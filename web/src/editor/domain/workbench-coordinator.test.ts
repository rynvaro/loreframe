import { describe, expect, it, vi } from "vitest";
import { ApiError, TransportError, type RevisionDetail, type LibraryAsset, type WorkDefinition } from "../../api";
import { rawNumber, setTitleOp, upsertElementOp, upsertVariableOp } from "../operations";
import { WorkbenchCoordinator } from "./workbench-coordinator";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

function revision(id: string, definition?: Partial<WorkDefinition>): RevisionDetail {
  return {
    revisionId: id, source: "manual",
    definition: {
      schemaVersion: 1, title: id, characters: { keeper: { name: "Keeper", persona: "Helpful" } },
      opening: { characterId: "keeper", text: "Welcome." }, entryPageId: "chat",
      pages: { chat: { title: "Chat", layout: { kind: "chat", characterId: "keeper" }, elements: [] } },
      variables: {}, actions: {}, worldbook: {}, assets: {}, ...definition,
    },
  } as RevisionDetail;
}

function setup() {
  let current = revision("base");
  const api = {
    getWork: vi.fn(async (workId: string) => ({ workId, title: current.definition.title, headRevisionId: current.revisionId, createdAt: "", updatedAt: "" })),
    getRevision: vi.fn(async (_workId: string, id: string) => id === current.revisionId ? current : revision(id)),
    listProposals: vi.fn(async () => ({ items: [] })),
    getProposal: vi.fn(async (id: string) => ({ proposalId: id, baseRevisionId: current.revisionId } as Awaited<ReturnType<import("../../api").LoreFrameClient["getProposal"]>>)),
    saveRevision: vi.fn<import("../../api").LoreFrameClient["saveRevision"]>(),
  };
  const controller = new WorkbenchCoordinator(api);
  return { api, controller, setHead(next: RevisionDetail) { current = next; } };
}

async function open(f: ReturnType<typeof setup>, workId = "work") {
  expect(f.controller.openWork(workId)).toBe(true);
  await vi.waitFor(() => expect(f.controller.getSnapshot().head).not.toBeNull());
}

describe("WorkbenchCoordinator", () => {
  it("publishes a guided scene atomically, reuses an asset, and blocks invalid or out-of-scope selection", async () => {
    const f = setup();
    await open(f);
    const asset: LibraryAsset = {
      kind: "image", catalogId: "parcel", name: "Parcel", width: 300, height: 250, aspectRatio: 1.2,
      mediaType: "image/svg+xml", tags: [], source: "bundled", scope: { kind: "system" },
      hasAnchors: false, imageUrl: "/api/assets/parcel", digest: "", anchors: {},
    };
    const seen: number[] = [];
    const unsubscribe = f.controller.subscribe(() => seen.push(f.controller.getSnapshot().buffer.length));
    expect(f.controller.applyGuidedScene({ ...asset, scope: { kind: "story", workId: "another" } })).toBe(false);
    expect(f.controller.applyGuidedScene({ ...asset, aspectRatio: Number.NaN })).toBe(false);
    expect(seen).toEqual([]);
    expect(f.controller.applyGuidedScene(asset)).toBe(true);
    expect(seen).toEqual([2]);
    const snapshot = f.controller.getSnapshot();
    expect(snapshot.buffer.map(op => op.op)).toEqual(["upsert_asset", "upsert_page"]);
    expect(snapshot.bufferBase).toBe("base");
    expect(snapshot.head?.revisionId).toBe("base");
    f.controller.onFormValidityChange(false);
    expect(f.controller.applyGuidedScene(asset)).toBe(false);
    f.controller.onFormValidityChange(true);
    expect(f.controller.applyGuidedScene(asset)).toBe(true);
    expect(f.controller.getSnapshot().buffer.filter(op => op.op === "upsert_asset")).toHaveLength(1);
    expect(f.controller.getSnapshot().buffer.filter(op => op.op === "upsert_page")).toHaveLength(2);
    expect(f.api.saveRevision).not.toHaveBeenCalled();
    unsubscribe();
  });


  it("ignores an older A read after opening A, B, and A again", async () => {
    const f = setup();
    const old = deferred<RevisionDetail>();
    f.api.getRevision.mockReturnValueOnce(old.promise);
    f.controller.openWork("A");
    await vi.waitFor(() => expect(f.api.getRevision).toHaveBeenCalledTimes(1));
    await open(f, "B");
    f.setHead(revision("new-A"));
    await open(f, "A");
    old.resolve(revision("old-A"));
    await old.promise;
    expect(f.controller.getSnapshot()).toMatchObject({ workGen: 3, openWorkId: "A", head: { revisionId: "new-A" } });
  });

  it("refuses reload during initial open and allows reload after the head arrives", async () => {
    const f = setup();
    const initial = deferred<RevisionDetail>();
    f.api.getRevision.mockReturnValueOnce(initial.promise);
    expect(f.controller.openWork("A")).toBe(true);
    await vi.waitFor(() => expect(f.api.getRevision).toHaveBeenCalledWith("A", "base"));

    f.setHead(revision("new"));
    await f.controller.reloadHead();
    expect(f.controller.getSnapshot()).toMatchObject({
      head: null, busy: false, error: "Open the work successfully before reloading its head.",
    });
    expect(f.api.getWork).toHaveBeenCalledTimes(1);
    expect(f.api.getRevision).toHaveBeenCalledTimes(1);
    expect(f.api.listProposals).toHaveBeenCalledTimes(1);

    initial.resolve(revision("base"));
    await vi.waitFor(() => expect(f.controller.getSnapshot().head?.revisionId).toBe("base"));
    await f.controller.reloadHead();
    expect(f.controller.getSnapshot()).toMatchObject({
      workGen: 1, head: { revisionId: "new" }, previewChoice: { kind: "revision", revisionId: "new" },
      error: null, busy: false,
    });
  });

  it("can reopen the same work after the initial read fails", async () => {
    const f = setup();
    f.api.getRevision.mockRejectedValueOnce(new Error("read failed"));
    expect(f.controller.openWork("A")).toBe(true);
    await vi.waitFor(() => expect(f.controller.getSnapshot().headError).toContain("read failed"));
    f.setHead(revision("reopened"));
    await open(f, "A");
    expect(f.controller.getSnapshot()).toMatchObject({
      workGen: 2, openWorkId: "A", head: { revisionId: "reopened" }, headError: null,
    });
  });

  it.each([
    ["open", "buffered"],
    ["open", "invalid-only"],
    ["new", "buffered"],
    ["new", "invalid-only"],
  ] as const)("refuses %s departure with a %s draft until discard", async (kind, draft) => {
    const f = setup();
    await open(f, "A");
    if (draft === "buffered") f.controller.onOperation(setTitleOp("unsaved"));
    else f.controller.onFormValidityChange(false);

    const leave = () => kind === "open" ? f.controller.openWork("B") : f.controller.leaveForNewWork();
    const { workGen, buffer, bufferBase, formInvalid, formEpoch } = f.controller.getSnapshot();
    expect(leave()).toBe(false);
    expect(f.controller.getSnapshot()).toMatchObject({
      openWorkId: "A", workGen, buffer, bufferBase, formInvalid, formEpoch, dirty: true,
      error: "Save or discard your edits before leaving this work.",
    });
    expect(f.api.getWork).toHaveBeenCalledTimes(1);
    expect(f.api.getRevision).toHaveBeenCalledTimes(1);
    expect(f.api.listProposals).toHaveBeenCalledTimes(1);
    expect(f.controller.discard()).toBe(true);
    expect(leave()).toBe(true);
    expect(f.controller.getSnapshot()).toMatchObject({
      openWorkId: kind === "open" ? "B" : null, workGen: workGen + 1, dirty: false,
    });
    if (kind === "open") await vi.waitFor(() => expect(f.controller.getSnapshot().head).not.toBeNull());
  });

  it.each(["open", "new"] as const)("allows %s departure after a confirmed save", async (kind) => {
    const f = setup();
    await open(f, "A");
    f.controller.onOperation(setTitleOp("draft"));
    f.setHead(revision("saved"));
    f.api.saveRevision.mockResolvedValueOnce({ revisionId: "saved", workId: "A", parentRevisionId: "base" });
    const leave = vi.fn(() => kind === "open" ? f.controller.openWork("B") : f.controller.leaveForNewWork());
    await f.controller.save(leave);
    expect(leave).toHaveBeenCalledWith("saved");
    expect(leave).toHaveReturnedWith(true);
    expect(f.controller.getSnapshot()).toMatchObject({
      openWorkId: kind === "open" ? "B" : null, workGen: 2, dirty: false,
    });
    if (kind === "open") await vi.waitFor(() => expect(f.controller.getSnapshot().head).not.toBeNull());
  });

  it("holds the save token through a delayed authoritative GET and rejects competing panel writes", async () => {
    const f = setup();
    await open(f);
    const confirmed = deferred<RevisionDetail>();
    f.api.saveRevision.mockResolvedValueOnce({ revisionId: "saved", workId: "work", parentRevisionId: "base" });
    f.setHead(revision("saved"));
    f.api.getRevision.mockReturnValueOnce(confirmed.promise);
    f.controller.onOperation(setTitleOp("my draft"));
    const save = f.controller.save();
    await vi.waitFor(() => expect(f.api.getRevision).toHaveBeenCalledTimes(2));
    f.controller.releaseMutation({});
    expect(f.controller.acquireMutation()).toBeNull();
    expect(f.controller.discard()).toBe(false);
    await f.controller.reloadHead();
    expect(f.api.getRevision).toHaveBeenCalledTimes(2);
    confirmed.resolve(revision("saved"));
    await save;
    expect(f.controller.getSnapshot()).toMatchObject({ head: { revisionId: "saved" }, busy: false, dirty: false });
  });

  it.each(["apply", "restore"] as const)("hands the %s token through its head refresh", async (kind) => {
    const f = setup();
    await open(f);
    const g = f.controller.getSnapshot().workGen;
    const token = f.controller.acquireMutation()!;
    const confirmed = deferred<RevisionDetail>();
    f.api.getRevision.mockReturnValueOnce(confirmed.promise);
    const settled = kind === "apply" ? f.controller.handleApplied(g, "work", "new", token)
      : f.controller.handleRestored(g, "work", "new", token);
    await vi.waitFor(() => expect(f.api.getRevision).toHaveBeenCalledTimes(2));
    expect(f.controller.acquireMutation()).toBeNull();
    expect(f.controller.canDispatchCreator(g, "work", "base")).toBe(false);
    confirmed.resolve(revision("new"));
    await settled;
    expect(f.controller.getSnapshot()).toMatchObject({ head: { revisionId: "new" }, busy: false });
    expect(f.controller.canDispatchCreator(g, "work", "new")).toBe(true);
  });

  it("enforces post-commit sync and never continues against an unread head", async () => {
    const f = setup();
    await open(f);
    f.controller.onOperation(setTitleOp("draft"));
    f.api.saveRevision.mockResolvedValueOnce({ revisionId: "committed", workId: "work", parentRevisionId: "base" });
    f.api.getWork.mockRejectedValueOnce(new Error("read failed"));
    const after = vi.fn();
    await f.controller.save(after);
    expect(after).not.toHaveBeenCalled();
    expect(f.controller.getSnapshot()).toMatchObject({
      head: { revisionId: "base" }, committedRevisionId: "committed", buffer: [],
      recovery: { kind: "sync-required" },
    });
    expect(f.controller.acquireMutation()).toBeNull();
    f.setHead(revision("committed"));
    await f.controller.reloadHead();
    expect(f.controller.getSnapshot()).toMatchObject({ head: { revisionId: "committed" }, recovery: { kind: "none" } });
    expect(f.api.saveRevision).toHaveBeenCalledTimes(1);
  });

  it("cancels an added element against its pinned base after a newer head reused the ID", async () => {
    const f = setup();
    await open(f);
    f.controller.onOperation(upsertElementOp("chat", { id: "element", kind: "text", text: "local" }));
    const edited = revision("remote");
    edited.definition.pages.chat.elements.push({ id: "element", kind: "text", text: "remote" });
    f.setHead(edited);
    await f.controller.reloadHead();
    expect(f.controller.getSnapshot()).toMatchObject({ bufferBase: "base", staleDraft: true });
    f.controller.onRemoveElement("chat", "element");
    const snapshot = f.controller.getSnapshot();
    expect(snapshot.buffer).toEqual([]);
    expect(snapshot.bufferBase).toBeNull();
    expect(snapshot.workingDefinition?.pages.chat.elements[0].text).toBe("remote");
  });

  it("keeps invalid-only drafts dirty and disallows a save, reload, or selection overwrite", async () => {
    const f = setup();
    await open(f);
    f.controller.onSelectResource({ kind: "work" });
    f.controller.onFormValidityChange(false);
    expect(f.controller.guard(true)).toMatchObject({ dirty: true });
    f.controller.onSelectResource({ kind: "opening" });
    await f.controller.save();
    await f.controller.reloadHead();
    expect(f.controller.getSnapshot().selection).toEqual({ kind: "work" });
    expect(f.api.saveRevision).not.toHaveBeenCalled();
    expect(f.api.getRevision).toHaveBeenCalledTimes(1);
    expect(f.controller.discard()).toBe(true);
    expect(f.controller.getSnapshot()).toMatchObject({ dirty: false, formInvalid: false });
  });

  it("replays the exact frozen save, and rejects a mismatched retry or abandonment-by-discard", async () => {
    const f = setup();
    await open(f);
    f.controller.onOperation(upsertVariableOp("count", { type: "number", default: rawNumber("1e3") }));
    f.api.saveRevision.mockImplementationOnce(async (_work, request) => {
      throw new TransportError("lost", request);
    }).mockResolvedValueOnce({ revisionId: "saved", workId: "work", parentRevisionId: "base" });
    await f.controller.save();
    const first = f.api.saveRevision.mock.calls[0][1];
    const retained = f.controller.getSnapshot().recovery;
    expect(first.body).toContain('"default":1e3');
    expect(retained.kind).toBe("unknown");
    if (retained.kind !== "unknown") throw new Error("missing retained request");
    expect(f.controller.acquireMutation({
      ...retained.operation, frozen: { ...first, body: first.body.replace("1e3", "1000") },
    })).toBeNull();
    expect(f.controller.discard()).toBe(false);
    f.setHead(revision("saved"));
    f.controller.retryRecovery();
    await vi.waitFor(() => expect(f.controller.getSnapshot().busy).toBe(false));
    expect(f.api.saveRevision.mock.calls[1][1]).toBe(first);
  });

  it("keeps the original draft on a server stale-base rejection", async () => {
    const f = setup();
    await open(f);
    f.controller.onOperation(setTitleOp("my draft"));
    f.api.saveRevision.mockRejectedValueOnce(new ApiError(409, {
      code: "stale_revision", message: "Head moved", context: { currentHeadRevisionId: "remote" },
    }));
    await f.controller.save();
    expect(f.controller.getSnapshot()).toMatchObject({ dirty: true, bufferBase: "base", staleHead: "remote", recovery: { kind: "sync-required" } });
  });
});
