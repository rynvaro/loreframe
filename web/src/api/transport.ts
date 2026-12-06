import { ApiError, TransportError, type ApiErrorBody } from "./errors";
import type { FrozenRequest } from "./request";

export type FetchFn = typeof fetch;

export class ApiTransport {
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
  async send<T>(
    frozen: FrozenRequest | null,
    method: string,
    url: string,
    body?: string | FormData,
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
    const multipart = body instanceof FormData;
    let response: Response;
    try {
      response = await this.fetchFn(url, {
        method,
        headers: multipart ? undefined : { "Content-Type": "application/json" },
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
      if (frozen || multipart) {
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
      // A close expects no body. A caller requiring a receipt
      // cannot treat 204 as success, even if it owns its multipart
      // retry identity outside this transport.
      if (frozen || opts?.validate) {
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
      if (frozen || multipart) {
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

  async get<T>(url: string): Promise<T> {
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
}
