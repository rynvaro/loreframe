import { playStatus, usePlayText } from "../application/play-copy";
import { useLocale } from "../application/locale";
import { useSessionAttachment } from "../sessions/use-session-attachment";
import { useState, useSyncExternalStore } from "react";
import type { LoreFrameClient } from "../api";
import { Player } from "../player/Player";
import { createPlayEntry, type PlayEntryScope } from "../sessions/play-entry";

export type PlayEntryProps = PlayEntryScope & {
  client: LoreFrameClient;
  statusText?: (source: string) => string;
  storyTitle?: string;
  presentation?: "public" | "studio";
  onRestart?: () => void;
  pinned?: boolean;
};

export function PlayEntry(props: PlayEntryProps) {
  const { client, revisionId, storyTitle, onRestart, pinned, presentation = "studio" } = props;
  const { copy } = useLocale();
  const t = usePlayText();
  const statusText = props.statusText ?? (source => playStatus(t, source));
  const [entry] = useState(() => createPlayEntry(props));
  useSessionAttachment(entry.attach);
  const { result, error, pending, lostFrozen } = useSyncExternalStore(entry.subscribe, entry.getSnapshot);
  const sessionIdentity = result && <p className="ed-status">
    {copy.playSession} {result.sessionId}; {copy.dialogueSession}{" "}
    {result.dialogueSessionId}.
  </p>;

  return (
    <div className="ed-panel lf-player-entry">
      <div className="lf-player-entry-heading">
        <div>
          <p className="lf-player-kicker">{t("Reading room")}</p>
          <h2>{storyTitle ?? copy.playEntry}</h2>
          <p className="ed-status">
            {presentation === "public" ? t("Playing a saved version.") : `${copy.savedRevision} ${revisionId}.`}
          </p>
        </div>
        <div className="ed-actions lf-session-controls">
          {onRestart && result ? <button type="button" className="ed-button" onClick={() => {
            if (window.confirm(t(pinned ? "Close this session and start a new one from this saved revision?" : "Close this session and start a new one from the latest saved revision?"))) {
              void entry.close(message => window.confirm(statusText(message)), onRestart);
            }
          }}>{copy.restart}</button> : null}
          <button type="button" className="ed-button" onClick={() => void entry.close(message => window.confirm(statusText(message)))}>
            {copy.closePlay}
          </button>
        </div>
      </div>
      {pending && !result ? <p className="ed-status">{copy.starting}</p> : null}
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          {statusText(error)}
        </p>
      ) : null}
      {lostFrozen ? (
        <button
          type="button"
          className="ed-button"
          disabled={pending}
          onClick={() => entry.retry()}
        >
          {copy.retryRequest}
        </button>
      ) : null}
      {result ? (
        <>
          {presentation === "studio" && sessionIdentity}
          <Player key={result.sessionId} client={client} initial={result} />
        </>
      ) : null}
      {presentation === "public" && <details className="lf-play-identifiers">
        <summary>{t("Session details")}</summary>
        <p className="ed-status">{copy.savedRevision} {revisionId}.</p>
        {sessionIdentity}
      </details>}
    </div>
  );
}
