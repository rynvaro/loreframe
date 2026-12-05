import { useEffect, useState, useSyncExternalStore } from "react";
import type { LoreFrameClient } from "../api";
import { Player } from "../player/Player";
import { createPlayEntry, type PlayEntryScope } from "../sessions/play-entry";

export type PlayEntryProps = PlayEntryScope & { client: LoreFrameClient };

export function PlayEntry(props: PlayEntryProps) {
  const { client, revisionId } = props;
  const [entry] = useState(() => createPlayEntry(props));
  useEffect(() => entry.attach(), [entry]);
  const { result, error, pending, lostFrozen } = useSyncExternalStore(entry.subscribe, entry.getSnapshot);

  return (
    <div className="ed-panel">
      <h2>Play entry</h2>
      <p className="ed-status">
        Saved revision {revisionId}.
      </p>
      {pending && !result ? <p className="ed-status">Starting play session…</p> : null}
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          {error}
        </p>
      ) : null}
      {lostFrozen ? (
        <button
          type="button"
          className="ed-button"
          disabled={pending}
          onClick={() => entry.retry()}
        >
          Retry the same request
        </button>
      ) : null}
      {result ? (
        <>
          <p className="ed-status">
            Play session {result.sessionId}; dialogue session{" "}
            {result.dialogueSessionId}.
          </p>
          <Player key={result.sessionId} client={client} initial={result} />
        </>
      ) : null}
      <div className="ed-actions">
        <button type="button" className="ed-button" onClick={() => void entry.close(message => window.confirm(message))}>
          Close play session
        </button>
      </div>
    </div>
  );
}
