import { describeApiError, type LoreFrameClient } from "../api";

export interface CleanupFailure {
  kind: "creator" | "play";
  sessionId: string;
  message: string;
}

// Independent entries can both fail to close during one departure. Keep
// each retry handle, and never let a late retry clear a different handle.
export function createSessionCleanup(client: Pick<LoreFrameClient, "closeCreatorSession" | "closePlaySession">) {
  let failures: CleanupFailure[] = [];
  const pending = new Set<string>();
  const listeners = new Set<() => void>();
  const keyOf = ({ kind, sessionId }: CleanupFailure) => `${kind}:${sessionId}`;
  const emit = () => listeners.forEach(listener => listener());
  const report = (failure: CleanupFailure) => {
    const index = failures.findIndex(item => keyOf(item) === keyOf(failure));
    failures = index < 0 ? [...failures, failure]
      : failures.map((item, i) => i === index ? failure : item);
    emit();
  };
  const retry = async (failure: CleanupFailure) => {
    const key = keyOf(failure);
    if (pending.has(key) || !failures.some(item => keyOf(item) === key)) return false;
    pending.add(key);
    try {
      if (failure.kind === "creator") await client.closeCreatorSession(failure.sessionId);
      else await client.closePlaySession(failure.sessionId);
      failures = failures.filter(item => keyOf(item) !== key);
      emit();
      return true;
    } catch (error) {
      report({ ...failure, message: describeApiError(error) });
      return false;
    } finally {
      pending.delete(key);
    }
  };
  return {
    getSnapshot: () => failures[0] ?? null,
    report, retry,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
  };
}
