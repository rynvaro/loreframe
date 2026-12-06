/**
 * One frozen mutating request: a stable requestId and the exact body
 * text to send. Build it once per logical request and reuse the same
 * object for an uncertain retry; never rebuild it from parsed values.
 */
export interface FrozenRequest {
  requestId: string;
  method: "POST" | "PUT" | "DELETE";
  url: string;
  /** Exact JSON body text, or "" for an empty-body POST. */
  body: string;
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
  method: "POST" | "PUT" | "DELETE",
  url: string,
  requestId: string,
  payload: unknown,
): FrozenRequest {
  return { requestId, method, url, body: JSON.stringify(payload) };
}

/** Freeze an already-built exact body text (raw-number preserving). */
export function freezeRaw(
  method: "POST" | "PUT" | "DELETE",
  url: string,
  requestId: string,
  body: string,
): FrozenRequest {
  return { requestId, method, url, body };
}
