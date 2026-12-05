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
