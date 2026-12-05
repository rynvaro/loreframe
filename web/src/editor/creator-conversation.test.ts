import { describe, expect, it, vi } from "vitest";
import { TransportError, type CreatorSession, type LoreFrameClient } from "../api";
import { createCreatorConversation } from "./creator-conversation";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}

const created: CreatorSession = {
  workId: "work", sessionId: "creator", attempts: 0, pending: false, createdAt: "", lastActivityAt: "",
};

function setup() {
  const create = vi.fn<LoreFrameClient["createCreatorSession"]>().mockResolvedValue(created);
  const close = vi.fn<LoreFrameClient["closeCreatorSession"]>().mockResolvedValue(undefined);
  const send = vi.fn<LoreFrameClient["sendCreatorMessage"]>().mockResolvedValue({
    outcome: "answer", reply: "Done", runRef: { runId: "run", sessionId: "creator" }, runStatus: "completed",
  });
  const conversation = createCreatorConversation({
    client: { createCreatorSession: create, closeCreatorSession: close, sendCreatorMessage: send },
    workId: "work", generation: 3, onCleanupFailed: vi.fn(),
  });
  const context = {
    headRevisionId: "base", dirty: false, selection: null, onDirtyGuard: vi.fn(),
    onProposalSaved: vi.fn(), canDispatchNewMessage: vi.fn(() => true),
  };
  return { conversation, context, create, send, close };
}

describe("creator conversation", () => {
  it("blocks a competing send and checks saved-head admission again after creation", async () => {
    const { conversation, context, create, send } = setup();
    const late = deferred<CreatorSession>();
    create.mockReturnValueOnce(late.promise);
    const detach = conversation.attach();
    conversation.setInput("Draft a scene");
    conversation.submit(context);
    conversation.submit(context);
    expect(create).toHaveBeenCalledTimes(1);
    context.canDispatchNewMessage.mockReturnValue(false);
    late.resolve(created);
    await vi.waitFor(() => expect(conversation.getSnapshot().pending).toBe(false));
    expect(context.canDispatchNewMessage).toHaveBeenCalledExactlyOnceWith("base", null);
    expect(send).not.toHaveBeenCalled();
    detach();
  });

  it("closes a late-known session after departure without sending its queued message", async () => {
    const { conversation, context, create, send, close } = setup();
    const late = deferred<CreatorSession>();
    create.mockReturnValueOnce(late.promise);
    const detach = conversation.attach();
    conversation.setInput("Draft a scene");
    conversation.submit(context);
    detach();
    late.resolve(created);
    await vi.waitFor(() => expect(close).toHaveBeenCalledExactlyOnceWith("creator"));
    expect(send).not.toHaveBeenCalled();
  });

  it("retains the original creation and message identities across separate lost responses", async () => {
    const { conversation, context, create, send } = setup();
    create.mockImplementationOnce(async (_workId, frozen) => { throw new TransportError("lost", frozen); });
    send.mockImplementationOnce(async (_id, frozen) => { throw new TransportError("lost", frozen); });
    const detach = conversation.attach();
    conversation.setInput("Draft a scene");
    conversation.submit(context);
    await vi.waitFor(() => expect(conversation.getSnapshot().creationLost).toBe(true));
    conversation.submit(context, true);
    await vi.waitFor(() => expect(conversation.getSnapshot().lostFrozen).not.toBeNull());
    expect(create.mock.calls[1][1]).toBe(create.mock.calls[0][1]);
    // Frozen replay is independent of new head admission.
    context.canDispatchNewMessage.mockReturnValue(false);
    conversation.submit({ ...context, headBlocked: true }, true);
    await vi.waitFor(() => expect(conversation.getSnapshot().input).toBe(""));
    expect(send.mock.calls[1][1]).toBe(send.mock.calls[0][1]);
    expect(create).toHaveBeenCalledTimes(2);
    detach();
  });
});
