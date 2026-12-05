import type { FrozenRequest } from "../api";

export interface SessionDeparture {
  requests: readonly (FrozenRequest | null)[];
  sessions: readonly (string | object | null)[];
}

// Consent is scoped to the exact outstanding requests and active session
// identities, not to a rendered boolean that can be reused by a later entry.
export function createDepartureConsent(read: () => SessionDeparture, prompt: (uncertain: boolean) => boolean) {
  const approvedRequests = new Set<FrozenRequest>();
  const approvedSessions = new Set<string | object>();
  const uncovered = () => {
    const { requests, sessions } = read();
    return {
      requests: requests.filter((value): value is FrozenRequest => value !== null && !approvedRequests.has(value)),
      sessions: sessions.filter((value): value is string | object => value !== null && !approvedSessions.has(value)),
    };
  };
  return {
    confirm() {
      const { requests, sessions } = uncovered();
      if ((requests.length || sessions.length) && !prompt(requests.length > 0)) return false;
      requests.forEach(request => approvedRequests.add(request));
      sessions.forEach(session => approvedSessions.add(session));
      return true;
    },
    coversCurrent() {
      const { requests, sessions } = uncovered();
      return requests.length === 0 && sessions.length === 0;
    },
  };
}
