import { describe, expect, it, vi } from "vitest";
import { ApiError, TransportError, type LoreFrameClient, type PlayStartResult } from "../api";
import { createSessionCleanup } from "./cleanup";
import { createPlayEntry } from "./play-entry";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { resolve, promise };
}

const created: PlayStartResult = {
  workId: "work", revisionId: "base", sessionId: "play", dialogueSessionId: "dialogue", state: {}, view: {},
};

function setup() {
  const create = vi.fn<LoreFrameClient["createPlaySession"]>().mockResolvedValue(created);
  const close = vi.fn<LoreFrameClient["closePlaySession"]>().mockResolvedValue(undefined);
  const callbacks = { onClose: vi.fn(), onCleanupFailed: vi.fn(), onCreationRisk: vi.fn() };
  const entry = createPlayEntry({
    client: { createPlaySession: create, closePlaySession: close },
    workId: "work", revisionId: "base", ...callbacks,
  });
  return { entry, create, close, ...callbacks };
}

describe("play entry", () => {
  it("hands off a restart only after an explicit successful close", async () => {
    const { entry, create, close, onClose } = setup();
    const detach = entry.attach();
    const restart = vi.fn();
    await vi.waitFor(() => expect(entry.getSnapshot().result).toBe(created));

    close.mockRejectedValueOnce(new ApiError(409, { code: "busy", message: "not closed" }));
    await entry.close(() => true, restart);
    expect(entry.getSnapshot().result).toBe(created);
    expect(restart).not.toHaveBeenCalled();

    await entry.close(() => true, restart);
    expect(entry.getSnapshot().result).toBeNull();
    expect(restart).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();
    expect(create).toHaveBeenCalledTimes(1);
    detach();
    await Promise.resolve();
    expect(close.mock.calls).toEqual([["play"], ["play"]]);
  });

  it("keeps one creation and does not close it during synchronous effect replay", async () => {
    const { entry, create, close } = setup();
    const firstDetach = entry.attach();
    firstDetach();
    const detach = entry.attach();
    await vi.waitFor(() => expect(entry.getSnapshot().result).toBe(created));
    expect(create).toHaveBeenCalledTimes(1);
    expect(close).not.toHaveBeenCalled();
    detach();
    await vi.waitFor(() => expect(close).toHaveBeenCalledExactlyOnceWith("play"));
  });

  it("leaves a cancelled pending attempt alone and cleans up a late returned ID after confirmed departure", async () => {
    const { entry, create, close, onClose } = setup();
    const late = deferred<PlayStartResult>();
    create.mockReturnValueOnce(late.promise);
    const detach = entry.attach();
    await vi.waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    await entry.close(() => false);
    expect(onClose).not.toHaveBeenCalled();
    expect(entry.getSnapshot().pending).toBe(true);
    await entry.close(() => true);
    expect(onClose).toHaveBeenCalledTimes(1);
    detach();
    late.resolve(created);
    await vi.waitFor(() => expect(close).toHaveBeenCalledExactlyOnceWith("play"));
    expect(entry.getSnapshot().result).toBeNull();
  });

  it("finishes explicit pending departure without waiting for React detach", async () => {
    const { entry, create, close, onClose } = setup();
    const late = deferred<PlayStartResult>();
    create.mockReturnValueOnce(late.promise);
    const detach = entry.attach();
    await vi.waitFor(() => expect(create).toHaveBeenCalledTimes(1));

    await entry.close(() => true);
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(close).not.toHaveBeenCalled();
    late.resolve(created);
    await vi.waitFor(() => expect(close).toHaveBeenCalledExactlyOnceWith("play"));

    expect(entry.getSnapshot()).toEqual({ result: null, error: null, pending: false, lostFrozen: null });
    entry.retry();
    await entry.close(() => true);
    detach();
    const detachAgain = entry.attach();
    await Promise.resolve();
    expect(create).toHaveBeenCalledTimes(1);
    expect(close).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
    detachAgain();
  });

  it("reports failed late cleanup after explicit departure only once even if it later detaches", async () => {
    const { entry, create, close, onCleanupFailed } = setup();
    const late = deferred<PlayStartResult>();
    create.mockReturnValueOnce(late.promise);
    close.mockRejectedValueOnce(new ApiError(409, { code: "busy", message: "not closed" }));
    const detach = entry.attach();
    await vi.waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    await entry.close(() => true);
    late.resolve(created);
    await vi.waitFor(() => expect(onCleanupFailed).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ kind: "play", sessionId: "play", message: expect.stringContaining("busy") }),
    ));

    detach();
    // Drain the detach turn and any attempted cleanup before testing manual retry.
    await new Promise<void>(resolve => setTimeout(resolve, 0));
    expect(close).toHaveBeenCalledExactlyOnceWith("play");
    expect(onCleanupFailed).toHaveBeenCalledTimes(1);

    const cleanup = createSessionCleanup({ closePlaySession: close, closeCreatorSession: vi.fn() });
    const failure = onCleanupFailed.mock.calls[0][0];
    cleanup.report(failure);
    await expect(cleanup.retry(failure)).resolves.toBe(true);
    expect(close.mock.calls).toEqual([["play"], ["play"]]);
    expect(cleanup.getSnapshot()).toBeNull();
  });

  it("does not leave a known live session when explicit close fails", async () => {
    const { entry, create, close, onClose, onCleanupFailed } = setup();
    close.mockRejectedValueOnce(new ApiError(409, { code: "busy", message: "not closed" }));
    const detach = entry.attach();
    await vi.waitFor(() => expect(entry.getSnapshot().result).toBe(created));
    await entry.close(() => true);
    expect(onClose).not.toHaveBeenCalled();
    expect(onCleanupFailed).not.toHaveBeenCalled();
    expect(entry.getSnapshot()).toMatchObject({ result: created, error: expect.stringContaining("busy") });

    await entry.close(() => true);
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(entry.getSnapshot()).toEqual({ result: null, error: null, pending: false, lostFrozen: null });
    detach();
    await Promise.resolve();
    expect(create).toHaveBeenCalledTimes(1);
    expect(close.mock.calls).toEqual([["play"], ["play"]]);
  });

  it("replays the exact lost creation once and never retries after departure", async () => {
    const { entry, create, close } = setup();
    create.mockImplementationOnce(async frozen => { throw new TransportError("lost", frozen); });
    const detach = entry.attach();
    await vi.waitFor(() => expect(entry.getSnapshot().lostFrozen).not.toBeNull());
    entry.retry();
    entry.retry();
    await vi.waitFor(() => expect(entry.getSnapshot().result).toBe(created));
    expect(create.mock.calls[1][0]).toBe(create.mock.calls[0][0]);
    expect(create).toHaveBeenCalledTimes(2);
    await entry.close(() => true);
    detach();
    entry.retry();
    expect(close).toHaveBeenCalledExactlyOnceWith("play");
    expect(create).toHaveBeenCalledTimes(2);
  });

  it("reports a failed close of a late session and retains the exact ID for retry", async () => {
    const { entry, create, close, onCleanupFailed } = setup();
    const late = deferred<PlayStartResult>();
    create.mockReturnValueOnce(late.promise);
    close.mockRejectedValueOnce(new ApiError(409, { code: "busy", message: "not closed" }));
    const detach = entry.attach();
    await vi.waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    detach();
    late.resolve(created);
    await vi.waitFor(() => expect(onCleanupFailed).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "play", sessionId: "play", message: expect.stringContaining("busy") }),
    ));
    const cleanup = createSessionCleanup({ closePlaySession: close, closeCreatorSession: vi.fn() });
    const failure = onCleanupFailed.mock.calls[0][0];
    cleanup.report(failure);
    await expect(cleanup.retry(failure)).resolves.toBe(true);
    expect(close.mock.calls).toEqual([["play"], ["play"]]);
    expect(cleanup.getSnapshot()).toBeNull();
  });

  it("keeps another cleanup failure when a slow retry finishes", async () => {
    const deferredClose = deferred<void>();
    const closeCreatorSession = vi.fn(() => deferredClose.promise);
    const cleanup = createSessionCleanup({ closeCreatorSession, closePlaySession: vi.fn() });
    const creator = { kind: "creator", sessionId: "old-creator", message: "busy" } as const;
    const play = { kind: "play", sessionId: "old-play", message: "busy" } as const;
    cleanup.report(creator);
    const initial = cleanup.retry(creator);
    cleanup.report(play);
    await expect(cleanup.retry(creator)).resolves.toBe(false);
    deferredClose.resolve(undefined);
    await expect(initial).resolves.toBe(true);
    expect(cleanup.getSnapshot()).toBe(play);
  });
});
