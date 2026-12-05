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

import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ApiError,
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

interface ConfirmState {
  message: string;
  proceed: () => void;
}

export function Workbench() {
  const client = useMemo(() => new LoreFrameClient(), []);
  const [works, setWorks] = useState<WorkSummary[]>([]);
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
  const [selection, setSelection] = useState<ResourceSelection | null>(null);
  const [previewChoice, setPreviewChoice] = useState<PreviewChoice | null>(null);
  const [proposals, setProposals] = useState<ProposalSummary[]>([]);
  const [selectedProposal, setSelectedProposal] =
    useState<ProposalDetail | null>(null);
  const [playRevisionId, setPlayRevisionId] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<ConfirmState | null>(null);
  const [saving, setSaving] = useState(false);
  const [lostSave, setLostSave] = useState<FrozenRequest | null>(null);
  const [staleHead, setStaleHead] = useState<string | null>(null);

  const dirty = buffer.length > 0;

  useEffect(() => {
    client
      .listWorks()
      .then((page) => setWorks(page.items))
      .catch((err: unknown) => {
        setWorksError(err instanceof Error ? err.message : String(err));
      });
    client
      .getCapabilities()
      .then(setCapabilities)
      .catch((err: unknown) => {
        setLoadError(
          `Capabilities unavailable: ${err instanceof Error ? err.message : String(err)}`,
        );
      });
    client
      .listAssets()
      .then((page) => setAssets(page.items))
      .catch((err: unknown) => {
        setLoadError(
          `Asset catalog unavailable: ${err instanceof Error ? err.message : String(err)}`,
        );
      });
  }, [client]);

  const loadHead = useCallback(
    async (workId: string) => {
      try {
        const work = await client.getWork(workId);
        const detail = await client.getRevision(workId, work.headRevisionId);
        setHead(detail);
        setHeadError(null);
        setPreviewChoice({ kind: "revision", revisionId: detail.revisionId });
        return detail;
      } catch (err) {
        setHeadError(err instanceof Error ? err.message : String(err));
        return null;
      }
    },
    [client],
  );

  const loadProposals = useCallback(
    async (workId: string) => {
      try {
        const page = await client.listProposals(workId);
        setProposals(page.items);
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      }
    },
    [client],
  );

  const openWork = useCallback(
    (workId: string) => {
      setOpenWorkId(workId);
      setShowCreate(false);
      setBuffer([]);
      setSelection(null);
      setSelectedProposal(null);
      setPlayRevisionId(null);
      setNotice(null);
      setError(null);
      setConfirm(null);
      setLostSave(null);
      setStaleHead(null);
      void loadHead(workId);
      void loadProposals(workId);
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
    (proceed: () => void, message: string) => {
      if (!dirty) {
        proceed();
        return;
      }
      setConfirm({ message, proceed });
    },
    [dirty],
  );

  const save = useCallback(
    async (after?: () => void, frozen?: FrozenRequest) => {
      if (!head || !openWorkId) return;
      setSaving(true);
      setError(null);
      setLostSave(null);
      setStaleHead(null);
      const effective =
        frozen ?? buildSaveFrozen(openWorkId, head.revisionId, operationsText);
      try {
        const result = await client.saveRevision(openWorkId, effective);
        const detail = await client.getRevision(openWorkId, result.revisionId);
        setHead(detail);
        setBuffer([]);
        setPreviewChoice({ kind: "revision", revisionId: result.revisionId });
        setNotice(`Saved as revision ${result.revisionId}.`);
        setConfirm(null);
        if (after) after();
      } catch (err) {
        if (err instanceof TransportError) {
          // Response lost: the outcome is unknown. Keep the frozen
          // request for an explicit retry with byte-identical body
          // and requestId; the buffer stays dirty either way.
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
            `Stale base: ${err.message} The head moved${current ? ` to ${current}` : ""}. Reload the head and reconcile explicitly; the buffer is kept and never auto-rebased.`,
          );
        } else {
          setError(err instanceof Error ? err.message : String(err));
        }
      } finally {
        setSaving(false);
      }
    },
    [client, openWorkId, head, operationsText],
  );

  const discard = useCallback(() => {
    setBuffer([]);
    setNotice("Unsaved edits discarded.");
    setConfirm(null);
  }, []);

  const reloadHead = useCallback(async () => {
    if (!openWorkId) return;
    const detail = await loadHead(openWorkId);
    if (detail) {
      setNotice(
        `Reloaded head ${detail.revisionId}. Reconcile the kept buffer against it explicitly.`,
      );
    }
  }, [loadHead, openWorkId]);

  const onOperation = useCallback((op: Operation) => {
    setBuffer((prev) => replaceBufferOp(prev, op));
    setNotice(null);
  }, []);

  const onRemoveElement = useCallback((pageId: string, elementId: string) => {
    setBuffer((prev) => {
      const without = prev.filter(
        (op) =>
          !(
            op.op === "upsert_element" &&
            op.pageId === pageId &&
            op.element?.id === elementId
          ),
      );
      return [...without, removeElementOp(pageId, elementId)];
    });
    setSelection((prev) =>
      prev && prev.kind === "element" && prev.id === elementId ? null : prev,
    );
  }, []);

  const onAdd = useCallback(
    (kind: AddKind, pageId?: string) => {
      if (!workingDefinition) return;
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

  const openProposal = useCallback(
    async (proposalId: string) => {
      try {
        const detail = await client.getProposal(proposalId);
        setSelectedProposal(detail);
        setPreviewChoice({ kind: "proposal", proposalId });
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      }
    },
    [client],
  );

  const handleProposalSaved = useCallback(
    async (proposalId: string) => {
      if (!openWorkId) return;
      await loadProposals(openWorkId);
      await openProposal(proposalId);
    },
    [loadProposals, openProposal, openWorkId],
  );

  const handleApplied = useCallback(
    async (appliedRevisionId: string) => {
      if (!openWorkId) return;
      const detail = await client.getRevision(openWorkId, appliedRevisionId);
      setHead(detail);
      setBuffer([]);
      setPreviewChoice({ kind: "revision", revisionId: appliedRevisionId });
      setSelectedProposal(null);
      await loadProposals(openWorkId);
      setNotice(`Proposal applied as revision ${appliedRevisionId}.`);
    },
    [client, openWorkId, loadProposals],
  );

  const handleRejected = useCallback(async () => {
    if (!openWorkId) return;
    setSelectedProposal(null);
    await loadProposals(openWorkId);
    setNotice("Proposal rejected; the work is unchanged.");
  }, [loadProposals, openWorkId]);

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
                disabled={!dirty || saving}
                onClick={() => void save()}
              >
                {saving ? "Saving…" : "Save"}
              </button>
              {lostSave ? (
                <button
                  type="button"
                  className="ed-button"
                  disabled={saving}
                  onClick={() => void save(undefined, lostSave)}
                >
                  Retry the same save
                </button>
              ) : null}
              <button
                type="button"
                className="ed-button"
                disabled={!dirty || saving}
                onClick={() =>
                  setConfirm({
                    message: "Discard all unsaved edits?",
                    proceed: discard,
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
          <ResourceNav
            definition={workingDefinition}
            selection={selection}
            onSelect={setSelection}
            onAdd={onAdd}
          />
        ) : undefined
      }
      side={
        head && openWorkId ? (
          <>
            <AssistantPanel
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
              <ProposalReview
                client={client}
                proposal={selectedProposal}
                onApplied={handleApplied}
                onRejected={handleRejected}
                onRefreshed={setSelectedProposal}
                onPreview={(proposalId) =>
                  setPreviewChoice({ kind: "proposal", proposalId })
                }
              />
            ) : proposals.some((p) => p.status === "pending") ? (
              <div className="ed-panel">
                <h2>Proposals</h2>
                <ul className="ed-list">
                  {proposals
                    .filter((p) => p.status === "pending")
                    .map((proposal) => (
                      <li key={proposal.proposalId}>
                        <span>
                          {proposal.proposalId} — base{" "}
                          {proposal.baseRevisionId}
                        </span>
                        <span className="ed-spacer" />
                        <button
                          type="button"
                          className="ed-button"
                          onClick={() => void openProposal(proposal.proposalId)}
                        >
                          Review
                        </button>
                      </li>
                    ))}
                </ul>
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
            client
              .listWorks()
              .then((page) => setWorks(page.items))
              .catch(() => undefined);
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
                  <button
                    type="button"
                    className="ed-button ed-button-primary"
                    disabled={saving}
                    onClick={() => {
                      const proceed = confirm.proceed;
                      void save(proceed);
                    }}
                  >
                    Save and continue
                  </button>
                  <button
                    type="button"
                    className="ed-button"
                    onClick={() => {
                      const proceed = confirm.proceed;
                      discard();
                      proceed();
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
              <>
                <h3>{selectionLabel(selection)}</h3>
                <PropertyForms
                  key={`${selectionKey(selection)}:${head.revisionId}`}
                  definition={workingDefinition}
                  selection={selection}
                  assets={assets}
                  capabilities={capabilities}
                  onOperation={onOperation}
                  onRemoveElement={onRemoveElement}
                />
              </>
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
            selectedElementId={
              selection?.kind === "element" ? selection.id : null
            }
            onSelectElement={(pageId, elementId) =>
              setSelection({ kind: "element", pageId, id: elementId })
            }
          />

          <HistoryPanel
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
            onRestored={async (revisionId) => {
              const detail = await client.getRevision(openWorkId, revisionId);
              setHead(detail);
              setBuffer([]);
              setPreviewChoice({ kind: "revision", revisionId });
              setNotice(`Restored as new head revision ${revisionId}.`);
            }}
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
