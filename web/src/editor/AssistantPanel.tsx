import { useSessionAttachment } from "../sessions/use-session-attachment";
import { useEffect, useState, useSyncExternalStore } from "react";
import { createCreatorConversation, type CreatorConversationProps } from "./creator-conversation";

export type AssistantPanelProps = CreatorConversationProps & {
  onSessionReader?: (read: (() => string | null) | null) => void;
};

export function AssistantPanel(props: AssistantPanelProps) {
  const { headBlocked, selection } = props;
  const [conversation] = useState(() => createCreatorConversation(props));
  useSessionAttachment(conversation.attach);
  const { sessionId, messages, input, pending, error, lostFrozen, creationLost, sessionGone, offline } =
    useSyncExternalStore(conversation.subscribe, conversation.getSnapshot);
  const { setInput, submit, discardLost, closeSession, startNewConversation } = conversation;
  const { onSessionReader } = props;
  useEffect(() => {
    onSessionReader?.(() => conversation.getSnapshot().sessionId);
    return () => onSessionReader?.(null);
  }, [conversation, onSessionReader]);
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
          onClick={() => submit(props)}
        >
          {pending ? "Waiting for the creator…" : "Send"}
        </button>
        {lostFrozen || creationLost ? (
          <>
            <button
              type="button"
              className="ed-button"
              disabled={pending || (headBlocked && !lostFrozen)}
              onClick={() => submit(props, true)}
            >
              Retry the same message
            </button>
            <button
              type="button"
              className="ed-button"
              disabled={pending}
              onClick={() => discardLost(message => window.confirm(message))}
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
              onClick={() => void startNewConversation(message => window.confirm(message))}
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
            onClick={() => void startNewConversation(message => window.confirm(message))}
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
