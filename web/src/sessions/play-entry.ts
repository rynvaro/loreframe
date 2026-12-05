import {
  ApiError, describeApiError, freezeCreatePlaySession, TransportError,
  type FrozenRequest, type LoreFrameClient, type PlayStartResult,
} from "../api";

export interface PlayEntryScope {
  client: Pick<LoreFrameClient, "createPlaySession" | "closePlaySession">;
  workId: string;
  revisionId: string;
  onClose: () => void;
  onCreationRisk?: (request: FrozenRequest | null) => void;
  onCleanupFailed: (failure: { kind: "play"; sessionId: string; message: string }) => void;
}

interface PlayEntrySnapshot {
  result: PlayStartResult | null;
  error: string | null;
  pending: boolean;
  lostFrozen: FrozenRequest | null;
}

// One controller owns one explicit entry. PlayerController owns gameplay only
// after creation succeeds; it neither creates nor cleans up this entry.
export function createPlayEntry({ client, workId, revisionId, onClose, onCreationRisk, onCleanupFailed }: PlayEntryScope) {
  const listeners = new Set<() => void>();
  let state: PlayEntrySnapshot = { result: null, error: null, pending: false, lostFrozen: null };
  const change = (patch: Partial<PlayEntrySnapshot>) => {
    state = { ...state, ...patch };
    listeners.forEach(listener => listener());
  };
  let mounted = false;
  let departed = false;
  let attachment = 0;
  let started = false;
  let creationRisk: FrozenRequest | null = null;
  let attempt: Promise<void> | null = null;
  let sessionId: string | null = null;
  let closing: Promise<void> | null = null;
  let closeRequested = false;

  const setRisk = (request: FrozenRequest | null) => {
    if (creationRisk === request) return;
    creationRisk = request;
    onCreationRisk?.(request);
  };

  const start = (request: FrozenRequest) => {
    if (!mounted || departed || attempt || closeRequested) return;
    // Reserve the promise synchronously, before notifying subscribers.
    attempt = Promise.resolve().then(async () => {
      try {
        if (!mounted || departed) {
          setRisk(null);
          return;
        }
        const result = await client.createPlaySession(request);
        sessionId = result.sessionId;
        setRisk(null);
        if (result.workId !== workId || result.revisionId !== revisionId) {
          throw new Error("The returned play session does not match the requested work and saved revision.");
        }
        if (!departed) change({ result, lostFrozen: null });
      } catch (error) {
        if (error instanceof TransportError) {
          if (!departed) change({
            lostFrozen: request,
            error: "The play-session response was lost. Retry with the same request to replay the created session.",
          });
        } else {
          if (error instanceof ApiError) setRisk(null);
          if (!departed) change({ lostFrozen: null, error: describeApiError(error) });
        }
      } finally {
        attempt = null;
        if (!departed) change({ pending: false });
      }
    });
    setRisk(request);
    if (!departed) change({ pending: true, error: null });
  };

  const closeKnown = (id: string) => {
    if (closing) return closing;
    const promise = Promise.resolve().then(() => client.closePlaySession(id)).then(() => {
      if (sessionId === id) sessionId = null;
    }).finally(() => {
      if (closing === promise) closing = null;
    });
    closing = promise;
    return promise;
  };

  // Explicit close and real detach converge here. Once terminal, the entry
  // owns one cleanup (or hands one failure to the cleanup registry), even
  // if the UI stays attached after onClose.
  const depart = () => {
    if (departed) return;
    departed = true;
    const pendingCreation = attempt;
    const pendingClose = closing;
    const closingId = sessionId;
    change({ result: null, error: null, pending: false, lostFrozen: null });
    setRisk(null);
    void (async () => {
      if (pendingCreation && !pendingClose) await pendingCreation;
      const id = pendingClose ? closingId : sessionId;
      if (!id) return;
      try {
        await (pendingClose ?? closeKnown(id));
      } catch (error) {
        onCleanupFailed({ kind: "play", sessionId: id, message: describeApiError(error) });
      }
    })();
  };

  const attach = () => {
    mounted = true;
    const ownAttachment = ++attachment;
    if (!started && !departed) {
      started = true;
      start(freezeCreatePlaySession(workId, revisionId));
    }
    return () => {
      if (attachment !== ownAttachment) return;
      mounted = false;
      // Synchronous effect replay (StrictMode) retains the same request and
      // session. A real unmount retains ownership until a late ID is closed.
      void Promise.resolve().then(() => {
        if (!mounted && attachment === ownAttachment) depart();
      });
    };
  };

  const close = async (confirm: (message: string) => boolean, afterClose = onClose) => {
    if (!mounted || departed || closeRequested) return;
    if (creationRisk && !confirm(
      "Play session creation may have succeeded. Without its ID, the session may remain allocated until idle expiry. Abandon this play entry?",
    )) return;
    closeRequested = true;
    change({ error: null });
    try {
      if (sessionId) await closeKnown(sessionId);
      if (departed) return;
      depart();
      if (mounted) afterClose();
    } catch (error) {
      if (mounted && !departed) change({
        error: `Could not close the play session: ${describeApiError(error)} Try closing again.`,
      });
    } finally {
      closeRequested = false;
    }
  };

  return {
    attach, close, getSnapshot: () => state,
    retry: () => { if (state.lostFrozen) start(state.lostFrozen); },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
  };
}
