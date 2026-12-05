import { describe, expect, it, vi } from "vitest";
import { ApiError, LoreFrameClient, TransportError, type FrozenRequest, type PlayStartResult } from "../editor/api";
import { PlayerController, type PlayerAPI } from "./controller";
import { assembleFeed } from "./feed";
import type { FeedEntry } from "./contracts";

const chat = {
  schemaVersion: 1, revisionId: "rev_1", stateSequence: 0, character: { id: "keeper", name: "Mira" },
  page: {
    id: "chat", title: "Chat", layout: { kind: "chat", characterId: "keeper" },
    elements: [{ id: "go", kind: "button", visible: true, enabled: true, label: "Go" }],
  },
};
const initial: PlayStartResult = {
  sessionId: "play_1", workId: "work_1", revisionId: "rev_1", dialogueSessionId: "dialogue_1",
  state: { stateSequence: 0, currentPageId: "chat", values: {} }, view: chat,
};
const opening: FeedEntry = { kind: "opening", sequence: 0, role: "assistant", text: "Welcome." };
const userMessage: FeedEntry = { kind: "message", runId: "run_1", messageId: "user_1", role: "user", text: "Hello", sequence: 0 };
const reply: FeedEntry = { kind: "message", runId: "run_1", messageId: "reply_1", role: "assistant", text: "Welcome back", sequence: 0 };

function fixture() {
  let session = { ...initial, busy: false, actionCount: 0, eventCount: 0, turnCount: 0 };
  let entries = [opening];
  const api = {
    getPlaySession: vi.fn(async () => session),
    getPlayFeed: vi.fn(async (_id: string, _cursor?: string) => ({ entries })),
    activatePlay: vi.fn<PlayerAPI["activatePlay"]>(),
    sendPlayMessage: vi.fn<PlayerAPI["sendPlayMessage"]>(),
    getPlayTraces: vi.fn<PlayerAPI["getPlayTraces"]>(),
  };
  const controller = new PlayerController(api, initial);
  return { api, controller, setFeed(next: FeedEntry[]) { entries = next; }, setSession(next: typeof session) { session = next; } };
}

describe("committed play", () => {
  it("reassembles paginated messages by message identity and never duplicates the opening", () => {
    const answer = { ...reply, chunkTotal: 2 };
    expect(assembleFeed([
      { entries: [opening, userMessage, { ...answer, text: "Welcome " }] },
      { entries: [opening, { ...answer, text: "back", chunkIndex: 1 }] },
    ])).toEqual([opening, userMessage, reply]);
    const nextRunReply = { ...reply, runId: "run_2", text: "Another reply" };
    expect(assembleFeed([{ entries: [reply, nextRunReply] }])).toEqual([reply, nextRunReply]);
    expect(() => assembleFeed([{ entries: [{ ...answer, text: "Welcome " }] }])).toThrow("missing chunks");
  });

  it("reads every committed feed page before publishing complete messages", async () => {
    const { api } = fixture();
    let release!: () => void;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    let started!: () => void;
    const secondRequested = new Promise<void>((resolve) => { started = resolve; });
    const pages = new Map([
      [undefined, { entries: [opening, userMessage, { ...reply, text: "Welcome ", chunkTotal: 2 }], nextCursor: "3" }],
      ["3", { entries: [{ ...reply, text: "back", chunkIndex: 1, chunkTotal: 2 }] }],
    ]);
    const getPage: PlayerAPI["getPlayFeed"] = async (_id, cursor) => {
      if (cursor) { started(); await gate; }
      return pages.get(cursor)!;
    };
    const custom = new PlayerController({ ...api, getPlayFeed: getPage }, initial);
    const load = custom.refresh();
    await secondRequested;
    expect(custom.getSnapshot().feed).toEqual([]);
    release();
    await load;
    expect(custom.getSnapshot().feed).toEqual([opening, userMessage, reply]);
  });

  it("navigates the same session at sequence zero, blocks concurrent actions, and reads canonical feedback", async () => {
    const { api, controller, setSession, setFeed } = fixture();
    await controller.refresh();
    expect(controller.getSnapshot().syncRequired).toBe(false);
    api.activatePlay.mockImplementation(async (request) => {
      const next = { ...chat, stateSequence: 1, page: { ...chat.page, id: "room" } };
      const event = { playSessionId: "play_1", requestId: request.requestId, sequence: 1, elementId: "go", beforePageId: "chat", afterPageId: "room", notifications: ["Arrived"] };
      setSession({ ...initial, view: next, state: { currentPageId: "room", stateSequence: 1, values: {} }, busy: false, actionCount: 1, eventCount: 1, turnCount: 0 });
      setFeed([opening, { kind: "action", sequence: 1, event }]);
      return { playSessionId: "play_1", requestId: request.requestId, sequence: 1, event, view: next, replayed: false };
    });
    expect(controller.submit({ kind: "action", elementId: "go" })).toBe(true);
    expect(controller.submit({ kind: "action", elementId: "go" })).toBe(false);
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    const request = api.activatePlay.mock.calls[0][0];
    expect(request.url).toBe("/api/play-sessions/play_1/actions");
    expect(JSON.parse(request.body)).toMatchObject({ expectedStateSequence: 0, pageId: "chat", elementId: "go" });
    expect(controller.getSnapshot().display?.game.currentPageId).toBe("room");
    expect(controller.getSnapshot().feed).toHaveLength(2);
  });

  it("retries a lost dialogue using the same body and displays only committed history", async () => {
    const { api, controller, setFeed } = fixture();
    await controller.refresh();
    api.sendPlayMessage.mockImplementationOnce(async (request) => { throw new TransportError("Lost", request); });
    api.sendPlayMessage.mockImplementationOnce(async () => {
      setFeed([opening, userMessage, reply]);
      return { reply: { text: "Receipt is not the feed" }, runId: "run_1", stateSequence: 0, replayed: true };
    });
    controller.submit({ kind: "message", input: "Hello" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot().outstanding).not.toBeNull();
    expect(controller.submit({ kind: "message", input: "Duplicate" })).toBe(false);
    controller.retry();
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(api.sendPlayMessage.mock.calls[1][0]).toBe(api.sendPlayMessage.mock.calls[0][0]);
    expect(controller.getSnapshot().feed).toEqual([opening, userMessage, reply]);
  });

  it.each(["busy", "capacity_exceeded"])("retains the first %s refusal and lets the user retry the exact input", async (code) => {
    const { api, controller, setFeed } = fixture();
    await controller.refresh();
    api.sendPlayMessage.mockRejectedValueOnce(new ApiError(409, { code, message: "Not admitted" }));
    api.sendPlayMessage.mockImplementationOnce(async () => {
      setFeed([opening, userMessage, reply]);
      return { reply: { text: reply.text }, runId: "run_1", stateSequence: 0, replayed: false };
    });
    controller.submit({ kind: "message", input: "Hello" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    const request = api.sendPlayMessage.mock.calls[0][0];
    expect(controller.getSnapshot().outstanding).toMatchObject({ request, phase: code === "busy" ? "not-admitted" : "capacity-refusal", input: "Hello" });
    expect(controller.getSnapshot().committedInput).toBeNull();
    expect(api.sendPlayMessage).toHaveBeenCalledTimes(1);
    controller.retry();
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(api.sendPlayMessage.mock.calls[1][0]).toBe(request);
    expect(controller.getSnapshot().committedInput).toEqual({ requestId: request.requestId, text: "Hello" });
  });

  it("reconciles a committed action whose POST response was lost without replaying it", async () => {
    const { api, controller, setFeed } = fixture();
    await controller.refresh();
    api.activatePlay.mockImplementationOnce(async (request) => {
      setFeed([opening, { kind: "action", sequence: 1, event: {
        playSessionId: "play_1", requestId: request.requestId, sequence: 1,
        elementId: "go", beforePageId: "chat", afterPageId: "chat",
      } }]);
      api.getPlaySession.mockResolvedValue({ ...initial,
        state: { ...initial.state, stateSequence: 1 }, view: { ...chat, stateSequence: 1 },
        busy: false, eventCount: 1, actionCount: 1, turnCount: 0,
      });
      throw new TransportError("Lost after commit", request);
    });
    controller.submit({ kind: "action", elementId: "go" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot()).toMatchObject({ outstanding: null, error: null });
    expect(controller.getSnapshot().feed.map((entry) => entry.kind)).toEqual(["opening", "action"]);
    expect(api.activatePlay).toHaveBeenCalledTimes(1);
  });

  it("learns a committed dialogue receipt only by explicitly replaying the lost request", async () => {
    const { api, controller, setFeed } = fixture();
    await controller.refresh();
    api.sendPlayMessage.mockImplementationOnce(async (request) => {
      setFeed([opening, userMessage, reply]);
      throw new TransportError("Lost after commit", request);
    }).mockResolvedValueOnce({ reply: { text: reply.text }, runId: "run_1", stateSequence: 0, replayed: true });
    controller.submit({ kind: "message", input: "Hello" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot()).toMatchObject({ feed: [opening, userMessage, reply], committedInput: null });
    expect(controller.getSnapshot().outstanding?.phase).toBe("delivery-unknown");
    controller.retry();
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(api.sendPlayMessage.mock.calls[1][0]).toBe(api.sendPlayMessage.mock.calls[0][0]);
    expect(controller.getSnapshot()).toMatchObject({ outstanding: null, feed: [opening, userMessage, reply] });
  });

  it.each(["own success", "own failure", "foreign"])("uses a retained receipt after typed uncertainty: %s", async (outcome) => {
    const { api, controller, setFeed } = fixture();
    await controller.refresh();
    const unavailable = new ApiError(500, { code: "outcome_unavailable", message: "Fenced", context: { runRef: { runId: "run_1" } } });
    api.sendPlayMessage.mockRejectedValueOnce(unavailable);
    api.getPlaySession.mockRejectedValueOnce(unavailable);
    controller.submit({ kind: "message", input: "Hello" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot().outstanding?.phase).toBe("fenced");
    controller.retry();
    expect(api.sendPlayMessage).toHaveBeenCalledTimes(1);
    if (outcome !== "own failure") setFeed([opening, userMessage, reply]);
    await controller.refresh();
    expect(controller.getSnapshot().outstanding?.runId).toBeUndefined();
    expect(controller.getSnapshot().committedInput).toBeNull();
    if (outcome === "own success") api.sendPlayMessage.mockResolvedValueOnce({
      reply: { text: reply.text }, runId: "run_1", stateSequence: 0, replayed: true,
    });
    else api.sendPlayMessage.mockRejectedValueOnce(outcome === "own failure"
      ? new ApiError(500, { code: "model_failed", message: "Terminal" }) : unavailable);
    controller.retry();
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(api.sendPlayMessage.mock.calls[1][0]).toBe(api.sendPlayMessage.mock.calls[0][0]);
    if (outcome === "own success") {
      expect(controller.getSnapshot().committedInput?.text).toBe("Hello");
    } else {
      expect(controller.getSnapshot().committedInput).toBeNull();
      if (outcome === "foreign") {
        expect(controller.getSnapshot().outstanding?.phase).toBe("fenced");
        controller.continueWithoutReplay();
      } else expect(controller.getSnapshot().error).toContain("model_failed");
    }
    expect(controller.getSnapshot().outstanding).toBeNull();
  });

  it("blocks stale state and concurrent refresh while waiting for the authoritative feed", async () => {
    const { api, controller } = fixture();
    await controller.refresh();
    api.sendPlayMessage.mockRejectedValueOnce(new ApiError(409, { code: "stale_state", message: "State moved" }));
    let release!: () => void;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    api.getPlayFeed.mockImplementationOnce(async () => { await gate; return { entries: [opening] }; });
    controller.submit({ kind: "message", input: "Hello" });
    await vi.waitFor(() => expect(api.getPlayFeed).toHaveBeenCalledTimes(2));
    await controller.refresh();
    expect(api.getPlayFeed).toHaveBeenCalledTimes(2);
    expect(controller.submit({ kind: "message", input: "Another" })).toBe(false);
    release();
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot()).toMatchObject({ outstanding: null, committedInput: null });
    expect(controller.getSnapshot().error).toContain("stale_state");
    controller.retry();
    expect(api.sendPlayMessage).toHaveBeenCalledTimes(1);
  });

  it.each(["failed read", "busy snapshot", "changed snapshot"])(
    "keeps the correlated capacity receipt through a %s, then resolves from one committed feed",
    async (interruption) => {
      const { api, controller, setFeed } = fixture();
      await controller.refresh();
      setFeed([opening, userMessage, reply]);
      api.sendPlayMessage.mockRejectedValueOnce(new ApiError(409, {
        code: "capacity_exceeded", message: "Reply retention capacity exceeded",
        context: { runRef: { runId: "run_1" } },
      }));
      const coherent = { ...initial, busy: false, actionCount: 0, eventCount: 0, turnCount: 1 };
      if (interruption === "failed read") api.getPlayFeed.mockRejectedValueOnce(new Error("Read failed"));
      else if (interruption === "busy snapshot") api.getPlaySession.mockResolvedValueOnce({ ...coherent, busy: true });
      else api.getPlaySession.mockResolvedValueOnce({ ...coherent, turnCount: 0 }).mockResolvedValueOnce(coherent);
      controller.submit({ kind: "message", input: "Hello" });
      await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
      expect(controller.getSnapshot().outstanding).toMatchObject({ phase: "capacity-correlated", input: "Hello", runId: "run_1" });
      expect(controller.getSnapshot().committedInput).toBeNull();
      controller.continueWithoutReplay();
      controller.retry();
      expect(controller.submit({ kind: "message", input: "Hello" })).toBe(false);
      api.getPlaySession.mockResolvedValue(coherent);
      await controller.refresh();
      expect(controller.getSnapshot()).toMatchObject({
        outstanding: null, error: null, committedInput: { text: "Hello" }, feed: [opening, userMessage, reply],
      });
      expect(api.sendPlayMessage).toHaveBeenCalledTimes(1);
    },
  );

  it("preserves the input and terminal capacity diagnostic when a coherent feed has no committed reply", async () => {
    const { api, controller, setFeed } = fixture();
    await controller.refresh();
    setFeed([opening, userMessage]); // A user entry alone is not a reply.
    api.sendPlayMessage.mockRejectedValueOnce(new ApiError(409, {
      code: "capacity_exceeded", message: "Output limit", context: { runRef: { runId: "run_1" } },
    }));
    api.getPlayFeed.mockRejectedValueOnce(new Error("Read failed"));
    controller.submit({ kind: "message", input: "Hello" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    await controller.refresh();
    expect(controller.getSnapshot()).toMatchObject({
      outstanding: null, committedInput: null, error: expect.stringContaining("Output limit"),
    });
    expect(api.sendPlayMessage).toHaveBeenCalledTimes(1);
  });

  it("does not let a user bypass a successful receipt before its committed feed appears", async () => {
    const { api, controller, setFeed } = fixture();
    await controller.refresh();
    api.sendPlayMessage.mockResolvedValueOnce({
      reply: { text: reply.text }, runId: "run_1", stateSequence: 0, replayed: false,
    });
    controller.submit({ kind: "message", input: "Hello" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot()).toMatchObject({ outstanding: { phase: "receipt" }, syncRequired: false });
    controller.continueWithoutReplay();
    controller.retry();
    expect(controller.submit({ kind: "message", input: "Hello" })).toBe(false);
    setFeed([opening, userMessage, reply]);
    await controller.refresh();
    expect(controller.getSnapshot()).toMatchObject({ outstanding: null, committedInput: { text: "Hello" } });
    expect(api.sendPlayMessage).toHaveBeenCalledTimes(1);
  });

  it("can replay a recorded action capacity refusal unchanged or leave it deliberately", async () => {
    const { api, controller } = fixture();
    await controller.refresh();
    api.activatePlay.mockRejectedValue(new ApiError(409, {
      code: "capacity_exceeded", message: "Action capacity exceeded",
    }));
    controller.submit({ kind: "action", elementId: "go" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot().outstanding?.phase).toBe("capacity-refusal");
    controller.retry();
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(api.activatePlay.mock.calls[1][0]).toBe(api.activatePlay.mock.calls[0][0]);
    expect(controller.getSnapshot()).toMatchObject({
      outstanding: { phase: "capacity-refusal" }, error: expect.stringContaining("Action capacity exceeded"),
    });
    controller.continueWithoutReplay();
    expect(controller.getSnapshot().outstanding).toBeNull();
  });

  it("distinguishes a failed Run from an oversized committed reply by Run identity", async () => {
    const { api, controller, setFeed } = fixture();
    await controller.refresh();
    setFeed([opening, userMessage, reply]);
    api.sendPlayMessage.mockRejectedValueOnce(new ApiError(500, {
      code: "capacity_exceeded", message: "Retained reply is oversized", context: { runRef: { runId: "run_1" } },
    }));
    controller.submit({ kind: "message", input: "Hello" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot().error).toBeNull();
    api.sendPlayMessage.mockRejectedValueOnce(new ApiError(500, {
      code: "model_failed", message: "Model failed", context: { runRef: { runId: "run_2" } },
    }));
    controller.submit({ kind: "message", input: "Another" });
    await vi.waitFor(() => expect(controller.getSnapshot().running).toBe(false));
    expect(controller.getSnapshot().error).toMatch("model_failed");
    expect(controller.getSnapshot().feed).toEqual([opening, userMessage, reply]);
  });

  it("handles paginated trace metadata without displaying debug-off provider bodies", async () => {
    const { api, controller } = fixture();
    const turn = { runId: "run_1", sequence: 0, matchedIds: ["lore"], reasons: [], reasonTotal: 0 };
    api.getPlayTraces.mockResolvedValueOnce({ sessionId: "play_1", debugTraceEnabled: false, turns: [turn], requests: [], nextCursor: "2" });
    api.getPlayTraces.mockResolvedValueOnce({ sessionId: "play_1", debugTraceEnabled: false, turns: [turn], requests: [] });
    await expect(controller.inspect()).resolves.toMatchObject({ turns: [turn], requests: [], debugTraceEnabled: false });
    expect(api.getPlayTraces).toHaveBeenNthCalledWith(2, "play_1", "2");
  });

  it("deduplicates turn metadata across debug request pages and retains unavailable entries", async () => {
    const { api, controller } = fixture();
    const turn = { runId: "run_1", sequence: 0, matchedIds: [], reasons: [], reasonTotal: 0 };
    const entry = { runId: "run_1", invocation: 1, capturedAt: "2026-01-01T00:00:00Z", statusCode: 200, failed: false, unavailable: true };
    api.getPlayTraces
      .mockResolvedValueOnce({ sessionId: "play_1", debugTraceEnabled: true, turns: [turn], requests: [entry], nextCursor: "1" })
      .mockResolvedValueOnce({ sessionId: "play_1", debugTraceEnabled: true, turns: [turn], requests: [
        { ...entry, invocation: 2, unavailable: false, requestBody: { messages: [] } },
      ] });
    const trace = await controller.inspect();
    expect(trace.turns).toEqual([turn]);
    expect(trace.requests).toMatchObject([{ unavailable: true }, { unavailable: false, requestBody: { messages: [] } }]);
  });

  it("treats authoritative absence as cleanup success but keeps real errors", async () => {
    const fetcher = vi.fn<typeof fetch>();
    fetcher.mockRejectedValueOnce(new TypeError("DELETE committed, response lost"));
    for (const code of ["session_not_found", "session_expired", "not_found", "session_closed", "cleanup_failed", "busy", "outcome_unavailable"]) {
      fetcher.mockResolvedValueOnce(new Response(JSON.stringify({ error: { code, message: code } }),
        { status: code.includes("not_found") || code === "session_expired" ? 404 : 409 }));
    }
    const api = new LoreFrameClient(fetcher);
    await expect(api.closePlaySession("play_1")).rejects.toBeInstanceOf(TransportError);
    await expect(api.closePlaySession("play_1")).resolves.toBeUndefined();
    await expect(api.closePlaySession("play_1")).resolves.toBeUndefined();
    for (const code of ["not_found", "session_closed", "cleanup_failed", "busy", "outcome_unavailable"]) {
      await expect(api.closePlaySession("play_1")).rejects.toMatchObject({ code });
    }
  });

  it("routes frozen writes and opaque pagination through the shared client", async () => {
    const fetcher = vi.fn<typeof fetch>().mockImplementation(async (_url, init) =>
      new Response(JSON.stringify(init?.method === "POST"
        ? { reply: { text: "Hello" }, stateSequence: 0, replayed: false }
        : { entries: [] })));
    const client = new LoreFrameClient(fetcher);
    const request: FrozenRequest = { method: "POST", url: "/api/play-sessions/play_1/messages", requestId: "request_1", body: '{"requestId":"request_1","expectedStateSequence":0,"input":"Hello"}' };
    await client.sendPlayMessage(request);
    await client.getPlayFeed("play_1", "cursor+1");
    expect(fetcher.mock.calls[0]).toEqual([request.url, expect.objectContaining({ body: request.body })]);
    expect(fetcher.mock.calls[1][0]).toBe("/api/play-sessions/play_1/feed?cursor=cursor%2B1");
  });
});
