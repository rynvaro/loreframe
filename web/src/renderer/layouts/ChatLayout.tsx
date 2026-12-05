// Chat layout (D3 section 2): header, conversation feed, flow
// elements, composer. Chat forbids positioned elements, so every
// element renders in flow order. The composer is a platform control,
// not an authored action; it renders only in player mode, and chat
// input is disabled in preview.

import { ElementRenderer } from "../ElementRenderer";
import type { LayoutProps } from "./LayoutProps";

export function ChatLayout({
  view,
  mode,
  assetResolver,
  onActivate,
  onSelect,
  selectedId,
  conversation,
  composer,
}: LayoutProps) {
  const character = view.character;
  return (
    <div className="lf-chat">
      <header className="lf-page-header">
        <h2 className="lf-page-title">{view.page.title}</h2>
        {character && (
          <span className="lf-page-subtitle">{character.name}</span>
        )}
      </header>
      <div className="lf-chat-feed" aria-label="Conversation">
        {conversation ?? (
          <p className="lf-chat-feed-empty">
            No conversation yet. The controller supplies the feed.
          </p>
        )}
      </div>
      <div className="lf-flow">
        {view.page.elements
          .filter((element) => element.visible)
          .map((element) => (
            <ElementRenderer
              key={element.id}
              element={element}
              mode={mode}
              assetResolver={assetResolver}
              presentation="flow"
              onActivate={onActivate}
              onSelect={onSelect}
              selected={selectedId === element.id}
            />
          ))}
      </div>
      {mode === "player" && composer && (
        <div className="lf-composer">{composer}</div>
      )}
    </div>
  );
}
