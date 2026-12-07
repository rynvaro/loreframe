import {
  ApiError, TransportError, cancelStoryDraftGenerationRequest, createStoryDraftRequest, endStoryDraftRequest,
  generateStoryDraftRequest, saveStoryDraftRequest, type FrozenRequest, type LoreFrameClient,
  type StoryDraft, type StoryDraftContent, type StoryDraftGeneration,
} from "../../api";

export const emptyStoryDraft: StoryDraftContent = {
  brief: "", title: "", characterName: "", characterPersona: "", opening: "",
};

export function draftContentKey(content: StoryDraftContent): string {
  // Normalize only optional empty wire fields, not authored partial input.
  const { avatarCatalogId, initialWorldbook } = content;
  return JSON.stringify([content.brief, content.title, content.characterName, content.characterPersona,
    content.opening, avatarCatalogId || "", initialWorldbook?.map(row => [row.content, row.keywords ?? []]) ?? []]);
}

type Mutation = { kind: "allocate" | "save" | "confirm" | "discard" | "generate"; frozen: FrozenRequest };
type Snapshot = {
  saved: StoryDraft | null; content: StoryDraftContent;
  generation: StoryDraftGeneration | null; generationId?: string;
  busy: "load" | Mutation["kind"] | null; cancelling: boolean;
  unknown: Mutation | null; conflict: StoryDraft | null;
  error: string | null; field?: string;
  // If generation finished but its saved fields could not be read, do not write
  // against an unverified snapshot. The recovery action stays read-only.
  needsRead: boolean;
};

export function createStoryDraftController(client: LoreFrameClient, initialId?: string, onAllocated?: (id: string) => void) {
  let draftId = initialId ?? "";
  let state: Snapshot = {
    saved: null, content: emptyStoryDraft, generation: null, busy: initialId ? "load" : null, cancelling: false,
    unknown: null, conflict: null, error: null, needsRead: false,
  };
  let lifetime = 0;
  let generationFence = 0;
  const listeners = new Set<() => void>();
  const matchesUnknownGeneration = (id: string) => state.unknown?.kind === "generate" && state.unknown.frozen.requestId === id;
  const mayCancelGeneration = () => !!state.generationId && !state.cancelling &&
    (!state.busy || state.busy === "generate") &&
    (!state.unknown || matchesUnknownGeneration(state.generationId));
  const patch = (next: Partial<Snapshot>) => {
    state = { ...state, ...next };
    listeners.forEach(listener => listener());
  };
  const dirty = () => draftContentKey(state.saved?.content ?? emptyStoryDraft) !== draftContentKey(state.content);
  const active = () => !draftId || state.saved?.state === "active";
  const setError = (error: unknown) => {
    patch({
      error: error instanceof ApiError ? error.code : error instanceof TransportError ? "transport" : "unknown",
      field: error instanceof ApiError ? error.details?.[0]?.path : undefined,
    });
  };
  async function recover(operationId?: string, manual = false, afterSave?: StoryDraft) {
    const mark = lifetime;
    const fence = ++generationFence;
    // The generation POST may still be in flight. Do not discard its busy lock.
    if (manual) patch({ error: null, field: undefined });
    try {
      const saved = await client.readStoryDraft(draftId);
      let generation: StoryDraftGeneration | null = null;
      const nextId = operationId ?? saved.latestGenerationRequestId;
      if (nextId) {
        try { generation = await client.readStoryDraftGeneration(draftId, nextId); }
        catch (e) {
          if (!operationId || !(e instanceof ApiError) || e.code !== "draft_generation_not_found") throw e;
        }
      }
      if (mark !== lifetime || fence !== generationFence) return;
      const requiresHead = generation?.status === "stale" ||
        (generation?.status === "succeeded" && (generation.publishedVersion ?? 0) > saved.version);
      if (requiresHead) patch({ needsRead: true });
      const authoritative = requiresHead ? await client.readStoryDraft(draftId) : saved;
      if (generation?.status === "succeeded" && (generation.publishedVersion ?? 0) > authoritative.version) {
        throw new Error("saved draft predates committed generation");
      }
      if (mark !== lifetime || fence !== generationFence) return;
      const pendingWrite = state.unknown;
      const movedSinceSave = !!afterSave && (authoritative.version !== afterSave.version || authoritative.state !== afterSave.state);
      const unsafeRefresh = movedSinceSave || dirty() || !!state.conflict || (pendingWrite && pendingWrite.kind !== "generate");
      if (!unsafeRefresh) patch({ saved: authoritative, content: authoritative.content, needsRead: false });
      else {
        patch({ needsRead: false, ...(authoritative.version !== state.saved?.version ||
          authoritative.state !== state.saved?.state ? { conflict: authoritative } : {}) });
      }
      patch({
        generation, generationId: nextId, ...(state.busy === "load" ? { busy: null } : {}),
        ...(generation && matchesUnknownGeneration(generation.requestId) ? { unknown: null } : {}),
      });
    } catch (error) {
      if (mark !== lifetime || fence !== generationFence) return;
      if (state.busy === "load") patch({ busy: null });
      setError(error);
    }
  }
  async function checkConflict(mark: number) {
    try {
      const latest = await client.readStoryDraft(draftId);
      if (mark === lifetime) patch({ conflict: latest, needsRead: false });
    } catch {
      if (mark === lifetime) patch({ needsRead: true });
    }
  }
  async function submit(op: Mutation): Promise<boolean> {
    if (state.busy || state.cancelling) return false;
    const mark = lifetime;
    const currentGenerationFence = ++generationFence;
    patch({ busy: op.kind, error: null, field: undefined, unknown: null,
      ...(op.kind === "generate" ? { generationId: op.frozen.requestId, generation: null } : {}) });
    try {
      if (op.kind === "allocate") {
        const result = await client.writeStoryDraft(op.frozen);
        if (mark !== lifetime) return false;
        draftId = result.draftId;
        patch({ saved: result });
        onAllocated?.(draftId);
      } else if (op.kind === "generate") {
        const result = await client.writeStoryDraftGeneration(draftId, op.frozen);
        if (mark !== lifetime || currentGenerationFence !== generationFence) return false;
        patch({ generation: result });
        if (result.status === "succeeded" || result.status === "stale") {
          // A suggestion is not the complete saved draft (opt-out preserves
          // manual rows which the generator did not see).
          patch({ needsRead: true });
          await recover(result.requestId);
        }
      } else {
        const lifecycle = op.kind === "confirm" ? "converted" : op.kind === "discard" ? "discarded" : "active";
        const result = await client.writeStoryDraft(op.frozen, draftId, lifecycle);
        if (mark !== lifetime) return false;
        // An exact replay is deliberately historical. Read the current draft
        // instead of treating that old receipt as the current writable head.
        patch({ saved: result, content: result.content, conflict: null });
        if (op.kind === "save") {
          patch({ needsRead: true });
          await recover(undefined, false, result);
        }
      }
      return true;
    } catch (error) {
      if (mark !== lifetime || (op.kind === "generate" && currentGenerationFence !== generationFence)) return false;
      setError(error);
      if (!(error instanceof ApiError) || (error.status >= 500 && !["capacity_exceeded", "draft_model_unavailable"].includes(error.code))) patch({ unknown: op });
      if (op.kind === "generate" && error instanceof ApiError && ["draft_generation_busy", "capacity_exceeded"].includes(error.code)) {
        // This operation was refused. The last local ID is not the owner;
        // discover the actual pending operation without another POST.
        patch({ generationId: undefined, needsRead: true });
        await recover();
      }
      if (error instanceof ApiError && ["draft_version_conflict", "draft_not_active"].includes(error.code)) {
        await checkConflict(mark);
      }
      return false;
    } finally {
      if (mark === lifetime && state.busy === op.kind) patch({ busy: null });
    }
  }
  const canMutate = () => active() && !state.busy && !state.unknown &&
    !state.conflict && !state.needsRead && !state.cancelling;
  async function flush() {
    if (!canMutate()) return false;
    if (!dirty()) return !!state.saved;
    if (!state.saved && !await submit({ kind: "allocate", frozen: createStoryDraftRequest() })) return false;
    if (!canMutate()) return false;
    return submit({ kind: "save", frozen: saveStoryDraftRequest(draftId, state.saved!.version, state.content) });
  }
  return {
    getSnapshot: () => state,
    subscribe(listener: () => void) { listeners.add(listener); return () => { listeners.delete(listener); }; },
    attach() {
      const current = ++lifetime;
      if (draftId) void recover();
      return () => { if (lifetime === current) { lifetime++; generationFence++; } };
    },
    dirty,
    busyForDeparture: () => !!state.busy && state.busy !== "load" || state.cancelling,
    warnings: () => dirty() || !!state.unknown || !!state.conflict,
    edit(content: StoryDraftContent) {
      if (!active() || state.busy || state.unknown || state.cancelling) return;
      patch({ content, field: undefined });
    },
    save: flush,
    async generate(include: boolean) {
      if (state.generation?.status === "pending" || !state.content.brief.trim()) return;
      if (!await flush() || !canMutate() || dirty()) return;
      const saved = state.saved!;
      await submit({ kind: "generate", frozen: generateStoryDraftRequest(draftId, {
        brief: saved.content.brief, expectedVersion: saved.version, includeInitialWorldbook: include,
      }) });
    },
    async resume() {
      const running = state.generation;
      if (!canMutate() || dirty() || running?.status !== "pending" || !running.interrupted || !running.resumeIntent ||
          running.resumeIntent.expectedVersion !== state.saved?.version) return;
      await submit({ kind: "generate", frozen: generateStoryDraftRequest(draftId, running.resumeIntent, running.requestId) });
    },
    async end(kind: "confirm" | "discard") {
      if (!canMutate()) return;
      if (kind === "confirm" && (!await flush() || !canMutate() || dirty())) return;
      if (!state.saved) return;
      await submit({ kind, frozen: endStoryDraftRequest(draftId, state.saved!.version, kind) });
    },
    retry() {
      if (state.unknown && !state.busy) void submit(state.unknown);
    },
    refresh() {
      if (!state.cancelling && !state.busy)
        void recover(state.unknown?.kind === "generate" ? state.unknown.frozen.requestId : undefined, true);
    },
    mayCancelGeneration,
    async cancelGeneration() {
      const id = state.generationId;
      if (!id || !mayCancelGeneration()) return;
      const mark = lifetime;
      patch({ cancelling: true, needsRead: true, error: null });
      try {
        const outcome = await client.writeStoryDraftGeneration(draftId, cancelStoryDraftGenerationRequest(draftId, id));
        if (mark !== lifetime) return;
        ++generationFence;
        patch({ generation: outcome, ...(matchesUnknownGeneration(id) ? { unknown: null } : {}) });
        await recover(id);
      } catch (error) {
        if (mark === lifetime) {
          setError(error);
          // POST and cancel may have raced. Recover the actual durable outcome.
          if (state.busy !== "generate") await recover(id);
        }
      } finally { if (mark === lifetime) patch({ cancelling: false }); }
    },
    acceptLatest(keepEdits: boolean) {
      if (!state.conflict || state.busy || state.unknown) return;
      const latest = state.conflict;
      patch({ saved: latest, content: keepEdits && latest.state === "active" ? state.content : latest.content,
        conflict: null, error: null, field: undefined, needsRead: false });
    },
    copySuggestion() {
      const g = state.generation;
      if (!canMutate() || g?.status !== "stale" || !g.suggestion) return;
      const { title, characterName, characterPersona, opening, avatarCatalogId, initialWorldbook } = g.suggestion;
      patch({ content: { ...state.content, title, characterName, characterPersona, opening, avatarCatalogId,
        ...(g.includeInitialWorldbook ? { initialWorldbook } : {}) } });
    },
  };
}
