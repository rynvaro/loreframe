import { useLocale } from "../application/locale";
import { useSessionAttachment } from "../sessions/use-session-attachment";
import { useState, useSyncExternalStore } from "react";
import type { LoreFrameClient } from "../api";
import { Player } from "../player/Player";
import { createPlayEntry, type PlayEntryScope } from "../sessions/play-entry";

export type PlayEntryProps = PlayEntryScope & {
  client: LoreFrameClient;
  statusText?: (source: string) => string;
};

export function PlayEntry(props: PlayEntryProps) {
  const { client, revisionId } = props;
  const { copy } = useLocale();
  const statusText = props.statusText ?? (source => source);
  const [entry] = useState(() => createPlayEntry(props));
  useSessionAttachment(entry.attach);
  const { result, error, pending, lostFrozen } = useSyncExternalStore(entry.subscribe, entry.getSnapshot);

  return (
    <div className="ed-panel">
      <h2>{copy.playEntry}</h2>
      <p className="ed-status">
        {copy.savedRevision} {revisionId}.
      </p>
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
      <div className="ed-actions">
        <button type="button" className="ed-button" onClick={() => void entry.close(message => window.confirm(statusText(message)))}>
          {copy.closePlay}
        </button>
      </div>
    </div>
  );
}
