// Play entry (D5 section 8). Starting real play pins an already
// saved revision to a fresh play session through the real T10
// route; the entry contract is the session's committed initial
// view. The entry view is read-only here: the interactive player
// controller (actions, dialogue, feed) arrives with T13, which
// reuses the same session DTOs and this entry. Closing the session
// fences it; a lost creation response is retried with the same
// frozen request, never recreated silently.
//
// One stable creation request per explicit entry (review fix):
// StrictMode replays the mount effect in development, and the
// in-flight creation promise is reused across the replay, so
// exactly one session is created. Unmounting closes the known
// session, or chains a close after an in-flight creation; a close
// chained by a StrictMode cleanup is cancelled when the effect
// runs again (a remount, not a real unmount). Leaving during
// creation requires explicit abandonment. A close failure is
// surfaced with a retry instead of swallowing the error and
// dropping the session.

import { useEffect, useRef, useState } from "react";
import {
  ApiError,
  describeApiError,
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
  onCreationRisk?: (request: FrozenRequest | null) => void;
  /**
   * A session close that failed while the entry was unmounting:
   * the parent surfaces the session id with a bounded retry
   * instead of the failure being swallowed.
   */
  onCleanupFailed: (failure: {
    kind: "play";
    sessionId: string;
    message: string;
  }) => void;
}

export function PlayEntry({ client, workId, revisionId, onClose, onCleanupFailed, onCreationRisk }: PlayEntryProps) {
  const [result, setResult] = useState<PlayStartResult | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [lostFrozen, setLostFrozen] = useState<FrozenRequest | null>(null);
  // One stable creation request per explicit entry, and the
  // in-flight creation promise: a StrictMode replay of the mount
  // effect reuses the same attempt instead of creating a second
  // session.
  const startedRef = useRef<FrozenRequest | null>(null);
  const startPromiseRef = useRef<Promise<PlayStartResult> | null>(null);
  const sessionIdRef = useRef<string | null>(null);
  const closingRef = useRef(false);
  const creationRiskRef = useRef<FrozenRequest | null>(null);
  // A close chained by a cleanup; cancelled when the effect runs
  // again (a StrictMode remount, not a real unmount).
  const closeChainRef = useRef<{ cancelled: boolean } | null>(null);

  const start = async (frozen?: FrozenRequest) => {
    setPending(true);
    setError(null);
    const request =
      frozen ?? startedRef.current ?? freezeCreatePlaySession(workId, revisionId);
    if (!frozen) startedRef.current = request;
    let attempt = startPromiseRef.current;
    if (!attempt || frozen) {
      creationRiskRef.current = request;
      onCreationRisk?.(request);
      attempt = (async () => {
        const created = await client.createPlaySession(request);
        sessionIdRef.current = created.sessionId;
        creationRiskRef.current = null;
        onCreationRisk?.(null);
        return created;
      })();
      startPromiseRef.current = attempt;
    }
    try {
      setResult(await attempt);
      setLostFrozen(null);
    } catch (err) {
      if (err instanceof TransportError) {
        setLostFrozen(request);
        setError(
          "The play-session response was lost. Retry with the same request to replay the created session.",
        );
      } else if (err instanceof ApiError) {
        creationRiskRef.current = null;
        onCreationRisk?.(null);
        setLostFrozen(null);
        setError(describeApiError(err));
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setPending(false);
    }
  };

  useEffect(() => {
    // A remount (StrictMode) cancels any close chained by the
    // previous cleanup: the session is live again, not abandoned.
    if (closeChainRef.current) closeChainRef.current.cancelled = true;
    closeChainRef.current = null;
    void start();
    return () => {
      const chain = { cancelled: false };
      closeChainRef.current = chain;
      const known = sessionIdRef.current;
      const pendingCreation = startPromiseRef.current;
      const doClose = async () => {
        let id = known;
        if (!id && pendingCreation) {
          try {
            id = (await pendingCreation).sessionId;
          } catch {
            // A lost response may hide a committed creation. Departure
            // was explicitly confirmed; there is no returned ID to close.
            id = null;
          }
        }
        if (id && !chain.cancelled) {
          // A failed close is reported to the parent with the
          // session id and a retry handle instead of being
          // swallowed: the session may still be alive on the
          // server, and the unmounting entry cannot show it.
          await client.closePlaySession(id).catch((err: unknown) =>
            onCleanupFailed({
              kind: "play",
              sessionId: id as string,
              message: describeApiError(err),
            }),
          );
        }
      };
      void doClose();
    };
    // Start once per mounted entry; revision changes remount via key.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const close = async () => {
    if (closingRef.current) return;
    closingRef.current = true;
    setError(null);
    try {
      // Explicit departure while pending or unknown requires consent.
      // If a pending creation later returns an ID, unmount cleanup
      // closes it. If the response was lost, idle expiry is the fallback.
      if (creationRiskRef.current && !window.confirm(
        "Play session creation may have succeeded. Without its ID, the session may remain allocated until idle expiry. Abandon this play entry?",
      )) {
        closingRef.current = false;
        return;
      }
      const id = sessionIdRef.current;
      if (id) {
        await client.closePlaySession(id);
        sessionIdRef.current = null;
        startPromiseRef.current = null;
      }
      onClose();
    } catch (err) {
      // A cleanup failure is surfaced with a retry instead of
      // silently dropping the session.
      closingRef.current = false;
      setError(
        `Could not close the play session: ${describeApiError(err)} Try closing again.`,
      );
    }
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
