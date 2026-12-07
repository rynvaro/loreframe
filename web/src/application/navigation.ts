export type Route =
  | { kind: "gallery" }
  | { kind: "studio" }
  | { kind: "create" }
  | { kind: "directCreate" }
  | { kind: "draft"; draftId: string }
  | { kind: "work"; workId: string }
  | { kind: "assets" }
  | { kind: "play"; workId: string; revisionId?: string }
  | { kind: "missing" };

const workSegment = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
export function parseRoute(path: string, search = ""): Route {
  if (path === "/") return { kind: "gallery" };
  if (path === "/studio") return { kind: "studio" };
  if (path === "/studio/new") return { kind: "create" };
  if (path === "/studio/new/manual") return { kind: "directCreate" };
  for (const prefix of ["/studio/new/resume/", "/studio/drafts/"]) {
    if (!path.startsWith(prefix)) continue;
    const draftId = path.slice(prefix.length);
    if (workSegment.test(draftId)) return { kind: "draft", draftId };
  }
  if (path === "/assets") return { kind: "assets" };
  for (const [prefix, kind] of [["/play/", "play"], ["/studio/works/", "work"]] as const) {
    if (!path.startsWith(prefix)) continue;
    const workId = path.slice(prefix.length);
    if (!workSegment.test(workId)) continue;
    if (kind === "work") return { kind, workId };
    const revisions = new URLSearchParams(search).getAll("revision");
    if (!revisions.length) return { kind, workId };
    if (revisions.length === 1 && workSegment.test(revisions[0])) return { kind, workId, revisionId: revisions[0] };
  }
  return { kind: "missing" };
}

export function studioDraftPath(draftId: string) {
  return `/studio/new/resume/${encodeURIComponent(draftId)}`;
}

export function studioWorkPath(workId: string) {
  return `/studio/works/${encodeURIComponent(workId)}`;
}

export function playPath(workId: string, revisionId?: string) {
  const path = `/play/${encodeURIComponent(workId)}`;
  return revisionId === undefined ? path : `${path}?revision=${encodeURIComponent(revisionId)}`;
}

// One check per navigation intent. Its owner can reuse consent to an exact
// session across a renewed guard without carrying it into a different intent.
type ValidateDeparture = () => boolean;
export type DepartureCheck = (proceed: (validate: ValidateDeparture) => void, isCurrent: () => boolean) => void;
export interface DepartureGuard {
  prepare: () => DepartureCheck;
  warnOnUnload: () => boolean;
}

interface Entry {
  index: number;
  url: string;
}
type Traversal =
  | { kind: "restore"; target: Entry; check?: DepartureCheck }
  | { kind: "accept"; target: Entry; check?: DepartureCheck; validate: ValidateDeparture };

// State is published only after consent. A popstate has already moved the
// browser cursor, so return to the current indexed entry before asking.
export function createNavigation(browser: Window) {
  const { history, location } = browser;
  const stateKey = "loreframeEntry";
  const url = () => location.pathname + location.search + location.hash;
  const indexOf = (state: unknown) => {
    const index = (state as Record<string, unknown> | null)?.[stateKey];
    return typeof index === "number" && Number.isSafeInteger(index) ? index : undefined;
  };
  const write = (entry: Entry, push: boolean) => {
    const currentState = history.state;
    const state = { ...(currentState && typeof currentState === "object" ? currentState : {}), [stateKey]: entry.index };
    if (push) history.pushState(state, "", entry.url);
    else history.replaceState(state, "", entry.url);
  };

  let current: Entry = { index: indexOf(history.state) ?? 0, url: url() };
  let route = parseRoute(location.pathname, location.search);
  let guard: DepartureGuard | null = null;
  let traversal: Traversal | null = null;
  let attemptId = 0;
  let pendingCreation: { entry: Entry; draftId: string } | undefined;
  const listeners = new Set<() => void>();

  const applyCreationPin = () => {
    if (pendingCreation?.entry !== current || traversal ||
        indexOf(history.state) !== current.index || url() !== current.url) return;
    // This is the same mounted entry, not a new navigation attempt.
    current.url = studioDraftPath(pendingCreation.draftId);
    pendingCreation = undefined;
    write(current, false);
  };
  const commit = (entry: Entry) => {
    pendingCreation = undefined;
    current = entry;
    const target = new URL(entry.url, location.origin);
    route = parseRoute(target.pathname, target.search);
    listeners.forEach(listener => listener());
  };
  const ask = (
    proceed: (validate: ValidateDeparture, check?: DepartureCheck) => void,
    check = guard?.prepare(),
  ) => {
    const origin = current;
    const id = ++attemptId;
    const isCurrent = () => current === origin && id === attemptId && !traversal;
    const allow = (validate: ValidateDeparture) => {
      if (!isCurrent() || !validate()) return;
      ++attemptId;
      proceed(validate, check);
    };
    if (check) check(allow, isCurrent);
    else allow(() => true);
  };

  const pop = (event: PopStateEvent) => {
    const index = indexOf(event.state);
    if (index === undefined) {
      // Entries not created by the application (for example a legacy
      // fragment entry) must not unmount the mounted route.
      write(current, false);
      return;
    }
    const landed = { index, url: url() };
    if (traversal?.kind === "accept" &&
        landed.index === traversal.target.index && landed.url === traversal.target.url) {
      const approved = traversal;
      traversal = null;
      // history.go is asynchronous: work may have changed after approval.
      // Do not publish the new route or ask a question at the landed URL.
      if (approved.validate()) commit(landed);
      else {
        traversal = { kind: "restore", target: landed, check: approved.check };
        history.go(current.index - landed.index);
      }
      return;
    }
    if (landed.index === current.index) {
      const move = traversal;
      traversal = null;
      applyCreationPin();
      if (move?.kind === "restore") ask((validate, check) => {
        traversal = { kind: "accept", target: move.target, validate, check };
        history.go(move.target.index - current.index);
      }, move.check);
      return;
    }
    // A new traversal supersedes any unanswered confirmation.
    ++attemptId;
    if (!guard && !traversal) {
      commit(landed);
      return;
    }
    traversal = { kind: "restore", target: landed };
    history.go(current.index - landed.index);
  };
  const unload = (event: BeforeUnloadEvent) => {
    if (!guard?.warnOnUnload()) return;
    event.preventDefault();
    event.returnValue = "";
  };

  return {
    attach() {
      if (indexOf(history.state) === undefined) write(current, false);
      browser.addEventListener("popstate", pop);
      browser.addEventListener("beforeunload", unload);
      return () => {
        browser.removeEventListener("popstate", pop);
        browser.removeEventListener("beforeunload", unload);
      };
    },
    register(value: DepartureGuard) {
      guard = value;
      return () => { if (guard === value) guard = null; };
    },
    bindStoryCreation() {
      const entry = current;
      return (draftId: string) => {
        // Accept a late receipt only for the entry that mounted its editor.
        if (current !== entry || route.kind !== "create" || !workSegment.test(draftId)) return;
        pendingCreation = { entry, draftId };
        applyCreationPin();
      };
    },
    navigate(path: string) {
      const target = new URL(path, location.origin);
      if (target.origin !== location.origin || parseRoute(target.pathname, target.search).kind === "missing") return;
      const nextUrl = target.pathname + target.search + target.hash;
      if (traversal || nextUrl === current.url) return;
      ask(() => {
        const next = { index: current.index + 1, url: nextUrl };
        write(next, true);
        commit(next);
      });
    },
    getSnapshot: () => route,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
  };
}

export type Navigation = ReturnType<typeof createNavigation>;
