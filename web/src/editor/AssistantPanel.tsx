import { createPortal } from "react-dom";
import type { ProposalSummary } from "../api";
import { CreatorAssetChoiceCards } from "../application/assets";
import { CreatorActivity } from "./CreatorActivity";
import { AssistantReply } from "./AssistantReply";
import { ProposalCardMetadata } from "./presentation/ProposalCardMetadata";
import { studioStatus, useStudioText } from "./studio-copy";
import { useSessionAttachment } from "../sessions/use-session-attachment";
import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { createCreatorConversation, type CreatorConversationProps } from "./creator-conversation";

export type AssistantPanelProps = CreatorConversationProps & {
  contextLabel?: string;
  proposalIndex: ReadonlyMap<string, ProposalSummary>;
  reviewBlocked: boolean;
  reviewProposalId?: string;
  review?: ReactNode;
  onReviewProposal: (id: string, target: "review" | "preview") => void;
  onSessionReader?: (read: (() => string | null) | null) => void;
};

export function AssistantPanel(props: AssistantPanelProps) {
  const { headBlocked, selection } = props;
  const t = useStudioText();
  const [conversation] = useState(() => createCreatorConversation(props));
  useSessionAttachment(conversation.attach);
  const { sessionId, messages, input, pending, error, lostFrozen, creationLost, sessionGone, offline, activity } =
    useSyncExternalStore(conversation.subscribe, conversation.getSnapshot);
  const { setInput, submit, chooseAsset, discardLost, closeSession, startNewConversation } = conversation;
  const { onSessionReader } = props;
  useEffect(() => {
    onSessionReader?.(() => conversation.getSnapshot().sessionId);
    return () => onSessionReader?.(null);
  }, [conversation, onSessionReader]);
  const threadRef = useRef<HTMLDivElement>(null);
  const followLatest = useRef(true);
  const historyReviewSlot = useRef<HTMLDivElement>(null);
  const [reviewHost] = useState(() => document.createElement("div"));
  const { reviewProposalId } = props;
  const hasOrigin = messages.some(message => message.proposalId === reviewProposalId && reviewProposalId !== undefined);
  useLayoutEffect(() => {
    const thread = threadRef.current;
    if (!thread) return;
    // Keep the review owner mounted even if its reply is cleared when
    // the author starts a new conversation. Only its DOM slot moves.
    const slot = reviewProposalId ? Array.from(thread.querySelectorAll<HTMLElement>("[data-review-slot]"))
      .reverse().find(node => node.dataset.reviewSlot === reviewProposalId) : undefined;
    const destination = slot ?? historyReviewSlot.current;
    if (destination) {
      if (reviewHost.parentNode !== destination) destination.appendChild(reviewHost);
    } else {
      reviewHost.remove();
    }
    if (followLatest.current) thread.scrollTop = thread.scrollHeight;
  }, [messages, reviewHost, reviewProposalId]);
  const composerDisabled = pending || lostFrozen !== null || creationLost;
  const offer = messages.slice().reverse().find(message => message.role === "assistant")?.offer;
  const activeOffer = offer && offer.baseRevisionId === props.headRevisionId &&
    offer.answer.runRef.sessionId === sessionId && !sessionGone ? offer : undefined;
  const suggestions = ["Create a new character", "Add a reading nook page",
    ...(selection?.kind === "page" || selection?.kind === "element" ? ["Add an interaction to the selected page"] : [])];
  return (
    <div className="ed-panel studio-copilot">
      <h2>{t("AI Create")}</h2>
      <p className="ed-status">{t("Describe changes in natural language. Review proposals before applying them.")}</p>
      {sessionId ? (
        <details className="ed-status"><summary>{t("Conversation details")}</summary>
          {t("Creator session {id}", { id: sessionId })}
        </details>
      ) : (
        <p className="ed-status">
          {t("No creator session yet. The first message opens one for this work.")}
        </p>
      )}
      {offline ? (
        <p className="ed-status" role="alert">
          {t("The creator is unavailable: no model is configured (offline mode). Manual editing still works.")}
        </p>
      ) : null}
      <div className="ed-chat-log studio-thread" role="log" aria-label={t("AI Copilot")} tabIndex={0}
        ref={threadRef} onScroll={event => {
          const thread = event.currentTarget;
          followLatest.current = thread.scrollHeight - thread.clientHeight - thread.scrollTop < 48;
        }}>
        {messages.length === 0 ? (
          <p className="ed-status">
            {t("Ask for a change, for example “Add a reading nook page”. The creator proposes; nothing applies without your approval.")}
          </p>
        ) : null}
        {messages.map((message, index) => (
          <div
            key={index}
            className={`ed-chat-message ed-chat-message-${message.role}`}
          >
            <strong>{t({ user: "You", assistant: "Copilot", system: "System" }[message.role])}:</strong>
            {message.role === "assistant" ? <AssistantReply text={message.text} /> :
              <div className="studio-message-plain">{message.role === "system" ? studioStatus(t, message.text) : message.text}</div>}
            {message.proposalId && (() => {
              const proposalId = message.proposalId;
              const proposal = props.proposalIndex.get(proposalId);
              return <div className="studio-proposal-card studio-chat-proposal" data-testid={`chat-proposal-${proposalId}`}>
                <ProposalCardMetadata proposal={proposal} />
                {proposal?.changeCount !== undefined &&
                  <span className="ed-status">{t("Changes: {count}", { count: proposal.changeCount })}</span>}
                {reviewProposalId === proposalId ? <div data-review-slot={proposalId} /> :
                  <div className="ed-actions">
                    <button type="button" className="ed-button" disabled={props.reviewBlocked}
                      onClick={() => props.onReviewProposal(proposalId, "review")}>{t("Review changes")}</button>
                    <button type="button" className="ed-button" disabled={props.reviewBlocked}
                      onClick={() => props.onReviewProposal(proposalId, "preview")}>{t("Open proposal preview")}</button>
                  </div>}
              </div>;
            })()}
          </div>
        ))}
        {reviewProposalId && !hasOrigin && <div ref={historyReviewSlot} className="studio-history-review">
          <p className="ed-status">{t("Reviewing a proposal from history")}</p>
          <ProposalCardMetadata proposal={props.proposalIndex.get(reviewProposalId)} />
        </div>}
        {createPortal(props.review, reviewHost)}
      </div>
      <div className="studio-compose-dock">
      {activeOffer && sessionId && <div className="studio-active-choices">
        <CreatorAssetChoiceCards answer={activeOffer.answer} workId={props.workId} sessionId={sessionId}
          disabled={composerDisabled || headBlocked}
          onChoose={id => {
            const card = activeOffer.answer.assetChoices?.find(item => item.catalogId === id);
            if (card) chooseAsset(props, activeOffer, id, t("Use image: {name}", { name: card.name }));
          }}
        />
      </div>}
      <div className="studio-composer">
        {!messages.length && !offline ? <div className="studio-prompts">
          <p>{t("Try asking:")}</p>
          <div className="ed-actions">
            {suggestions.map(example => <button className="ed-button" type="button" key={example}
              disabled={composerDisabled || headBlocked}
              onClick={() => setInput(t(example))}>{t(example)}</button>)}
          </div>
        </div> : null}
        <div className="ed-field">
          <label>
            {t("Message to the creator")}
            <textarea
              rows={3}
              value={input}
              placeholder={t("Tell me what you want to create…")}
              disabled={composerDisabled}
              onChange={(event) => setInput(event.target.value)}
            />
          </label>
        </div>
        {error ? (
          <p className="ed-status ed-status-error studio-composer-error" role="alert" tabIndex={0}>
            {studioStatus(t, error)}
          </p>
        ) : null}
        <div className="ed-actions">
          <button
            type="button"
            className="ed-button ed-button-primary"
            disabled={headBlocked || pending || lostFrozen !== null || creationLost || !input.trim()}
            onClick={() => submit(props)}
          >
            {t(pending ? "Waiting for the creator…" : "Send")}
          </button>
          {lostFrozen || creationLost ? (
            <>
              <button
                type="button"
                className="ed-button"
                disabled={pending || (headBlocked && !lostFrozen)}
                onClick={() => submit(props, true)}
              >
                {t("Retry the same message")}
              </button>
              <button
                type="button"
                className="ed-button"
                disabled={pending}
                onClick={() => discardLost(message => window.confirm(t(message)))}
              >
                {t("Discard lost request")}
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
                {t("Close session")}
              </button>
              <button
                type="button"
                className="ed-button"
                disabled={pending}
                onClick={() => void startNewConversation(message => window.confirm(t(message)))}
              >
                {t("New conversation")}
              </button>
            </>
          ) : null}
          {sessionGone ? (
            <button
              type="button"
              className="ed-button"
              disabled={pending}
              onClick={() => void startNewConversation(message => window.confirm(t(message)))}
            >
              {t("Start a new conversation")}
            </button>
          ) : null}
        </div>
        {props.contextLabel && <p className="ed-status">
          {t("Editing context: {name}", { name: props.contextLabel })}
        </p>}
      </div>
      </div>
      {!offline && <CreatorActivity target={activity} pending={pending} />}
    </div>
  );
}
