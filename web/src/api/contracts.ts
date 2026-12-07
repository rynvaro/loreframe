import type { ApiErrorDetail } from "./errors";

// Wire shapes shared by the editor and player. The Go DTOs remain authoritative.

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
  headline?: { kind: string; status: string; label?: string };
  changeCount?: number;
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

export interface CreatorAssetChoice {
  catalogId: string;
  name: string;
  style?: string;
  imageUrl: string;
}

export interface CreatorMessageResponse {
  runRef: RunRef;
  runStatus: string;
  outcome: "answer" | "proposal_saved" | string;
  reply?: string;
  proposalId?: string;
  proposalStatus?: string;
  diagnostic?: string;
  assetChoices?: CreatorAssetChoice[];
}

export interface CreatorSelection {
  kind?: string;
  id?: string;
  parentPageId?: string;
  answerRunId?: string;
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

// Wire shapes from the committed player/session API.
export interface PlayState {
  currentPageId: string;
  stateSequence: number;
  values: Record<string, unknown>;
}

export interface PlayEvent {
  playSessionId: string;
  sequence: number;
  requestId: string;
  elementId: string;
  beforePageId: string;
  afterPageId: string;
  notifications?: string[];
  variableChanges?: Record<string, { before: unknown; after: unknown }>;
}

export type FeedEntry =
  | { kind: "opening"; sequence: number; role: "assistant"; text: string }
  | { kind: "action"; sequence: number; event: PlayEvent }
  | { kind: "message"; sequence: number; runId: string; messageId: string; role: "user" | "assistant"; text: string; chunkIndex?: number; chunkTotal?: number };

export interface FeedPage {
  entries: FeedEntry[];
  nextCursor?: string;
}

export interface PlayActionResult {
  playSessionId: string;
  requestId: string;
  sequence: number;
  event: PlayEvent;
  view: unknown;
  replayed: boolean;
}

export interface PlayMessageResult {
  reply: { text: string; runId?: string };
  runId?: string;
  stateSequence: number;
  traceRef?: string;
  replayed: boolean;
}

export interface TurnTrace {
  runId: string;
  sequence: number;
  matchedIds: string[];
  reasons: { id: string; matched: boolean; reason: string }[];
  reasonTotal: number;
}

export interface RequestTrace {
  runId: string;
  invocation: number;
  capturedAt: string;
  statusCode: number;
  failed: boolean;
  unavailable: boolean;
  requestBody?: unknown;
}

export interface TracePage {
  sessionId: string;
  debugTraceEnabled: boolean;
  turns: TurnTrace[];
  requests: RequestTrace[];
  nextCursor?: string;
}

export type AssetRole = "background" | "object" | "avatar";
export type LibraryCollection = "system" | "shared" | "story";
export type AssetScope = { kind: "system" | "shared" } | { kind: "story"; workId: string };
export type AssetRegion = { x: number; y: number; width: number; height: number };
export type LibraryCard = {
  catalogId: string; kind: "image"; name?: string; role?: AssetRole;
  category?: string; style?: string; description?: string; tags: string[];
  mediaType: string; width: number; height: number; aspectRatio: number;
  source: "bundled" | "uploaded" | "generated"; scope: AssetScope;
  hasAnchors: boolean; imageUrl: string;
};
export type LibraryAsset = LibraryCard & { digest: string; anchors: Record<string, AssetRegion> };
type LibraryFilters = { q?: string; role?: AssetRole; category?: string; style?: string; cursor?: string };
export type GlobalLibraryQuery = LibraryFilters & { workId?: undefined; collection?: Exclude<LibraryCollection, "story"> };
export type WorkLibraryQuery = LibraryFilters & { workId: string; collection?: LibraryCollection | "available" };
export type LibraryQuery = GlobalLibraryQuery | WorkLibraryQuery;
export type LibraryPage = {
  items: LibraryCard[];
  facets: Record<"roles" | "categories" | "styles", { value: string; count: number }[]>;
  nextCursor?: string;
};
export type FrozenAssetUpload = Readonly<{ requestId: string; metadata: string; file: File; workId?: string }>;

export type GenerationFailure = "no_valid_drawing" | "attempt_failed" | "timed_out" | "registration_capacity";

export type GenerationStatus = {
  generationOperationId: string;
  destination: { kind: "shared" } | { kind: "story"; workId: string };
  outcome:
    | { state: "pending"; attempt: "active" | "inactive"; retryExhausted?: boolean; failure?: GenerationFailure }
    | { state: "committed"; asset: LibraryAsset }
    | { state: "cancelled" };
};
