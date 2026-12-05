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

import { useRef, useState } from "react";
import {
  ApiError,
  freezeCreateCreatorSession,
  freezeCreatorMessage,
  LoreFrameClient,
  TransportError,
  type CreatorSelection,
  type FrozenRequest,
} from "./api";
import type { ResourceSelection } from "./PropertyForms";

export interface AssistantMessage {
  role: "user" | "assistant" | "system";
  text: string;
}

export interface AssistantPanelProps {
  client: LoreFrameClient;
  workId: string;
  headRevisionId: string;
  selection: ResourceSelection | null;
  dirty: boolean;
  /** Require save/discard before starting AI work against the head. */
  onDirtyGuard: (proceed: () => void) => void;
  onProposalSaved: (proposalId: string) => void;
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
  headRevisionId,
  selection,
  dirty,
  onDirtyGuard,
  onProposalSaved,
}: AssistantPanelProps) {
  const [sessionId, setSessionId] = useState<string | null>(null);
  const [messages, setMessages] = useState<AssistantMessage[]>([]);
  const [input, setInput] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [lostFrozen, setLostFrozen] = useState<FrozenRequest | null>(null);
  const [sessionGone, setSessionGone] = useState(false);
  const [offline, setOffline] = useState(false);
  const sessionRef = useRef<string | null>(null);

  const append = (message: AssistantMessage) =>
    setMessages((prev) => [...prev, message]);

  const describeError = (err: unknown): string => {
    if (err instanceof ApiError) {
      const context =
        err.context.runRef !== undefined || err.context.runStatus !== undefined
          ? ` (run ${String((err.context.runRef as { runId?: string } | undefined)?.runId ?? "?")}, status ${String(err.context.runStatus ?? "?")})`
          : "";
      return `${err.code}: ${err.message}${context}`;
    }
    return err instanceof Error ? err.message : String(err);
  };

  const ensureSession = async (): Promise<string> => {
    if (sessionRef.current) {
      return sessionRef.current;
    }
    const frozen = freezeCreateCreatorSession(workId);
    try {
      const session = await client.createCreatorSession(workId, frozen);
      sessionRef.current = session.sessionId;
      setSessionId(session.sessionId);
      return session.sessionId;
    } catch (err) {
      if (err instanceof ApiError && err.code === "execution_failed") {
        // Offline mode (no LLM_MODEL): creator messages are
        // unavailable; the author can still edit manually.
        setOffline(true);
      }
      throw err;
    }
  };

  const send = async (frozen: FrozenRequest) => {
    const id = sessionRef.current;
    if (!id) {
      setError("No creator session is open.");
      return;
    }
    setPending(true);
    setError(null);
    setLostFrozen(null);
    setSessionGone(false);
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
        onProposalSaved(response.proposalId);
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
    } catch (err) {
      if (err instanceof TransportError) {
        // Response lost: the outcome is unknown. Keep the frozen
        // request for an explicit retry; the server replays the
        // retained outcome without starting another Run.
        setLostFrozen(frozen);
        setError(
          "The creator response was lost. Retry with the same request to replay the retained outcome; no new Run will start.",
        );
        return;
      }
      if (err instanceof ApiError) {
        if (err.code === "session_not_found") {
          // The process-local session is gone. A retry of the same
          // frozen request lets the server look up the durable
          // proposal first; only if that also reports not-found is
          // the outcome truly lost.
          setSessionGone(true);
          setLostFrozen(frozen);
          setError(
            "The creator session is gone. Retry the same message to replay a durable proposal, or start a new conversation explicitly.",
          );
          return;
        }
        if (err.code === "no_valid_candidate") {
          append({
            role: "system",
            text: `No valid candidate: ${err.message}${err.context.runStatus ? ` (run status ${String(err.context.runStatus)})` : ""}`,
          });
          setError(describeError(err));
          return;
        }
        if (err.code === "capacity_exceeded") {
          setError(
            `${describeError(err)} A capacity error with a completed Run does not start a new Run; wait or close the session.`,
          );
          return;
        }
        setError(describeError(err));
        return;
      }
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setPending(false);
    }
  };

  const submit = (retryFrozen?: FrozenRequest) => {
    const text = input;
    if (!retryFrozen && !text.trim()) return;
    const proceed = async () => {
      if (!retryFrozen) {
        append({ role: "user", text });
        setInput("");
      }
      try {
        await ensureSession();
        const frozen =
          retryFrozen ??
          freezeCreatorMessage(
            sessionRef.current ?? "",
            headRevisionId,
            text,
            selectionForMessage(selection),
          );
        await send(frozen);
      } catch (err) {
        setError(describeError(err));
      }
    };
    if (dirty && !retryFrozen) {
      // D5 section 2: save or discard before AI editing against the
      // current head. The guard runs proceed after the author saves
      // or discards; the input stays in the composer meanwhile.
      onDirtyGuard(() => void proceed());
      return;
    }
    void proceed();
  };

  const startNewConversation = () => {
    sessionRef.current = null;
    setSessionId(null);
    setSessionGone(false);
    setLostFrozen(null);
    setError(null);
    append({
      role: "system",
      text: "Starting a new creator conversation with a fresh session and request ID. The previous outcome stays lost unless a durable proposal replays.",
    });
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
            disabled={pending}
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
          disabled={pending || !input.trim()}
          onClick={() => submit()}
        >
          {pending ? "Waiting for the creator…" : "Send"}
        </button>
        {lostFrozen ? (
          <button
            type="button"
            className="ed-button"
            disabled={pending}
            onClick={() => submit(lostFrozen)}
          >
            Retry the same request
          </button>
        ) : null}
        {sessionGone ? (
          <button
            type="button"
            className="ed-button"
            disabled={pending}
            onClick={startNewConversation}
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
