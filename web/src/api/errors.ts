import type { FrozenRequest } from "./request";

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
