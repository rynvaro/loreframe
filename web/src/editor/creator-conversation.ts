// Assistant conversation (D5 section 6, final T10 handoff). One
// creator session per work, created lazily with a stable requestId.
// Messages carry requestId, the exact saved base revision and the
// optional editor selection (omitted, never null). Outcomes are
// interpreted by outcome/runRef/runStatus, never by reply text
// alone: answer shows the reply (absent means absent, never
// fabricated); proposal_saved loads the authoritative proposal
// detail and hands it to review; no_valid_candidate is a 422 with
// safe diagnostics, not an answer. A lost response keeps its frozen
// request for an explicit retry with byte-identical body and
// requestId: the server replays the retained outcome or, after the
// session disappears, the durable proposal. The panel never silently
// creates a fresh session or reruns a lost message; a capacity error
// with a completed Run never authorizes an automatic new Run.
//
// Frozen identity (review fix): one unresolved request is kept at
// a time, with its exact scope, body and ID. A new Send is blocked
// while it is unresolved, until an explicit replay or a deliberate
// abandonment. The creation request is frozen too: a lost creation
// response replays with the same request ID, never a fresh one, so
// no second session is created. Concurrent callers share one
// in-flight creation promise. The input is retained until the
// exchange completes. A typed capacity error distinguishes a
// confirmed admitted result (runRef/runStatus present: replayable)
// from a pre-admission rejection (no Run started). The session can
// be closed explicitly, a new conversation closes the old session
// first, and unmounting closes the known session (or chains a close
// after an in-flight creation) instead of leaking it against the
// shared 32-session cap.

import {
  ApiError,
  describeApiError,
  freezeCreateCreatorSession,
  freezeCreatorMessage,
  freezeCreatorAssetChoice,
  LoreFrameClient,
  TransportError,
  type CreatorSelection,
  type CreatorMessageResponse,
  type FrozenRequest,
} from "../api";
import type { ResourceSelection } from "./domain/editor-contracts";

export type CreatorActivityTarget = { sessionId: string; requestId: string };

export type AssetOffer = {
  answer: CreatorMessageResponse;
  baseRevisionId: string;
  brief: string;
};

export interface AssistantMessage {
  role: "user" | "assistant" | "system";
  text: string;
  offer?: AssetOffer;
  proposalId?: string;
}

export interface CreatorConversationProps {
  client: Pick<LoreFrameClient, "createCreatorSession" | "sendCreatorMessage" | "closeCreatorSession">;
  workId: string;
  /** The workbench generation this panel was rendered under; a send captures it when it starts. */
  generation: number;
  headRevisionId: string;
  selection: ResourceSelection | null;
  dirty: boolean;
  /** New messages must wait for a synchronized head; frozen message replay is separate. */
  headBlocked?: boolean;
  canDispatchNewMessage?: (baseRevisionId: string, selection: ResourceSelection | null) => boolean;
  /** Non-null while a creation is pending or its outcome is unknown. */
  onCreationRisk?: (request: FrozenRequest | null) => void;
  /** Require save/discard before starting AI work against the head. */
  onDirtyGuard: (proceed: (baseRevisionId: string) => void) => void;
  /** The generation and work are the ones captured when the send started. */
  onProposalSaved: (gen: number, workId: string, proposalId: string) => void;
  /**
   * A session close that failed while the panel was unmounting:
   * the parent surfaces the session id with a bounded retry
   * instead of the failure being swallowed.
   */
  onCleanupFailed: (failure: {
    kind: "creator";
    sessionId: string;
    message: string;
  }) => void;
}

function selectionForMessage(
  selection: ResourceSelection | null,
): CreatorSelection | undefined {
  if (!selection) return undefined;
  switch (selection.kind) {
    case "work":
    case "opening":
    case "entryPage":
      return undefined;
    case "element":
      return {
        kind: "element",
        id: selection.id,
        parentPageId: selection.pageId,
      };
    default:
      return { kind: selection.kind, id: selection.id };
  }
}

type CreationScope = Pick<CreatorConversationProps, "client" | "workId" | "generation" | "onCreationRisk" | "onCleanupFailed">;
type SubmitContext = Pick<CreatorConversationProps, "dirty" | "headBlocked" | "headRevisionId" |
  "selection" | "canDispatchNewMessage" | "onDirtyGuard" | "onProposalSaved">;

interface ConversationSnapshot {
  activity: CreatorActivityTarget | null;
  sessionId: string | null;
  messages: AssistantMessage[];
  input: string;
  pending: boolean;
  error: string | null;
  lostFrozen: FrozenRequest | null;
  creationLost: boolean;
  sessionGone: boolean;
  offline: boolean;
}

export function createCreatorConversation({ client, workId, generation, onCreationRisk, onCleanupFailed }: CreationScope) {
  let state: ConversationSnapshot = {
    activity: null, sessionId: null, messages: [], input: "", pending: false, error: null, lostFrozen: null,
    creationLost: false, sessionGone: false, offline: false,
  };
  const listeners = new Set<() => void>();
  const change = (patch: Partial<ConversationSnapshot>) => {
    state = { ...state, ...patch };
    listeners.forEach(listener => listener());
  };
  const setInput = (input: string) => change({ input });
  const setPending = (pending: boolean) => change({ pending });
  const setError = (error: string | null) => change({ error });
  const setLostFrozen = (lostFrozen: FrozenRequest | null) => change({ lostFrozen });
  const setCreationLost = (creationLost: boolean) => change({ creationLost });
  const setSessionGone = (sessionGone: boolean) => change({ sessionGone });
  const append = (message: AssistantMessage) => change({ messages: [...state.messages, message] });

  let mounted = false;
  let creationFrozen: FrozenRequest | null = null;
  let creating: Promise<string> | null = null;
  let closing: { id: string; promise: Promise<void> } | null = null;
  let attachment = 0;
  const closeKnown = (id: string) => {
    if (closing?.id === id) return closing.promise;
    const promise = Promise.resolve().then(() => client.closeCreatorSession(id)).then(() => {
      if (state.sessionId === id) change({ sessionId: null, activity: null });
    }).finally(() => {
      if (closing?.promise === promise) closing = null;
    });
    closing = { id, promise };
    return promise;
  };

  const attach = () => {
    mounted = true;
    const ownAttachment = ++attachment;
    return () => {
      if (attachment !== ownAttachment) return;
      mounted = false;
      const pendingCreation = creating;
      void Promise.resolve().then(async () => {
        let id = state.sessionId;
        if (!id && pendingCreation) id = await pendingCreation.catch(() => null);
        // A synchronous React effect replay is not a departure.
        if (mounted || attachment !== ownAttachment || !id || state.sessionId !== id) return;
        try {
          await closeKnown(id);
        } catch (error) {
          onCleanupFailed({ kind: "creator", sessionId: id, message: describeApiError(error) });
        }
      });
    };
  };

  const ensureSession = async (): Promise<string> => {
    if (state.sessionId) {
      return state.sessionId;
    }
    if (creating) {
      return creating;
    }
    const frozen =
      creationFrozen ?? freezeCreateCreatorSession(workId);
    creationFrozen = frozen;
    onCreationRisk?.(frozen);
    const attempt = (async () => {
      try {
        const session = await client.createCreatorSession(workId, frozen);
        change({ sessionId: session.sessionId });
        creationFrozen = null;
        setCreationLost(false);
        onCreationRisk?.(null);
        return session.sessionId;
      } catch (err) {
        // A definitive error spends the frozen request (a new
        // attempt builds a fresh one); a lost response keeps it
        // for the replay.
        if (err instanceof ApiError) {
          creationFrozen = null;
          setCreationLost(false);
          onCreationRisk?.(null);
          if (err.code === "execution_failed") {
            // Offline mode (no LLM_MODEL): creator messages are
            // unavailable; the author can still edit manually.
            change({ offline: true });
          }
        }
        throw err;
      } finally {
        creating = null;
      }
    })();
    creating = attempt;
    return attempt;
  };

  /** Send one frozen message; true when the exchange completed. */
  const send = async (
    frozen: FrozenRequest,
    gen: number,
    wid: string,
    onProposalSaved: CreatorConversationProps["onProposalSaved"],
  ): Promise<boolean> => {
    const id = state.sessionId;
    if (!id) {
      setError("No creator session is open.");
      return false;
    }
    change({ activity: { sessionId: id, requestId: frozen.requestId } });
    try {
      const response = await client.sendCreatorMessage(id, frozen);
      if (response.outcome === "proposal_saved" && response.proposalId) {
        append({
          role: "assistant",
          proposalId: response.proposalId,
          text:
            response.reply !== undefined && response.reply !== ""
              ? response.reply
              : `Proposal saved (${response.proposalId}, status ${response.proposalStatus ?? "pending"}). The acknowledgement text was not returned; open the exact candidate to review it.`,
        });
        onProposalSaved(gen, wid, response.proposalId);
      } else if (response.outcome === "answer") {
        const request = JSON.parse(frozen.body) as { input: string; baseRevisionId: string };
        const offer = response.runStatus === "completed" && response.runRef.sessionId === id && response.assetChoices?.length
          ? { answer: response, baseRevisionId: request.baseRevisionId, brief: request.input }
          : undefined;
        append({
          ...(offer && { offer }),
          role: "assistant",
          text:
            response.reply !== undefined && response.reply !== ""
              ? response.reply
              : "(The Run completed without a reply.)",
        });
      } else {
        append({
          role: "assistant",
          text: `Outcome ${response.outcome} (run ${response.runRef.runId}, ${response.runStatus}).${response.diagnostic ? ` ${response.diagnostic}` : ""}`,
        });
      }
      return true;
    } catch (err) {
      if (err instanceof TransportError) {
        // Response lost: the outcome is unknown. Keep the frozen
        // request for an explicit retry; the server replays the
        // retained outcome without starting another Run.
        setLostFrozen(frozen);
        setError(
          "The creator response was lost. Retry with the same request to replay the retained outcome; no new Run will start.",
        );
        return false;
      }
      if (err instanceof ApiError) {
        switch (err.code) {
          case "session_not_found":
            // The process-local session is gone. A retry of the same
            // frozen request lets the server look up the durable
            // proposal first; only if that also reports not-found is
            // the outcome truly lost.
            setSessionGone(true);
            setLostFrozen(frozen);
            setError(
              "The creator session is gone. Retry the same message to replay a durable proposal, or start a new conversation explicitly.",
            );
            return false;
          case "outcome_unavailable":
            setLostFrozen(frozen);
            setError(
              `${describeApiError(err)} The outcome is unavailable for now; retry the same message to replay it when the session reconciles.`,
            );
            return false;
          case "busy":
            setLostFrozen(frozen);
            setError(
              `${describeApiError(err)} The session is busy with another attempt; retry the same message with the same request ID.`,
            );
            return false;
          case "capacity_exceeded": {
            // A completed Run (runRef/runStatus present) is a
            // confirmed admitted result: replayable, never a new
            // Run. Without it the request was rejected before
            // admission and no Run started.
            const admitted = err.context.runRef !== undefined;
            setLostFrozen(frozen);
            setError(
              admitted
                ? `${describeApiError(err)} The admitted Run completed; retrying replays its outcome, it does not start a new Run.`
                : `${describeApiError(err)} No Run was started (rejected before admission); retry later or close the session.`,
            );
            return false;
          }
          case "no_valid_candidate":
            append({
              role: "system",
              text: `No valid candidate: ${err.message}${err.context.runStatus ? ` (run status ${String(err.context.runStatus)})` : ""}`,
            });
            setError(describeApiError(err));
            // Terminal: the exchange completed with a definitive
            // answer, so the input is cleared.
            return true;
          default:
            setError(describeApiError(err));
            return false;
        }
      }
      setError(err instanceof Error ? err.message : String(err));
      return false;
    }
  };

  const submit = ({ headBlocked, dirty, headRevisionId, selection, canDispatchNewMessage,
    onDirtyGuard, onProposalSaved }: SubmitContext, retry = false, choice?: { offer: AssetOffer; catalogId: string; label: string }) => {
    const { lostFrozen, creationLost, pending, input } = state;
    if (!mounted || (retry && !lostFrozen && !creationLost)) return;
    const retryFrozen = retry ? lostFrozen ?? undefined : undefined;
    // A new submission is blocked while an earlier request is
    // unresolved; only an explicit replay or a deliberate
    // abandonment (Discard lost request) resolves it.
    if ((lostFrozen || creationLost) && !retry) return;
    if (pending || (headBlocked && !retryFrozen)) return;
    const text = choice?.offer.brief ?? input;
    const choiceRequest = choice || (retryFrozen && (JSON.parse(retryFrozen.body).selection?.kind === "catalog_asset"));
    if (!retryFrozen && !creationLost && !text.trim()) return;
    const proceed = async (baseRevisionId: string) => {
      if (!mounted || state.pending || state.lostFrozen !== lostFrozen || state.creationLost !== creationLost) return;
      // Bind the send at its start: the generation and work
      // captured here travel with the proposal-saved callback, so
      // a late response cannot reopen a proposal in a newer
      // session.
      const gen = generation;
      const wid = workId;
      if (choice && (baseRevisionId !== choice.offer.baseRevisionId ||
          state.sessionId !== choice.offer.answer.runRef.sessionId || state.sessionGone)) {
        setError("This image choice is no longer current. Search again.");
        return;
      }
      setPending(true);
      setError(null);
      if (!retryFrozen && !creationLost) {
        append({ role: "user", text: choice?.label ?? text });
      }
      try {
        if (!choice) await ensureSession();
        // A creation that resolved after unmount (a work switch
        // while the creation was in flight) must not proceed to
        // dispatch its message: the session is being closed by
        // the unmount cleanup, and the message was never sent.
        if (!mounted) return;
        if (!retryFrozen && canDispatchNewMessage &&
            !canDispatchNewMessage(baseRevisionId, choice ? null : selection)) {
          setError("The head or selected resource changed while preparing the message. Reload or select a saved resource and try again.");
          return;
        }
        const frozen =
          retryFrozen ??
          (choice ? freezeCreatorAssetChoice(state.sessionId ?? "", baseRevisionId, text, choice.offer.answer, choice.catalogId) :
          freezeCreatorMessage(
            state.sessionId ?? "",
            baseRevisionId,
            text,
            selectionForMessage(selection),
          ));
        const ok = await send(frozen, gen, wid, onProposalSaved);
        if (ok) {
          if (!choiceRequest) setInput("");
          setLostFrozen(null);
          setCreationLost(false);
        }
      } catch (err) {
        if (err instanceof TransportError) {
          // The creation response was lost: the session may or may
          // not exist. Keep the creation identity for the retry
          // and the input for the message.
          setCreationLost(true);
          setError(
            "The creator session creation response was lost. Retry the same message with the original creation request while replay remains available.",
          );
        } else {
          setError(describeApiError(err));
        }
      } finally {
        setPending(false);
      }
    };
    if (dirty && !retryFrozen) {
      // D5 section 2: save or discard before AI editing against the
      // current head. The guard runs proceed after the author saves
      // or discards; the input stays in the composer meanwhile.
      // A frozen replay skips the guard: its base is already baked
      // into the frozen request.
      onDirtyGuard((base) => void proceed(base));
      return;
    }
    void proceed(headRevisionId);
  };

  const discardLost = (confirm: (message: string) => boolean) => {
    if (!mounted || state.pending) return;
    if (state.creationLost) {
      if (!confirm("Creator session creation may have succeeded. Without its ID, the session may remain allocated until idle expiry. Abandon the exact creation request?")) return;
      creationFrozen = null;
      onCreationRisk?.(null);
    }
    setLostFrozen(null);
    setCreationLost(false);
    setError(null);
    append({
      role: "system",
      text: "Lost request discarded. The outcome stays unknown; send again to start a fresh attempt.",
    });
  };

  const closeSession = async () => {
    const id = state.sessionId;
    if (!mounted || !id || state.pending) return;
    setPending(true);
    setError(null);
    try {
      await closeKnown(id);
      setSessionGone(false);
      setLostFrozen(null);
      setCreationLost(false);
      append({ role: "system", text: "Creator session closed." });
    } catch (err) {
      // The session is kept on a cleanup failure so the author can
      // retry the close instead of silently losing the session.
      setError(describeApiError(err));
    } finally {
      setPending(false);
    }
  };

  const startNewConversation = async (confirm: (message: string) => boolean) => {
    if (!mounted || state.pending) return;
    if (creationFrozen) {
      if (!confirm("Creator session creation may have succeeded and may remain allocated until idle expiry. Abandon the exact creation request?")) return;
      creationFrozen = null;
      onCreationRisk?.(null);
    }
    // Send stays disabled while the old session closes: without
    // this, a message sent during the close would dispatch against
    // a session that is being torn down.
    setPending(true);
    try {
      if (state.sessionId && !state.sessionGone) {
        // Close the live session first; a failure aborts the switch
        // instead of silently dropping the old session.
        try {
          await closeKnown(state.sessionId);
        } catch (err) {
          setError(
            `Could not close the previous session: ${describeApiError(err)} Close it again or keep using it.`,
          );
          return;
        }
      }
      change({ sessionId: null, activity: null });
      setSessionGone(false);
      setLostFrozen(null);
      setCreationLost(false);
      setError(null);
      append({
        role: "system",
        text: "Starting a new creator conversation with a fresh session and request ID. The previous outcome stays lost unless a durable proposal replays.",
      });
    } finally {
      setPending(false);
    }
  };

  return {
    attach, getSnapshot: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    setInput, submit,
    chooseAsset: (context: SubmitContext, offer: AssetOffer, catalogId: string, label: string) =>
      submit(context, false, { offer, catalogId, label }),
    discardLost, closeSession, startNewConversation,
  };
}
