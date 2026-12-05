// Workbench (T12, D5). The actual workbench replaces the
// fixture-only App: creation/reopen, resource navigation, typed
// property forms, an edit buffer with save/discard, preview, saved
// version selection, assistant conversation, proposal diff and
// approval/rejection, historical restoration and play entry. It
// reuses the T11 renderer/theme and the thin shared API client;
// T13 reuses the client and the shell.
//
// The edit buffer is a list of typed operations against one explicit
// saved base revision. It is separate from the immutable saved
// revision and from preview. Save and discard are explicit; a
// failed save keeps the buffer, a stale base never auto-rebases,
// and switching work, starting AI work, applying a proposal,
// restoring or playing all require save/discard first (an inline
// confirmation, never a silent loss). Theme switching never touches
// the buffer: theme state lives only in the shared controller.
//
// Work/base/buffer boundaries (review fix): every asynchronous
// completion is bound to the work and generation it was started
// for, so a late response can never overwrite another work's
// display; opening a work clears the old display immediately and
// the assistant/history panels are keyed by work, so no creator
// session, selected revision, pending message or frozen request
// crosses works. Edits are frozen while a save is in flight.
// The committed revision is never installed as the head without
// re-reading the authoritative head: a replay or another client's
// advance can leave the head ahead of the committed revision, and
// a failed follow-up read keeps the old head with the committed
// revision reported, never a stale head presented as current.
// Reloading the head while the buffer is dirty inspects only; the
// buffer stays tied to its original base until the author
// explicitly discards it or reconciles it.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ApiError,
  describeApiError,
  freezeRaw,
  LoreFrameClient,
  newRequestId,
  TransportError,
  type AssetSummary,
  type CapabilitySet,
  type FrozenRequest,
  type ProposalDetail,
  type ProposalSummary,
  type RevisionDetail,
  type WorkDefinition,
  type WorkSummary,
} from "./api";
import {
  applyOperations,
  buildManualSaveBody,
  newResourceId,
  removeElementOp,
  serializeOperations,
  upsertActionOp,
  upsertAssetOp,
  upsertCharacterOp,
  upsertElementOp,
  upsertPageOp,
  upsertVariableOp,
  upsertWorldbookOp,
  type Operation,
} from "./operations";
import { AppShell } from "./shell";
import { CreateWork } from "./CreateWork";
import { ResourceNav, type AddKind } from "./ResourceNav";
import {
  PropertyForms,
  selectionKey,
  selectionLabel,
  type ResourceSelection,
} from "./PropertyForms";
import { PreviewPane, type PreviewChoice } from "./PreviewPane";
import { AssistantPanel } from "./AssistantPanel";
import { ProposalReview } from "./ProposalReview";
import { HistoryPanel } from "./HistoryPanel";
import { PlayEntry } from "./PlayEntry";
import "./editor.css";

/** Buffer identity: one operation per target, replaced on re-edit. */
function bufferKey(op: Operation): string {
  switch (op.op) {
    case "set_title":
    case "set_opening":
    case "set_entry_page":
      return op.op;
    case "upsert_element":
      return `${op.op}:${op.pageId ?? ""}:${op.element?.id ?? ""}`;
    case "remove_element":
      return `${op.op}:${op.pageId ?? ""}:${op.elementId ?? ""}`;
    default:
      return `${op.op}:${op.id ?? ""}`;
  }
}

function replaceBufferOp(buffer: Operation[], op: Operation): Operation[] {
  const key = bufferKey(op);
  const index = buffer.findIndex((item) => bufferKey(item) === key);
  if (index >= 0) {
    const next = [...buffer];
    next[index] = op;
    return next;
  }
  return [...buffer, op];
}

/**
 * Build a manual-save frozen request with a single requestId shared
 * by the body text and the frozen envelope. (A body built with two
 * different IDs would fingerprint as a different request on retry.)
 */
function buildSaveFrozen(
  workId: string,
  baseRevisionId: string,
  operationsText: string,
): FrozenRequest {
  const requestId = newRequestId();
  return freezeRaw(
    "POST",
    `/api/works/${workId}/revisions`,
    requestId,
    buildManualSaveBody(requestId, baseRevisionId, operationsText),
  );
}

const LIST_PAGE_SIZE = 20;

/** A dirty-guard continuation: the explicitly resolved saved base. */
type GuardProceed = (baseRevisionId: string) => void;

/**
 * The operations text embedded verbatim in a manual-save frozen
 * body (the last field, so a textual slice preserves raw numeric
 * literals that a JSON round-trip would normalize away).
 */
function frozenOperationsText(frozen: FrozenRequest): string | null {
  const marker = ',"operations":';
  const index = frozen.body.lastIndexOf(marker);
  if (index < 0 || !frozen.body.endsWith("}")) return null;
  return frozen.body.slice(index + marker.length, -1);
}

interface ConfirmState {
  message: string;
  proceed: GuardProceed;
  // Whether the dialog may offer "Save and continue". Continuations
  // that pin the current head (proposal apply) must not offer it:
  // saving first advances the head past the pinned base, so the
  // server would reject the continuation as stale (and mark the
  // proposal conflicted). Those offer only discard-and-continue.
  allowSave: boolean;
}

export function Workbench() {
  const client = useMemo(() => new LoreFrameClient(), []);
  const [works, setWorks] = useState<WorkSummary[]>([]);
  const [worksCursor, setWorksCursor] = useState<string | undefined>(undefined);
  const [worksHasMore, setWorksHasMore] = useState(false);
  const [worksError, setWorksError] = useState<string | null>(null);
  const [openWorkId, setOpenWorkId] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);
  const [capabilities, setCapabilities] = useState<CapabilitySet | null>(null);
  const [assets, setAssets] = useState<AssetSummary[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);

  // Per-work editor state.
  const [head, setHead] = useState<RevisionDetail | null>(null);
  const [headError, setHeadError] = useState<string | null>(null);
  const [buffer, setBuffer] = useState<Operation[]>([]);
  // The revision the buffer's operations are authored against.
  // It is explicit, never derived from the current head: after a
  // replay or another client's advance the head can move past the
  // buffer's base, and the buffer stays tied to its original base
  // until the author discards or reconciles it.
  const [bufferBase, setBufferBase] = useState<string | null>(null);
  const [selection, setSelection] = useState<ResourceSelection | null>(null);
  const [previewChoice, setPreviewChoice] = useState<PreviewChoice | null>(null);
  const [proposals, setProposals] = useState<ProposalSummary[]>([]);
  const [proposalsCursor, setProposalsCursor] = useState<string | undefined>(undefined);
  const [proposalsHasMore, setProposalsHasMore] = useState(false);
  const [selectedProposal, setSelectedProposal] =
    useState<ProposalDetail | null>(null);
  const [playRevisionId, setPlayRevisionId] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<ConfirmState | null>(null);
  const [saving, setSaving] = useState(false);
  const [lostSave, setLostSave] = useState<FrozenRequest | null>(null);
  const [staleHead, setStaleHead] = useState<string | null>(null);
  const [committedRevisionId, setCommittedRevisionId] = useState<string | null>(null);
  const [inspectedHead, setInspectedHead] = useState<string | null>(null);
  // Invalid draft input in the property forms: it blocks save,
  // preview and navigation until corrected or discarded, so a save
  // can never silently submit the previous value while invalid
  // text is displayed. formEpoch remounts the forms on discard.
  const [formInvalid, setFormInvalid] = useState(false);
  const [formEpoch, setFormEpoch] = useState(0);

  // One work-scoped generation: incremented on every openWork, so
  // async completions can check they still belong to the open work.
  const workGenRef = useRef(0);
  const openWorkIdRef = useRef<string | null>(null);
  const savingRef = useRef(false);
  useEffect(() => {
    openWorkIdRef.current = openWorkId;
  }, [openWorkId]);
  useEffect(() => {
    savingRef.current = saving;
  }, [saving]);
  const isCurrent = useCallback(
    (gen: number, workId: string) =>
      workGenRef.current === gen && openWorkIdRef.current === workId,
    [],
  );

  // Dirty means the buffer has operations, or the form holds
  // invalid draft input that has not been published to the buffer.
  const dirty = buffer.length > 0 || formInvalid;

  const loadWorks = useCallback(
    async (cursor?: string) => {
      try {
        const page = await client.listWorks(LIST_PAGE_SIZE, cursor);
        if (cursor) {
          setWorks((prev) => [...prev, ...page.items]);
        } else {
          setWorks(page.items);
        }
        setWorksCursor(page.nextCursor);
        setWorksHasMore(Boolean(page.nextCursor));
      } catch (err: unknown) {
        setWorksError(describeApiError(err));
      }
    },
    [client],
  );

  useEffect(() => {
    void loadWorks();
    client
      .getCapabilities()
      .then(setCapabilities)
      .catch((err: unknown) => {
        setLoadError(
          `Capabilities unavailable: ${describeApiError(err)}`,
        );
      });
    client
      .listAssets()
      .then((page) => setAssets(page.items))
      .catch((err: unknown) => {
        setLoadError(
          `Asset catalog unavailable: ${describeApiError(err)}`,
        );
      });
  }, [client, loadWorks]);

  const loadHead = useCallback(
    async (workId: string, gen: number) => {
      try {
        const work = await client.getWork(workId);
        const detail = await client.getRevision(workId, work.headRevisionId);
        if (!isCurrent(gen, workId)) return null;
        setHead(detail);
        setHeadError(null);
        setPreviewChoice({ kind: "revision", revisionId: detail.revisionId });
        return detail;
      } catch (err) {
        if (!isCurrent(gen, workId)) return null;
        setHeadError(describeApiError(err));
        return null;
      }
    },
    [client, isCurrent],
  );

  const loadProposals = useCallback(
    async (workId: string, gen: number, cursor?: string) => {
      try {
        const page = await client.listProposals(workId, LIST_PAGE_SIZE, cursor);
        if (!isCurrent(gen, workId)) return;
        if (cursor) {
          setProposals((prev) => [...prev, ...page.items]);
        } else {
          setProposals(page.items);
        }
        setProposalsCursor(page.nextCursor);
        setProposalsHasMore(Boolean(page.nextCursor));
      } catch (err) {
        if (!isCurrent(gen, workId)) return;
        setError(describeApiError(err));
      }
    },
    [client, isCurrent],
  );

  const loadMoreProposals = useCallback(async () => {
    if (!openWorkId || !proposalsCursor) return;
    await loadProposals(openWorkId, workGenRef.current, proposalsCursor);
  }, [loadProposals, openWorkId, proposalsCursor]);

  const openWork = useCallback(
    (workId: string) => {
      workGenRef.current += 1;
      const gen = workGenRef.current;
      openWorkIdRef.current = workId;
      setOpenWorkId(workId);
      setShowCreate(false);
      // Clear the old display immediately: the previous head,
      // buffer, proposals and selection belong to another work, and
      // a late response for the previous work must have nothing to
      // overwrite.
      setHead(null);
      setHeadError(null);
      setBuffer([]);
      setBufferBase(null);
      setSelection(null);
      setSelectedProposal(null);
      setPlayRevisionId(null);
      setNotice(null);
      setError(null);
      setConfirm(null);
      setLostSave(null);
      setStaleHead(null);
      setCommittedRevisionId(null);
      setInspectedHead(null);
      setFormInvalid(false);
      setFormEpoch((epoch) => epoch + 1);
      setProposals([]);
      setProposalsCursor(undefined);
      setProposalsHasMore(false);
      void loadHead(workId, gen);
      void loadProposals(workId, gen);
    },
    [loadHead, loadProposals],
  );

  const workingDefinition: WorkDefinition | null = useMemo(() => {
    if (!head) return null;
    try {
      return applyOperations(head.definition, buffer);
    } catch (err) {
      setError(
        `Edit buffer is inconsistent: ${err instanceof Error ? err.message : String(err)}`,
      );
      return head.definition;
    }
  }, [head, buffer]);

  const operationsText = useMemo(() => serializeOperations(buffer), [buffer]);

  const requireClean = useCallback(
    (proceed: GuardProceed, message: string, opts?: { allowSave?: boolean }) => {
      if (!dirty) {
        proceed(bufferBase ?? head?.revisionId ?? "");
        return;
      }
      setConfirm({ message, proceed, allowSave: opts?.allowSave ?? true });
    },
    [dirty, bufferBase, head],
  );

  const save = useCallback(
    async (after?: (savedRevisionId: string) => void, frozen?: FrozenRequest) => {
      if (!head || !openWorkId) return;
      const gen = workGenRef.current;
      const workId = openWorkId;
      setSaving(true);
      setError(null);
      setLostSave(null);
      setStaleHead(null);
      setCommittedRevisionId(null);
      // The save is authored against the buffer's explicit base,
      // not the current head: the head may have advanced past the
      // buffer's base, and sending the head as the base would be a
      // silent rebase.
      const base = bufferBase ?? head.revisionId;
      const effective =
        frozen ?? buildSaveFrozen(workId, base, operationsText);
      try {
        const result = await client.saveRevision(workId, effective);
        // The committed revision is not the current head: another
        // client may have advanced the head between our commit and
        // this read, and a replay returns an older committed
        // revision. Re-read the authoritative head instead of
        // installing the returned revision.
        try {
          const work = await client.getWork(workId);
          const detail = await client.getRevision(workId, work.headRevisionId);
          if (!isCurrent(gen, workId)) return;
          setHead(detail);
          // The frozen request covered the whole buffer only when
          // its operations text matches the buffer exactly; if the
          // author edited after the response was lost, the newer
          // edits stay buffered against their original base.
          if (frozenOperationsText(effective) === operationsText) {
            setBuffer([]);
            setBufferBase(null);
          }
          setPreviewChoice({ kind: "revision", revisionId: detail.revisionId });
          setNotice(
            detail.revisionId === result.revisionId
              ? `Saved as revision ${result.revisionId}.`
              : `Saved as revision ${result.revisionId}; the head has since advanced to ${detail.revisionId}.`,
          );
        } catch (readErr) {
          // The commit succeeded (201) but the follow-up read
          // failed: the revision is committed and the displayed
          // head is stale. Keep the old head, say so, and offer a
          // reload; the committed operations leave the buffer.
          if (!isCurrent(gen, workId)) return;
          setCommittedRevisionId(result.revisionId);
          if (frozenOperationsText(effective) === operationsText) {
            setBuffer([]);
            setBufferBase(null);
          }
          setPreviewChoice({ kind: "revision", revisionId: result.revisionId });
          setError(
            `Saved as revision ${result.revisionId}, but the head could not be reloaded: ${describeApiError(readErr)}. The revision is committed; reload the head to see it.`,
          );
        }
        setConfirm(null);
        if (after && isCurrent(gen, workId)) after(result.revisionId);
      } catch (err) {
        if (!isCurrent(gen, workId)) return;
        if (err instanceof TransportError) {
          // Response lost: the outcome is unknown. Keep the frozen
          // request for an explicit retry with byte-identical body
          // and requestId; the buffer stays dirty either way. While
          // it is unresolved, no new save may be built: a fresh
          // requestId would risk a duplicate revision if the lost
          // one committed.
          setLostSave(effective);
          setError(
            "The save response was lost. Retry with the same request to replay the committed revision.",
          );
        } else if (err instanceof ApiError && err.code === "stale_revision") {
          const current = String(
            (err.context as { currentHeadRevisionId?: unknown })
              .currentHeadRevisionId ?? "",
          );
          setStaleHead(current);
          setError(
            `Stale base: ${describeApiError(err)} The head moved${current ? ` to ${current}` : ""}. Reload the head and reconcile explicitly; the buffer is kept and never auto-rebased.`,
          );
        } else {
          setError(describeApiError(err));
        }
      } finally {
        setSaving(false);
      }
    },
    [client, openWorkId, head, bufferBase, operationsText, isCurrent],
  );

  const discard = useCallback(() => {
    setBuffer([]);
    setBufferBase(null);
    // Remount the forms so invalid draft text is cleared too.
    setFormEpoch((epoch) => epoch + 1);
    setFormInvalid(false);
    setNotice("Unsaved edits discarded.");
    setConfirm(null);
  }, []);

  const reloadHead = useCallback(async () => {
    if (!openWorkId) return;
    const gen = workGenRef.current;
    const workId = openWorkId;
    try {
      const work = await client.getWork(workId);
      const detail = await client.getRevision(workId, work.headRevisionId);
      if (!isCurrent(gen, workId)) return;
      if (buffer.length > 0) {
        // Inspect only: the buffer stays tied to its original base.
        // Installing the new head here would silently rebase the
        // buffer onto it, so the next save would commit against a
        // base the author never reconciled.
        setInspectedHead(detail.revisionId);
        setNotice(
          `The current head is ${detail.revisionId}; your edits are still based on ${head?.revisionId}. Discard the buffer to work from the new head.`,
        );
      } else {
        setHead(detail);
        setPreviewChoice({ kind: "revision", revisionId: detail.revisionId });
        setInspectedHead(null);
        setNotice(`Reloaded head ${detail.revisionId}.`);
      }
    } catch (err) {
      if (!isCurrent(gen, workId)) return;
      setError(describeApiError(err));
    }
  }, [client, openWorkId, buffer.length, head, isCurrent]);

  const onOperation = useCallback(
    (op: Operation) => {
      // Edits are frozen while a save is in flight: the buffer is
      // being committed, and an edit made during the save would
      // otherwise be lost when the save clears the buffer. The
      // forms are also disabled (fieldset) while saving; this is
      // the backstop for programmatic callers.
      if (savingRef.current) return;
      // The first operation pins the buffer's base to the current
      // head; later operations keep that base.
      setBufferBase((prev) => prev ?? head?.revisionId ?? null);
      setBuffer((prev) => {
        let next = replaceBufferOp(prev, op);
        // Layout conversion: a chat layout forbids rectangles, so
        // switching a page to chat strips the rects of its elements
        // (the elements survive; only the inapplicable attribute is
        // converted away). A rect can also be removed explicitly
        // per element.
        if (op.op === "upsert_page" && op.page?.layout.kind === "chat") {
          const page = workingDefinition?.pages[op.id ?? ""];
          for (const element of page?.elements ?? []) {
            if (element.rect) {
              next = replaceBufferOp(
                next,
                upsertElementOp(op.id ?? "", { ...element, rect: undefined }),
              );
            }
          }
        }
        return next;
      });
      setNotice(null);
    },
    [head, workingDefinition],
  );

  const onRemoveElement = useCallback(
    (pageId: string, elementId: string) => {
      if (savingRef.current) return;
      // A never-saved addition is cancelled outright: dropping its
      // upsert and emitting remove_element would make the server
      // reject the save (the element does not exist in the base).
      // An element that exists in the base keeps its remove.
      const inBase =
        head?.definition.pages[pageId]?.elements.some(
          (element) => element.id === elementId,
        ) ?? false;
      setBuffer((prev) => {
        const without = prev.filter(
          (op) =>
            !(
              op.op === "upsert_element" &&
              op.pageId === pageId &&
              op.element?.id === elementId
            ),
        );
        if (inBase) return [...without, removeElementOp(pageId, elementId)];
        return without;
      });
      setSelection((prev) =>
        prev && prev.kind === "element" && prev.id === elementId ? null : prev,
      );
    },
    [head],
  );

  const onAdd = useCallback(
    (kind: AddKind, pageId?: string) => {
      if (!workingDefinition || savingRef.current) return;
      switch (kind) {
        case "character": {
          const id = newResourceId("character");
          onOperation(
            upsertCharacterOp(id, { name: "New character", persona: "" }),
          );
          setSelection({ kind: "character", id });
          break;
        }
        case "page": {
          const id = newResourceId("page");
          onOperation(
            upsertPageOp(id, {
              title: "New page",
              layout: {
                kind: "chat",
                characterId:
                  Object.keys(workingDefinition.characters)[0] ?? "",
              },
            }),
          );
          setSelection({ kind: "page", id });
          break;
        }
        case "element": {
          if (!pageId) return;
          const id = newResourceId("element");
          onOperation(
            upsertElementOp(pageId, { id, kind: "text", text: "New text" }),
          );
          setSelection({ kind: "element", pageId, id });
          break;
        }
        case "action": {
          const id = newResourceId("action");
          onOperation(
            upsertActionOp(id, { effects: [{ kind: "notify", text: "" }] }),
          );
          setSelection({ kind: "action", id });
          break;
        }
        case "variable": {
          const id = newResourceId("variable");
          onOperation(upsertVariableOp(id, { type: "string", default: "" }));
          setSelection({ kind: "variable", id });
          break;
        }
        case "worldbook": {
          const id = newResourceId("entry");
          onOperation(
            upsertWorldbookOp(id, { enabled: true, keywords: [], content: "" }),
          );
          setSelection({ kind: "worldbook", id });
          break;
        }
        case "asset": {
          const id = newResourceId("asset");
          const first = assets[0]?.catalogId ?? "";
          onOperation(upsertAssetOp(id, { kind: "image", catalogId: first }));
          setSelection({ kind: "asset", id });
          break;
        }
      }
    },
    [workingDefinition, assets, onOperation],
  );

  const onSelectResource = useCallback(
    (next: ResourceSelection) => {
      if (formInvalid) {
        setError(
          "Fix the invalid field value, or discard the form, before switching resources.",
        );
        return;
      }
      setError(null);
      setSelection(next);
    },
    [formInvalid],
  );

  const onFormValidityChange = useCallback((valid: boolean) => {
    setFormInvalid(!valid);
    if (valid) {
      setError((prev) =>
        prev ===
        "Fix the invalid field value, or discard the form, before switching resources."
          ? null
          : prev,
      );
    }
  }, []);

  const openProposal = useCallback(
    async (proposalId: string, gen?: number, workId?: string) => {
      const g = gen ?? workGenRef.current;
      const wid = workId ?? openWorkIdRef.current;
      if (!wid) return;
      try {
        const detail = await client.getProposal(proposalId);
        if (!isCurrent(g, wid)) return;
        setSelectedProposal(detail);
        setPreviewChoice({ kind: "proposal", proposalId });
      } catch (err) {
        if (!isCurrent(g, wid)) return;
        setError(describeApiError(err));
      }
    },
    [client, isCurrent],
  );

  const handleProposalSaved = useCallback(
    async (proposalId: string) => {
      if (!openWorkId) return;
      const gen = workGenRef.current;
      const workId = openWorkId;
      await loadProposals(workId, gen);
      await openProposal(proposalId, gen, workId);
    },
    [loadProposals, openProposal, openWorkId],
  );

  const handleApplied = useCallback(
    async (appliedRevisionId: string) => {
      if (!openWorkId) return;
      const gen = workGenRef.current;
      const workId = openWorkId;
      // The apply is gated on a clean buffer, so nothing is
      // cleared here. Re-read the authoritative head instead of
      // installing the applied revision: another client may have
      // advanced past it, and a failed follow-up read keeps the
      // old head with the committed revision reported.
      try {
        const work = await client.getWork(workId);
        const detail = await client.getRevision(workId, work.headRevisionId);
        if (!isCurrent(gen, workId)) return;
        setHead(detail);
        setPreviewChoice({ kind: "revision", revisionId: detail.revisionId });
        setNotice(
          detail.revisionId === appliedRevisionId
            ? `Proposal applied as revision ${appliedRevisionId}.`
            : `Proposal applied as revision ${appliedRevisionId}; the head is now ${detail.revisionId}.`,
        );
      } catch (readErr) {
        if (!isCurrent(gen, workId)) return;
        setCommittedRevisionId(appliedRevisionId);
        setError(
          `Proposal applied as revision ${appliedRevisionId}, but the head could not be reloaded: ${describeApiError(readErr)}. The revision is committed; reload the head to see it.`,
        );
      }
      setSelectedProposal(null);
      await loadProposals(workId, gen);
    },
    [client, openWorkId, loadProposals, isCurrent],
  );

  const handleRejected = useCallback(async () => {
    if (!openWorkId) return;
    const gen = workGenRef.current;
    setSelectedProposal(null);
    await loadProposals(openWorkId, gen);
    setNotice("Proposal rejected; the work is unchanged.");
  }, [loadProposals, openWorkId]);

  const handleRestored = useCallback(
    async (revisionId: string) => {
      if (!openWorkId) return;
      const gen = workGenRef.current;
      const workId = openWorkId;
      // Same head discipline as save/apply: re-read the
      // authoritative head; a failed read keeps the old head with
      // the committed revision reported.
      try {
        const work = await client.getWork(workId);
        const detail = await client.getRevision(workId, work.headRevisionId);
        if (!isCurrent(gen, workId)) return;
        setHead(detail);
        setPreviewChoice({ kind: "revision", revisionId: detail.revisionId });
        setNotice(
          detail.revisionId === revisionId
            ? `Restored as new head revision ${revisionId}.`
            : `Restored as new head revision ${revisionId}; the head is now ${detail.revisionId}.`,
        );
      } catch (readErr) {
        if (!isCurrent(gen, workId)) return;
        setCommittedRevisionId(revisionId);
        setError(
          `Restored as new head revision ${revisionId}, but the head could not be reloaded: ${describeApiError(readErr)}. The revision is committed; reload the head to see it.`,
        );
      }
    },
    [client, openWorkId, isCurrent],
  );

  const previewForPane: PreviewChoice =
    previewChoice ??
    (head
      ? { kind: "revision", revisionId: head.revisionId }
      : { kind: "manual" });

  return (
    <AppShell
      title="LoreFrame"
      toolbar={
        <>
          <label htmlFor="work-select">Work: </label>
          <select
            id="work-select"
            value={openWorkId ?? ""}
            onChange={(event) => {
              const value = event.target.value;
              if (value) {
                requireClean(
                  () => openWork(value),
                  "Save or discard your edits before switching works.",
                );
              }
            }}
          >
            <option value="">Select a work</option>
            {works.map((work) => (
              <option key={work.workId} value={work.workId}>
                {work.title}
              </option>
            ))}
          </select>{" "}
          <button
            type="button"
            className="ed-button"
            onClick={() =>
              requireClean(
                () => {
                  setShowCreate(true);
                  openWorkIdRef.current = null;
                  setOpenWorkId(null);
                },
                "Save or discard your edits before creating a new work.",
              )
            }
          >
            New work
          </button>
          {head ? (
            <>
              <button
                type="button"
                className="ed-button ed-button-primary"
                disabled={!dirty || saving || formInvalid || lostSave !== null}
                onClick={() => void save()}
              >
                {saving ? "Saving…" : "Save"}
              </button>
              {lostSave ? (
                <>
                  <button
                    type="button"
                    className="ed-button"
                    disabled={saving}
                    onClick={() => void save(undefined, lostSave)}
                  >
                    Retry the same save
                  </button>
                  <button
                    type="button"
                    className="ed-button"
                    disabled={saving}
                    title="Abandon the lost save request. The next save builds a fresh request; if the lost one committed, the server fences the duplicate with a stale-base error."
                    onClick={() => {
                      setLostSave(null);
                      setError(null);
                      setNotice(
                        "Lost save discarded. Save again to commit the buffered edits with a fresh request.",
                      );
                    }}
                  >
                    Discard lost save
                  </button>
                </>
              ) : null}
              <button
                type="button"
                className="ed-button"
                disabled={!dirty || saving}
                onClick={() =>
                  setConfirm({
                    message: "Discard all unsaved edits?",
                    proceed: () => discard(),
                    // A pure discard confirm never offers save:
                    // saving and then discarding would be nonsense.
                    allowSave: false,
                  })
                }
              >
                Discard
              </button>
              {dirty ? <span className="ed-dirty">● Unsaved edits</span> : null}
            </>
          ) : null}
        </>
      }
      navigation={
        head && workingDefinition ? (
          <fieldset disabled={saving} className="ed-freeze">
            <ResourceNav
              definition={workingDefinition}
              selection={selection}
              onSelect={onSelectResource}
              onAdd={onAdd}
            />
          </fieldset>
        ) : undefined
      }
      side={
        head && openWorkId ? (
          <>
            <AssistantPanel
              key={openWorkId}
              client={client}
              workId={openWorkId}
              headRevisionId={head.revisionId}
              selection={selection}
              dirty={dirty}
              onDirtyGuard={(proceed) =>
                requireClean(
                  proceed,
                  "Save or discard your edits before the creator works against the saved head.",
                )
              }
              onProposalSaved={handleProposalSaved}
            />
            {selectedProposal ? (
              <>
                <button
                  type="button"
                  className="ed-button"
                  onClick={() => setSelectedProposal(null)}
                >
                  Back to proposals
                </button>
                <ProposalReview
                  client={client}
                  proposal={selectedProposal}
                  dirty={dirty}
                  onDirtyGuard={(proceed) =>
                    requireClean(
                      proceed,
                      "Save or discard your edits before rejecting a proposal.",
                    )
                  }
                  // Applying pins the proposal's base revision, so
                  // saving first is not offered: it would advance
                  // the head past that base and the apply would fail
                  // as stale (marking the proposal conflicted).
                  onDirtyGuardApply={(proceed) =>
                    requireClean(
                      proceed,
                      "Applying pins this proposal's base revision. Discard your edits to apply now, or cancel and save them separately — saving first would make this proposal stale.",
                      { allowSave: false },
                    )
                  }
                  onApplied={handleApplied}
                  onRejected={handleRejected}
                  onRefreshed={setSelectedProposal}
                  onPreview={(proposalId) =>
                    setPreviewChoice({ kind: "proposal", proposalId })
                  }
                />
              </>
            ) : null}
            {proposals.length > 0 ? (
              <div className="ed-panel">
                <h2>Proposals</h2>
                <ul className="ed-list">
                  {proposals.map((proposal) => (
                    <li key={proposal.proposalId}>
                      <span>
                        {proposal.proposalId} — base{" "}
                        {proposal.baseRevisionId} — {proposal.status}
                      </span>
                      <span className="ed-spacer" />
                      <button
                        type="button"
                        className="ed-button"
                        onClick={() => void openProposal(proposal.proposalId)}
                      >
                        Review {proposal.proposalId}
                      </button>
                    </li>
                  ))}
                </ul>
                {proposalsHasMore ? (
                  <button
                    type="button"
                    className="ed-button"
                    onClick={() => void loadMoreProposals()}
                  >
                    Load more proposals
                  </button>
                ) : null}
              </div>
            ) : null}
          </>
        ) : undefined
      }
    >
      {worksError ? (
        <p className="ed-status ed-status-error" role="alert">
          Could not list works: {worksError}
        </p>
      ) : null}
      {loadError ? (
        <p className="ed-status ed-status-error" role="alert">
          {loadError}
        </p>
      ) : null}
      {showCreate ? (
        <CreateWork
          client={client}
          assets={assets}
          onCreated={(workId) => {
            void loadWorks();
            openWork(workId);
          }}
          onCancel={() => setShowCreate(false)}
        />
      ) : !openWorkId ? (
        <div className="ed-panel">
          <h2>Works</h2>
          {works.length === 0 ? (
            <p className="ed-status">
              No works yet. Create one to start authoring.
            </p>
          ) : (
            <>
              <ul className="ed-list">
                {works.map((work) => (
                  <li key={work.workId}>
                    <span>
                      {work.title}
                      <br />
                      <span className="ed-status">
                        Head {work.headRevisionId}; updated {work.updatedAt}
                      </span>
                    </span>
                    <span className="ed-spacer" />
                    <button
                      type="button"
                      className="ed-button"
                      onClick={() =>
                        requireClean(
                          () => openWork(work.workId),
                          "Save or discard your edits before switching works.",
                        )
                      }
                    >
                      Open
                    </button>
                  </li>
                ))}
              </ul>
              {worksHasMore ? (
                <button
                  type="button"
                  className="ed-button"
                  onClick={() => void loadWorks(worksCursor)}
                >
                  Load more works
                </button>
              ) : null}
            </>
          )}
        </div>
      ) : !head || !workingDefinition ? (
        <div className="ed-panel">
          <h2>Opening work…</h2>
          {headError ? (
            <p className="ed-status ed-status-error" role="alert">
              {headError}
            </p>
          ) : (
            <p className="ed-status">Loading the saved head revision…</p>
          )}
        </div>
      ) : (
        <>
          <div className="ed-panel">
            <h2>{head.title}</h2>
            <p className="ed-status">
              Head revision {head.revisionId} ({head.source});{" "}
              {buffer.length} buffered operation(s).
              {buffer.length > 0 && bufferBase && bufferBase !== head.revisionId
                ? ` Buffer is based on ${bufferBase}; the head has advanced.`
                : ""}
            </p>
            {notice ? (
              <p className="ed-status ed-status-success" role="status">
                {notice}
              </p>
            ) : null}
            {error ? (
              <p className="ed-status ed-status-error" role="alert">
                {error}
              </p>
            ) : null}
            {inspectedHead ? (
              <p className="ed-status" role="status">
                Current head is {inspectedHead}; your edits are based on{" "}
                {head.revisionId}.
              </p>
            ) : null}
            {committedRevisionId ? (
              <p className="ed-status" role="status">
                Committed revision {committedRevisionId} is saved; reload the
                head to see it.
              </p>
            ) : null}
            {staleHead ? (
              <button
                type="button"
                className="ed-button"
                onClick={() => void reloadHead()}
              >
                Reload head {staleHead}
              </button>
            ) : null}
            {confirm ? (
              <div
                className="ed-confirm"
                role="alertdialog"
                aria-label="Unsaved edits"
              >
                <p>{confirm.message}</p>
                <div className="ed-actions">
                  {confirm.allowSave ? (
                    <button
                      type="button"
                      className="ed-button ed-button-primary"
                      disabled={saving || formInvalid || lostSave !== null}
                      onClick={() => {
                        const proceed = confirm.proceed;
                        void save(proceed);
                      }}
                    >
                      Save and continue
                    </button>
                  ) : null}
                  <button
                    type="button"
                    className="ed-button"
                    onClick={() => {
                      const proceed = confirm.proceed;
                      discard();
                      proceed(head.revisionId);
                    }}
                  >
                    Discard and continue
                  </button>
                  <button
                    type="button"
                    className="ed-button"
                    onClick={() => setConfirm(null)}
                  >
                    Cancel
                  </button>
                </div>
              </div>
            ) : null}
          </div>

          <div className="ed-panel">
            <h2>Edit</h2>
            {selection ? (
              <fieldset disabled={saving} className="ed-freeze">
                <h3>{selectionLabel(selection)}</h3>
                <PropertyForms
                  key={`${selectionKey(selection)}:${head.revisionId}:${formEpoch}`}
                  definition={workingDefinition}
                  selection={selection}
                  assets={assets}
                  capabilities={capabilities}
                  onOperation={onOperation}
                  onRemoveElement={onRemoveElement}
                  onValidityChange={onFormValidityChange}
                />
              </fieldset>
            ) : (
              <p className="ed-status">
                Select a resource to edit it. Unsaved edits are kept in the
                buffer until you save or discard them.
              </p>
            )}
          </div>

          <div className="ed-panel">
            <h2>Preview source</h2>
            <div className="ed-actions">
              <button
                type="button"
                className="ed-button"
                aria-pressed={previewForPane.kind === "revision"}
                onClick={() =>
                  setPreviewChoice({
                    kind: "revision",
                    revisionId: head.revisionId,
                  })
                }
              >
                Saved revision
              </button>
              <button
                type="button"
                className="ed-button"
                aria-pressed={previewForPane.kind === "manual"}
                onClick={() => setPreviewChoice({ kind: "manual" })}
              >
                Unsaved edits
              </button>
              <button
                type="button"
                className="ed-button"
                aria-pressed={previewForPane.kind === "proposal"}
                disabled={!selectedProposal}
                onClick={() =>
                  selectedProposal &&
                  setPreviewChoice({
                    kind: "proposal",
                    proposalId: selectedProposal.proposalId,
                  })
                }
              >
                Proposal
                {selectedProposal ? ` ${selectedProposal.proposalId}` : ""}
              </button>
            </div>
          </div>

          <PreviewPane
            key={`${openWorkId}:${head.revisionId}`}
            client={client}
            workId={openWorkId}
            definition={workingDefinition}
            choice={previewForPane}
            baseRevisionId={head.revisionId}
            operationsText={operationsText}
            allowSelect={
              previewForPane.kind === "manual" ||
              (previewForPane.kind === "revision" &&
                previewForPane.revisionId === head.revisionId)
            }
            selectedElementId={
              selection?.kind === "element" ? selection.id : null
            }
            onSelectElement={(pageId, elementId) =>
              setSelection({ kind: "element", pageId, id: elementId })
            }
          />

          <HistoryPanel
            key={openWorkId}
            client={client}
            workId={openWorkId}
            headRevisionId={head.revisionId}
            dirty={dirty}
            onDirtyGuard={(proceed) =>
              requireClean(
                proceed,
                "Save or discard your edits before restoring a historical revision.",
              )
            }
            onPreviewRevision={(revisionId) =>
              setPreviewChoice({ kind: "revision", revisionId })
            }
            onPlayRevision={(revisionId) =>
              requireClean(
                () => setPlayRevisionId(revisionId),
                "Save or discard your edits before playing a saved revision.",
              )
            }
            onRestored={handleRestored}
          />

          {playRevisionId ? (
            <PlayEntry
              key={playRevisionId}
              client={client}
              workId={openWorkId}
              revisionId={playRevisionId}
              onClose={() => setPlayRevisionId(null)}
            />
          ) : null}
        </>
      )}
    </AppShell>
  );
}
