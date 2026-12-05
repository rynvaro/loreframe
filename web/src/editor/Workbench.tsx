import type { Navigation } from "../application/navigation";
import { useLocale } from "../application/locale";
import { createSessionCleanup } from "../sessions/cleanup";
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
import { AppShell } from "./shell";
import { CreateWork } from "./CreateWork";
import { ResourceNav } from "./ResourceNav";
import { selectionKey } from "./resource-selection";
import { WorkbenchToolbar } from "./presentation/WorkbenchToolbar";
import { WorkList, WorkOpening } from "./presentation/WorkList";
import { ProposalList } from "./presentation/ProposalList";
import { RevisionStatus, DraftConfirmation } from "./presentation/RevisionStatus";
import { ResourceInspector } from "./presentation/ResourceInspector";
import { PreviewSource } from "./presentation/PreviewSource";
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

export function Workbench({ navigation, sessionCleanup }: {
  navigation?: Navigation;
  sessionCleanup?: ReturnType<typeof createSessionCleanup>;
} = {}) {
  const { copy } = useLocale();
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
  const creatorSessionRef = useRef<string | null>(null);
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
  const [localCleanup] = useState(() => createSessionCleanup(client));
  const cleanup = sessionCleanup ?? localCleanup;
  const cleanupFailure = useSyncExternalStore(cleanup.subscribe, cleanup.getSnapshot);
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
    creatorSessionRef.current = null;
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
      opts?: { allowSave?: boolean; headWrite?: boolean; sessionDeparture?: "work" | "play"; routeDeparture?: boolean },
    ) => {
      const plan = coordinator.guard(opts?.headWrite, opts?.allowSave);
      if (!plan) return;
      // Consent is scoped to the exact creation requests. Recheck at the
      // continuation too, since a new request could have appeared meanwhile.
      const approved = new Set<FrozenRequest>();
      const approvedSessions = new Set<string | object>();
      const beforeProceed = () => {
        if (!opts?.sessionDeparture) return true;
        const risks = creationRisksRef.current;
        const requests = (opts.sessionDeparture === "work"
          ? [risks.creator, risks.play] : [risks.play])
          .filter((request): request is FrozenRequest =>
            request !== null && !approved.has(request));
        const known = opts.routeDeparture
          ? [creatorSessionRef.current, playEntryRef.current].filter(
            (session): session is string | object => session !== null && !approvedSessions.has(session),
          ) : [];
        if (requests.length > 0) {
          const message = opts.routeDeparture ? copy.leaveRisk
            : "Session creation may have succeeded. Without a returned ID, a session may remain allocated until idle expiry. Abandon the pending or unknown creation and leave?";
          if (!window.confirm(message)) return false;
        } else if (known.length > 0 && !window.confirm(copy.leavePlay)) {
          return false;
        }
        requests.forEach(request => approved.add(request));
        known.forEach(session => approvedSessions.add(session));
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
    [coordinator, copy.leaveRisk, copy.leavePlay],
  );

  useEffect(() => navigation?.register({
    attempt(proceed) {
      requireClean(proceed, copy.leaveStudio, { sessionDeparture: "work", routeDeparture: true });
    },
    warnOnUnload() {
      const { dirty, busy, recovery } = coordinator.getSnapshot();
      const { creator, play } = creationRisksRef.current;
      return Boolean(dirty || busy || recovery.kind === "unknown" || creator || play || creatorSessionRef.current || playEntryRef.current);
    },
  }), [navigation, coordinator, requireClean, copy.leaveStudio]);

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
      if (!isCurrent(gen, workId)) return;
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

  const retryCleanupClose = useCallback(async () => {
    if (cleanupFailure && await cleanup.retry(cleanupFailure)) {
      setNotice(`Closed the ${cleanupFailure.kind} session ${cleanupFailure.sessionId}.`);
    }
  }, [cleanup, cleanupFailure, setNotice]);

  const switchWork = (workId: string) => requireClean(
    () => openWork(workId),
    "Save or discard your edits before switching works.",
    { sessionDeparture: "work" },
  );
  const requestNewWork = () => requireClean(
    () => {
      if (!coordinator.leaveForNewWork()) return;
      resetEntryPresentation();
      setShowCreate(true);
    },
    "Save or discard your edits before creating a new work.",
    { sessionDeparture: "work" },
  );
  const saveBlocked = busy || formInvalid || staleDraft || recovery.kind !== "none";
  const confirmSave = (dialog: ConfirmState) => {
    if (dialog.beforeProceed && !dialog.beforeProceed()) return;
    // Close the dialog first so its discard continuation cannot race the save.
    clearConfirm();
    void save(dialog.proceed);
  };
  const confirmDiscard = (dialog: ConfirmState, revisionId: string) => {
    if (dialog.beforeProceed && !dialog.beforeProceed()) return;
    // The coordinator can refuse discard while a head operation is unresolved.
    if (!discard()) return;
    dialog.proceed(revisionId);
  };

  const previewForPane: PreviewChoice =
    previewChoice ??
    (head
      ? { kind: "revision", revisionId: head.revisionId }
      : { kind: "manual" });

  return (
    <AppShell
      title="LoreFrame"
      toolbar={
        <WorkbenchToolbar
          works={works} openWorkId={openWorkId} hasHead={Boolean(head)}
          workSelectionBlocked={busy || confirm !== null || recovery.kind === "unknown"}
          dirty={dirty} saving={saving} saveBlocked={!dirty || saveBlocked}
          discardBlocked={!dirty || busy || recovery.kind === "unknown"}
          onSwitchWork={switchWork}
          onNewWork={requestNewWork}
          onSave={() => void save()}
          onDiscard={() => setConfirm({
            message: "Discard all unsaved edits?",
            proceed: () => discard(),
            allowSave: false,
          })}
        />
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
              key={workGen}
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
              onSessionChange={(id) => {
                if (isCurrent(workGen, openWorkId)) creatorSessionRef.current = id;
              }}
              onDirtyGuard={(proceed) =>
                requireClean(
                  proceed,
                  "Save or discard your edits before the creator works against the saved head.",
                  { headWrite: true },
                )
              }
              onProposalSaved={handleProposalSaved}
              onCleanupFailed={cleanup.report}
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
                  key={`${workGen}:${selectedProposal.proposalId}`}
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
            <ProposalList
              proposals={proposals} proposalsHasMore={proposalsHasMore}
              reviewBlocked={busy || recovery.kind === "unknown"}
              onReview={(proposalId) => void openProposal(proposalId)}
              onMore={() => void loadMoreProposals()}
            />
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
        <WorkList
          works={works} worksHasMore={worksHasMore}
          onOpen={switchWork} onMore={() => void loadWorks(worksCursor)}
        />
      ) : !head || !workingDefinition ? (
          <WorkOpening headError={headError} />
      ) : (
        <>
          <RevisionStatus
            head={head} operationCount={buffer.length} bufferBase={bufferBase}
            notice={notice} error={error} inspectedHead={inspectedHead}
            recovery={recovery} busy={busy} formInvalid={formInvalid} staleHead={staleHead}
            committedRevisionId={committedRevisionId} cleanupFailure={cleanupFailure}
            abandonArmed={abandonArmed} onSetAbandonArmed={setAbandonArmed}
            onRetryRecovery={() => void retryRecovery()}
            onAbandonRecovery={() => void abandonRecovery()}
            onRetryCleanup={() => void retryCleanupClose()}
            onReload={() => void reloadHead()}
          >
            {confirm ? (
              <DraftConfirmation
                message={confirm.message}
                saveBlocked={saveBlocked}
                discardBlocked={busy || recovery.kind === "unknown"}
                onSave={confirm.allowSave ? () => confirmSave(confirm) : undefined}
                onDiscard={() => confirmDiscard(confirm, head.revisionId)}
                onCancel={clearConfirm}
              />
            ) : null}
          </RevisionStatus>

          <ResourceInspector
            selection={selection}
            blocked={editsBlocked}
            formKey={selection ? `${selectionKey(selection)}:${buffer.length > 0 ? bufferBase ?? head.revisionId : head.revisionId}:${formEpoch}` : ""}
            definition={workingDefinition}
            assets={assets}
            capabilities={capabilities}
            onOperation={onOperation}
            onRemoveElement={onRemoveElement}
            onValidityChange={onFormValidityChange}
          />

          <PreviewSource
            choice={previewForPane}
            revisionId={head.revisionId}
            proposalId={selectedProposal?.proposalId ?? null}
            manualBlocked={formInvalid}
            onChoice={setPreviewChoice}
          />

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
            key={workGen}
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
              key={`${workGen}:${playRevisionId}`}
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
              onCleanupFailed={cleanup.report}
            />
          ) : null}
        </>
      )}
    </AppShell>
  );
}
