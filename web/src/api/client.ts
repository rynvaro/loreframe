import { draftGenerationPath, storyDraftPath, storyDraftsPath,
  type StoryDraft, type StoryDraftGeneration, type StoryDraftSummary } from "./story-drafts";
// One same-origin API facade for both authored works and play. Endpoint
// validators stay here; transport does not own domain or retry policy.
import { ApiError } from "./errors";
import type { FrozenRequest } from "./request";
import { ApiTransport, type FetchFn } from "./transport";
import type {
  AssetSummary,
  LibraryAsset,
  LibraryPage,
  LibraryQuery,
  FrozenAssetUpload,
  GenerationStatus,
  CapabilitySet,
  CreatorMessageResponse,
  CreatorSession,
  FeedPage,
  ListPage,
  PlayActionResult,
  PlayMessageResult,
  PlaySessionSnapshot,
  PlayStartResult,
  PreviewResponse,
  PreviewSource,
  ProposalDetail,
  ProposalOutcome,
  ProposalSummary,
  RevisionDetail,
  RevisionResponse,
  RevisionSummary,
  TracePage,
  WorkSummary,
} from "./contracts";

// Minimal success-contract validators.
//
// Each validator checks only the required outcome/identity of one
// route's success body — enough to detect a syntactically valid
// {} / null / wrong DTO — never a second complete schema. A
// validator failure makes a mutation uncertain (the frozen request
// is kept) and a read a diagnostic.
// ---------------------------------------------------------------------------

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function hasString(value: Record<string, unknown>, key: string): boolean {
  return typeof value[key] === "string";
}

/** A revision write returns the new revision identity. */
function isRevisionResponse(value: unknown): boolean {
  return isRecord(value) && hasString(value, "revisionId");
}

/** A proposal decision returns the proposal identity and status. */
function isProposalOutcome(value: unknown): boolean {
  return (
    isRecord(value) && hasString(value, "proposalId") && hasString(value, "status")
  );
}

/** A preview returns its source identity and a PageView payload. */
function isPreviewResponse(value: unknown): boolean {
  return (
    isRecord(value) &&
    isRecord(value.source) &&
    hasString(value.source, "kind") &&
    "pageView" in value
  );
}

/** A creator session creation returns the session identity. */
function isCreatorSession(value: unknown): boolean {
  return isRecord(value) && hasString(value, "sessionId");
}

/** A creator message returns the Run reference, status and outcome. */
function isCreatorMessageResponse(value: unknown): boolean {
  return (
    isRecord(value) &&
    isRecord(value.runRef) &&
    hasString(value.runRef, "runId") &&
    hasString(value, "runStatus") &&
    hasString(value, "outcome")
  );
}

/** A play session creation returns the session identity. */
function isPlayStartResult(value: unknown): boolean {
  return isRecord(value) && hasString(value, "sessionId");
}

function isAssetReceipt(value: unknown, requestId: string, workId?: string, expectedCatalogId?: string): boolean {
  if (!isRecord(value) || value.requestId !== requestId || !isRecord(value.asset)) return false;
  const { catalogId, scope } = value.asset;
  return typeof catalogId === "string" && /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(catalogId) &&
    (!expectedCatalogId || catalogId === expectedCatalogId) && isRecord(scope) &&
    (scope.kind === "shared" || (!!workId && scope.kind === "story" && scope.workId === workId));
}

function isGenerationReceipt(value: unknown, id: string, workId?: string): boolean {
  if (!isRecord(value) || value.generationOperationId !== id || !isRecord(value.destination) || !isRecord(value.outcome)) return false;
  const { destination, outcome } = value;
  if (workId ? destination.kind !== "story" || destination.workId !== workId : destination.kind !== "shared") return false;
  switch (outcome.state) {
    case "cancelled": return true;
    case "pending":
      return (outcome.attempt === "active" || outcome.attempt === "inactive") &&
        (outcome.retryExhausted === undefined || typeof outcome.retryExhausted === "boolean") &&
        (outcome.failure === undefined || outcome.failure === "no_valid_drawing" ||
          outcome.failure === "attempt_failed" || outcome.failure === "timed_out" || outcome.failure === "registration_capacity");
    case "committed":
      return isAssetReceipt({ requestId: id, asset: outcome.asset }, id, workId) &&
        isRecord(outcome.asset) && outcome.asset.source === "generated";
    default: return false;
  }
}

export function assetLibraryBase(workId?: string): string {
  return workId ? `/api/works/${encodeURIComponent(workId)}/asset-library` : "/api/asset-library";
}

/** Work views use scoped image URLs without changing the PageView or renderer contracts. */
export function workAssetImageURL(workId: string, catalogId: string): string {
  return `${assetLibraryBase(workId)}/items/${encodeURIComponent(catalogId)}/image`;
}

function isStoryDraftContent(v: unknown): boolean {
  if (!isRecord(v) || !["brief", "title", "characterName", "characterPersona", "opening"].every(k => hasString(v, k))) return false;
  if (v.avatarCatalogId !== undefined && !hasString(v, "avatarCatalogId")) return false;
  return v.initialWorldbook === undefined || (Array.isArray(v.initialWorldbook) &&
    v.initialWorldbook.every(row => isRecord(row) && hasString(row, "content") &&
      (row.keywords === undefined || (Array.isArray(row.keywords) && row.keywords.every(k => typeof k === "string")))));
}

function isStoryDraft(v: unknown, draftId?: string): boolean {
  if (!isRecord(v) || !hasString(v, "draftId") || (draftId && v.draftId !== draftId) ||
      !Number.isSafeInteger(v.version) || !isStoryDraftContent(v.content)) return false;
  return v.state === "active" || v.state === "discarded" ||
    (v.state === "converted" && hasString(v, "workId") && hasString(v, "revisionId"));
}

function isStoryDraftGeneration(v: unknown, draftId: string, requestId: string): boolean {
  if (!isRecord(v) || v.draftId !== draftId || v.requestId !== requestId ||
      typeof v.includeInitialWorldbook !== "boolean" || !Number.isSafeInteger(v.expectedVersion)) return false;
  switch (v.status) {
    case "pending": return isRecord(v.resumeIntent) && hasString(v.resumeIntent, "brief") &&
      v.resumeIntent.expectedVersion === v.expectedVersion && v.resumeIntent.includeInitialWorldbook === v.includeInitialWorldbook;
    case "succeeded": return Number.isSafeInteger(v.publishedVersion);
    case "stale": return isStoryDraftContent(v.suggestion);
    case "failed": case "cancelled": return true;
    default: return false;
  }
}

export class LoreFrameClient {
  private readonly transport: ApiTransport;

  constructor(fetchFn?: FetchFn) {
    this.transport = new ApiTransport(fetchFn);
  }

  listStoryDrafts(): Promise<{ items: StoryDraftSummary[] }> {
    return this.transport.send(null, "GET", storyDraftsPath, undefined, {
      validate: v => isRecord(v) && Array.isArray(v.items) &&
        v.items.every(item => isRecord(item) && hasString(item, "draftId") &&
          hasString(item, "title") && Number.isSafeInteger(item.version)),
    });
  }

  readStoryDraft(draftId: string): Promise<StoryDraft> {
    return this.transport.send(null, "GET", storyDraftPath(draftId), undefined, {
      validate: v => isStoryDraft(v, draftId),
    });
  }

  writeStoryDraft(frozen: FrozenRequest, draftId?: string, state: StoryDraft["state"] = "active"): Promise<StoryDraft> {
    return this.transport.send(frozen, frozen.method, frozen.url, frozen.body, {
      validate: v => isStoryDraft(v, draftId) && isRecord(v) && v.state === state,
    });
  }

  readStoryDraftGeneration(draftId: string, requestId: string): Promise<StoryDraftGeneration> {
    return this.transport.send(null, "GET", draftGenerationPath(draftId, requestId), undefined, {
      validate: v => isStoryDraftGeneration(v, draftId, requestId),
    });
  }

  writeStoryDraftGeneration(draftId: string, frozen: FrozenRequest): Promise<StoryDraftGeneration> {
    return this.transport.send(frozen, frozen.method, frozen.url, frozen.body, {
      validate: v => isStoryDraftGeneration(v, draftId, frozen.requestId),
    });
  }

  // -- works -------------------------------------------------------------

  listWorks(limit?: number, cursor?: string): Promise<ListPage<WorkSummary>> {
    const params = new URLSearchParams();
    if (limit !== undefined) params.set("limit", String(limit));
    if (cursor) params.set("cursor", cursor);
    const query = params.toString();
    return this.transport.get<ListPage<WorkSummary>>(
      `/api/works${query ? `?${query}` : ""}`,
    );
  }

  /** Create a work from a frozen request (stable requestId, exact body). */
  createWork(frozen: FrozenRequest): Promise<RevisionResponse> {
    return this.transport.send<RevisionResponse>(frozen, "POST", frozen.url, frozen.body, {
      validate: isRevisionResponse,
    });
  }

  getWork(workId: string): Promise<WorkSummary> {
    return this.transport.get<WorkSummary>(`/api/works/${encodeURIComponent(workId)}`);
  }

  listRevisions(
    workId: string,
    limit?: number,
    cursor?: string,
  ): Promise<ListPage<RevisionSummary>> {
    const params = new URLSearchParams();
    if (limit !== undefined) params.set("limit", String(limit));
    if (cursor) params.set("cursor", cursor);
    const query = params.toString();
    return this.transport.get<ListPage<RevisionSummary>>(
      `/api/works/${encodeURIComponent(workId)}/revisions${query ? `?${query}` : ""}`,
    );
  }

  getRevision(workId: string, revisionId: string): Promise<RevisionDetail> {
    return this.transport.get<RevisionDetail>(
      `/api/works/${encodeURIComponent(workId)}/revisions/${encodeURIComponent(revisionId)}`,
    );
  }

  /**
   * Save the edit buffer as a new revision. The body is the exact
   * frozen save text built by operations.buildManualSaveBody; the
   * client sends it verbatim and never re-serializes it.
   */
  saveRevision(workId: string, frozen: FrozenRequest): Promise<RevisionResponse> {
    return this.transport.send<RevisionResponse>(
      frozen,
      "POST",
      `/api/works/${encodeURIComponent(workId)}/revisions`,
      frozen.body,
      { validate: isRevisionResponse },
    );
  }

  restoreRevision(
    workId: string,
    frozen: FrozenRequest,
  ): Promise<RevisionResponse> {
    return this.transport.send<RevisionResponse>(
      frozen,
      "POST",
      `/api/works/${encodeURIComponent(workId)}/restore`,
      frozen.body,
      { validate: isRevisionResponse },
    );
  }

  preview(
    workId: string,
    pageId: string | undefined,
    source: PreviewSource,
  ): Promise<PreviewResponse> {
    // The preview body is built here, not frozen: a preview is a
    // read-only projection, never a durable write, so it carries no
    // retry identity. The operations text for a manual source is
    // inserted verbatim (raw-number preserving) rather than parsed.
    const sourceJson =
      source.kind === "manual" && source.operationsText !== undefined
        ? `{"kind":"manual","baseRevisionId":${JSON.stringify(source.baseRevisionId)},"operations":${source.operationsText}}`
        : JSON.stringify({
            kind: source.kind,
            ...(source.revisionId !== undefined
              ? { revisionId: source.revisionId }
              : {}),
            ...(source.baseRevisionId !== undefined &&
            source.kind !== "manual"
              ? { baseRevisionId: source.baseRevisionId }
              : {}),
            ...(source.proposalId !== undefined
              ? { proposalId: source.proposalId }
              : {}),
          });
    const body = pageId
      ? `{"pageId":${JSON.stringify(pageId)},"source":${sourceJson}}`
      : `{"source":${sourceJson}}`;
    return this.transport.send<PreviewResponse>(
      null,
      "POST",
      `/api/works/${encodeURIComponent(workId)}/preview`,
      body,
      { validate: isPreviewResponse },
    );
  }

  listProposals(
    workId: string,
    limit?: number,
    cursor?: string,
    order?: "newest",
  ): Promise<ListPage<ProposalSummary>> {
    const params = new URLSearchParams();
    if (limit !== undefined) params.set("limit", String(limit));
    if (cursor) params.set("cursor", cursor);
    if (order) params.set("order", order);
    const query = params.toString();
    return this.transport.get<ListPage<ProposalSummary>>(
      `/api/works/${encodeURIComponent(workId)}/proposals${query ? `?${query}` : ""}`,
    );
  }

  getProposal(proposalId: string): Promise<ProposalDetail> {
    return this.transport.get<ProposalDetail>(
      `/api/proposals/${encodeURIComponent(proposalId)}`,
    );
  }

  /**
   * Explicit approval: empty body, exact proposal path identity.
   * The request is frozen even though the body is empty, so an
   * untyped or malformed response is uncertain and the exact same
   * request can be retried: the server replays an applied approval
   * by proposal identity.
   */
  applyProposal(frozen: FrozenRequest): Promise<ProposalOutcome> {
    return this.transport.send<ProposalOutcome>(frozen, "POST", frozen.url, frozen.body, {
      validate: isProposalOutcome,
    });
  }

  /**
   * Explicit rejection: empty body, exact proposal path identity.
   * Frozen like apply: repeated rejection is idempotent on the
   * server, so the same frozen request is the safe retry.
   */
  rejectProposal(frozen: FrozenRequest): Promise<ProposalOutcome> {
    return this.transport.send<ProposalOutcome>(frozen, "POST", frozen.url, frozen.body, {
      validate: isProposalOutcome,
    });
  }

  // -- creator sessions ----------------------------------------------------

  createCreatorSession(workId: string, frozen: FrozenRequest): Promise<CreatorSession> {
    return this.transport.send<CreatorSession>(
      frozen,
      "POST",
      `/api/works/${encodeURIComponent(workId)}/creator-sessions`,
      frozen.body,
      { validate: isCreatorSession },
    );
  }

  getCreatorSession(sessionId: string): Promise<CreatorSession> {
    return this.transport.get<CreatorSession>(
      `/api/creator-sessions/${encodeURIComponent(sessionId)}`,
    );
  }

  /**
   * Send one creator message from its frozen body. On TransportError
   * the caller may retry with the same frozen request: the server
   * replays the retained outcome or, after the session disappears,
   * the durable proposal, without starting another Run. The caller
   * must never silently create a fresh session or rerun a lost
   * message when the retry guarantee has ended.
   */
  sendCreatorMessage(
    sessionId: string,
    frozen: FrozenRequest,
  ): Promise<CreatorMessageResponse> {
    return this.transport.send<CreatorMessageResponse>(
      frozen,
      "POST",
      `/api/creator-sessions/${encodeURIComponent(sessionId)}/messages`,
      frozen.body,
      { validate: isCreatorMessageResponse },
    );
  }

  closeCreatorSession(sessionId: string): Promise<void> {
    return this.transport.send<void>(
      null,
      "DELETE",
      `/api/creator-sessions/${encodeURIComponent(sessionId)}`,
    );
  }

  // -- play sessions ------------------------------------------------------

  createPlaySession(frozen: FrozenRequest): Promise<PlayStartResult> {
    return this.transport.send<PlayStartResult>(
      frozen,
      "POST",
      "/api/play-sessions",
      frozen.body,
      { validate: isPlayStartResult },
    );
  }

  getPlaySession(sessionId: string): Promise<PlaySessionSnapshot> {
    return this.transport.get<PlaySessionSnapshot>(
      `/api/play-sessions/${encodeURIComponent(sessionId)}`,
    );
  }

  activatePlay(frozen: FrozenRequest): Promise<PlayActionResult> {
    return this.transport.send(frozen, frozen.method, frozen.url, frozen.body, {
      validate: (value) => isRecord(value) && hasString(value, "playSessionId") &&
        value.requestId === frozen.requestId && Number.isSafeInteger(value.sequence),
    });
  }

  sendPlayMessage(frozen: FrozenRequest): Promise<PlayMessageResult> {
    return this.transport.send(frozen, frozen.method, frozen.url, frozen.body, {
      validate: (value) => isRecord(value) && isRecord(value.reply) &&
        hasString(value.reply, "text") && Number.isSafeInteger(value.stateSequence),
    });
  }

  getPlayFeed(sessionId: string, cursor?: string): Promise<FeedPage> {
    return this.transport.get(`/api/play-sessions/${encodeURIComponent(sessionId)}/feed` +
      (cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""));
  }

  getPlayTraces(sessionId: string, cursor?: string): Promise<TracePage> {
    return this.transport.get(`/api/play-sessions/${encodeURIComponent(sessionId)}/traces` +
      (cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""));
  }

  async closePlaySession(sessionId: string): Promise<void> {
    try {
      await this.transport.send<void>(null, "DELETE",
        `/api/play-sessions/${encodeURIComponent(sessionId)}`);
    } catch (error) {
      // A typed absence is the desired cleanup outcome, including when
      // the original DELETE committed but its response was lost.
      if (error instanceof ApiError && error.status === 404 &&
        (error.code === "session_not_found" || error.code === "session_expired")) return;
      throw error;
    }
  }

  // -- capabilities and assets ---------------------------------------------

  getCapabilities(): Promise<CapabilitySet> {
    return this.transport.get<CapabilitySet>("/api/capabilities");
  }

  searchLibrary(query: LibraryQuery): Promise<LibraryPage> {
    const { workId, collection, q, role, category, style, cursor } = query;
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries({ collection, q, role, category, style, cursor })) {
      if (value) params.set(key, value);
    }
    return this.transport.get<LibraryPage>(`${assetLibraryBase(workId)}/search?${params}`);
  }

  libraryAsset(catalogId: string, workId?: string): Promise<LibraryAsset> {
    return this.transport.get<LibraryAsset>(`${assetLibraryBase(workId)}/items/${encodeURIComponent(catalogId)}`);
  }

  uploadAsset(upload: FrozenAssetUpload): Promise<{ requestId: string; asset: LibraryAsset }> {
    const data = new FormData();
    data.set("requestId", upload.requestId);
    data.set("metadata", upload.metadata);
    data.set("image", upload.file);
    return this.transport.send(null, "POST", `${assetLibraryBase(upload.workId)}/uploads`, data, {
      validate: value => isAssetReceipt(value, upload.requestId, upload.workId),
    });
  }

  shareAsset(request: FrozenRequest, catalogId: string): Promise<{ requestId: string; asset: LibraryAsset }> {
    return this.transport.send(request, request.method, request.url, request.body, {
      validate: value => isAssetReceipt(value, request.requestId, undefined, catalogId),
    });
  }

  generateAsset(request: FrozenRequest, workId?: string): Promise<GenerationStatus> {
    return this.transport.send(request, request.method, request.url, request.body, {
      validate: value => isGenerationReceipt(value, request.requestId, workId),
    });
  }

  generationStatus(operationId: string, workId?: string): Promise<GenerationStatus> {
    const url = `${assetLibraryBase(workId)}/generations/${encodeURIComponent(operationId)}`;
    return this.transport.send(null, "GET", url, undefined, {
      validate: value => isGenerationReceipt(value, operationId, workId),
    });
  }

  listAssets(): Promise<ListPage<AssetSummary>> {
    return this.transport.get<ListPage<AssetSummary>>("/api/assets");
  }
}
