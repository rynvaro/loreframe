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

import { useEffect, useRef, useState } from "react";
import {
  ApiError,
  describeApiError,
  freezeCreateCreatorSession,
  freezeCreatorMessage,
  LoreFrameClient,
  TransportError,
  type CreatorSelection,
  type FrozenRequest,
} from "../api";
import type { ResourceSelection } from "./PropertyForms";

export interface AssistantMessage {
  role: "user" | "assistant" | "system";
  text: string;
}

export interface AssistantPanelProps {
  client: LoreFrameClient;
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

export function AssistantPanel({
  client,
  workId,
  generation,
  headRevisionId,
  selection,
  dirty,
  headBlocked = false,
  canDispatchNewMessage,
  onCreationRisk,
  onDirtyGuard,
  onProposalSaved,
  onCleanupFailed,
}: AssistantPanelProps) {
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [messages, setMessages] = useState<AssistantMessage[]>([]);
  const [input, setInput] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [lostFrozen, setLostFrozen] = useState<FrozenRequest | null>(null);
  const [creationLost, setCreationLost] = useState(false);
  const [sessionGone, setSessionGone] = useState(false);
  const [offline, setOffline] = useState(false);
  const sessionRef = useRef<string | null>(null);
  // Whether this panel is still mounted: a creation that resolves
  // after unmount (a work switch) must not proceed to dispatch
  // its message. StrictMode's double-mount re-sets it on remount.
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  // The frozen creation request: a lost creation response replays
  // with this exact request, never a fresh ID.
  const creationFrozenRef = useRef<FrozenRequest | null>(null);
  // One in-flight creation promise shared by concurrent callers, so
  // a double click cannot create two sessions.
  const creatingRef = useRef<Promise<string> | null>(null);

  const append = (message: AssistantMessage) =>
    setMessages((prev) => [...prev, message]);

  // Unmount closes the known session (or chains a close after an
  // in-flight creation) instead of leaking it. The panel is keyed
  // by work, so switching works unmounts it and closes the old
  // session; StrictMode's double-mount in development runs this
  // before any session exists, so nothing is closed. A failed
  // close is reported to the parent with the session id and a
  // retry handle instead of being swallowed: a lost creation
  // followed by a switch would otherwise leave no known id.
  useEffect(() => {
    return () => {
      const known = sessionRef.current;
      const pendingCreation = creatingRef.current;
      if (known) {
        void client
          .closeCreatorSession(known)
          .catch((err: unknown) =>
            onCleanupFailed({
              kind: "creator",
              sessionId: known,
              message: describeApiError(err),
            }),
          );
      } else if (pendingCreation) {
        void pendingCreation.then(
          (id) =>
            client.closeCreatorSession(id).catch((err: unknown) =>
              onCleanupFailed({
                kind: "creator",
                sessionId: id,
                message: describeApiError(err),
              }),
            ),
          // A transport failure may mean creation committed without
          // a returned ID. Departure was explicitly confirmed; expiry
          // is the remaining fallback, not proof that no session exists.
          () => undefined,
        );
      }
    };
    // The cleanup reports through the parent's stable setter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [client]);

  const ensureSession = async (): Promise<string> => {
    if (sessionRef.current) {
      return sessionRef.current;
    }
    if (creatingRef.current) {
      return creatingRef.current;
    }
    const frozen =
      creationFrozenRef.current ?? freezeCreateCreatorSession(workId);
    creationFrozenRef.current = frozen;
    onCreationRisk?.(frozen);
    const attempt = (async () => {
      try {
        const session = await client.createCreatorSession(workId, frozen);
        sessionRef.current = session.sessionId;
        setSessionId(session.sessionId);
        creationFrozenRef.current = null;
        setCreationLost(false);
        onCreationRisk?.(null);
        return session.sessionId;
      } catch (err) {
        // A definitive error spends the frozen request (a new
        // attempt builds a fresh one); a lost response keeps it
        // for the replay.
        if (err instanceof ApiError) {
          creationFrozenRef.current = null;
          setCreationLost(false);
          onCreationRisk?.(null);
          if (err.code === "execution_failed") {
            // Offline mode (no LLM_MODEL): creator messages are
            // unavailable; the author can still edit manually.
            setOffline(true);
          }
        }
        throw err;
      } finally {
        creatingRef.current = null;
      }
    })();
    creatingRef.current = attempt;
    return attempt;
  };

  /** Send one frozen message; true when the exchange completed. */
  const send = async (
    frozen: FrozenRequest,
    gen: number,
    wid: string,
  ): Promise<boolean> => {
    const id = sessionRef.current;
    if (!id) {
      setError("No creator session is open.");
      return false;
    }
    try {
      const response = await client.sendCreatorMessage(id, frozen);
      if (response.outcome === "proposal_saved" && response.proposalId) {
        append({
          role: "assistant",
          text:
            response.reply !== undefined && response.reply !== ""
              ? response.reply
              : `Proposal saved (${response.proposalId}, status ${response.proposalStatus ?? "pending"}). The acknowledgement text was not returned; review the exact candidate below.`,
        });
        onProposalSaved(gen, wid, response.proposalId);
      } else if (response.outcome === "answer") {
        append({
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

  const submit = (retryFrozen?: FrozenRequest, isRetry = false) => {
    // A new submission is blocked while an earlier request is
    // unresolved; only an explicit replay or a deliberate
    // abandonment (Discard lost request) resolves it.
    if ((lostFrozen || creationLost) && !isRetry) return;
    if (pending || (headBlocked && !retryFrozen)) return;
    const text = input;
    if (!retryFrozen && !creationLost && !text.trim()) return;
    const proceed = async (baseRevisionId: string) => {
      if (!mountedRef.current) return;
      // Bind the send at its start: the generation and work
      // captured here travel with the proposal-saved callback, so
      // a late response cannot reopen a proposal in a newer
      // session.
      const gen = generation;
      const wid = workId;
      setPending(true);
      setError(null);
      if (!retryFrozen && !creationLost) {
        append({ role: "user", text });
      }
      try {
        await ensureSession();
        // A creation that resolved after unmount (a work switch
        // while the creation was in flight) must not proceed to
        // dispatch its message: the session is being closed by
        // the unmount cleanup, and the message was never sent.
        if (!mountedRef.current) return;
        if (!retryFrozen && canDispatchNewMessage &&
            !canDispatchNewMessage(baseRevisionId, selection)) {
          setError("The head or selected resource changed while preparing the message. Reload or select a saved resource and try again.");
          return;
        }
        const frozen =
          retryFrozen ??
          freezeCreatorMessage(
            sessionRef.current ?? "",
            baseRevisionId,
            text,
            selectionForMessage(selection),
          );
        const ok = await send(frozen, gen, wid);
        if (ok) {
          setInput("");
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

  const discardLost = () => {
    if (creationLost) {
      if (!window.confirm("Creator session creation may have succeeded. Without its ID, the session may remain allocated until idle expiry. Abandon the exact creation request?")) return;
      creationFrozenRef.current = null;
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
    const id = sessionRef.current;
    if (!id) return;
    setPending(true);
    setError(null);
    try {
      await client.closeCreatorSession(id);
      sessionRef.current = null;
      setSessionId(null);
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

  const startNewConversation = async () => {
    if (creationFrozenRef.current) {
      if (!window.confirm("Creator session creation may have succeeded and may remain allocated until idle expiry. Abandon the exact creation request?")) return;
      creationFrozenRef.current = null;
      onCreationRisk?.(null);
    }
    // Send stays disabled while the old session closes: without
    // this, a message sent during the close would dispatch against
    // a session that is being torn down.
    setPending(true);
    try {
      if (sessionRef.current && !sessionGone) {
        // Close the live session first; a failure aborts the switch
        // instead of silently dropping the old session.
        try {
          await client.closeCreatorSession(sessionRef.current);
        } catch (err) {
          setError(
            `Could not close the previous session: ${describeApiError(err)} Close it again or keep using it.`,
          );
          return;
        }
      }
      sessionRef.current = null;
      setSessionId(null);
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

  return (
    <div className="ed-panel">
      <h2>Assistant</h2>
      {sessionId ? (
        <p className="ed-status">Creator session {sessionId}</p>
      ) : (
        <p className="ed-status">
          No creator session yet. The first message opens one for this work.
        </p>
      )}
      {offline ? (
        <p className="ed-status" role="alert">
          The creator is unavailable: no model is configured (offline
          mode). Manual editing still works.
        </p>
      ) : null}
      <div className="ed-chat-log" aria-live="polite">
        {messages.length === 0 ? (
          <p className="ed-status">
            Ask for a change, for example “Add a reading nook page”. The
            creator proposes; nothing applies without your approval.
          </p>
        ) : null}
        {messages.map((message, index) => (
          <div
            key={index}
            className={`ed-chat-message ed-chat-message-${message.role}`}
          >
            <strong>{message.role}:</strong> {message.text}
          </div>
        ))}
      </div>
      <div className="ed-field">
        <label>
          Message to the creator
          <textarea
            rows={3}
            value={input}
            disabled={pending || lostFrozen !== null || creationLost}
            onChange={(event) => setInput(event.target.value)}
          />
        </label>
      </div>
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          {error}
        </p>
      ) : null}
      <div className="ed-actions">
        <button
          type="button"
          className="ed-button ed-button-primary"
          disabled={headBlocked || pending || lostFrozen !== null || creationLost || !input.trim()}
          onClick={() => submit()}
        >
          {pending ? "Waiting for the creator…" : "Send"}
        </button>
        {lostFrozen || creationLost ? (
          <>
            <button
              type="button"
              className="ed-button"
              disabled={pending || (headBlocked && !lostFrozen)}
              onClick={() => submit(lostFrozen ?? undefined, true)}
            >
              Retry the same message
            </button>
            <button
              type="button"
              className="ed-button"
              disabled={pending}
              onClick={discardLost}
            >
              Discard lost request
            </button>
          </>
        ) : null}
        {sessionId && !sessionGone ? (
          <>
            <button
              type="button"
              className="ed-button"
              disabled={pending}
              onClick={() => void closeSession()}
            >
              Close session
            </button>
            <button
              type="button"
              className="ed-button"
              disabled={pending}
              onClick={() => void startNewConversation()}
            >
              New conversation
            </button>
          </>
        ) : null}
        {sessionGone ? (
          <button
            type="button"
            className="ed-button"
            disabled={pending}
            onClick={() => void startNewConversation()}
          >
            Start a new conversation
          </button>
        ) : null}
      </div>
      {selection ? (
        <p className="ed-status">
          Selection: {selection.kind}
          {"id" in selection ? ` ${selection.id}` : ""} (sent with the
          next message).
        </p>
      ) : null}
    </div>
  );
}
