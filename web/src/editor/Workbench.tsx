import { ChevronDown, Image, Sparkles } from "lucide-react";
import { proposalLifecycleLabel, revisionReceiptLabel, studioStatus, useStudioText } from "./studio-copy";
import "./studio.css";
import { createDepartureConsent } from "../application/departure-consent";
import { playPath, studioWorkPath, type Navigation } from "../application/navigation";
import { useLocale } from "../application/locale";
import { createSessionCleanup } from "../sessions/cleanup";
// Workbench (T12, D5). The actual workbench replaces the
// fixture-only App: creation/reopen, resource navigation, typed
// property forms, an edit buffer with save/discard, preview, saved
// version selection, assistant conversation, proposal diff and
// approval/rejection, historical restoration and saved-player links. It
// reuses the T11 renderer/theme and the thin shared API client;
// T13 reuses the client and the shell.
//
// The edit buffer is a list of typed operations against one explicit
// saved base revision. It is separate from the immutable saved
// revision and from preview. Save and discard are explicit; a
// failed save keeps the buffer, a stale base never auto-rebases,
// and switching work, starting AI work, applying a proposal,
// and restoring all require save/discard first (an inline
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

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  describeApiError, LoreFrameClient, type AssetSummary, type CapabilitySet,
  type ElementKind, type FrozenRequest, type WorkSummary,
} from "../api";
import { LIST_PAGE_SIZE, WorkbenchCoordinator } from "./domain/workbench-coordinator";
import type { AddKind } from "./domain/editor-contracts";
import { AppShell } from "./shell";
import { CreateWork } from "./CreateWork";
import { GuidedContentForm } from "./GuidedContentForm";
import type { GuidedContent } from "./domain/guided-content";
import { SceneTools } from "./SceneTools";
import { StudioAssets } from "./StudioAssets";
import { upsertAssetOp } from "./operations";
import { AdvancedResources, ResourceNav } from "./ResourceNav";
import { selectionKey, contextualSelectionLabel } from "./resource-selection";
import { WorkbenchToolbar } from "./presentation/WorkbenchToolbar";
import { WorkList, WorkOpening } from "./presentation/WorkList";
import { ProposalList } from "./presentation/ProposalList";
import { RevisionStatus, RevisionDetails, DraftConfirmation } from "./presentation/RevisionStatus";
import { ResourceInspector } from "./presentation/ResourceInspector";
import { PreviewSource } from "./presentation/PreviewSource";
import { PreviewPane, type PreviewChoice } from "./PreviewPane";
import { AssistantPanel } from "./AssistantPanel";
import { ProposalReview } from "./ProposalReview";
import { HistoryPanel } from "./HistoryPanel";
import "./editor.css";

type WorkspaceView = "create" | "edit" | "versions" | "preview" | "advanced";

type GuideMode = "scene" | "background" | "image" | "chat" | "text" | "interaction";
function guideLabel(mode: GuideMode) {
  switch (mode) {
    case "scene": return "Add scene";
    case "background": return "Replace background";
    case "image": return "Add image";
    case "chat": return "Add chat page";
    case "text": return "Add text";
    case "interaction": return "Add interaction";
  }
}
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

export function Workbench({ navigation, sessionCleanup, initialWorkId, sharedClient }: {
  navigation?: Navigation;
  initialWorkId?: string;
  sharedClient?: LoreFrameClient;
  sessionCleanup?: ReturnType<typeof createSessionCleanup>;
} = {}) {
  const { copy } = useLocale();
  const t = useStudioText();
  const client = useMemo(() => sharedClient ?? new LoreFrameClient(), [sharedClient]);
  const [works, setWorks] = useState<WorkSummary[]>([]);
  const [worksCursor, setWorksCursor] = useState<string | undefined>(undefined);
  const [worksHasMore, setWorksHasMore] = useState(false);
  const worksLoad = useRef(0);
  const [worksLoading, setWorksLoading] = useState(true);
  const [worksError, setWorksError] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);
  const [capabilities, setCapabilities] = useState<CapabilitySet | null>(null);
  const [assets, setAssets] = useState<AssetSummary[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);

  // Creation risk belongs to the mounted entry, not to the head lock.
  const creatorCreationRisk = useRef<FrozenRequest | null>(null);
  const creatorSessionRef = useRef<(() => string | null) | null>(null);
  const assetLockRef = useRef(false);
  const [assetLocked, setAssetLocked] = useState(false);
  const mountedAssetOwner = useRef<string | null>(null);
  const onAssetLock = (owner: string, locked: boolean) => {
    if (mountedAssetOwner.current !== owner) return;
    assetLockRef.current = locked;
    setAssetLocked(locked);
  };
  const [view, setView] = useState<WorkspaceView>("create");
  const [phonePane, setPhonePane] = useState<"canvas" | "inspector">("canvas");
  const [workspacePreviewSource, setWorkspacePreviewSource] = useState<PreviewChoice | null>(null);
  const [versionPreview, setVersionPreview] = useState<string | null>(null);
  const [guide, setGuide] = useState<{ mode: GuideMode; workGen: number; workId: string; revisionId: string; pageId?: string; epoch: number; target: string; nonce: number } | null>(null);
  const guideSequence = useRef(0);
  // Form input is not a draft operation. Track its owner synchronously
  // so route and mutation admission see it before React re-renders.
  const pendingGuideRef = useRef<number | null>(null);
  const [pendingGuide, setPendingGuide] = useState<number | null>(null);
  const closeGuide = useCallback(() => {
    pendingGuideRef.current = null;
    setPendingGuide(null);
    setGuide(null);
  }, []);
  const guideRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (guide) guideRef.current?.focus();
  }, [guide]);
  const [railExpanded, setRailExpanded] = useState(true);
  const [phoneProposalPaneOpen, setPhoneProposalPaneOpen] = useState(false);
  const historyRegion = useRef<HTMLDivElement>(null);
  const proposalReviewRegion = useRef<HTMLDivElement>(null);
  const previewRegion = useRef<HTMLDivElement>(null);
  const propertiesRegion = useRef<HTMLDivElement>(null);
  const [coordinator] = useState(() => new WorkbenchCoordinator(client));
  const {
    workGen, openWorkId, head, headError, buffer, bufferBase, workingDefinition, operationsText, selection,
    proposals, proposalIndex, proposalsHasMore, selectedProposal, previewChoice, formInvalid, formEpoch,
    dirty, staleDraft, busy, editsBlocked, saving, recovery, retrySignal, staleHead,
    committedRevisionId, inspectedHead, notice, error, draftProblems,
  } = useSyncExternalStore(coordinator.subscribe, coordinator.getSnapshot);
  const {
    isCurrent, acquireMutation, releaseMutation, setNotice, setSelectedProposal,
    setPreviewChoice, loadProposals, loadMoreProposals, openProposal, backToProposals,
    handleApplied, handleRestored, handleActionLost, handleActionResolved, reloadHead,
    onOperation, onRemoveElement, onSelectResource, onFormValidityChange, abandonRecovery,
  } = coordinator;
  const guideMatches = (intent: NonNullable<typeof guide>, current = coordinator.getSnapshot()) =>
    intent.workGen === current.workGen && intent.workId === current.openWorkId &&
    intent.revisionId === current.head?.revisionId && intent.epoch === current.formEpoch &&
    (!intent.pageId || intent.target === JSON.stringify(current.workingDefinition?.pages[intent.pageId]));
  const guideHasInput = guide !== null && guide.nonce === pendingGuide;
  const activeGuide = guide && (assetLocked || guideHasInput || guideMatches(guide)) ? guide : null;
  const guideTargetChanged = guideHasInput && !guideMatches(guide);
  const assetGuide = activeGuide && (activeGuide.mode === "scene" || activeGuide.mode === "background" || activeGuide.mode === "image");
  const guidedOwner = assetGuide ? `guided:${activeGuide.nonce}` : null;
  const advancedOwner = !activeGuide && view === "advanced" && selection?.kind === "asset"
    ? `advanced:${workGen}:${selection.id}` : null;
  const assetOwner = guidedOwner ?? advancedOwner;
  const mountedGuide = useRef<number | null>(null);
  useLayoutEffect(() => {
    mountedGuide.current = activeGuide?.nonce ?? null;
    return () => { mountedGuide.current = null; };
  }, [activeGuide]);
  useLayoutEffect(() => {
    mountedAssetOwner.current = assetOwner;
    return () => { if (mountedAssetOwner.current === assetOwner) mountedAssetOwner.current = null; };
  }, [assetOwner]);
  useEffect(() => {
    if (guide && !activeGuide && pendingGuideRef.current === null && !assetLockRef.current) closeGuide();
  }, [guide, activeGuide, closeGuide]);
  const canAssetStart = (owner: string) => {
    const current = coordinator.getSnapshot();
    return mountedAssetOwner.current === owner && !current.editsBlocked && !current.formInvalid &&
      (!guide || owner !== guidedOwner || guideMatches(guide, current));
  };
  const switchWorkspaceView = (next: WorkspaceView) => {
    if (assetLockRef.current || pendingGuideRef.current !== null) return;
    closeGuide();
    setView(next);
  };
  const clearConfirm = useCallback(() => setConfirm(null), []);
  const save = useCallback((after?: GuardProceed) => {
    if (assetLockRef.current || pendingGuideRef.current !== null) return;
    return coordinator.save(after, undefined, clearConfirm);
  }, [coordinator, clearConfirm]);
  const retryRecovery = useCallback(() => coordinator.retryRecovery(clearConfirm), [coordinator, clearConfirm]);
  const discard = useCallback(() => {
    if (assetLockRef.current || !coordinator.discard()) return false;
    closeGuide();
    clearConfirm();
    return true;
  }, [coordinator, clearConfirm, closeGuide]);
  useEffect(() => {
    setWorkspacePreviewSource(value => value?.kind === "proposal" ? value : null);
  }, [head?.revisionId]);
  const onAdd = useCallback((kind: AddKind, pageId?: string, subtype?: ElementKind) => {
    coordinator.addResource(assets, kind, pageId, subtype);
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
      const request = ++worksLoad.current;
      setWorksLoading(true);
      setWorksError(null);
      if (!cursor) {
        setWorksCursor(undefined);
        setWorksHasMore(false);
      }
      try {
        const page = await client.listWorks(LIST_PAGE_SIZE, cursor);
        if (request !== worksLoad.current) return;
        if (cursor) {
          setWorks((prev) => [...prev, ...page.items]);
        } else {
          setWorks(page.items);
        }
        setWorksCursor(page.nextCursor);
        setWorksHasMore(Boolean(page.nextCursor));
      } catch (err: unknown) {
        if (request === worksLoad.current) setWorksError(describeApiError(err));
      } finally {
        if (request === worksLoad.current) setWorksLoading(false);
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
    setView("create");
    setPhoneProposalPaneOpen(false);
    setVersionPreview(null);
    setWorkspacePreviewSource(null);
    closeGuide();
    setRailExpanded(true);
    setPhonePane("canvas");
    creatorSessionRef.current = null;
    creatorCreationRisk.current = null;
    setConfirm(null);
  }, [closeGuide]);

  const openWork = useCallback((workId: string) => {
    if (pendingGuideRef.current !== null || !coordinator.openWork(workId)) return;
    setShowCreate(false);
    resetEntryPresentation();
  }, [coordinator, resetEntryPresentation]);

  useEffect(() => {
    if (initialWorkId && coordinator.getSnapshot().openWorkId !== initialWorkId) openWork(initialWorkId);
  }, [coordinator, initialWorkId, openWork]);

  const sessionConsent = useCallback((forRoute = false) =>
    createDepartureConsent(() => ({
      requests: [creatorCreationRisk.current],
      sessions: forRoute ? [creatorSessionRef.current?.() ?? null] : [],
    }), uncertain => window.confirm(uncertain
      ? forRoute ? copy.leaveRisk
        : t("Session creation may have succeeded. Without a returned ID, a session may remain allocated until idle expiry. Abandon the pending or unknown creation and leave?")
      : copy.leavePlay)), [copy.leaveRisk, copy.leavePlay, t]);

  const requireClean = useCallback(
    (
      proceed: GuardProceed,
      message: string,
      opts?: {
        allowSave?: boolean;
        headWrite?: boolean;
        sessionDeparture?: boolean;
        beforeDeparture?: () => boolean;
      },
    ) => {
      if (assetLockRef.current) return;
      const plan = coordinator.guard(opts?.headWrite, opts?.allowSave);
      if (!plan) return;
      const consent = opts?.sessionDeparture ? sessionConsent() : null;
      const pending = pendingGuideRef.current;
      const allowed = () => !assetLockRef.current && (opts?.beforeDeparture?.() ?? true) && (consent?.confirm() ?? true);
      const beforeProceed = () => pendingGuideRef.current === pending && allowed();
      const guardedProceed: GuardProceed = (base) => {
        if (pendingGuideRef.current === null && allowed()) proceed(base);
      };
      if (!plan.dirty && pending === null) {
        guardedProceed(plan.base);
        return;
      }
      setConfirm({
        message: pending === null ? message : plan.dirty
          ? "Discard the unfinished form and all unsaved edits before continuing?"
          : "Discard the unfinished form before continuing?",
        proceed: guardedProceed,
        beforeProceed,
        allowSave: pending === null && plan.allowSave,
      });
    },
    [coordinator, sessionConsent],
  );

  useEffect(() => navigation?.register({
    prepare() {
      const consent = sessionConsent(true);
      const validate = () => !assetLockRef.current && pendingGuideRef.current === null && coordinator.readyToLeave() && consent.coversCurrent();
      return (proceed, isCurrent) => {
        requireClean(() => proceed(validate), copy.leaveStudio, {
          // Check ownership before Save/Discard runs, not just afterward.
          beforeDeparture: () => isCurrent() && consent.confirm(),
        });
      };
    },
    warnOnUnload() {
      return assetLockRef.current || pendingGuideRef.current !== null || !coordinator.readyToLeave() || Boolean(
        creatorCreationRisk.current || creatorSessionRef.current?.(),
      );
    },
  }), [navigation, coordinator, requireClean, sessionConsent, copy.leaveStudio]);

  const handleProposalSaved = useCallback(
    async (gen: number, workId: string, proposalId: string) => {
      // The generation is the one captured when the creator send
      // started, not the workbench's current one: a late callback
      // from a superseded session (A -> B -> A while a Run was
      // pending) is ignored instead of reopening the proposal in
      // the new session.
      if (!isCurrent(gen, workId)) return;
      // Refresh the list without interrupting an explicit selection or a review.
      const opening = openProposal(proposalId, gen, workId, true);
      await loadProposals(workId, gen);
      if (!await opening && isCurrent(gen, workId)) {
        setNotice("A new proposal was saved; review it from the proposals list.");
      }
    },
    [loadProposals, openProposal, isCurrent, setNotice],
  );

  const handleRejected = useCallback(
    async (gen: number, workId: string) => {
      if (!isCurrent(gen, workId)) return;
      // The panel closes first (the proposal is terminal; its
      // buttons must not stay enabled during the reload), and the
      // notice is written only if this session is still current.
      coordinator.markProposalRejected();
      setSelectedProposal(null);
      await loadProposals(workId, gen);
      if (isCurrent(gen, workId)) {
        setNotice("Proposal rejected; the work is unchanged.");
      }
    },
    [loadProposals, isCurrent, coordinator, setSelectedProposal],
  );

  const retryCleanupClose = useCallback(async () => {
    if (cleanupFailure && await cleanup.retry(cleanupFailure)) {
      setNotice(`Closed the ${cleanupFailure.kind} session ${cleanupFailure.sessionId}.`);
    }
  }, [cleanup, cleanupFailure, setNotice]);

  const switchWork = (workId: string) => {
    if (navigation && initialWorkId) {
      navigation.navigate(studioWorkPath(workId));
      return;
    }
    requireClean(() => openWork(workId), "Save or discard your edits before switching works.", { sessionDeparture: true });
  };
  const requestNewWork = () => {
    if (navigation && initialWorkId) {
      navigation.navigate("/studio/new");
      return;
    }
    requireClean(() => {
      if (!coordinator.leaveForNewWork()) return;
      resetEntryPresentation();
      setShowCreate(true);
    }, "Save or discard your edits before creating a new work.", { sessionDeparture: true });
  };
  const requestLibrary = () => {
    if (navigation && initialWorkId) {
      navigation.navigate("/studio");
      return;
    }
    requireClean(() => {
      if (!coordinator.leaveForNewWork()) return;
      resetEntryPresentation();
      setShowCreate(false);
      void loadWorks();
    }, "Save or discard your edits before returning to your stories.", { sessionDeparture: true });
  };
  const jumpTo = (region: HTMLDivElement | null) => {
    region?.focus({ preventScroll: true });
    region?.scrollIntoView?.({ block: "start" });
  };
  const saveBlocked = guideHasInput || assetLocked || busy || formInvalid || staleDraft || recovery.kind !== "none";
  const confirmSave = (dialog: ConfirmState) => {
    if (assetLockRef.current || pendingGuideRef.current !== null || (dialog.beforeProceed && !dialog.beforeProceed())) return;
    // Close the dialog first so its discard continuation cannot race the save.
    clearConfirm();
    void save(dialog.proceed);
  };
  const confirmDiscard = (dialog: ConfirmState, revisionId: string) => {
    if (assetLockRef.current || (dialog.beforeProceed && !dialog.beforeProceed())) return;
    // The coordinator can refuse discard while a head operation is unresolved.
    if (!discard()) return;
    dialog.proceed(revisionId);
  };

  const selectWorkspaceResource = (next: Parameters<typeof onSelectResource>[0]) => {
    if (assetLockRef.current || pendingGuideRef.current !== null || coordinator.getSnapshot().editsBlocked) return;
    const active = coordinator.getSnapshot().selection;
    const alreadySelected = active && selectionKey(active) === selectionKey(next);
    if (!alreadySelected) onSelectResource(next);
    if (alreadySelected || coordinator.getSnapshot().selection === next) {
      closeGuide();
      setView(next.kind === "action" || next.kind === "variable" || next.kind === "asset" ? "advanced" : "edit");
      setPhonePane("inspector");
    }
  };
  const openGuide = (mode: GuideMode, targetPageId?: string) => {
    const current = coordinator.getSnapshot();
    if (assetLockRef.current || pendingGuideRef.current !== null || current.editsBlocked || current.formInvalid || current.staleDraft ||
        !current.openWorkId || !current.head) return;
    setGuide({ mode, workGen: current.workGen, workId: current.openWorkId, revisionId: current.head.revisionId,
      pageId: targetPageId, epoch: current.formEpoch, nonce: ++guideSequence.current,
      target: targetPageId ? JSON.stringify(current.workingDefinition?.pages[targetPageId]) : "" });
  };
  const finishGuide = () => {
    mountedGuide.current = null;
    if (pendingGuideRef.current !== null) clearConfirm();
    closeGuide();
    setView("edit");
    setPhonePane("canvas");
  };
  const submitContent = (input: GuidedContent) => {
    if (!activeGuide || mountedGuide.current !== activeGuide.nonce || input.kind !== activeGuide.mode ||
        assetLockRef.current || !guideMatches(activeGuide)) return;
    if (!coordinator.applyGuidedContent(input)) {
      setNotice(t("This edit could not be added. Check the selected resources and try again."));
      return;
    }
    finishGuide();
  };
  const addWorkspaceResource = (kind: AddKind, targetPageId?: string, subtype?: ElementKind) => {
    if (assetLockRef.current || pendingGuideRef.current !== null) return;
    const old = coordinator.getSnapshot().selection;
    onAdd(kind, targetPageId, subtype);
    if (old !== coordinator.getSnapshot().selection) {
      closeGuide();
      setView(kind === "action" || kind === "variable" || kind === "asset" ? "advanced" : "edit");
      setPhonePane("inspector");
    }
  };

  const previewForPane: PreviewChoice =
    previewChoice ??
    (dirty || !head ? { kind: "manual" } : { kind: "revision", revisionId: head.revisionId });

  const reviewBlocked = busy || recovery.kind === "unknown";
  const revealProposal = async (proposalId: string, target: "review" | "preview") => {
    if (!await openProposal(proposalId)) return;
    if (target === "preview") setPhoneProposalPaneOpen(true);
    requestAnimationFrame(() => {
      if (!openWorkId || !isCurrent(workGen, openWorkId) ||
        coordinator.getSnapshot().selectedProposal?.proposalId !== proposalId) return;
      jumpTo(target === "preview" ? previewRegion.current : proposalReviewRegion.current);
    });
  };

  const proposalPanel =
        head && openWorkId ? (
          <>
            {selectedProposal ? (
              <div ref={proposalReviewRegion} tabIndex={-1} className="studio-current-proposal">
                <button
                  type="button"
                  className="ed-button"
                  disabled={busy || recovery.kind === "unknown"}
                  onClick={backToProposals}
                >
                  {t("Collapse review")}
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
                  onPreview={(proposalId) => {
                    setPreviewChoice({ kind: "proposal", proposalId });
                    setPhoneProposalPaneOpen(true);
                    if (window.matchMedia?.("(max-width: 65rem)").matches) {
                      requestAnimationFrame(() => jumpTo(previewRegion.current));
                    }
                  }}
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
              </div>
            ) : null}
          </>
        ) : undefined;
  const assistantPanel = head && openWorkId ? (
            <AssistantPanel
              key={workGen}
              client={client}
              workId={openWorkId}
              generation={workGen}
              headRevisionId={head.revisionId}
              selection={selection}
              contextLabel={selection && workingDefinition ? (selection.kind === "element"
                ? contextualSelectionLabel(selection, workingDefinition, t) + " · " +
                  contextualSelectionLabel({ kind: "page", id: selection.pageId }, workingDefinition, t)
                : contextualSelectionLabel(selection, workingDefinition, t)) : undefined}
              dirty={dirty}
              headBlocked={editsBlocked}
              canDispatchNewMessage={(baseRevisionId, target) =>
                coordinator.canDispatchCreator(workGen, openWorkId, baseRevisionId, target)}
              onCreationRisk={(request) => {
                if (isCurrent(workGen, openWorkId)) {
                  creatorCreationRisk.current = request;
                }
              }}
              onSessionReader={(read) => {
                if (isCurrent(workGen, openWorkId)) creatorSessionRef.current = read;
              }}
              onDirtyGuard={(proceed) =>
                requireClean(
                  proceed,
                  "Save or discard your edits before the creator works against the saved head.",
                  { headWrite: true },
                )
              }
              onProposalSaved={handleProposalSaved}
              proposalIndex={proposalIndex}
              reviewBlocked={reviewBlocked}
              reviewProposalId={selectedProposal?.proposalId}
              review={proposalPanel}
              onReviewProposal={(id, target) => void revealProposal(id, target)}
              onCleanupFailed={cleanup.report}
            />
  ) : null;
  const proposalsPanel = (<ProposalList key={workGen}
              proposals={proposals.map(proposal => proposalIndex.get(proposal.proposalId) ?? proposal)}
              proposalsHasMore={proposalsHasMore} selectedId={selectedProposal?.proposalId}
              reviewBlocked={reviewBlocked}
              onReview={(proposalId) => void revealProposal(proposalId, "review")}
              onMore={() => void loadMoreProposals()}
            />);
  const advancedSelection = selection?.kind === "asset" || selection?.kind === "action" || selection?.kind === "variable";
  const selectedPage = selection?.kind === "page" ? selection.id : selection?.kind === "element" ? selection.pageId : undefined;
  const pageId = selectedPage;
  const affectedPages = selectedProposal?.diff.changes.flatMap(change => {
    const id = change.kind === "page" ? change.id : change.pageId;
    return id && selectedProposal.candidate.pages[id] ? [id] : [];
  }) ?? [];
  const affectedPage = pageId && affectedPages.includes(pageId) ? pageId : affectedPages[0];
  const candidateShown = view === "create" && previewForPane.kind === "proposal" &&
    selectedProposal?.proposalId === previewForPane.proposalId;
  const showCanvas = view === "preview" || (view === "edit" && Boolean(pageId)) || (candidateShown && !!affectedPage);
  const autoPreview: PreviewChoice = dirty || !head ? { kind: "manual" } : { kind: "revision", revisionId: head.revisionId };
  const contextualPreview: PreviewChoice = view === "edit" ? autoPreview :
    view === "preview" ? workspacePreviewSource ?? autoPreview : previewForPane;

  const renderPreview = (choice: PreviewChoice, editing = false) => head && openWorkId && workingDefinition ? (
<PreviewPane
              key={`${openWorkId}:${head.revisionId}:${choice.kind === "proposal" ? choice.proposalId : choice.kind === "revision" ? choice.revisionId : "manual"}`}
              client={client}
              workId={openWorkId}
              definition={workingDefinition}
              choice={choice}
              selectedPageId={editing ? pageId : undefined}
              initialPageId={choice.kind === "proposal" ? affectedPage : view === "preview" ? pageId : undefined}
              candidateStatus={choice.kind === "proposal" && selectedProposal?.proposalId === choice.proposalId
                ? selectedProposal.status : undefined}
              mode={view === "create" ? "candidate" : view === "versions" ? "historical" : editing ? "canvas" : "standard"}
              // The manual preview is authored against the buffer's
              // base, not the current head: sending the head as the
              // base would preview old-base operations over a new
              // head.
              baseRevisionId={bufferBase ?? head.revisionId}
              operationsText={operationsText}
              allowSelect={
                !guideHasInput && (editing || view === "preview") && (choice.kind === "manual" ||
                (choice.kind === "revision" &&
                  choice.revisionId === head.revisionId))
              }
              selectedElementId={
                selection?.kind === "element" ? selection.id : null
              }
              // A preview click routes through the same draft guard
              // as navigation: an invalid form must be fixed or
              // discarded first, or the click would unmount the form
              // and silently lose the invalid text.
              onSelectElement={(pid, id) => selectWorkspaceResource({ kind: "element", pageId: pid, id })}
              // A manual preview omits invalid draft text from its
              // operations, so it is blocked while a field is
              // invalid instead of showing a candidate that
              // disagrees with what the author sees.
              onManualValidation={(details, base, operations) =>
                coordinator.reportPreviewValidation(workGen, openWorkId, base, operations, details)}
              manualBlocked={formInvalid || staleDraft}
            />
  ) : null;

  // A locally loaded head can still be the pre-mutation revision.
  // Dirty and guided edits do not change which saved revision we know.
  const savedPlayBlocked = busy || recovery.kind === "sync-required" ||
    (recovery.kind === "unknown" && recovery.operation.kind !== "reject");
  const receiptLabel = notice && !error && recovery.kind === "none" ? revisionReceiptLabel(notice) : null;
  const revisionReceipt = notice && receiptLabel ? { notice, label: receiptLabel } : null;

  return (
    <AppShell
      title="LoreFrame"
      studio
      viewportWorkspace={view === "create" && !!head && !!workingDefinition && !showCreate && !activeGuide && !draftProblems.length}
      wide={!head || !workingDefinition}
      navigationLabel={t("Story structure")}
      toolbar={
        <WorkbenchToolbar
          works={works} openWorkId={openWorkId} openTitle={head?.definition.title} hasHead={Boolean(head)}
          workSelectionBlocked={assetLocked || busy || confirm !== null || recovery.kind === "unknown"}
          dirty={dirty} isSaved={!busy && recovery.kind === "none"} saving={saving} saveBlocked={!dirty || assetLocked || saveBlocked}
          discardBlocked={!dirty || guideHasInput || assetLocked || busy || recovery.kind === "unknown"}
          onSwitchWork={switchWork}
          onNewWork={requestNewWork}
          onSave={() => void save()}
          onLibrary={requestLibrary}
          onHistory={() => switchWorkspaceView("versions")}
          playHref={openWorkId && head && !savedPlayBlocked ? playPath(openWorkId, head.revisionId) : undefined}
          savedPlayBlocked={savedPlayBlocked}
          onPreview={() => {
             if (!assetLockRef.current && pendingGuideRef.current === null) {
               if (view !== "preview") setWorkspacePreviewSource(null);
               switchWorkspaceView("preview");
             }
           }}
          viewBlocked={assetLocked || guideHasInput} versionsActive={view === "versions"} revisionReceipt={revisionReceipt}
          onDiscard={() => {
            if (pendingGuideRef.current !== null) return;
            setConfirm({
              message: "Discard all unsaved edits?",
              proceed: () => {},
              beforeProceed: () => pendingGuideRef.current === null,
              allowSave: false,
            });
          }}
        />
      }
      navigation={
        head && workingDefinition ? (
          <div className="studio-rail" data-expanded={railExpanded}>
            <button type="button" className="ed-button studio-workspace-toggle" aria-expanded={railExpanded}
              aria-controls="studio-workspace-navigation" disabled={assetLocked}
              onClick={() => setRailExpanded(value => !value)}>{t("Workspace")} <ChevronDown size={16} aria-hidden /></button>
            <div id="studio-workspace-navigation" className="studio-rail-content">
              <button type="button" className="ed-button studio-ai-entry" aria-current={view === "create"}
                disabled={assetLocked || guideHasInput} onClick={() => switchWorkspaceView("create")}><Sparkles size={16} aria-hidden /> {t("AI Create")}</button>
              <fieldset disabled={editsBlocked || assetLocked || guideHasInput} className="ed-freeze">
                <ResourceNav
                  key={workGen} definition={workingDefinition} selection={view === "edit" ? selection : null}
                  onSelect={selectWorkspaceResource} onAdd={addWorkspaceResource}
                  onAddScene={() => openGuide("scene")}
                  onAddChat={() => openGuide("chat")}
                  onAdvanced={() => switchWorkspaceView("advanced")}
                />
              </fieldset>
            </div>
          </div>
        ) : undefined
      }

    >
      {worksError ? (
        <p className="ed-status ed-status-error" role="alert">
          {t("Could not list works:")} {studioStatus(t, worksError)}
        </p>
      ) : null}
      {loadError ? (
        <p className="ed-status ed-status-error" role="alert">
          {studioStatus(t, loadError)}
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
      ) : !openWorkId && !initialWorkId ? (
        <WorkList
          works={works} worksHasMore={worksHasMore} navigation={navigation}
          loading={worksLoading} failed={worksError !== null}
          onCreate={requestNewWork} onRetry={() => void loadWorks()}
          onOpen={switchWork} onMore={() => void loadWorks(worksCursor)}
        />
      ) : !openWorkId || !head || !workingDefinition ? (
          <WorkOpening headError={headError} />
      ) : (
        <>
          <RevisionStatus
            head={head} bufferBase={bufferBase}
            notice={revisionReceipt ? null : notice} error={error} inspectedHead={inspectedHead}
            recovery={recovery} busy={busy || assetLocked || guideHasInput} formInvalid={formInvalid} staleHead={staleHead}
            committedRevisionId={committedRevisionId} cleanupFailure={cleanupFailure}
            abandonArmed={abandonArmed} onSetAbandonArmed={setAbandonArmed}
            onRetryRecovery={() => { if (!assetLockRef.current) void retryRecovery(); }}
            onAbandonRecovery={() => { if (!assetLockRef.current) void abandonRecovery(); }}
            onRetryCleanup={() => void retryCleanupClose()}
            onReload={() => { if (!assetLockRef.current && pendingGuideRef.current === null) void reloadHead(); }}
          >
            {confirm ? (
              <DraftConfirmation
                message={t(confirm.message)}
                saveBlocked={saveBlocked}
                discardBlocked={assetLocked || busy || recovery.kind === "unknown"}
                onSave={confirm.allowSave ? () => confirmSave(confirm) : undefined}
                onDiscard={() => confirmDiscard(confirm, head.revisionId)}
                onCancel={clearConfirm}
              />
            ) : null}
          </RevisionStatus>

          {!!draftProblems.length && workingDefinition && <section className="ed-panel" aria-label={t("Fix draft fields")}>
            <h2>{t("Fix draft fields")}</h2>
            <ul>{draftProblems.map((problem, index) => <li key={index}>
              <button type="button" className="ed-button" disabled={editsBlocked || formInvalid || assetLocked || guideHasInput}
                onClick={() => selectWorkspaceResource(problem.resource)}>
                {contextualSelectionLabel(problem.resource, workingDefinition, t)}
              </button>{" "}{problem.message ?? problem.code}
            </li>)}</ul>
          </section>}
          {activeGuide && isCurrent(activeGuide.workGen, activeGuide.workId) && head && workingDefinition && <div className="ed-panel"
            ref={guideRef} tabIndex={-1} role="region" aria-label={t(guideLabel(activeGuide.mode))}>
            <div className="ed-actions">
              <h2>{t(guideLabel(activeGuide.mode))}</h2>
              <button type="button" className="ed-button" disabled={assetLocked}
                onClick={() => {
                  if (assetLockRef.current) return;
                  if (pendingGuideRef.current !== null) clearConfirm();
                  closeGuide();
                }}>{t("Cancel")}</button>
            </div>
            {guideHasInput && <p className="ed-status" role="status">{t(guideTargetChanged
              ? "The work changed. Your form is still here, but cannot be added to this draft."
              : "Finish or cancel this form before switching resources or saving.")}</p>}
            {guidedOwner ? <>
              <p>{activeGuide.mode === "image"
                ? t("Choose an image to add to the draft. Scene images start centered at their original proportions.")
                : t("Choose a background. The scene uses the image’s original ratio.")}</p>
              <StudioAssets key={guidedOwner}
                client={client} navigation={navigation} workId={activeGuide.workId} storyTitle={head.definition.title}
                anyImage disabled={editsBlocked || formInvalid || staleDraft || activeGuide.revisionId !== head.revisionId}
                canStart={() => canAssetStart(guidedOwner)} onLocked={locked => onAssetLock(guidedOwner, locked)} onSelect={asset => {
                  if (assetLockRef.current || !canAssetStart(guidedOwner)) return;
                  if (activeGuide.mode === "image" && activeGuide.pageId) {
                    submitContent({ kind: "image", asset, pageId: activeGuide.pageId });
                    return;
                  }
                  if (!guideMatches(activeGuide) || !coordinator.applyGuidedScene(asset, activeGuide.pageId)) {
                    setNotice(t("This background could not be used in the current draft. Reopen the picker and try again."));
                    return;
                  }
                  finishGuide();
                }} />
            </> : (activeGuide.mode === "chat" || activeGuide.mode === "text" || activeGuide.mode === "interaction") &&
              <GuidedContentForm key={activeGuide.nonce} mode={activeGuide.mode} pageId={activeGuide.pageId}
                definition={workingDefinition} blocked={editsBlocked || formInvalid || staleDraft || guideTargetChanged}
                onEdit={() => {
                  if (mountedGuide.current !== activeGuide.nonce) return;
                  if (pendingGuideRef.current === null) clearConfirm();
                  pendingGuideRef.current = activeGuide.nonce;
                  setPendingGuide(activeGuide.nonce);
                }} onSubmit={submitContent} />}
          </div>}
          {view === "edit" && pageId && <div className="studio-phone-switch ed-actions">
            <button type="button" className="ed-button" aria-pressed={phonePane === "canvas"} onClick={() => setPhonePane("canvas")}>{t("Canvas")}</button>
            <button type="button" className="ed-button" aria-pressed={phonePane === "inspector"} onClick={() => setPhonePane("inspector")}>{t("Inspector")}</button>
          </div>}
          <div className="studio-context" data-view={view} data-phone-pane={phonePane} data-scene={Boolean(pageId)}>
          <div className="studio-conversation" hidden={view !== "create"}>
            {assistantPanel}
          </div>
          {view === "create" && <button type="button" className="ed-button studio-proposal-pane-toggle"
            aria-controls="studio-proposal-pane" aria-expanded={phoneProposalPaneOpen}
            onClick={() => setPhoneProposalPaneOpen(open => !open)}>
            <Image size={16} aria-hidden /> {t("Preview and proposal history")}
          </button>}
          <div className="studio-preview-column" id="studio-proposal-pane" data-phone-open={phoneProposalPaneOpen}
            role={view === "create" ? "region" : undefined}
            aria-label={view === "create" ? t("Preview and proposal history") : undefined}
            tabIndex={view === "create" ? 0 : undefined}>
          {view === "create" && !showCanvas && <aside className="ed-panel studio-workspace-empty studio-review"
            aria-label={t("Candidate preview")} ref={previewRegion} tabIndex={-1}>
            <Image size={26} aria-hidden />
            <h2>{t("Candidate preview")}</h2>
            {candidateShown && selectedProposal && <p className="studio-source-label">{proposalLifecycleLabel(selectedProposal.status, t)}</p>}
            <p>{t(candidateShown ? "This proposal does not change a page. Open View changes to inspect its fields."
              : "Preview a proposal here before approving it. Your saved story stays unchanged.")}</p>
          </aside>}
          <div ref={view === "create" && showCanvas ? previewRegion : undefined} tabIndex={-1} className="studio-section studio-preview" hidden={!showCanvas}>
            {view === "preview" && <PreviewSource
              choice={contextualPreview}
              revisionId={head.revisionId}
              proposalId={selectedProposal?.proposalId ?? null}
              manualBlocked={formInvalid || staleDraft}
              onChoice={setWorkspacePreviewSource}
            />}

            {view === "edit" && pageId
              ? <SceneTools definition={workingDefinition} pageId={pageId} selection={selection}
                  blocked={editsBlocked || assetLocked || guideHasInput} onSelect={selectWorkspaceResource}
                  onBackground={() => openGuide("background", pageId)}
                  onAdd={kind => openGuide(kind === "image" || kind === "text" ? kind : "interaction", pageId)}>
                  {renderPreview(contextualPreview, true)}
                </SceneTools>
              : showCanvas ? renderPreview(contextualPreview) : null}
          </div>
          <div hidden={view !== "create"}>{proposalsPanel}</div>
          </div>
          {view === "advanced" && <fieldset disabled={editsBlocked || assetLocked || guideHasInput} className="ed-freeze studio-advanced-fieldset">
            <AdvancedResources definition={workingDefinition} selection={selection}
              onSelect={selectWorkspaceResource} onAdd={addWorkspaceResource} />
            {selection && !advancedSelection && <button type="button" className="ed-button"
              onClick={() => switchWorkspaceView("edit")}>{t("Back to editor")}</button>}
          </fieldset>}
          <div ref={propertiesRegion} tabIndex={-1} className="studio-section studio-properties" hidden={view !== "edit" && !(view === "advanced" && advancedSelection)}>
            <ResourceInspector
              selection={selection}
              blocked={editsBlocked || assetLocked || guideHasInput}
              feedback={selection ? field => {
                const matching = draftProblems.filter(problem => problem.field === field &&
                  selectionKey(problem.resource) === selectionKey(selection));
                return matching.length ? matching.map(problem => problem.message ?? problem.code).join("; ") : undefined;
              } : undefined}
              formKey={selection ? `${selectionKey(selection)}:${buffer.length > 0 ? bufferBase ?? head.revisionId : head.revisionId}:${formEpoch}` : ""}
              definition={workingDefinition}
              assets={assets}
              capabilities={capabilities}
              onOperation={op => { if (!assetLockRef.current && pendingGuideRef.current === null) onOperation(op); }}
              onRemoveElement={(pid, id) => {
                if (assetLockRef.current || pendingGuideRef.current !== null) return;
                onRemoveElement(pid, id);
                if (!coordinator.getSnapshot().selection) selectWorkspaceResource({ kind: "page", id: pid });
              }}
              onEditAction={id => selectWorkspaceResource({ kind: "action", id })}
              onValidityChange={onFormValidityChange}
            />
            {advancedOwner && selection?.kind === "asset" && <StudioAssets key={advancedOwner}
              client={client} navigation={navigation} workId={openWorkId} storyTitle={head.definition.title}
              disabled={editsBlocked || formInvalid} canStart={() => canAssetStart(advancedOwner)}
              onLocked={locked => onAssetLock(advancedOwner, locked)}
              onSelect={asset => {
                if (assetLockRef.current || !isCurrent(workGen, openWorkId) || !canAssetStart(advancedOwner)) return;
                const current = coordinator.getSnapshot();
                if (current.editsBlocked || current.formInvalid || current.selection !== selection) return;
                onOperation(upsertAssetOp(selection.id, { kind: "image", catalogId: asset.catalogId }));
              }}
            />}
          </div>

          <div ref={historyRegion} tabIndex={-1} className="studio-section studio-history" hidden={view !== "versions"}>
            {view === "versions" && <div className="ed-panel studio-version-diagnostics">
              {revisionReceipt && <p className="ed-status ed-status-success">{studioStatus(t, revisionReceipt.notice)}</p>}
              <RevisionDetails head={head} operationCount={buffer.length} bufferBase={bufferBase} recovery={recovery} />
            </div>}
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
              onPreviewRevision={setVersionPreview}
              renderPreview={id => view === "versions" && versionPreview === id
                ? renderPreview({ kind: "revision", revisionId: id }) : null}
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

          </div>
          </div>
        </>
      )}
    </AppShell>
  );
}
