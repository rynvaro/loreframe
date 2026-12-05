// Chat layout (D3 section 2): header, conversation feed, flow
// elements, composer. Chat forbids positioned elements, so every
// element renders in flow order. The composer is a platform control,
// not an authored action; it renders only in player mode, and chat
// input is disabled in preview. The header shows the character's
// approved avatar through the injected resolver, with the
// character's initial as a safe fallback when the avatar is absent
// or its bytes fail to load.

import { useRendererText } from "../copy";
import { useLayoutEffect, useRef, useState } from "react";
import { ElementRenderer } from "../ElementRenderer";
import type { AssetResolver } from "../assets";
import type { CharacterDisplay } from "../types";
import type { LayoutProps } from "./LayoutProps";

function CharacterAvatar({
  character,
  assetResolver,
}: {
  character: CharacterDisplay;
  assetResolver: AssetResolver;
}) {
  const resolved = character.avatarAssetId
    ? assetResolver(character.avatarAssetId)
    : undefined;
  // Failure belongs to the mounted source: a changed source
  // clears a previous failure during render, so the new source
  // mounts and retries instead of pinning the fallback. The
  // image is keyed by source so a superseded load can never
  // deliver its error to the new mount.
  const [failedSrc, setFailedSrc] = useState<string | undefined>(undefined);
  if (failedSrc !== undefined && failedSrc !== resolved?.src) {
    setFailedSrc(undefined);
  }
  const initial = character.name.trim().charAt(0) || "?";
  if (!resolved || failedSrc === resolved.src) {
    return (
      <span className="lf-avatar-fallback" aria-hidden="true">
        {initial}
      </span>
    );
  }
  return (
    <img
      key={resolved.src}
      className="lf-avatar"
      src={resolved.src}
      width={resolved.width}
      height={resolved.height}
      alt=""
      onError={() => setFailedSrc(resolved.src)}
    />
  );
}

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
  const t = useRendererText();
  const character = view.character;
  const feedRef = useRef<HTMLDivElement>(null);
  const followLatest = useRef(true);
  useLayoutEffect(() => {
    const feed = feedRef.current;
    // Follow new replies only if the reader was already at the end.
    if (mode === "player" && feed && followLatest.current) feed.scrollTop = feed.scrollHeight;
  }, [conversation, mode]);
  return (
    <div className="lf-chat">
      <header className="lf-page-header">
        <h2 className="lf-page-title">{view.page.title}</h2>
        {character && (
          <span className="lf-character">
            <CharacterAvatar
              character={character}
              assetResolver={assetResolver}
            />
            <span className="lf-page-subtitle">{character.name}</span>
          </span>
        )}
      </header>
      <div className="lf-chat-feed" ref={feedRef} role="region" aria-label={t("Conversation")}
        tabIndex={mode === "player" ? 0 : undefined}
        onScroll={mode === "player" ? ({ currentTarget: feed }) => {
          followLatest.current = feed.scrollHeight - feed.clientHeight - feed.scrollTop <= 4;
        } : undefined}>
        {conversation ?? (
          <p className="lf-chat-feed-empty">
            {t("No conversation yet. The controller supplies the feed.")}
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
