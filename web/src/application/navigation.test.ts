import { describe, expect, it, vi } from "vitest";
import { createNavigation, parseRoute, playPath } from "./navigation";
import { resolveLocale } from "./locale";

function browserHistory() {
  const events = new EventTarget();
  let entries: { url: string; state: unknown }[] = [{ url: "/", state: null }];
  let pointer = 0;
  const location = { origin: "http://localhost", pathname: "/", search: "", hash: "" };
  const visit = (url: string) => {
    const u = new URL(url, location.origin);
    Object.assign(location, { pathname: u.pathname, search: u.search, hash: u.hash });
  };
  const history = {
    get state() { return entries[pointer].state; },
    pushState(state: unknown, _unused: string, url: string) {
      entries = [...entries.slice(0, pointer + 1), { url, state }];
      visit(url);
      pointer++;
    },
    replaceState(state: unknown, _unused: string, url: string) {
      entries[pointer] = { url, state };
      visit(url);
    },
    go(delta: number) {
      queueMicrotask(() => {
        const next = pointer + delta;
        if (next < 0 || next >= entries.length) return;
        pointer = next;
        visit(entries[pointer].url);
        events.dispatchEvent(new PopStateEvent("popstate", { state: entries[pointer].state }));
      });
    },
  };
  return {
    window: { location, history, addEventListener: events.addEventListener.bind(events),
      removeEventListener: events.removeEventListener.bind(events) } as unknown as Window,
    back: () => history.go(-1), forward: () => history.go(1), position: () => pointer,
  };
}

describe("application route boundary", () => {
  it("matches canonical paths and locale preference/fallback", () => {
    expect(parseRoute("/")).toEqual({ kind: "gallery" });
    expect(parseRoute("/studio")).toEqual({ kind: "studio" });
    expect(parseRoute("/studio/new")).toEqual({ kind: "create" });
    expect(parseRoute("/studio/new/manual")).toEqual({ kind: "directCreate" });
    expect(parseRoute("/studio/new/resume/setup-1")).toEqual({ kind: "draft", draftId: "setup-1" });
    expect(parseRoute("/studio/drafts/draft_1")).toEqual({ kind: "draft", draftId: "draft_1" });
    expect(parseRoute("/studio/works/A_12")).toEqual({ kind: "work", workId: "A_12" });
    expect(parseRoute("/assets")).toEqual({ kind: "assets" });
    expect(parseRoute("/play/A_12")).toEqual({ kind: "play", workId: "A_12" });
    expect(playPath("A_12", "rev_1")).toBe("/play/A_12?revision=rev_1");
    expect(parseRoute("/play/A_12", "?revision=rev_1")).toEqual({ kind: "play", workId: "A_12", revisionId: "rev_1" });
    for (const query of ["?revision=", "?revision=a%2Fb", "?revision=rev_1&revision=rev_2"]) {
      expect(parseRoute("/play/A_12", query)).toEqual({ kind: "missing" });
    }
    for (const malformed of ["/studio/", "/studio/drafts/a%2Fb", "/studio/drafts/abc/extra", "/studio/works/a%2Fb", "/studio/works/a/b", "/assets/missing.js", "/assets/", "/play/", "/play/a/b", "/play/a%2Fb", "/play/-a", "/play/" + "a".repeat(65)]) {
      expect(parseRoute(malformed)).toEqual({ kind: "missing" });
    }
    expect(resolveLocale("zh-CN", ["en-US"])).toBe("zh-CN");
    expect(resolveLocale(null, ["fr", "zh-TW"])).toBe("zh-CN");
    expect(resolveLocale("unknown", ["fr"])).toBe("en-US");
  });

  it("restores back and forward positions before consulting the mounted guard", async () => {
    const b = browserHistory();
    const router = createNavigation(b.window);
    const detach = router.attach();
    router.navigate("/studio");
    router.navigate("/play/abc?revision=rev_2");
    b.back();
    await vi.waitFor(() => expect(router.getSnapshot()).toEqual({ kind: "studio" }));
    const approve = vi.fn<(proceed: () => void) => void>();
    const unsubscribe = router.register({ prepare: () => proceed => approve(() => proceed(() => true)), warnOnUnload: () => true });

    b.back();
    await vi.waitFor(() => expect(approve).toHaveBeenCalledTimes(1));
    expect(b.position()).toBe(1);
    expect(b.window.location.pathname).toBe("/studio");
    expect(router.getSnapshot()).toEqual({ kind: "studio" });

    b.forward();
    await vi.waitFor(() => expect(approve).toHaveBeenCalledTimes(2));
    expect(b.position()).toBe(1);
    approve.mock.calls[0][0](); // Superseded approval cannot navigate.
    expect(router.getSnapshot()).toEqual({ kind: "studio" });
    approve.mock.calls[1][0]();
    await vi.waitFor(() => expect(router.getSnapshot()).toEqual({ kind: "play", workId: "abc", revisionId: "rev_2" }));

    unsubscribe();
    b.back();
    await vi.waitFor(() => expect(router.getSnapshot()).toEqual({ kind: "studio" }));
    expect(b.position()).toBe(1);
    detach();
  });

  it("pins a late setup receipt only when its guarded history entry is restored", async () => {
    const b = browserHistory();
    const router = createNavigation(b.window);
    const detach = router.attach();
    router.navigate("/studio");
    router.navigate("/studio/new");
    const fromSetup = router.bindStoryCreation();
    const decline = vi.fn();
    const unguard = router.register({ prepare: () => () => decline(), warnOnUnload: () => true });
    const route = router.getSnapshot();
    const mountedRouteUpdates = vi.fn();
    const unsubscribe = router.subscribe(mountedRouteUpdates);
    b.back();
    await Promise.resolve(); // The browser landed on Studio; restore is queued.
    expect(b.window.location.pathname).toBe("/studio");
    fromSetup("setup-1");
    expect(b.window.location.pathname).toBe("/studio");
    await vi.waitFor(() => expect(decline).toHaveBeenCalledTimes(1));
    expect(b.window.location.pathname).toBe("/studio/new/resume/setup-1");
    expect(router.getSnapshot()).toBe(route);
    expect(mountedRouteUpdates).not.toHaveBeenCalled();

    unguard();
    b.back();
    await vi.waitFor(() => expect(b.window.location.pathname).toBe("/studio"));
    router.navigate("/studio/new");
    fromSetup("stale-receipt");
    expect(b.window.location.pathname).toBe("/studio/new");
    unsubscribe();
    detach();
  });

});
