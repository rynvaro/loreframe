// Play entry (D5 section 8). Starting real play pins an already
// saved revision to a fresh play session through the real T10
// route; the entry contract is the session's committed initial
// view. The entry view is read-only here: the interactive player
// controller (actions, dialogue, feed) arrives with T13, which
// reuses the same session DTOs and this entry. Closing the session
// fences it; a lost creation response is retried with the same
// frozen request, never recreated silently.

import { useEffect, useState } from "react";
import {
  ApiError,
  freezeCreatePlaySession,
  LoreFrameClient,
  TransportError,
  type FrozenRequest,
  type PlayStartResult,
} from "./api";
import { createViewAssetResolver, PageRenderer, type PageView } from "../renderer";

export interface PlayEntryProps {
  client: LoreFrameClient;
  workId: string;
  revisionId: string;
  onClose: () => void;
}

export function PlayEntry({ client, workId, revisionId, onClose }: PlayEntryProps) {
  const [result, setResult] = useState<PlayStartResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [lostFrozen, setLostFrozen] = useState<FrozenRequest | null>(null);

  const start = async (frozen?: FrozenRequest) => {
    setPending(true);
    setError(null);
    setLostFrozen(null);
    const request = frozen ?? freezeCreatePlaySession(workId, revisionId);
    try {
      setResult(await client.createPlaySession(request));
    } catch (err) {
      if (err instanceof TransportError) {
        setLostFrozen(request);
        setError(
          "The play-session response was lost. Retry with the same request to replay the created session.",
        );
      } else if (err instanceof ApiError) {
        setError(`${err.code}: ${err.message}`);
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setPending(false);
    }
  };

  useEffect(() => {
    void start();
    // Start once per mounted entry; revision changes remount via key.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const close = async () => {
    if (result) {
      try {
        await client.closePlaySession(result.sessionId);
      } catch {
        // Closing is best-effort here; the server fences the
        // session on idle expiry regardless.
      }
    }
    onClose();
  };

  const view = result?.view as PageView | undefined;
  const assetResolver = view
    ? createViewAssetResolver(
        view,
        (catalogId) => `/api/assets/${catalogId}`,
      )
    : undefined;

  return (
    <div className="ed-panel">
      <h2>Play entry</h2>
      <p className="ed-status">
        Saved revision {revisionId}. Interactive play (actions, dialogue,
        feed) arrives with T13; this entry starts the real session and
        shows its committed initial view.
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
          onClick={() => void start(lostFrozen)}
        >
          Retry the same request
        </button>
      ) : null}
      {result && view && assetResolver ? (
        <>
          <p className="ed-status">
            Play session {result.sessionId}; dialogue session{" "}
            {result.dialogueSessionId}.
          </p>
          <PageRenderer
            view={result.view}
            mode="player"
            assetResolver={assetResolver}
          />
        </>
      ) : null}
      <div className="ed-actions">
        <button type="button" className="ed-button" onClick={() => void close()}>
          Close play session
        </button>
      </div>
    </div>
  );
}
