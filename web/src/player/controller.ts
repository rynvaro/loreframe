import {
  ApiError, TransportError, describeApiError, freezeJson, newRequestId,
  type FrozenRequest, type LoreFrameClient, type PlayStartResult,
} from "../editor/api";
import { parsePageView, type PageView } from "../renderer";
import type { FeedEntry, PlayState, TracePage } from "./contracts";
import { assembleFeed, readPages } from "./feed";

export type PlayerAPI = Pick<LoreFrameClient,
  "getPlaySession" | "getPlayFeed" | "getPlayTraces" | "activatePlay" | "sendPlayMessage">;

type Intent = { kind: "action"; elementId: string } | { kind: "message"; input: string };
type Outstanding = { request: FrozenRequest; kind: Intent["kind"]; runId?: string; retryable: boolean };
interface Display {
  view: PageView;
  game: PlayState;
}

export interface PlayerSnapshot {
  display: Display | null;
  feed: FeedEntry[];
  running: boolean;
  syncRequired: boolean;
  outstanding: Outstanding | null;
  serverBusy: boolean;
  closed: boolean;
  error: string | null;
}

const closedCodes = new Set(["session_not_found", "session_expired", "session_closed"]);

function readDisplay(session: PlayStartResult, initial: PlayStartResult): Display {
  const view = parsePageView(session.view);
  const { currentPageId, stateSequence, values } = session.state;
  if (session.sessionId !== initial.sessionId || session.revisionId !== initial.revisionId ||
      session.workId !== initial.workId || session.dialogueSessionId !== initial.dialogueSessionId ||
      view.revisionId !== initial.revisionId || currentPageId !== view.page.id ||
      stateSequence !== view.stateSequence || !Number.isSafeInteger(stateSequence) ||
      typeof currentPageId !== "string" || typeof stateSequence !== "number" ||
      !values || typeof values !== "object" || Array.isArray(values)) {
    throw new Error("The server returned an inconsistent play session snapshot.");
  }
  return { view, game: { currentPageId, stateSequence, values: values as Record<string, unknown> } };
}

export class PlayerController {
  private listeners = new Set<() => void>();
  private snapshot: PlayerSnapshot;
  private started = false;

  constructor(private readonly api: PlayerAPI, private readonly initial: PlayStartResult) {
    let display: Display | null = null;
    try { display = readDisplay(initial, initial); } catch { /* Refresh can recover a bad entry snapshot. */ }
    this.snapshot = {
      display, feed: [], running: false, syncRequired: true, outstanding: null,
      serverBusy: false, closed: false, error: null,
    };
  }

  readonly getSnapshot = () => this.snapshot;
  readonly subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  private update(patch: Partial<PlayerSnapshot>) {
    this.snapshot = { ...this.snapshot, ...patch };
    this.listeners.forEach((listener) => listener());
  }

  start() {
    if (this.started) return;
    this.started = true;
    void this.refresh();
  }

  private readError(error: unknown) {
    if (error instanceof ApiError && closedCodes.has(error.code)) {
      this.update({ closed: true, outstanding: null });
    }
    this.update({ syncRequired: true, error: describeApiError(error) });
  }

  private async reconcile() {
    const id = this.initial.sessionId;
    const before = await this.api.getPlaySession(id);
    const display = readDisplay(before, this.initial);
    if (before.busy) {
      this.update({ serverBusy: true, syncRequired: true });
      return;
    }
    const feed = assembleFeed(await readPages((cursor) => this.api.getPlayFeed(id, cursor)));
    const after = await this.api.getPlaySession(id);
    readDisplay(after, this.initial);
    if (after.busy || after.eventCount !== before.eventCount ||
        after.turnCount !== before.turnCount || after.state.stateSequence !== display.game.stateSequence) {
      this.update({ serverBusy: after.busy, syncRequired: true });
      return;
    }
    const outstanding = this.snapshot.outstanding;
    const committed = outstanding && feed.some((entry) =>
      (outstanding.kind === "action" && entry.kind === "action" && entry.event.requestId === outstanding.request.requestId) ||
      (outstanding.kind === "message" && entry.kind === "message" && entry.role === "assistant" &&
        outstanding.runId !== undefined && entry.runId === outstanding.runId));
    this.update({
      display, feed, serverBusy: false, syncRequired: false,
      ...(committed ? { outstanding: null, error: null } : {}),
    });
  }

  async refresh() {
    if (this.snapshot.running || this.snapshot.closed) return;
    this.update({ running: true, error: null });
    try { await this.reconcile(); }
    catch (error) { this.readError(error); }
    finally { this.update({ running: false }); }
  }

  submit(intent: Intent): boolean {
    const { display, running, syncRequired, outstanding, serverBusy, closed } = this.snapshot;
    if (!display || running || syncRequired || outstanding || serverBusy || closed) return false;
    const requestId = newRequestId();
    const expectedStateSequence = display.game.stateSequence;
    const scope = `/api/play-sessions/${encodeURIComponent(this.initial.sessionId)}`;
    let request: FrozenRequest;
    if (intent.kind === "action") {
      if (!display.view.page.elements.some((e) => e.id === intent.elementId &&
        (e.kind === "button" || e.kind === "hotspot") && e.visible && e.enabled)) return false;
      request = freezeJson("POST", `${scope}/actions`, requestId, {
        requestId, expectedStateSequence, pageId: display.game.currentPageId, elementId: intent.elementId,
      });
    } else {
      if (!intent.input.trim() || display.view.page.layout.kind !== "chat") return false;
      request = freezeJson("POST", `${scope}/messages`, requestId, {
        requestId, expectedStateSequence, input: intent.input,
      });
    }
    void this.execute({ request, kind: intent.kind, retryable: true }, false);
    return true;
  }

  retry() {
    const { outstanding, running, syncRequired, serverBusy, closed } = this.snapshot;
    if (!outstanding?.retryable || running || syncRequired || serverBusy || closed) return;
    void this.execute(outstanding, true);
  }

  continueWithoutReplay() {
    const { outstanding, running, syncRequired, serverBusy, closed } = this.snapshot;
    if (outstanding && !running && !syncRequired && !serverBusy && !closed) {
      this.update({ outstanding: null, error: null });
    }
  }

  private async execute(operation: Outstanding, retry: boolean) {
    this.update({ running: true, syncRequired: true, error: null });
    let diagnostic: string | null = null;
    let failedRun: string | undefined;
    let failureCode: string | undefined;
    try {
      // Results are receipts, not the current page or conversation.
      if (operation.kind === "action") {
        await this.api.activatePlay(operation.request);
        this.update({ outstanding: { ...operation, retryable: false } });
      } else {
        const receipt = await this.api.sendPlayMessage(operation.request);
        const runId = receipt.runId ?? receipt.reply.runId;
        this.update({ outstanding: { ...operation, retryable: false, runId } });
      }
    } catch (error) {
      diagnostic = describeApiError(error);
      if (error instanceof ApiError) {
        failureCode = error.code;
        const runRef = error.context.runRef as { runId?: unknown } | undefined;
        failedRun = typeof runRef?.runId === "string" ? runRef.runId : undefined;
      }
      if (error instanceof TransportError) {
        this.update({ outstanding: operation });
      } else if (failureCode === "outcome_unavailable") {
        // Inspect can reconcile the fenced outcome, but it never authorizes
        // a fresh request. A Run reported by this error may be foreign.
        this.update({ outstanding: { ...operation, retryable: false } });
      } else if (retry && failureCode === "busy") {
        this.update({ outstanding: operation });
      } else {
        this.update({ outstanding: null, closed: !!failureCode && closedCodes.has(failureCode) });
      }
    }
    try {
      if (!this.snapshot.closed) await this.reconcile();
      const recoveredReply = failedRun && failureCode === "capacity_exceeded" &&
        this.snapshot.feed.some((entry) => entry.kind === "message" &&
          entry.role === "assistant" && entry.runId === failedRun);
      if (recoveredReply) diagnostic = null;
      if (this.snapshot.outstanding && !diagnostic) diagnostic = "The operation outcome is not confirmed.";
      if (diagnostic && !(this.snapshot.outstanding === null && operation.kind === "action" &&
          this.snapshot.feed.some((entry) => entry.kind === "action" && entry.event.requestId === operation.request.requestId))) {
        this.update({ error: diagnostic });
      }
    } catch (error) {
      this.readError(error);
      if (diagnostic) this.update({ error: `${diagnostic} Refresh failed: ${describeApiError(error)}` });
    } finally {
      this.update({ running: false });
    }
  }

  async inspect(): Promise<TracePage> {
    const pages = await readPages((cursor) => this.api.getPlayTraces(this.initial.sessionId, cursor));
    const first = pages[0];
    if (pages.some((page) => page.sessionId !== this.initial.sessionId ||
      page.debugTraceEnabled !== first.debugTraceEnabled)) {
      throw new Error("The server returned traces for a different dialogue session.");
    }
    const turns = new Map(pages.flatMap((page) => page.turns ?? []).map((turn) => [turn.runId, turn]));
    const requests = new Map(pages.flatMap((page) => page.requests ?? []).map((request) =>
      [`${request.runId}:${request.invocation}`, request]));
    return {
      sessionId: first.sessionId, debugTraceEnabled: first.debugTraceEnabled,
      turns: [...turns.values()], requests: first.debugTraceEnabled ? [...requests.values()] : [],
    };
  }
}
