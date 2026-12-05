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
