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

import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  describeApiError, LoreFrameClient, type AssetSummary, type CapabilitySet,
  type FrozenRequest, type WorkSummary,
} from "../api";
import { LIST_PAGE_SIZE, WorkbenchCoordinator } from "./domain/workbench-coordinator";
import type { AddKind } from "./domain/editor-contracts";
import { describeHeadOperation } from "./domain/head-operation";
import { AppShell } from "./shell";
import { CreateWork } from "./CreateWork";
import { ResourceNav } from "./ResourceNav";
import {
  PropertyForms,
  selectionKey,
  selectionLabel,
} from "./PropertyForms";
import { PreviewPane, type PreviewChoice } from "./PreviewPane";
import { AssistantPanel } from "./AssistantPanel";
import { ProposalReview } from "./ProposalReview";
import { HistoryPanel } from "./HistoryPanel";
import { PlayEntry } from "./PlayEntry";
import "./editor.css";

type GuardProceed = (baseRevisionId: string) => void;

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

export function Workbench() {
  const client = useMemo(() => new LoreFrameClient(), []);
  const [works, setWorks] = useState<WorkSummary[]>([]);
  const [worksCursor, setWorksCursor] = useState<string | undefined>(undefined);
  const [worksHasMore, setWorksHasMore] = useState(false);
  const [worksError, setWorksError] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);
  const [capabilities, setCapabilities] = useState<CapabilitySet | null>(null);
  const [assets, setAssets] = useState<AssetSummary[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [playRevisionId, setPlayRevisionId] = useState<string | null>(null);
  // Creation risk belongs to the mounted entry, not to the head lock.
  const creationRisksRef = useRef<{
    creator: FrozenRequest | null;
    play: FrozenRequest | null;
  }>({ creator: null, play: null });
  const playEntryRef = useRef<object | null>(null);
  const activePlayEntry = playEntryRef.current;
  const [coordinator] = useState(() => new WorkbenchCoordinator(client));
  const {
    workGen, openWorkId, head, headError, buffer, bufferBase, workingDefinition, operationsText, selection,
    proposals, proposalsHasMore, selectedProposal, previewChoice, formInvalid, formEpoch,
    dirty, staleDraft, busy, editsBlocked, saving, recovery, retrySignal, staleHead,
    committedRevisionId, inspectedHead, notice, error,
  } = useSyncExternalStore(coordinator.subscribe, coordinator.getSnapshot);
  const {
    isCurrent, acquireMutation, releaseMutation, setNotice, setSelectedProposal,
    setPreviewChoice, loadProposals, loadMoreProposals, openProposal, backToProposals,
    handleApplied, handleRestored, handleActionLost, handleActionResolved, reloadHead,
    onOperation, onRemoveElement, onSelectResource, onFormValidityChange, abandonRecovery,
  } = coordinator;
  const clearConfirm = useCallback(() => setConfirm(null), []);
  const save = useCallback((after?: GuardProceed) => coordinator.save(after, undefined, clearConfirm), [coordinator, clearConfirm]);
  const retryRecovery = useCallback(() => coordinator.retryRecovery(clearConfirm), [coordinator, clearConfirm]);
  const discard = useCallback(() => {
    if (!coordinator.discard()) return false;
    clearConfirm();
    return true;
  }, [coordinator, clearConfirm]);
  const onAdd = useCallback((kind: AddKind, pageId?: string) => {
    coordinator.addResource(assets, kind, pageId);
  }, [assets, coordinator]);
  const [confirm, setConfirm] = useState<ConfirmState | null>(null);
  // Explicit abandonment is a two-step confirmation: abandoning
  // is not a rollback, so the author confirms knowing the server
  // may have committed the request.
  const [abandonArmed, setAbandonArmed] = useState(false);
  useEffect(() => {
    setAbandonArmed(false);
  }, [recovery]);
  // A session close that failed while its panel was unmounting
  // (a work switch): the session id and a bounded manual retry
  // live here, where the author still is, instead of being
  // swallowed by the unmounting panel.
  const [cleanupFailure, setCleanupFailure] = useState<{
    kind: "creator" | "play";
    sessionId: string;
    message: string;
  } | null>(null);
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

  const resetEntryPresentation = useCallback(() => {
    setPlayRevisionId(null);
    playEntryRef.current = null;
    creationRisksRef.current = { creator: null, play: null };
    setConfirm(null);
  }, []);

  const openWork = useCallback((workId: string) => {
    if (!coordinator.openWork(workId)) return;
    setShowCreate(false);
    resetEntryPresentation();
  }, [coordinator, resetEntryPresentation]);

  const requireClean = useCallback(
    (
      proceed: GuardProceed,
      message: string,
      opts?: { allowSave?: boolean; headWrite?: boolean; sessionDeparture?: "work" | "play" },
    ) => {
      const plan = coordinator.guard(opts?.headWrite, opts?.allowSave);
      if (!plan) return;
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
      if (!plan.dirty) {
        guardedProceed(plan.base);
        return;
      }
      setConfirm({
        message,
        proceed: guardedProceed,
        beforeProceed,
        allowSave: plan.allowSave,
      });
    },
    [coordinator],
  );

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
      if (coordinator.getSnapshot().editsBlocked) {
        setNotice(
          "A new proposal was saved; review it from the proposals list.",
        );
        return;
      }
      await openProposal(proposalId, gen, workId);
    },
    [loadProposals, openProposal, isCurrent, coordinator, setNotice],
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
                  if (!coordinator.leaveForNewWork()) return;
                  resetEntryPresentation();
                  setShowCreate(true);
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
              canDispatchNewMessage={(baseRevisionId, target) =>
                coordinator.canDispatchCreator(workGen, openWorkId, baseRevisionId, target)}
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
                      coordinator.getSnapshot().selectedProposal?.proposalId !==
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
