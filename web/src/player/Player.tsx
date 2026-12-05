import { useEffect, useState, useSyncExternalStore } from "react";
import { describeApiError, type PlayStartResult } from "../editor/api";
import { createViewAssetResolver, PageRenderer } from "../renderer";
import { awaitsCommitFeed, PlayerController, type PlayerAPI } from "./controller";
import type { FeedEntry, TracePage } from "./contracts";
import "./player.css";

function eventFeedback(entry: Extract<FeedEntry, { kind: "action" }>) {
  const { event } = entry;
  return [
    ...(event.notifications ?? []),
    ...(event.beforePageId !== event.afterPageId ? [`Moved to ${event.afterPageId}.`] : []),
    ...Object.entries(event.variableChanges ?? {}).map(([key, change]) =>
      `${key}: ${JSON.stringify(change.before)} → ${JSON.stringify(change.after)}`),
  ].join(" ") || "Action completed.";
}

function CommittedFeed({ feed }: { feed: FeedEntry[] }) {
  if (feed.length === 0) return <p>No committed conversation or events.</p>;
  return <ol className="lf-player-feed">
    {feed.map((entry) => {
      if (entry.kind === "action") {
        return <li key={`event:${entry.event.sequence}:${entry.event.requestId}`}>
          <strong>Game:</strong> {eventFeedback(entry)}
        </li>;
      }
      return <li key={entry.kind === "opening" ? "opening" : JSON.stringify([entry.runId, entry.messageId])}>
        <strong>{entry.role === "user" ? "You:" : "Character:"}</strong> {entry.text}
      </li>;
    })}
  </ol>;
}

function PlayerDiagnostics({ controller }: { controller: PlayerController }) {
  const [trace, setTrace] = useState<TracePage | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function load() {
    setPending(true);
    setError(null);
    setTrace(null);
    try { setTrace(await controller.inspect()); }
    catch (failure) { setError(describeApiError(failure)); }
    finally { setPending(false); }
  }

  return <details className="lf-player-inspection">
    <summary>Local dialogue inspection</summary>
    <button type="button" className="ed-button" disabled={pending} onClick={() => void load()}>
      {pending ? "Loading traces…" : "Load dialogue traces"}
    </button>
    {error && <p role="alert">{error}</p>}
    {trace && <>
      {!trace.debugTraceEnabled && <p>Provider request capture is disabled.</p>}
      {!trace.turns.length && <p>No recorded dialogue turns.</p>}
      {trace.turns.map((turn) => <details key={turn.runId}>
        <summary>Run {turn.runId} at state {turn.sequence}</summary>
        <p>Worldbook matches: {turn.matchedIds.join(", ") || "none"}</p>
        {turn.reasons.length > 0 && <ul>{turn.reasons.map((reason) =>
          <li key={reason.id}>{reason.id}: {reason.matched ? "matched" : "not matched"} ({reason.reason})</li>,
        )}</ul>}
        {turn.reasonTotal > turn.reasons.length && <p>Additional reasons were not retained.</p>}
      </details>)}
      {trace.debugTraceEnabled && !trace.requests.length && <p>No provider requests captured.</p>}
      {trace.requests.map((request) => <details key={`${request.runId}:${request.invocation}`}>
        <summary>Outgoing request {request.invocation} for {request.runId}</summary>
        {request.unavailable || request.requestBody == null
          ? <p>Request body unavailable.</p>
          : <pre>{JSON.stringify(request.requestBody, null, 2)}</pre>}
      </details>)}
    </>}
  </details>;
}

export function Player({ client, initial }: { client: PlayerAPI; initial: PlayStartResult }) {
  const [controller] = useState(() => new PlayerController(client, initial));
  const state = useSyncExternalStore(controller.subscribe, controller.getSnapshot);
  const [input, setInput] = useState("");
  useEffect(() => controller.start(), [controller]);
  const committedInput = state.committedInput;
  useEffect(() => {
    if (committedInput) setInput((text) => text === committedInput.text ? "" : text);
  }, [committedInput]);

  const blocked = state.running || state.syncRequired || state.serverBusy || state.closed || !!state.outstanding;
  const committed = state.display?.view;
  const view = committed && blocked ? {
    ...committed,
    page: { ...committed.page, elements: committed.page.elements.map((element) =>
      element.kind === "button" || element.kind === "hotspot" ? { ...element, enabled: false } : element) },
  } : committed;
  const conversation = <CommittedFeed feed={state.feed} />;
  const lastAction = state.feed.filter((entry) => entry.kind === "action").at(-1);
  return <section className="lf-player" aria-label="Interactive player">
    {state.error && <p role="alert" className="ed-status ed-status-error">{state.error}</p>}
    {state.running && <p role="status">Updating play session…</p>}
    {state.serverBusy && <p>The session is busy. Refresh after the active operation finishes.</p>}
    {state.closed && <p>This session is no longer available. Close this entry to start fresh.</p>}
    {state.outstanding && <p>
      {state.outstanding.phase === "not-admitted"
        ? "The server did not admit the previous request. Retry it explicitly or continue without replaying."
        : state.outstanding.phase === "capacity-refusal"
          ? "The server reported a capacity limit. Retrying the same request may return a recorded refusal."
          : state.outstanding.phase === "capacity-correlated"
            ? "The server reported a capacity limit. Refresh to check whether the reply was committed."
            : state.outstanding.phase === "receipt"
              ? "The request succeeded. Waiting to confirm it in the committed feed."
              : "The previous outcome is unknown. Checking the same request may start it if it was never admitted."}
    </p>}
    {(state.syncRequired || state.outstanding) && !state.closed && (
      <button type="button" className="ed-button" disabled={state.running} onClick={() => void controller.refresh()}>Refresh play session</button>
    )}
    {state.outstanding && !awaitsCommitFeed(state.outstanding.phase) && !state.closed && (
      <button type="button" className="ed-button" disabled={state.running || state.syncRequired || state.serverBusy}
        onClick={() => controller.retry()}>
        {state.outstanding.phase === "fenced" ? "Check the same play request" : "Retry the same play operation"}
      </button>
    )}
    {state.outstanding && !awaitsCommitFeed(state.outstanding.phase) && !state.closed && !state.syncRequired && !state.serverBusy && (
      <button type="button" className="ed-button" disabled={state.running}
        onClick={() => controller.continueWithoutReplay()}>Continue without replaying</button>
    )}
    {view && <PageRenderer
      view={view}
      assetResolver={createViewAssetResolver(view, (id) => `/api/assets/${encodeURIComponent(id)}`)}
      onActivate={(elementId) => controller.submit({ kind: "action", elementId })}
      conversation={conversation}
      composer={<form className="lf-player-compose" onSubmit={(event) => {
        event.preventDefault();
        controller.submit({ kind: "message", input });
      }}>
        <label>Message to character
          <textarea rows={2} disabled={state.running || !!state.outstanding || state.closed} value={input} onChange={(event) => setInput(event.target.value)} />
        </label>
        <button className="ed-button" type="submit" disabled={blocked || !input.trim()}>Send to character</button>
      </form>}
    />}
    {view?.page.layout.kind === "scene" && <>
      {lastAction?.kind === "action" && <p role="status">{eventFeedback(lastAction)}</p>}
      <details><summary>Conversation and game events</summary>{conversation}</details>
    </>}
    {state.display && <details>
      <summary>Game state</summary>
      <p>Page {state.display.game.currentPageId}, state {state.display.game.stateSequence}</p>
      <dl>{Object.entries(state.display.game.values).map(([key, value]) =>
        <div key={key}><dt>{key}</dt><dd>{JSON.stringify(value)}</dd></div>,
      )}</dl>
    </details>}
    <PlayerDiagnostics controller={controller} />
  </section>;
}
