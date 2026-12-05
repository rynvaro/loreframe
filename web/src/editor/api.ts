import type { FeedPage, PlayActionResult, PlayMessageResult, TracePage } from "../player/contracts";

// Thin shared typed API client (T12, D7 sections 6-7). The client
// speaks the merged T09/T10 wire contracts exactly and invents no
// second schema: DTO shapes below mirror internal/httpapi/dto.go and
// internal/httpapi/sessions.go, and the preview/session envelopes are
// pinned to the canonical internal/httpapi/testdata fixtures by
// api.test.ts. T13 reuses this client and the application shell in
// shell.tsx. All URLs are relative same-origin paths.
//
// Uncertain delivery (D7 section 4): a mutating call is built once
// as a FrozenRequest — one requestId and one exact body string — and
// retried, if at all, by resending that same frozen object. The
// client never re-serializes a retry: JSON.parse + JSON.stringify
// would destroy numeric literal identity (1.0 becomes 1, 1e3 becomes
// 1000), so the frozen body text is the only payload a retry may
// send. A fetch-level failure (no HTTP response received) raises
// TransportError carrying the frozen request; the caller decides
// whether the outcome is still safely retryable. An HTTP error
// response raises ApiError with the server's typed code, details and
// context. The client never fabricates a lost reply: a 404
// session_not_found after a lost creator response means the outcome
// is unknown unless the server returns a durable proposal replay.

export type FetchFn = typeof fetch;

export interface ApiErrorDetail {
  path: string;
  code: string;
  message?: string;
}

export interface ApiErrorBody {
  code: string;
  message: string;
  details?: ApiErrorDetail[];
  context?: Record<string, unknown>;
}

/** One typed server error envelope (D7 section 8). */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: ApiErrorDetail[];
  readonly context: Record<string, unknown>;

  constructor(status: number, body: ApiErrorBody) {
    super(body.message);
    this.name = "ApiError";
    this.status = status;
    this.code = body.code;
    this.details = body.details ?? [];
    this.context = body.context ?? {};
  }
}

/**
 * Render a server error as actionable text: the typed code, the
 * message, and every structured detail with its path. Callers show
 * this instead of only err.message, so a dangling reference names
 * the exact field that failed.
 */
export function describeApiError(err: unknown): string {
  if (err instanceof ApiError) {
    const context =
      err.context.runRef !== undefined || err.context.runStatus !== undefined
        ? ` (run ${String((err.context.runRef as { runId?: string } | undefined)?.runId ?? "?")}, status ${String(err.context.runStatus ?? "?")})`
        : "";
    const details = err.details
      .map(
        (d) =>
          `${d.path}: ${d.message ?? d.code}`,
      )
      .join("; ");
    return `${err.code}: ${err.message}${context}${details ? ` [${details}]` : ""}`;
  }
  return err instanceof Error ? err.message : String(err);
}

/**
 * One frozen mutating request: a stable requestId and the exact body
 * text to send. Build it once per logical request and reuse the same
 * object for an uncertain retry; never rebuild it from parsed values.
 */
export interface FrozenRequest {
  requestId: string;
  method: "POST" | "DELETE";
  url: string;
  /** Exact JSON body text, or "" for an empty-body POST. */
  body: string;
}

/**
 * A fetch-level failure: no HTTP response was received, so the server
 * outcome is unknown. Carries the frozen request so the caller can
 * retry with byte-identical body and requestId when the retry
 * guarantee still holds. The client itself never auto-retries.
 */
export class TransportError extends Error {
  readonly frozen: FrozenRequest | null;

  constructor(message: string, frozen: FrozenRequest | null) {
    super(message);
    this.name = "TransportError";
    this.frozen = frozen;
  }
}

/** One stable request ID for a logical request (D7 section 4). */
export function newRequestId(): string {
  if (
    typeof crypto !== "undefined" &&
    typeof crypto.randomUUID === "function"
  ) {
    return crypto.randomUUID();
  }
  return `req_${Date.now().toString(36)}_${Math.floor(Math.random() * 0xffffffff).toString(36)}`;
}

/**
 * Freeze a JSON mutating request: serialize the payload exactly once.
 * Callers that need raw-number preservation must build the body text
 * themselves (see operations.buildManualSaveBody) and pass it via
 * freezeRaw instead; never JSON.parse + JSON.stringify a frozen body.
 */
export function freezeJson(
  method: "POST" | "DELETE",
  url: string,
  requestId: string,
  payload: unknown,
): FrozenRequest {
  return { requestId, method, url, body: JSON.stringify(payload) };
}

/** Freeze an already-built exact body text (raw-number preserving). */
export function freezeRaw(
  method: "POST" | "DELETE",
  url: string,
  requestId: string,
  body: string,
): FrozenRequest {
  return { requestId, method, url, body };
}

// ---------------------------------------------------------------------------
// Wire types (mirror the Go DTOs; see the file header).
// ---------------------------------------------------------------------------

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface Predicate {
  variable: string;
  /** Raw JSON literal; parsed against the variable's declared type. */
  equals: unknown;
}

export interface Condition {
  all: Predicate[];
}

export interface Character {
  name: string;
  persona: string;
  avatarAssetId?: string;
}

export interface Opening {
  characterId: string;
  text: string;
}

export type LayoutKind = "chat" | "scene";

export interface Layout {
  kind: LayoutKind;
  characterId?: string;
  backgroundAssetId?: string;
  aspectRatio?: number;
}

export type ElementKind = "button" | "hotspot" | "image" | "text";

export interface WorkElement {
  id: string;
  kind: ElementKind;
  label?: string;
  actionId?: string;
  assetId?: string;
  alt?: string;
  text?: string;
  rect?: Rect;
  visibleWhen?: Condition;
}

export interface Page {
  title: string;
  layout: Layout;
  elements: WorkElement[];
}

export type EffectKind = "set" | "navigate" | "notify";

export interface Effect {
  kind: EffectKind;
  variable?: string;
  /** Raw JSON literal for a set effect. */
  value?: unknown;
  pageId?: string;
  text?: string;
}

export interface Action {
  when?: Condition;
  effects: Effect[];
}

export type VariableType = "boolean" | "integer" | "number" | "string";

export interface Variable {
  type: VariableType;
  /** Raw JSON literal; parsed against type. */
  default: unknown;
}

export interface WorldbookEntry {
  enabled: boolean;
  keywords: string[];
  when?: Condition;
  content: string;
}

export interface AssetRef {
  kind: string;
  catalogId: string;
}

export interface WorkDefinition {
  schemaVersion: number;
  title: string;
  characters: Record<string, Character>;
  opening: Opening;
  entryPageId: string;
  variables: Record<string, Variable>;
  pages: Record<string, Page>;
  actions: Record<string, Action>;
  worldbook: Record<string, WorldbookEntry>;
  assets: Record<string, AssetRef>;
}

export type OperationName =
  | "set_title"
  | "upsert_character"
  | "set_opening"
  | "set_entry_page"
  | "upsert_variable"
  | "upsert_page"
  | "upsert_element"
  | "remove_element"
  | "upsert_action"
  | "upsert_worldbook_entry"
  | "upsert_asset";

/**
 * One typed domain operation (D5 section 4). The client builds
 * operations as structured values for editing, but the save body is
 * serialized once by operations.serializeOperations, which preserves
 * raw numeric literals; the parsed form is never re-serialized for a
 * retry.
 */
export interface Operation {
  op: OperationName;
  id?: string;
  pageId?: string;
  elementId?: string;
  title?: string;
  character?: Character;
  opening?: Opening;
  page?: { title: string; layout: Layout };
  element?: WorkElement;
  action?: Action;
  variable?: Variable;
  entry?: WorldbookEntry;
  asset?: AssetRef;
}

export interface WorkSummary {
  workId: string;
  headRevisionId: string;
  title: string;
  createdAt: string;
  updatedAt: string;
}

export interface RevisionSummary {
  workId: string;
  revisionId: string;
  parentRevisionId?: string;
  source: string;
  title: string;
  createdAt: string;
}

export interface RevisionDetail extends RevisionSummary {
  definition: WorkDefinition;
}

export interface RevisionResponse {
  workId: string;
  revisionId: string;
  parentRevisionId: string;
}

export interface ResourceChange {
  kind: string;
  id?: string;
  pageId?: string;
  status: "added" | "updated" | "removed";
  fields?: string[];
  before?: unknown;
  after?: unknown;
  unchangedActionId?: string;
}

export interface ElementOrderChange {
  pageId: string;
  before: string[];
  after: string[];
}

export interface Diff {
  changes: ResourceChange[];
  elementOrder: ElementOrderChange[];
}

export interface ValidationReport {
  valid: boolean;
  details?: ApiErrorDetail[];
}

export interface ProposalSummary {
  proposalId: string;
  workId: string;
  baseRevisionId: string;
  status: "pending" | "applied" | "rejected" | "conflicted";
  appliedRevisionId?: string;
  createdAt: string;
  resolvedAt?: string;
}

export interface ProposalDetail extends ProposalSummary {
  sourceSessionId: string;
  sourceRunId: string;
  requestId: string;
  candidate: WorkDefinition;
  operations: Operation[];
  diff: Diff;
  validation: ValidationReport;
}

export interface ProposalOutcome {
  proposalId: string;
  status: string;
  appliedRevisionId?: string;
}

export interface ListPage<T> {
  items: T[];
  nextCursor?: string;
}

export type PreviewSourceKind = "revision" | "manual" | "proposal";

export interface PreviewSource {
  kind: PreviewSourceKind;
  revisionId?: string;
  baseRevisionId?: string;
  proposalId?: string;
  /** Raw operations JSON text for a manual source (never re-serialized). */
  operationsText?: string;
}

export interface PreviewSourceIdentity {
  kind: PreviewSourceKind;
  revisionId?: string;
  baseRevisionId?: string;
  proposalId?: string;
  proposalStatus?: string;
}

export interface PreviewResponse {
  source: PreviewSourceIdentity;
  /** PageView JSON; strictly decoded by the renderer (parsePageView). */
  pageView: unknown;
  chatInputDisabled: boolean;
}

export interface CreatorSession {
  sessionId: string;
  workId: string;
  attempts: number;
  pending: boolean;
  pendingRunId?: string;
  createdAt: string;
  lastActivityAt: string;
}

export interface RunRef {
  sessionId: string;
  runId: string;
}

export interface CreatorMessageResponse {
  runRef: RunRef;
  runStatus: string;
  outcome: "answer" | "proposal_saved" | string;
  reply?: string;
  proposalId?: string;
  proposalStatus?: string;
  diagnostic?: string;
}

export interface CreatorSelection {
  kind?: string;
  id?: string;
  parentPageId?: string;
}

export interface PlayStartResult {
  sessionId: string;
  dialogueSessionId: string;
  workId: string;
  revisionId: string;
  state: Record<string, unknown>;
  view: unknown;
}

export interface PlaySessionSnapshot {
  sessionId: string;
  workId: string;
  revisionId: string;
  dialogueSessionId: string;
  state: Record<string, unknown>;
  view: unknown;
  busy: boolean;
  actionCount: number;
  turnCount: number;
  eventCount: number;
}

export interface AssetSummary {
  catalogId: string;
  kind: string;
  width: number;
  height: number;
  aspectRatio: number;
  description?: string;
  anchors?: Record<string, Rect>;
}

export interface LayoutCapability {
  kind: string;
  description: string;
  requiredFields: string[];
  forbiddenFields: string[];
  flowOnly: boolean;
}

export interface ComponentLayoutRule {
  layout: string;
  rect: "prohibited" | "optional" | "required";
}

export interface ComponentCapability {
  kind: string;
  description: string;
  requiredFields: string[];
  optionalFields: string[];
  interaction: string;
  layouts: ComponentLayoutRule[];
}

export interface EffectCapability {
  kind: string;
  description: string;
  requiredFields: string[];
  forbiddenFields: string[];
}

export interface VariableTypeCapability {
  type: string;
  description: string;
}

export interface CapabilitySet {
  schemaVersion: number;
  layouts: LayoutCapability[];
  components: ComponentCapability[];
  effects: EffectCapability[];
  variableTypes: VariableTypeCapability[];
}

// ---------------------------------------------------------------------------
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

// ---------------------------------------------------------------------------
// Client
// ---------------------------------------------------------------------------

export class LoreFrameClient {
  private readonly fetchFn: FetchFn;

  /**
   * The default fetch is wrapped, not stored bare: extracting the
   * global `fetch` and calling it detached throws "Illegal
   * invocation" in a real browser. The wrapper invokes the global
   * directly, so the receiver stays correct.
   */
  constructor(fetchFn: FetchFn = (...args) => fetch(...args)) {
    this.fetchFn = fetchFn;
  }

  // A mutating request carries a frozen request: an untyped or
  // malformed response means the outcome is unknown, never a
  // success and never a bare unknown_error that would let the
  // caller discard the frozen identity and start a new request.
  // opts.validate checks the minimal route-specific success
  // contract (the required outcome/identity), not a second full
  // schema: a syntactically valid {} / null / wrong DTO is
  // detected the same way a truncated body is.
  private async send<T>(
    frozen: FrozenRequest | null,
    method: string,
    url: string,
    body?: string,
    opts?: { validate?: (value: unknown) => boolean },
  ): Promise<T> {
    // A frozen request is the exact scope: a retry resends its
    // method, URL and body verbatim, never a scope rebuilt from
    // arguments that may have changed since the first attempt.
    if (frozen) {
      method = frozen.method;
      url = frozen.url;
      body = frozen.body;
    }
    let response: Response;
    try {
      response = await this.fetchFn(url, {
        method,
        headers: { "Content-Type": "application/json" },
        body,
      });
    } catch (error) {
      throw new TransportError(
        `request to ${url} failed before a response was received: ${error instanceof Error ? error.message : String(error)}`,
        frozen,
      );
    }
    if (!response.ok) {
      // Preserve the typed server outcome; callers decide whether it
      // represents a known failure, committed effect, or fenced request.
      // An untyped error body (a proxy 502, a truncated envelope)
      // cannot prove the mutation did not commit, so for a
      // mutation it is uncertain and keeps the frozen request.
      // A read has no side effects, so it keeps the ordinary
      // unknown_error diagnostic.
      const envelope = await this.parseErrorEnvelope(response);
      if (envelope) {
        throw new ApiError(response.status, envelope);
      }
      if (frozen) {
        throw new TransportError(
          `request to ${url} returned ${response.status} with an untyped error body; the outcome is unknown`,
          frozen,
        );
      }
      throw new ApiError(response.status, {
        code: "unknown_error",
        message: `request failed with HTTP ${response.status} and no typed error envelope`,
      });
    }
    if (response.status === 204) {
      // A mutation requires a result body: a 204 means the outcome
      // is unknown. A close returns no body by contract, so 204
      // is its expected success.
      if (frozen) {
        throw new TransportError(
          `request to ${url} returned 204 with no result body; the outcome is unknown`,
          frozen,
        );
      }
      return undefined as T;
    }
    let value: unknown;
    try {
      value = await response.json();
    } catch {
      // Headers arrived but the body is unreadable: the outcome is
      // unknown, exactly like a lost response. Keep the frozen
      // request so the caller can retry it while the guarantee
      // holds; never surface a bare JSON parse error as a success.
      throw new TransportError(
        `request to ${url} returned ${response.status} with an unreadable body; the outcome is unknown`,
        frozen,
      );
    }
    if (opts?.validate && !opts.validate(value)) {
      // A syntactically valid body that fails the minimal
      // success contract is malformed the same way a truncated
      // body is: for a mutation the outcome is unknown and the
      // frozen request is kept; for a read it is a diagnostic.
      if (frozen) {
        throw new TransportError(
          `request to ${url} returned ${response.status} with a body missing its required result; the outcome is unknown`,
          frozen,
        );
      }
      throw new Error(
        `request to ${url} returned ${response.status} with a body missing its required result`,
      );
    }
    return value as T;
  }

  // Returns the typed error envelope when the response carries
  // one, and null when the body is missing, unparsable, or
  // untyped. The caller decides what an untyped failure means:
  // a read reports unknown_error, a mutation is uncertain.
  private async parseErrorEnvelope(
    response: Response,
  ): Promise<ApiErrorBody | null> {
    let parsed: unknown = null;
    try {
      parsed = await response.json();
    } catch {
      parsed = null;
    }
    const envelope =
      parsed !== null &&
      typeof parsed === "object" &&
      "error" in parsed &&
      (parsed as { error: unknown }).error !== null &&
      typeof (parsed as { error: unknown }).error === "object"
        ? ((parsed as { error: ApiErrorBody }).error as ApiErrorBody)
        : null;
    if (envelope && typeof envelope.code === "string") {
      return envelope;
    }
    return null;
  }

  private async toApiError(response: Response): Promise<ApiError> {
    const envelope = await this.parseErrorEnvelope(response);
    if (envelope) {
      return new ApiError(response.status, envelope);
    }
    return new ApiError(response.status, {
      code: "unknown_error",
      message: `request failed with HTTP ${response.status} and no typed error envelope`,
    });
  }

  private async get<T>(url: string): Promise<T> {
    let response: Response;
    try {
      response = await this.fetchFn(url, { method: "GET" });
    } catch (error) {
      throw new TransportError(
        `request to ${url} failed before a response was received: ${error instanceof Error ? error.message : String(error)}`,
        null,
      );
    }
    if (!response.ok) {
      throw await this.toApiError(response);
    }
    try {
      return (await response.json()) as T;
    } catch {
      throw new Error(
        `request to ${url} returned ${response.status} with an unreadable body`,
      );
    }
  }

  // -- works -------------------------------------------------------------

  listWorks(limit?: number, cursor?: string): Promise<ListPage<WorkSummary>> {
    const params = new URLSearchParams();
    if (limit !== undefined) params.set("limit", String(limit));
    if (cursor) params.set("cursor", cursor);
    const query = params.toString();
    return this.get<ListPage<WorkSummary>>(
      `/api/works${query ? `?${query}` : ""}`,
    );
  }

  /** Create a work from a frozen request (stable requestId, exact body). */
  createWork(frozen: FrozenRequest): Promise<RevisionResponse> {
    return this.send<RevisionResponse>(frozen, "POST", frozen.url, frozen.body, {
      validate: isRevisionResponse,
    });
  }

  getWork(workId: string): Promise<WorkSummary> {
    return this.get<WorkSummary>(`/api/works/${encodeURIComponent(workId)}`);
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
    return this.get<ListPage<RevisionSummary>>(
      `/api/works/${encodeURIComponent(workId)}/revisions${query ? `?${query}` : ""}`,
    );
  }

  getRevision(workId: string, revisionId: string): Promise<RevisionDetail> {
    return this.get<RevisionDetail>(
      `/api/works/${encodeURIComponent(workId)}/revisions/${encodeURIComponent(revisionId)}`,
    );
  }

  /**
   * Save the edit buffer as a new revision. The body is the exact
   * frozen save text built by operations.buildManualSaveBody; the
   * client sends it verbatim and never re-serializes it.
   */
  saveRevision(workId: string, frozen: FrozenRequest): Promise<RevisionResponse> {
    return this.send<RevisionResponse>(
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
    return this.send<RevisionResponse>(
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
    return this.send<PreviewResponse>(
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
  ): Promise<ListPage<ProposalSummary>> {
    const params = new URLSearchParams();
    if (limit !== undefined) params.set("limit", String(limit));
    if (cursor) params.set("cursor", cursor);
    const query = params.toString();
    return this.get<ListPage<ProposalSummary>>(
      `/api/works/${encodeURIComponent(workId)}/proposals${query ? `?${query}` : ""}`,
    );
  }

  getProposal(proposalId: string): Promise<ProposalDetail> {
    return this.get<ProposalDetail>(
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
    return this.send<ProposalOutcome>(frozen, "POST", frozen.url, frozen.body, {
      validate: isProposalOutcome,
    });
  }

  /**
   * Explicit rejection: empty body, exact proposal path identity.
   * Frozen like apply: repeated rejection is idempotent on the
   * server, so the same frozen request is the safe retry.
   */
  rejectProposal(frozen: FrozenRequest): Promise<ProposalOutcome> {
    return this.send<ProposalOutcome>(frozen, "POST", frozen.url, frozen.body, {
      validate: isProposalOutcome,
    });
  }

  // -- creator sessions ----------------------------------------------------

  createCreatorSession(workId: string, frozen: FrozenRequest): Promise<CreatorSession> {
    return this.send<CreatorSession>(
      frozen,
      "POST",
      `/api/works/${encodeURIComponent(workId)}/creator-sessions`,
      frozen.body,
      { validate: isCreatorSession },
    );
  }

  getCreatorSession(sessionId: string): Promise<CreatorSession> {
    return this.get<CreatorSession>(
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
    return this.send<CreatorMessageResponse>(
      frozen,
      "POST",
      `/api/creator-sessions/${encodeURIComponent(sessionId)}/messages`,
      frozen.body,
      { validate: isCreatorMessageResponse },
    );
  }

  closeCreatorSession(sessionId: string): Promise<void> {
    return this.send<void>(
      null,
      "DELETE",
      `/api/creator-sessions/${encodeURIComponent(sessionId)}`,
    );
  }

  // -- play sessions ------------------------------------------------------

  createPlaySession(frozen: FrozenRequest): Promise<PlayStartResult> {
    return this.send<PlayStartResult>(
      frozen,
      "POST",
      "/api/play-sessions",
      frozen.body,
      { validate: isPlayStartResult },
    );
  }

  getPlaySession(sessionId: string): Promise<PlaySessionSnapshot> {
    return this.get<PlaySessionSnapshot>(
      `/api/play-sessions/${encodeURIComponent(sessionId)}`,
    );
  }

  activatePlay(frozen: FrozenRequest): Promise<PlayActionResult> {
    return this.send(frozen, frozen.method, frozen.url, frozen.body, {
      validate: (value) => isRecord(value) && hasString(value, "playSessionId") &&
        value.requestId === frozen.requestId && Number.isSafeInteger(value.sequence),
    });
  }

  sendPlayMessage(frozen: FrozenRequest): Promise<PlayMessageResult> {
    return this.send(frozen, frozen.method, frozen.url, frozen.body, {
      validate: (value) => isRecord(value) && isRecord(value.reply) &&
        hasString(value.reply, "text") && Number.isSafeInteger(value.stateSequence),
    });
  }

  getPlayFeed(sessionId: string, cursor?: string): Promise<FeedPage> {
    return this.get(`/api/play-sessions/${encodeURIComponent(sessionId)}/feed` +
      (cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""));
  }

  getPlayTraces(sessionId: string, cursor?: string): Promise<TracePage> {
    return this.get(`/api/play-sessions/${encodeURIComponent(sessionId)}/traces` +
      (cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""));
  }

  async closePlaySession(sessionId: string): Promise<void> {
    try {
      await this.send<void>(null, "DELETE",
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
    return this.get<CapabilitySet>("/api/capabilities");
  }

  listAssets(): Promise<ListPage<AssetSummary>> {
    return this.get<ListPage<AssetSummary>>("/api/assets");
  }
}

/** Build a create-work frozen request (stable requestId, exact body). */
export function freezeCreateWork(input: {
  title: string;
  characterName: string;
  characterPersona: string;
  avatarCatalogId?: string;
  opening: string;
}): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson("POST", "/api/works", requestId, {
    requestId,
    title: input.title,
    character: {
      name: input.characterName,
      persona: input.characterPersona,
      ...(input.avatarCatalogId
        ? { avatarCatalogId: input.avatarCatalogId }
        : {}),
    },
    opening: input.opening,
  });
}

/** Build a restore frozen request (stable requestId, exact body). */
export function freezeRestore(
  workId: string,
  baseRevisionId: string,
  sourceRevisionId: string,
): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson(
    "POST",
    `/api/works/${encodeURIComponent(workId)}/restore`,
    requestId,
    { requestId, baseRevisionId, sourceRevisionId },
  );
}

/** Build a creator-session creation frozen request. */
export function freezeCreateCreatorSession(workId: string): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson(
    "POST",
    `/api/works/${encodeURIComponent(workId)}/creator-sessions`,
    requestId,
    { requestId },
  );
}

/**
 * Build a creator message frozen request. Selection is omitted when
 * absent, never null (D7 section 7).
 */
export function freezeCreatorMessage(
  sessionId: string,
  baseRevisionId: string,
  input: string,
  selection?: CreatorSelection,
): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson(
    "POST",
    `/api/creator-sessions/${encodeURIComponent(sessionId)}/messages`,
    requestId,
    {
      requestId,
      baseRevisionId,
      input,
      ...(selection ? { selection } : {}),
    },
  );
}

/** Build a play-session creation frozen request. */
export function freezeCreatePlaySession(
  workId: string,
  revisionId: string,
): FrozenRequest {
  const requestId = newRequestId();
  return freezeJson("POST", "/api/play-sessions", requestId, {
    requestId,
    workId,
    revisionId,
  });
}

/**
 * Build a proposal apply/reject frozen request. The endpoint takes
 * an empty body (the stored candidate is authoritative), so the
 * frozen request is the exact method + proposal path with an empty
 * body. The requestId is a client-side handle only; the server
 * replays by proposal identity, so retrying the same frozen
 * request is safe after an uncertain response.
 */
export function freezeProposalAction(
  proposalId: string,
  action: "apply" | "reject",
): FrozenRequest {
  return freezeRaw(
    "POST",
    `/api/proposals/${encodeURIComponent(proposalId)}/${action}`,
    newRequestId(),
    "",
  );
}
