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
  onRestart?: () => void;
};

export function PlayEntry(props: PlayEntryProps) {
  const { client, revisionId, storyTitle, onRestart } = props;
  const { copy } = useLocale();
  const t = usePlayText();
  const statusText = props.statusText ?? (source => playStatus(t, source));
  const [entry] = useState(() => createPlayEntry(props));
  useSessionAttachment(entry.attach);
  const { result, error, pending, lostFrozen } = useSyncExternalStore(entry.subscribe, entry.getSnapshot);

  return (
    <div className="ed-panel lf-player-entry">
      <div className="lf-player-entry-heading">
        <div>
          <p className="lf-player-kicker">{t("Reading room")}</p>
          <h2>{storyTitle ?? copy.playEntry}</h2>
          <p className="ed-status">
            {copy.savedRevision} {revisionId}.
          </p>
        </div>
        <div className="ed-actions lf-session-controls">
          {onRestart && result ? <button type="button" className="ed-button" onClick={() => {
            if (window.confirm(t("Close this session and start a new one from the latest saved revision?"))) {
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
          <p className="ed-status">
            {copy.playSession} {result.sessionId}; {copy.dialogueSession}{" "}
            {result.dialogueSessionId}.
          </p>
          <Player key={result.sessionId} client={client} initial={result} />
        </>
      ) : null}
    </div>
  );
}
