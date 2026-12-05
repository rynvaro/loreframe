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
// Reloading installs the authoritative head separately from the
// pinned draft. A stale draft cannot be saved or silently rebased.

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
} from "../api";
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
  beforeProceed?: () => boolean;
}

/**
 * A head-changing operation whose outcome is unknown: the request
 * was sent, the response was lost, and the server may or may not
 * have committed it. The frozen request is the operation's
 * identity: a retry replays the exact URL, body and requestId.
 */
export type HeadOperation =
  | {
      kind: "save";
      workId: string;
      generation: number;
      baseRevisionId: string;
      frozen: FrozenRequest;
    }
  | {
      kind: "restore";
      workId: string;
      generation: number;
      baseRevisionId: string;
      targetRevisionId: string;
      frozen: FrozenRequest;
    }
  | {
      kind: "apply" | "reject";
      workId: string;
      generation: number;
      proposalId: string;
      frozen: FrozenRequest;
    };

/**
 * Workbench-owned unresolved head-operation state. The token
 * protects an in-flight execution; recovery protects the logical
 * operation when no execution is in flight. One admission helper
 * checks both, synchronously, for every normal mutation, frozen
 * retry, reload and dirty continuation. `sync-required` (finding
 * 3's state) appears here only as the explicit-abandonment
 * target: a commit known to have happened, or possibly happened,
 * whose head has not been re-read yet.
 */
export type Recovery =
  | { kind: "none" }
  | { kind: "unknown"; operation: HeadOperation }
  | {
      kind: "sync-required";
      workId: string;
      generation: number;
      committedRevisionId?: string;
      reason: string;
    };

/** A parent-initiated retry of a panel-owned operation. */
export type RetrySignal = { operation: HeadOperation; nonce: number };

/** Two operations are the same retry target when they are the same frozen request. */
export function sameHeadOperation(a: HeadOperation, b: HeadOperation): boolean {
  return (
    a.kind === b.kind &&
    a.workId === b.workId &&
    a.generation === b.generation &&
    a.frozen.requestId === b.frozen.requestId &&
    a.frozen.method === b.frozen.method &&
    a.frozen.url === b.frozen.url &&
    a.frozen.body === b.frozen.body
  );
}

function describeHeadOperation(op: HeadOperation): string {
  switch (op.kind) {
    case "save":
      return `save for work ${op.workId} (base ${op.baseRevisionId})`;
    case "restore":
      return `restore of ${op.targetRevisionId} in work ${op.workId}`;
    case "apply":
      return `apply for proposal ${op.proposalId}`;
    case "reject":
      return `reject for proposal ${op.proposalId}`;
  }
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
  const [head, setHeadState] = useState<RevisionDetail | null>(null);
  const headRef = useRef<RevisionDetail | null>(null);
  const setHead = useCallback((next: RevisionDetail | null) => {
    headRef.current = next;
    setHeadState(next);
  }, []);
  const [headError, setHeadError] = useState<string | null>(null);
  const [buffer, setBuffer] = useState<Operation[]>([]);
  // The revision the buffer's operations are authored against.
  // It is explicit, never derived from the current head: after a
  // replay or another client's advance the head can move past the
  // buffer's base, and the buffer stays tied to its original base
  // until the author discards or reconciles it.
  const [bufferBase, setBufferBase] = useState<string | null>(null);
  // The definition the buffer's operations are authored against:
  // the head's definition at the moment the buffer was first
  // pinned. The working definition is always computed from this
  // base, never from a newer head, so old-base operations are
  // never displayed or previewed over a new head.
  const [baseDefinition, setBaseDefinition] = useState<WorkDefinition | null>(null);
  const [selection, setSelection] = useState<ResourceSelection | null>(null);
  const [previewChoice, setPreviewChoice] = useState<PreviewChoice | null>(null);
  const [proposals, setProposals] = useState<ProposalSummary[]>([]);
  const [proposalsCursor, setProposalsCursor] = useState<string | undefined>(undefined);
  const [proposalsHasMore, setProposalsHasMore] = useState(false);
  const [selectedProposal, setSelectedProposal] =
    useState<ProposalDetail | null>(null);
  const [playRevisionId, setPlayRevisionId] = useState<string | null>(null);
  // Creation risk belongs to the mounted entry, not to the head lock.
  const creationRisksRef = useRef<{
    creator: FrozenRequest | null;
    play: FrozenRequest | null;
  }>({ creator: null, play: null });
  const playEntryRef = useRef<object | null>(null);
  const activePlayEntry = playEntryRef.current;
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<ConfirmState | null>(null);
  const [saving, setSaving] = useState(false);
  // One unresolved head operation, owned by the workbench: a lost
  // save, restore or proposal action keeps its identity and frozen
  // request here (not in the panel that started it), so switching
  // proposals, closing a panel or switching works cannot silently
  // drop the only retry handle. The ref is the synchronous
  // admission authority; the state mirrors it for rendering.
  const [recovery, setRecovery] = useState<Recovery>({ kind: "none" });
  const recoveryRef = useRef<Recovery>({ kind: "none" });
  const setRecoveryState = useCallback((next: Recovery) => {
    recoveryRef.current = next;
    setRecovery(next);
  }, []);
  // A parent-initiated retry of a panel-owned operation
  // (apply/reject/restore): the owning panel runs it in an effect
  // when the nonce changes and the operation matches its retained
  // one. The save retry is executed by the workbench directly.
  const [retrySignal, setRetrySignal] = useState<RetrySignal | null>(null);
  const retrySignalNonceRef = useRef(0);
  // Explicit abandonment is a two-step confirmation: abandoning
  // is not a rollback, so the author confirms knowing the server
  // may have committed the request.
  const [abandonArmed, setAbandonArmed] = useState(false);
  useEffect(() => {
    setAbandonArmed(false);
  }, [recovery]);
  const [staleHead, setStaleHead] = useState<string | null>(null);
  const [committedRevisionId, setCommittedRevisionId] = useState<string | null>(null);
  const [inspectedHead, setInspectedHead] = useState<string | null>(null);
  // A session close that failed while its panel was unmounting
  // (a work switch): the session id and a bounded manual retry
  // live here, where the author still is, instead of being
  // swallowed by the unmounting panel.
  const [cleanupFailure, setCleanupFailure] = useState<{
    kind: "creator" | "play";
    sessionId: string;
    message: string;
  } | null>(null);
  // Invalid draft input in the property forms: it blocks save,
  // preview and navigation until corrected or discarded, so a save
  // can never silently submit the previous value while invalid
  // text is displayed. formEpoch remounts the forms on discard.
  const [formInvalid, setFormInvalid] = useState(false);
  const [formEpoch, setFormEpoch] = useState(0);

  // One work-scoped generation: incremented on every openWork, so
  // async completions can check they still belong to the open work.
  // The state mirrors the ref for rendering: children receive the
  // generation as a prop and capture it when an action starts, so
  // a late callback carries the generation of the operation that
  // started it, not the workbench's current one.
  const [workGen, setWorkGen] = useState(0);
  const workGenRef = useRef(0);
  const openWorkIdRef = useRef<string | null>(null);
  useEffect(() => {
    openWorkIdRef.current = openWorkId;
  }, [openWorkId]);

  // One exclusive admission token for head-changing operations
  // (save, apply, reject, restore, reload), including retries
  // and clean paths: at most one top-level operation may hold it
  // at a time. acquireMutation returns the token when the gate is
  // free and null when another operation owns it — a refusal, not
  // a queue. The ref is authoritative and the check-and-set is
  // synchronous, so two operations racing in the same tick cannot
  // both acquire. releaseMutation drops only the token it is
  // given, so a late finally cannot release a newer operation's
  // token. A child hands the token it acquired to the parent's
  // follow-up head refresh (handleApplied/handleRestored) instead
  // of the refresh acquiring a second operation; the token is held
  // until that authoritative read finishes. The state mirror only
  // drives disabled rendering.
  // Selection reads issued before a head operation must not replace
  // its owning proposal, even if they return after the token is released.
  const proposalSeqRef = useRef(0);
  const mutationTokenRef = useRef<object | null>(null);
  const [mutationHeld, setMutationHeld] = useState(false);
  const busy = mutationHeld;
  // One admission helper for head operations: it checks BOTH the
  // execution token and the unresolved-operation recovery,
  // synchronously, so every normal mutation, frozen retry, reload
  // and dirty continuation routes through the same refusal. A
  // retry is admitted only when it is the exact retained
  // operation; anything else is refused while an operation is
  // unresolved. A reload is admitted while sync-required (that is
  // its recovery path) but not while an operation is unknown.
  const admissionRefusal = useCallback(
    (retryOf?: HeadOperation, reload = false): string | null => {
      if (mutationTokenRef.current !== null) {
        return "A save, apply or restore is still in progress; wait for it to finish before starting another action.";
      }
      const rec = recoveryRef.current;
      if (rec.kind === "unknown") {
        if (retryOf && sameHeadOperation(rec.operation, retryOf)) {
          return null;
        }
        if (reload) {
          return `The ${describeHeadOperation(rec.operation)} response was lost. Retry the same ${rec.operation.kind} or abandon it before reloading the head.`;
        }
        return `The ${describeHeadOperation(rec.operation)} response was lost. Retry the same ${rec.operation.kind} or abandon it before starting another action.`;
      }
      if (rec.kind === "sync-required" && !reload) {
        return "The head needs to be reloaded before any new head write: reload the head first.";
      }
      return null;
    },
    [],
  );
  const acquireMutation = useCallback(
    (retryOf?: HeadOperation): object | null => {
      if (admissionRefusal(retryOf) !== null) return null;
      proposalSeqRef.current += 1;
      const token = {};
      mutationTokenRef.current = token;
      setMutationHeld(true);
      return token;
    },
    [admissionRefusal],
  );
  const acquireReload = useCallback((): object | null => {
    if (admissionRefusal(undefined, true) !== null) return null;
    proposalSeqRef.current += 1;
    const token = {};
    mutationTokenRef.current = token;
    setMutationHeld(true);
    return token;
  }, [admissionRefusal]);
  const releaseMutation = useCallback((token: object) => {
    if (mutationTokenRef.current !== token) return;
    mutationTokenRef.current = null;
    setMutationHeld(false);
  }, []);
  // A ref mirror of the buffer for reads that complete after an
  // await: decisions about the buffer must use its state at
  // completion time, never the length captured at invocation.
  const bufferRef = useRef<Operation[]>([]);
  useEffect(() => {
    bufferRef.current = buffer;
  }, [buffer]);
  // A ref mirror of the selected proposal: a late proposal
  // refetch (reconciliation after a lost apply/reject) is accepted
  // only when it is the proposal still selected, so it can never
  // replace an unrelated selection.
  const selectedProposalRef = useRef<ProposalDetail | null>(null);
  useEffect(() => {
    selectedProposalRef.current = selectedProposal;
  }, [selectedProposal]);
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
      // An unresolved head operation is never silently cleared by
      // a work switch: the author must retry or explicitly abandon
      // it first (the dirty guard routes there). Refusing the
      // switch is the backstop; the guard dialog normally prevents
      // reaching it. A sync-required marker, by contrast, is an
      // explicit exit: the new work re-reads its head fresh.
      if (recoveryRef.current.kind === "unknown") {
        const op = recoveryRef.current.operation;
        setError(
          `The ${describeHeadOperation(op)} response was lost. Retry the same ${op.kind} or abandon it before switching works.`,
        );
        return;
      }
      workGenRef.current += 1;
      const gen = workGenRef.current;
      setWorkGen(gen);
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
      setBaseDefinition(null);
      setSelection(null);
      setSelectedProposal(null);
      setPlayRevisionId(null);
      playEntryRef.current = null;
      creationRisksRef.current = { creator: null, play: null };
      setNotice(null);
      setError(null);
      setConfirm(null);
      setStaleHead(null);
      setCommittedRevisionId(null);
      setRecoveryState({ kind: "none" });
      setRetrySignal(null);
      setInspectedHead(null);
      setFormInvalid(false);
      setFormEpoch((epoch) => epoch + 1);
      setProposals([]);
      setProposalsCursor(undefined);
      setProposalsHasMore(false);
      void loadHead(workId, gen);
      void loadProposals(workId, gen);
    },
    [loadHead, loadProposals, setRecoveryState],
  );

  const workingDefinition: WorkDefinition | null = useMemo(() => {
    if (!head) return null;
    // The buffer is applied to its pinned base definition, never
    // to a newer head: after another client's advance the head can
    // move past the buffer's base, and applying old-base operations
    // over the new head would display (and preview) edits the
    // author never made against that head. While the buffer is
    // empty the base follows the head.
    const base =
      buffer.length > 0 ? (baseDefinition ?? head.definition) : head.definition;
    try {
      return applyOperations(base, buffer);
    } catch (err) {
      setError(
        `Edit buffer is inconsistent: ${err instanceof Error ? err.message : String(err)}`,
      );
      return head.definition;
    }
  }, [head, buffer, baseDefinition]);

  useEffect(() => {
    if (buffer.length === 0) {
      setBufferBase(null);
      setBaseDefinition(null);
      setInspectedHead(null);
    }
  }, [buffer.length]);

  const operationsText = useMemo(() => serializeOperations(buffer), [buffer]);
  const staleDraft = buffer.length > 0 && bufferBase !== null &&
    (bufferBase !== head?.revisionId ||
      (inspectedHead !== null && inspectedHead !== bufferBase));
  const editsBlocked = busy || recovery.kind !== "none";

  const requireClean = useCallback(
    (
      proceed: GuardProceed,
      message: string,
      opts?: { allowSave?: boolean; headWrite?: boolean; sessionDeparture?: "work" | "play" },
    ) => {
      // The mutation gate: while a save, apply, restore or head
      // refresh is pending, no new head-dependent action may start
      // (and no guard dialog may open on top of one). The author
      // waits for the in-flight mutation to resolve.
      if (mutationTokenRef.current !== null) {
        setError(
          "A save, apply or restore is still in progress; wait for it to finish before starting another action.",
        );
        return;
      }
      // An unresolved head operation blocks every conflicting
      // action until it is retried or explicitly abandoned: the
      // dialog must never offer to discard the buffer and run a
      // continuation that the recovery would refuse.
      const rec = recoveryRef.current;
      if (rec.kind === "unknown") {
        const op = rec.operation;
        setError(
          `The ${describeHeadOperation(op)} response was lost. Retry the same ${op.kind} or abandon it before starting another action.`,
        );
        return;
      }
      // Sync-required blocks head writes: a dirty guard must not
      // offer "Save and continue" (the save would be refused) and
      // must not discard the buffer for a head-write continuation
      // that would then be refused. Work exits and play are not
      // head writes and keep the dialog.
      if (rec.kind === "sync-required" && opts?.headWrite) {
        setError(
          "The head needs to be reloaded before this action: reload the head first.",
        );
        return;
      }
      // Consent is scoped to the exact creation requests. Recheck at the
      // continuation too, since a new request could have appeared meanwhile.
      const approved = new Set<FrozenRequest>();
      const beforeProceed = () => {
        if (!opts?.sessionDeparture) return true;
        const risks = creationRisksRef.current;
        const requests = (opts.sessionDeparture === "work"
          ? [risks.creator, risks.play] : [risks.play])
          .filter((request): request is FrozenRequest =>
            request !== null && !approved.has(request));
        if (requests.length === 0) return true;
        if (!window.confirm(
          "Session creation may have succeeded. Without a returned ID, a session may remain allocated until idle expiry. Abandon the pending or unknown creation and leave?",
        )) return false;
        requests.forEach((request) => approved.add(request));
        return true;
      };
      const guardedProceed: GuardProceed = (base) => {
        if (beforeProceed()) proceed(base);
      };
      if (!dirty) {
        guardedProceed(head?.revisionId ?? "");
        return;
      }
      setConfirm({
        message,
        proceed: guardedProceed,
        beforeProceed,
        allowSave:
          rec.kind === "none" && !staleDraft ? (opts?.allowSave ?? true) : false,
      });
    },
    [dirty, bufferBase, head, staleDraft],
  );

  const save = useCallback(
    async (after?: (savedRevisionId: string) => void, frozen?: FrozenRequest) => {
      if (!head || !openWorkId) return;
      if (!frozen && (formInvalid || staleDraft)) {
        setError("Correct invalid input or discard the stale draft before saving.");
        return;
      }
      // A fresh save while any head operation's outcome is unknown
      // would risk a conflicting write against a head the lost one
      // may have committed: only a retry with the frozen request
      // may run. The toolbar and guard dialog disable the fresh
      // path; this is the backstop.
      if (recoveryRef.current.kind === "unknown" && !frozen) {
        const op = recoveryRef.current.operation;
        setError(
          `The ${describeHeadOperation(op)} response was lost. Retry the same ${op.kind} or abandon it before saving again.`,
        );
        return;
      }
      const gen = workGenRef.current;
      const workId = openWorkId;
      // The save is authored against the buffer's explicit base,
      // not the current head: the head may have advanced past the
      // buffer's base, and sending the head as the base would be a
      // silent rebase.
      const base = bufferBase ?? head.revisionId;
      const effective =
        frozen ?? buildSaveFrozen(workId, base, operationsText);
      // Exclusive admission: a second top-level head mutation
      // cannot start while one is in flight, and no head write
      // may start while an operation is unresolved — except the
      // exact retry of the retained operation. The toolbar disables
      // Save while busy or unresolved; this synchronous check is
      // the backstop for programmatic callers and same-tick races.
      const retryOf: HeadOperation | undefined = frozen
        ? {
            kind: "save",
            workId,
            generation: gen,
            baseRevisionId: base,
            frozen: effective,
          }
        : undefined;
      const token = acquireMutation(retryOf);
      if (!token) {
        setError(
          admissionRefusal(retryOf) ??
            "A save, apply or restore is still in progress; wait for it to finish before starting another action.",
        );
        return;
      }
      setSaving(true);
      setError(null);
      // A retry clears the retained operation optimistically: the
      // token is held for its duration, so nothing else can start,
      // and a lost response re-establishes it below.
      if (frozen) setRecoveryState({ kind: "none" });
      setStaleHead(null);
      setCommittedRevisionId(null);
      // The dirty-guard continuation runs only after this save's
      // token is released, and only against a confirmed head: the
      // continuation's own operation acquires the token
      // synchronously at its start, in the same task, so no other
      // operation can interleave between the release and the
      // acquisition.
      let continuationRevisionId: string | null = null;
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
            setBaseDefinition(null);
          }
          setPreviewChoice({ kind: "revision", revisionId: detail.revisionId });
          const headAdvanced = detail.revisionId !== result.revisionId;
          setNotice(
            headAdvanced
              ? `Saved as revision ${result.revisionId}; the head has since advanced to ${detail.revisionId}.`
              : `Saved as revision ${result.revisionId}.`,
          );
          // A dirty-guard continuation runs only against a known
          // valid base: if the head advanced past the committed
          // revision, the continuation's target (apply, restore,
          // creator, play, work switch) would run against a base
          // the save did not produce. Report the success and stop
          // the continuation; the author retries the action after
          // reloading.
          if (after && isCurrent(gen, workId)) {
            if (headAdvanced) {
              setError(
                `Saved as revision ${result.revisionId}, but the head has since advanced to ${detail.revisionId}; the requested follow-up did not run. Reload the head and try it again.`,
              );
            } else {
              continuationRevisionId = result.revisionId;
            }
          }
        } catch (readErr) {
          // The commit succeeded (201) but the follow-up read
          // failed: the revision is committed and the displayed
          // head is stale. Keep the old head, say so, and offer a
          // reload; the committed operations leave the buffer. The
          // continuation does not run: there is no known valid base
          // to run it against.
          if (!isCurrent(gen, workId)) return;
          setCommittedRevisionId(result.revisionId);
          setRecoveryState({
            kind: "sync-required", workId, generation: gen,
            committedRevisionId: result.revisionId,
            reason: "The save committed, but the current head could not be read.",
          });
          if (frozenOperationsText(effective) === operationsText) {
            setBuffer([]);
            setBufferBase(null);
            setBaseDefinition(null);
          }
          setPreviewChoice({ kind: "revision", revisionId: result.revisionId });
          setError(
            `Saved as revision ${result.revisionId}, but the head could not be reloaded: ${describeApiError(readErr)}. The revision is committed; reload the head to see it.${after ? " The requested follow-up did not run." : ""}`,
          );
        }
        setConfirm(null);
      } catch (err) {
        if (!isCurrent(gen, workId)) return;
        if (err instanceof TransportError) {
          // Response lost: the outcome is unknown. Retain the
          // operation in the workbench recovery (set here, before
          // the finally releases the token) so the exact frozen
          // request survives for an explicit retry with
          // byte-identical body and requestId; the buffer stays
          // dirty either way. While it is unresolved, no new save
          // may be built: a fresh requestId would risk a duplicate
          // revision if the lost one committed.
          setRecoveryState({
            kind: "unknown",
            operation: {
              kind: "save",
              workId,
              generation: gen,
              baseRevisionId: base,
              frozen: effective,
            },
          });
          setError(
            "The save response was lost. Retry with the same request to replay the committed revision.",
          );
        } else if (err instanceof ApiError && err.code === "stale_revision") {
          const current = String(
            (err.context as { currentHeadRevisionId?: unknown })
              .currentHeadRevisionId ?? "",
          );
          setStaleHead(current);
          setRecoveryState({
            kind: "sync-required", workId, generation: gen,
            reason: "The save base is stale; reload the authoritative head.",
          });
          setError(
            `Stale base: ${describeApiError(err)} The head moved${current ? ` to ${current}` : ""}. Reload the head and reconcile explicitly; the buffer is kept and never auto-rebased.`,
          );
        } else {
          if (frozen) {
            setRecoveryState({
              kind: "sync-required", workId, generation: gen,
              reason: "The retained save could not be replayed; reconcile the head before continuing.",
            });
          }
          setError(describeApiError(err));
        }
      } finally {
        setSaving(false);
        releaseMutation(token);
      }
      if (after && continuationRevisionId !== null && isCurrent(gen, workId)) {
        after(continuationRevisionId);
      }
    },
    [client, openWorkId, head, bufferBase, operationsText, isCurrent, acquireMutation, releaseMutation, admissionRefusal, setRecoveryState, formInvalid, staleDraft],
  );

  const discard = useCallback((): boolean => {
    // An unresolved operation blocks discarding the buffer: the
    // frozen request's operations are the buffered edits, so
    // discarding them and then retrying would resurrect edits the
    // author just threw away. Abandon the operation first (in the
    // recovery notice), then discard.
    if (recoveryRef.current.kind === "unknown") {
      const op = recoveryRef.current.operation;
      setError(
        `The ${describeHeadOperation(op)} response was lost. Retry the same ${op.kind} or abandon it before discarding the buffer.`,
      );
      return false;
    }
    setBuffer([]);
    setBufferBase(null);
    setBaseDefinition(null);
    setInspectedHead(null);
    // Remount the forms so invalid draft text is cleared too.
    setFormEpoch((epoch) => epoch + 1);
    setFormInvalid(false);
    setNotice("Unsaved edits discarded.");
    setConfirm(null);
    return true;
  }, []);

  const reloadHead = useCallback(async () => {
    if (!openWorkId) return;
    if (formInvalid) {
      setError("Correct or explicitly discard invalid input before reloading the head.");
      return;
    }
    // Exclusive admission, like save: the reload is a head
    // operation, and a second head read resolving after the first
    // would let an older snapshot replace a newer one. Reload is
    // also the recovery path for a sync-required marker, so it is
    // admitted there — but never while an operation is unresolved.
    // The button is disabled while busy or unresolved; this
    // synchronous check is the backstop.
    const token = acquireReload();
    if (!token) {
      setError(
        admissionRefusal(undefined, true) ??
          "A save, apply or restore is still in progress; wait for it to finish before starting another action.",
      );
      return;
    }
    const gen = workGenRef.current;
    const workId = openWorkId;
    try {
      const work = await client.getWork(workId);
      const detail = await client.getRevision(workId, work.headRevisionId);
      if (!isCurrent(gen, workId)) return;
      // Install the authoritative head independently of the pinned draft.
      // A dirty draft still renders and previews against its original base.
      // If the base is stale, Save is disabled until explicit discard.
      const proposal = selectedProposalRef.current;
      const refreshed = proposal
        ? await client.getProposal(proposal.proposalId)
        : null;
      const proposalPage = await client.listProposals(workId, LIST_PAGE_SIZE);
      if (!isCurrent(gen, workId)) return;
      setHead(detail);
      setStaleHead(null);
      setCommittedRevisionId(null);
      setError(null);
      if (bufferRef.current.length > 0 && bufferBase !== detail.revisionId) {
        setInspectedHead(detail.revisionId);
        setNotice(
          `The current head is ${detail.revisionId}; your edits are still based on ${bufferBase ?? head?.revisionId}. Discard the buffer to work from the new head.`,
        );
      } else {
        setPreviewChoice({ kind: "revision", revisionId: detail.revisionId });
        setInspectedHead(null);
        setNotice(`Reloaded head ${detail.revisionId}.`);
      }
      // Abandoned proposal decisions may already be terminal on the server.
      if (refreshed) setSelectedProposal(refreshed);
      setProposals(proposalPage.items);
      setProposalsCursor(proposalPage.nextCursor);
      setProposalsHasMore(Boolean(proposalPage.nextCursor));
      if (recoveryRef.current.kind === "sync-required") {
        setRecoveryState({ kind: "none" });
      }
    } catch (err) {
      if (!isCurrent(gen, workId)) return;
      setError(describeApiError(err));
    } finally {
      releaseMutation(token);
    }
  }, [client, openWorkId, bufferBase, head, isCurrent, acquireReload, admissionRefusal, setRecoveryState, releaseMutation, formInvalid, setHead]);

  const onOperation = useCallback(
    (op: Operation) => {
      // Edits are frozen while a head mutation is in flight, and
      // while a head operation is unresolved: the buffer (or head)
      // is being committed or replaced, and an edit made during
      // the mutation would otherwise be authored against a base
      // that no longer holds. The forms are also disabled
      // (fieldset) while busy or unresolved; this is the backstop
      // for programmatic callers.
      if (mutationTokenRef.current !== null) return;
      if (recoveryRef.current.kind !== "none") return;
      // The first operation pins the buffer's base to the current
      // head: its revision id and its definition together, so the
      // working definition never mixes old-base operations with a
      // newer head.
      if (buffer.length === 0) {
        setBufferBase(head?.revisionId ?? null);
        setBaseDefinition(head?.definition ?? null);
      }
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
    [head, buffer.length, workingDefinition],
  );

  const onRemoveElement = useCallback(
    (pageId: string, elementId: string) => {
      if (mutationTokenRef.current !== null) return;
      if (recoveryRef.current.kind !== "none") return;
      // Removing a resource routes through the same draft guard as
      // selection and adding: an invalid form must be fixed or
      // discarded first, or the removal would unmount the form and
      // silently lose the invalid text. Removing the invalid field
      // itself (a predicate row, a rectangle) stays available
      // inside the form: that is the targeted fix for the invalid
      // input, and its validity key unregisters on unmount.
      if (formInvalid) {
        setError(
          "Fix the invalid field value, or discard the form, before removing a resource.",
        );
        return;
      }
      // A never-saved addition is cancelled outright: dropping its
      // upsert and emitting remove_element would make the server
      // reject the save (the element does not exist in the base).
      // An element that exists in the base keeps its remove.
      const inBase =
        (buffer.length > 0 ? baseDefinition : head?.definition)?.pages[pageId]?.elements.some(
          (element) => element.id === elementId,
        ) ?? false;
      if (buffer.length === 0 && inBase) {
        setBufferBase(head?.revisionId ?? null);
        setBaseDefinition(head?.definition ?? null);
      }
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
    [head, formInvalid, baseDefinition, buffer.length],
  );

  const onAdd = useCallback(
    (kind: AddKind, pageId?: string) => {
      if (!workingDefinition || mutationTokenRef.current !== null) return;
      if (recoveryRef.current.kind !== "none") return;
      // Adding a resource switches the selection, which unmounts
      // the current form: an invalid form must be fixed or
      // discarded first, or its invalid text is silently lost.
      if (formInvalid) {
        setError(
          "Fix the invalid field value, or discard the form, before adding a resource.",
        );
        return;
      }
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
    [workingDefinition, assets, onOperation, formInvalid],
  );

  const onSelectResource = useCallback(
    (next: ResourceSelection) => {
      if (mutationTokenRef.current !== null || recoveryRef.current.kind !== "none") return;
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
      // Clearing the draft guard error once the form is valid
      // again: any of the guard messages starts with this prefix.
      setError((prev) =>
        prev !== null && prev.startsWith("Fix the invalid field value")
          ? null
          : prev,
      );
    }
  }, []);

  const proposalSelectionBlocked = useCallback(
    () =>
      mutationTokenRef.current !== null ||
      recoveryRef.current.kind === "unknown",
    [],
  );

  const openProposal = useCallback(
    async (proposalId: string, gen?: number, workId?: string) => {
      const g = gen ?? workGenRef.current;
      const wid = workId ?? openWorkIdRef.current;
      if (!wid || !isCurrent(g, wid) || proposalSelectionBlocked()) return;
      // Only the latest selection read may update the panel. Admission
      // and Back also invalidate this sequence, so an earlier read cannot
      // replace the operation's owner even after the operation completes.
      const seq = (proposalSeqRef.current += 1);
      const canSelect = () =>
        isCurrent(g, wid) &&
        proposalSeqRef.current === seq &&
        !proposalSelectionBlocked();
      try {
        const detail = await client.getProposal(proposalId);
        if (!canSelect()) return;
        setSelectedProposal(detail);
        setPreviewChoice({ kind: "proposal", proposalId });
      } catch (err) {
        if (!canSelect()) return;
        setError(describeApiError(err));
      }
    },
    [client, isCurrent, proposalSelectionBlocked],
  );

  const backToProposals = useCallback(() => {
    if (proposalSelectionBlocked()) return;
    proposalSeqRef.current += 1;
    setSelectedProposal(null);
  }, [proposalSelectionBlocked]);

  const handleProposalSaved = useCallback(
    async (gen: number, workId: string, proposalId: string) => {
      // The generation is the one captured when the creator send
      // started, not the workbench's current one: a late callback
      // from a superseded session (A -> B -> A while a Run was
      // pending) is ignored instead of reopening the proposal in
      // the new session.
      if (!isCurrent(gen, workId)) return;
      await loadProposals(workId, gen);
      if (!isCurrent(gen, workId)) return;
      // A decision is active (a mutation in flight or an
      // unresolved operation): do not yank the author out of the
      // review panel with an automatic selection, including a
      // creator-driven one. The new proposal waits in the list.
      if (
        mutationTokenRef.current !== null ||
        recoveryRef.current.kind !== "none"
      ) {
        setNotice(
          "A new proposal was saved; review it from the proposals list.",
        );
        return;
      }
      await openProposal(proposalId, gen, workId);
    },
    [loadProposals, openProposal, isCurrent],
  );

  const handleApplied = useCallback(
    async (gen: number, workId: string, appliedRevisionId: string, token: object) => {
      // The child hands off the token it acquired when the apply
      // started: this follow-up head refresh continues the same
      // operation, it does not acquire a second one. The token is
      // held until the authoritative read finishes and released
      // here, even when this session is no longer current.
      try {
        if (!isCurrent(gen, workId)) return;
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
          setRecoveryState({
            kind: "sync-required", workId, generation: gen,
            committedRevisionId: appliedRevisionId,
            reason: "The proposal committed, but the current head could not be read.",
          });
          setError(
            `Proposal applied as revision ${appliedRevisionId}, but the head could not be reloaded: ${describeApiError(readErr)}. The revision is committed; reload the head to see it.`,
          );
        }
        setSelectedProposal(null);
        await loadProposals(workId, gen);
      } finally {
        releaseMutation(token);
      }
    },
    [client, loadProposals, isCurrent, releaseMutation, setRecoveryState],
  );

  const handleRejected = useCallback(
    async (gen: number, workId: string) => {
      // The panel closes first (the proposal is terminal; its
      // buttons must not stay enabled during the reload), and the
      // notice is written only if this session is still current.
      setSelectedProposal(null);
      await loadProposals(workId, gen);
      if (isCurrent(gen, workId)) {
        setNotice("Proposal rejected; the work is unchanged.");
      }
    },
    [loadProposals, isCurrent],
  );

  const handleRestored = useCallback(
    async (gen: number, workId: string, revisionId: string, token: object) => {
      // Same handoff as the apply refresh: the child hands off
      // the token it acquired when the restore started, and it is
      // held until this authoritative read finishes.
      try {
        if (!isCurrent(gen, workId)) return;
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
          setRecoveryState({
            kind: "sync-required", workId, generation: gen,
            committedRevisionId: revisionId,
            reason: "The restore committed, but the current head could not be read.",
          });
          setError(
            `Restored as new head revision ${revisionId}, but the head could not be reloaded: ${describeApiError(readErr)}. The revision is committed; reload the head to see it.`,
          );
        }
      } finally {
        releaseMutation(token);
      }
    },
    [client, isCurrent, releaseMutation, setRecoveryState],
  );

  // The recovery notice's handlers. A child reports a lost
  // operation here (before its finally releases the token) and
  // reports resolution when the outcome is established (success,
  // terminal refetch, or a definitive error). Resolution clears
  // only the operation it names.
  const handleActionLost = useCallback(
    (operation: HeadOperation) => {
      if (!isCurrent(operation.generation, operation.workId)) return;
      setRecoveryState({ kind: "unknown", operation });
    },
    [isCurrent, setRecoveryState],
  );
  const handleActionResolved = useCallback(
    (operation: HeadOperation, syncReason?: string) => {
      if (!isCurrent(operation.generation, operation.workId)) return;
      const rec = recoveryRef.current;
      if (rec.kind === "unknown" && !sameHeadOperation(rec.operation, operation)) return;
      if (syncReason) {
        setRecoveryState({
          kind: "sync-required", workId: operation.workId,
          generation: operation.generation, reason: syncReason,
        });
      } else if (rec.kind === "unknown") {
        setRecoveryState({ kind: "none" });
      }
    },
    [isCurrent, setRecoveryState],
  );

  // Retry the retained operation from the recovery notice. A save
  // runs here; apply/reject/restore are panel-owned, so the notice
  // signals the owning panel, which runs its own retry in an
  // effect when the nonce changes and the operation matches.
  const retryRecovery = useCallback(() => {
    if (mutationTokenRef.current !== null) return;
    const rec = recoveryRef.current;
    if (rec.kind !== "unknown") return;
    if (rec.operation.kind === "save") {
      void save(undefined, rec.operation.frozen);
      return;
    }
    retrySignalNonceRef.current += 1;
    setRetrySignal({
      operation: rec.operation,
      nonce: retrySignalNonceRef.current,
    });
  }, [save]);

  // Explicit abandonment is not a rollback: the server may have
  // committed the request, so the workbench moves to
  // sync-required (the buffer is preserved) instead of pretending
  // nothing happened. A reload reconciles the head.
  const abandonRecovery = useCallback(() => {
    if (mutationTokenRef.current !== null) return;
    const rec = recoveryRef.current;
    if (rec.kind !== "unknown") return;
    setRecoveryState({
      kind: "sync-required",
      workId: rec.operation.workId,
      generation: rec.operation.generation,
      reason: `Abandoned the ${describeHeadOperation(rec.operation)} request. The server may have committed it; reload the head to reconcile.`,
    });
    setNotice(
      "Abandoned the unresolved request. It may have committed on the server; reload the head to reconcile.",
    );
  }, [setRecoveryState]);

  // A failed session close reported by an unmounted panel: one
  // bounded manual retry here, where the author still is. The
  // session id is the retry handle; a failed retry keeps the
  // notice with the new error instead of swallowing it.
  const retryCleanupClose = useCallback(async () => {
    if (!cleanupFailure) return;
    try {
      if (cleanupFailure.kind === "creator") {
        await client.closeCreatorSession(cleanupFailure.sessionId);
      } else {
        await client.closePlaySession(cleanupFailure.sessionId);
      }
      setCleanupFailure(null);
      setNotice(
        `Closed the ${cleanupFailure.kind} session ${cleanupFailure.sessionId}.`,
      );
    } catch (err) {
      setCleanupFailure({
        ...cleanupFailure,
        message: describeApiError(err),
      });
    }
  }, [client, cleanupFailure]);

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
            disabled={busy || confirm !== null || recovery.kind === "unknown"}
            onChange={(event) => {
              const value = event.target.value;
              if (value) {
                requireClean(
                  () => openWork(value),
                  "Save or discard your edits before switching works.",
                  { sessionDeparture: "work" },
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
            disabled={busy || confirm !== null || recovery.kind === "unknown"}
            onClick={() =>
              requireClean(
                () => {
                  workGenRef.current += 1;
                  setWorkGen(workGenRef.current);
                  creationRisksRef.current = { creator: null, play: null };
                  playEntryRef.current = null;
                  setPlayRevisionId(null);
                  setHead(null);
                  setRecoveryState({ kind: "none" });
                  setShowCreate(true);
                  openWorkIdRef.current = null;
                  setOpenWorkId(null);
                },
                "Save or discard your edits before creating a new work.",
                { sessionDeparture: "work" },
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
                disabled={
                  !dirty || busy || formInvalid || staleDraft || recovery.kind !== "none"
                }
                onClick={() => void save()}
              >
                {saving ? "Saving…" : "Save"}
              </button>
              <button
                type="button"
                className="ed-button"
                disabled={!dirty || busy || recovery.kind === "unknown"}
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
          <fieldset
            disabled={editsBlocked}
            className="ed-freeze"
          >  <ResourceNav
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
              generation={workGen}
              headRevisionId={head.revisionId}
              selection={selection}
              dirty={dirty}
              headBlocked={editsBlocked}
              canDispatchNewMessage={(baseRevisionId, target) => {
                const saved = headRef.current;
                if (!isCurrent(workGen, openWorkId) ||
                    mutationTokenRef.current !== null ||
                    recoveryRef.current.kind !== "none" ||
                    !saved || saved.revisionId !== baseRevisionId) return false;
                if (!target) return true;
                const def = saved.definition;
                switch (target.kind) {
                  case "work": case "opening": case "entryPage": return true;
                  case "character": return Boolean(def.characters[target.id]);
                  case "page": return Boolean(def.pages[target.id]);
                  case "element": return Boolean(def.pages[target.pageId]?.elements.some(e => e.id === target.id));
                  case "action": return Boolean(def.actions[target.id]);
                  case "variable": return Boolean(def.variables[target.id]);
                  case "worldbook": return Boolean(def.worldbook[target.id]);
                  case "asset": return Boolean(def.assets[target.id]);
                }
              }}
              onCreationRisk={(request) => {
                if (isCurrent(workGen, openWorkId)) {
                  creationRisksRef.current.creator = request;
                }
              }}
              onDirtyGuard={(proceed) =>
                requireClean(
                  proceed,
                  "Save or discard your edits before the creator works against the saved head.",
                  { headWrite: true },
                )
              }
              onProposalSaved={handleProposalSaved}
              onCleanupFailed={setCleanupFailure}
            />
            {selectedProposal ? (
              <>
                <button
                  type="button"
                  className="ed-button"
                  disabled={busy || recovery.kind === "unknown"}
                  onClick={backToProposals}
                >
                  Back to proposals
                </button>
                <ProposalReview
                  key={selectedProposal.proposalId}
                  client={client}
                  proposal={selectedProposal}
                  workId={openWorkId}
                  generation={workGen}
                  dirty={dirty}
                  onDirtyGuard={(proceed) =>
                    requireClean(
                      proceed,
                      "Save or discard your edits before rejecting a proposal.",
                      { headWrite: true },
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
                      { allowSave: false, headWrite: true },
                    )
                  }
                  onApplied={handleApplied}
                  onRejected={handleRejected}
                  onRefreshed={(gen, wid, proposal) => {
                    // A late refetch is accepted only when it is
                    // the proposal still selected: a delayed P1
                    // refetch must never replace a P2 selection.
                    if (!isCurrent(gen, wid)) return;
                    if (
                      selectedProposalRef.current?.proposalId !==
                      proposal.proposalId
                    ) {
                      return;
                    }
                    setSelectedProposal(proposal);
                  }}
                  onPreview={(proposalId) =>
                    setPreviewChoice({ kind: "proposal", proposalId })
                  }
                  busy={busy}
                  recoveryActive={recovery.kind !== "none"}
                  retainedOperation={
                    recovery.kind === "unknown" &&
                    (recovery.operation.kind === "apply" ||
                      recovery.operation.kind === "reject")
                      ? recovery.operation
                      : null
                  }
                  onActionLost={handleActionLost}
                  onActionResolved={handleActionResolved}
                  retrySignal={retrySignal}
                  onAcquireMutation={acquireMutation}
                  onReleaseMutation={releaseMutation}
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
                        disabled={busy || recovery.kind === "unknown"}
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
                  { sessionDeparture: "work" },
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
              {recovery.kind === "sync-required" ? "Last loaded revision" : "Head revision"} {head.revisionId} ({head.source});{" "}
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
                {bufferBase ?? head.revisionId}.
              </p>
            ) : null}
            {recovery.kind === "unknown" ? (
              <p className="ed-status ed-status-error" role="alert">
                Unresolved {describeHeadOperation(recovery.operation)}: the
                response was lost. The outcome is unknown — the request
                may have committed. Retry the exact request, or abandon
                it. Abandoning does not roll it back; reload the head
                to reconcile.{" "}
                <button
                  type="button"
                  className="ed-button"
                  disabled={busy}
                  onClick={() => void retryRecovery()}
                >
                  Retry the same {recovery.operation.kind}
                </button>{" "}
                {abandonArmed ? (
                  <>
                    <span>
                      The server may have committed this request.
                      Abandoning drops the retry handle.{" "}
                    </span>
                    <button
                      type="button"
                      className="ed-button"
                      disabled={busy}
                      onClick={() => void abandonRecovery()}
                    >
                      Confirm abandon
                    </button>{" "}
                    <button
                      type="button"
                      className="ed-button"
                      onClick={() => setAbandonArmed(false)}
                    >
                      Cancel
                    </button>
                  </>
                ) : (
                  <button
                    type="button"
                    className="ed-button"
                    disabled={busy}
                    onClick={() => setAbandonArmed(true)}
                  >
                    Abandon
                  </button>
                )}
              </p>
            ) : null}
            {recovery.kind === "sync-required" ? (
              <p className="ed-status" role="status">
                Head sync required: {recovery.reason}
              </p>
            ) : null}
            {committedRevisionId ? (
              <p className="ed-status" role="status">
                Committed revision {committedRevisionId} is saved; reload the
                head to see it.
              </p>
            ) : null}
            {cleanupFailure ? (
              <p className="ed-status ed-status-error" role="alert">
                Could not close the {cleanupFailure.kind} session{" "}
                {cleanupFailure.sessionId}: {cleanupFailure.message}. The
                session may still be alive on the server.{" "}
                <button
                  type="button"
                  className="ed-button"
                  onClick={() => void retryCleanupClose()}
                >
                  Retry close
                </button>
              </p>
            ) : null}
            {staleHead || committedRevisionId || recovery.kind === "sync-required" ? (
              <button
                type="button"
                className="ed-button"
                disabled={busy || recovery.kind === "unknown" || formInvalid}
                onClick={() => void reloadHead()}
              >
                Reload head{staleHead ? ` ${staleHead}` : ""}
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
                      disabled={
                        busy || formInvalid || staleDraft || recovery.kind !== "none"
                      }
                      onClick={() => {
                        if (confirm.beforeProceed && !confirm.beforeProceed()) return;
                        const proceed = confirm.proceed;
                        // Close the dialog before the save starts:
                        // leaving it open would let the author click
                        // "Discard and continue" while the save is
                        // in flight, running the continuation twice
                        // (once from the discard, once from the
                        // save) and discarding the edits being
                        // committed.
                        setConfirm(null);
                        void save(proceed);
                      }}
                    >
                      Save and continue
                    </button>
                  ) : null}
                  <button
                    type="button"
                    className="ed-button"
                    disabled={busy || recovery.kind === "unknown"}
                    onClick={() => {
                      if (confirm.beforeProceed && !confirm.beforeProceed()) return;
                      const proceed = confirm.proceed;
                      // The discard is refused while an operation
                      // is unresolved (the frozen request's
                      // operations are the buffered edits); the
                      // continuation must not run on a refusal.
                      if (!discard()) return;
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
              <fieldset
                disabled={editsBlocked}
                className="ed-freeze"
              >  <h3>{selectionLabel(selection)}</h3>
                <PropertyForms
                  key={`${selectionKey(selection)}:${buffer.length > 0 ? bufferBase ?? head.revisionId : head.revisionId}:${formEpoch}`}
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
                // A manual preview omits invalid draft text from
                // its operations: block it while a field is invalid
                // instead of showing a candidate that disagrees
                // with what the author sees.
                disabled={formInvalid}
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
            // The manual preview is authored against the buffer's
            // base, not the current head: sending the head as the
            // base would preview old-base operations over a new
            // head.
            baseRevisionId={bufferBase ?? head.revisionId}
            operationsText={operationsText}
            allowSelect={
              previewForPane.kind === "manual" ||
              (previewForPane.kind === "revision" &&
                previewForPane.revisionId === head.revisionId)
            }
            selectedElementId={
              selection?.kind === "element" ? selection.id : null
            }
            // A preview click routes through the same draft guard
            // as navigation: an invalid form must be fixed or
            // discarded first, or the click would unmount the form
            // and silently lose the invalid text.
            onSelectElement={(pageId, elementId) =>
              onSelectResource({ kind: "element", pageId, id: elementId })
            }
            // A manual preview omits invalid draft text from its
            // operations, so it is blocked while a field is
            // invalid instead of showing a candidate that
            // disagrees with what the author sees.
            manualBlocked={formInvalid}
          />

          <HistoryPanel
            key={openWorkId}
            client={client}
            workId={openWorkId}
            generation={workGen}
            headRevisionId={head.revisionId}
            dirty={dirty}
            onDirtyGuard={(proceed) =>
              requireClean(
                proceed,
                "Save or discard your edits before restoring a historical revision.",
                { headWrite: true },
              )
            }
            onPreviewRevision={(revisionId) =>
              setPreviewChoice({ kind: "revision", revisionId })
            }
            onPlayRevision={(revisionId) => {
              if (playRevisionId === revisionId) return;
              requireClean(
                () => {
                  playEntryRef.current = {};
                  creationRisksRef.current.play = null;
                  setPlayRevisionId(revisionId);
                },
                "Save or discard your edits before playing a saved revision.",
                { sessionDeparture: "play" },
              );
            }}
            onRestored={handleRestored}
            busy={busy}
            recoveryActive={recovery.kind !== "none"}
            retainedOperation={
              recovery.kind === "unknown" &&
              recovery.operation.kind === "restore"
                ? recovery.operation
                : null
            }
            onRestoreLost={handleActionLost}
            onRestoreResolved={handleActionResolved}
            retrySignal={retrySignal}
            onAcquireMutation={acquireMutation}
            onReleaseMutation={releaseMutation}
          />

          {playRevisionId ? (
            <PlayEntry
              key={playRevisionId}
              client={client}
              workId={openWorkId}
              revisionId={playRevisionId}
              onClose={() => {
                if (playEntryRef.current !== activePlayEntry) return;
                playEntryRef.current = null;
                creationRisksRef.current.play = null;
                setPlayRevisionId(null);
              }}
              onCreationRisk={(request) => {
                if (isCurrent(workGen, openWorkId) &&
                    playEntryRef.current === activePlayEntry) {
                  creationRisksRef.current.play = request;
                }
              }}
              onCleanupFailed={setCleanupFailure}
            />
          ) : null}
        </>
      )}
    </AppShell>
  );
}
