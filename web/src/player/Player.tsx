import { useEffect, useState, useSyncExternalStore } from "react";
import { describeApiError, type FeedEntry, type PlayStartResult, type TracePage } from "../api";
import { playStatus, usePlayText, type PlayText } from "../application/play-copy";
import { workAssetImageURL } from "../api";
import { createViewAssetResolver, PageRenderer } from "../renderer";
import { awaitsCommitFeed, PlayerController, type PlayerAPI } from "./controller";
import "./player.css";

function eventFeedback(t: PlayText, entry: Extract<FeedEntry, { kind: "action" }>) {
  const { event } = entry;
  return [
    ...(event.notifications ?? []),
    ...(event.beforePageId !== event.afterPageId ? [t("Moved to {id}.", { id: event.afterPageId })] : []),
    ...Object.entries(event.variableChanges ?? {}).map(([key, change]) =>
      `${key}: ${JSON.stringify(change.before)} → ${JSON.stringify(change.after)}`),
  ].join(" ") || t("Action completed.");
}

function CommittedFeed({ feed }: { feed: FeedEntry[] }) {
  const t = usePlayText();
  if (feed.length === 0) return <p>{t("No committed conversation or events.")}</p>;
  return <ol className="lf-player-feed" aria-live="polite" aria-relevant="additions">
    {feed.map((entry) => {
      if (entry.kind === "action") {
        return <li className="lf-player-event" key={`event:${entry.event.sequence}:${entry.event.requestId}`}>
          <strong>{t("Game:")}</strong> {eventFeedback(t, entry)}
        </li>;
      }
      return <li className={entry.role === "user" ? "lf-player-voice lf-player-you" : "lf-player-voice"}
        key={entry.kind === "opening" ? "opening" : JSON.stringify([entry.runId, entry.messageId])}>
        <strong>{t(entry.role === "user" ? "You:" : "Character:")}</strong> {entry.text}
      </li>;
    })}
  </ol>;
}

function PlayerDiagnostics({ controller }: { controller: PlayerController }) {
  const t = usePlayText();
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
    <summary>{t("Local dialogue inspection")}</summary>
    <button type="button" className="ed-button" disabled={pending} onClick={() => void load()}>
      {t(pending ? "Loading traces…" : "Load dialogue traces")}
    </button>
    {error && <p role="alert">{playStatus(t, error)}</p>}
    {trace && <>
      {!trace.debugTraceEnabled && <p>{t("Provider request capture is disabled.")}</p>}
      {!trace.turns.length && <p>{t("No recorded dialogue turns.")}</p>}
      {trace.turns.map((turn) => <details key={turn.runId}>
        <summary>{t("Run {id} at state {seq}", { id: turn.runId, seq: turn.sequence })}</summary>
        <p>{t("Worldbook matches: {ids}", { ids: turn.matchedIds.join(", ") || t("none") })}</p>
        {turn.reasons.length > 0 && <ul>{turn.reasons.map((reason) =>
          <li key={reason.id}>{reason.id}: {t(reason.matched ? "matched" : "not matched")} ({reason.reason})</li>,
        )}</ul>}
        {turn.reasonTotal > turn.reasons.length && <p>{t("Additional reasons were not retained.")}</p>}
      </details>)}
      {trace.debugTraceEnabled && !trace.requests.length && <p>{t("No provider requests captured.")}</p>}
      {trace.requests.map((request) => <details key={`${request.runId}:${request.invocation}`}>
        <summary>{t("Outgoing request {number} for {id}", { number: request.invocation, id: request.runId })}</summary>
        {request.unavailable || request.requestBody == null
          ? <p>{t("Request body unavailable.")}</p>
          : <pre>{JSON.stringify(request.requestBody, null, 2)}</pre>}
      </details>)}
    </>}
  </details>;
}

export function Player({ client, initial }: { client: PlayerAPI; initial: PlayStartResult }) {
  const t = usePlayText();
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
  const isScene = view?.page.layout.kind === "scene";
  const lastAction = state.feed.filter((entry) => entry.kind === "action").at(-1);
  const needsRecovery = !state.closed && (state.syncRequired || state.outstanding);

  return <section className="lf-player" aria-label={t("Interactive player")}>
    {(state.error || state.running || state.serverBusy || state.closed || needsRecovery) && <div className="lf-player-status">
      {state.error && <p role="alert" className="ed-status ed-status-error">{playStatus(t, state.error)}</p>}
      {state.running && <p role="status">{t("Updating play session…")}</p>}
      {state.serverBusy && <p>{t("The session is busy. Refresh after the active operation finishes.")}</p>}
      {state.closed && <p>{t("This session is no longer available. Close this entry to start fresh.")}</p>}
      {state.outstanding && <p>{t(
        state.outstanding.phase === "not-admitted"
          ? "The server did not admit the previous request. Retry it explicitly or continue without replaying."
          : state.outstanding.phase === "capacity-refusal"
            ? "The server reported a capacity limit. Retrying the same request may return a recorded refusal."
            : state.outstanding.phase === "capacity-correlated"
              ? "The server reported a capacity limit. Refresh to check whether the reply was committed."
              : state.outstanding.phase === "receipt"
                ? "The request succeeded. Waiting to confirm it in the committed feed."
                : "The previous outcome is unknown. Checking the same request may start it if it was never admitted.",
      )}</p>}
      <div className="ed-actions">
        {needsRecovery && <button type="button" className="ed-button" disabled={state.running} onClick={() => void controller.refresh()}>{t("Refresh play session")}</button>}
        {state.outstanding && !awaitsCommitFeed(state.outstanding.phase) && !state.closed && <>
          <button type="button" className="ed-button" disabled={state.running || state.syncRequired || state.serverBusy}
            onClick={() => controller.retry()}>
            {t(state.outstanding.phase === "fenced" ? "Check the same play request" : "Retry the same play operation")}
          </button>
          {!state.syncRequired && !state.serverBusy &&
            <button type="button" className="ed-button" disabled={state.running}
              onClick={() => controller.continueWithoutReplay()}>{t("Continue without replaying")}</button>}
        </>}
      </div>
    </div>}
    {view && <div className={isScene ? "lf-player-stage lf-player-stage-scene" : "lf-player-stage lf-player-stage-chat"}>
      <div className="lf-player-page">
        <p className="lf-player-kicker">{t(isScene ? "Story scene" : "Character conversation")}</p>
        <PageRenderer
          view={view}
          text={t}
          assetResolver={createViewAssetResolver(view, (id) => workAssetImageURL(initial.workId, id))}
          onActivate={(elementId) => controller.submit({ kind: "action", elementId })}
          conversation={!isScene ? <CommittedFeed feed={state.feed} /> : undefined}
          composer={<form className="lf-player-compose" onSubmit={(event) => {
            event.preventDefault();
            controller.submit({ kind: "message", input });
          }}>
            <label>{t("Message to character")}
              <textarea rows={2} placeholder={t("Talk to the character…")}
                disabled={state.running || !!state.outstanding || state.closed} value={input}
                onChange={(event) => setInput(event.target.value)} />
            </label>
            <button className="ed-button ed-button-primary" type="submit" disabled={blocked || !input.trim()}>{t("Send to character")}</button>
          </form>}
        />
      </div>
      {isScene && <div className="lf-player-scene-journal">
        {lastAction?.kind === "action" && <p role="status" className="lf-player-feedback">{eventFeedback(t, lastAction)}</p>}
        <details><summary>{t("Conversation and game events")}</summary><CommittedFeed feed={state.feed} /></details>
      </div>}
    </div>}
    <div className="lf-player-tools">
      {state.display && <details>
        <summary>{t("Game state")}</summary>
        <p>{t("Page {page}, state {sequence}", { page: state.display.game.currentPageId, sequence: state.display.game.stateSequence })}</p>
        <dl>{Object.entries(state.display.game.values).map(([key, value]) =>
          <div key={key}><dt>{key}</dt><dd>{JSON.stringify(value)}</dd></div>,
        )}</dl>
      </details>}
      <PlayerDiagnostics controller={controller} />
    </div>
  </section>;
}
