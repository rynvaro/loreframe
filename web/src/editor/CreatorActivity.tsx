import { Activity, X } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { useStudioText, type StudioText } from "./studio-copy";

import type { CreatorActivityTarget } from "./creator-conversation";

const kinds = new Set(["turn.started", "model.started", "model.completed", "tool.started",
  "tool.completed", "tool.failed", "activity.incomplete", "turn.completed", "proposal.saved",
  "turn.failed", "turn.unavailable"]);
const terminal = new Set(["turn.completed", "proposal.saved", "turn.failed"]);
const toolLabels: Readonly<Record<string, string>> = {
  list_resources: "List story resources", read_resource: "Read story resource",
  search_assets: "Search assets", propose_changes: "Validate proposal",
};
type ActivityRow = { sequence: number; kind: string; tool?: string };
type Feed = { target: CreatorActivityTarget; rows: ActivityRow[]; status: "connecting" | "live" | "interrupted" | "complete" | "incomplete" };

function eventLabel(row: ActivityRow, t: StudioText): string {
  const tool = t(row.tool && Object.hasOwn(toolLabels, row.tool) ? toolLabels[row.tool] : "Tool call");
  switch (row.kind) {
    case "turn.started": return t("Creator run started");
    case "model.started": return t("Model is responding");
    case "model.completed": return t("Model step finished");
    case "tool.started": return t("Calling: {tool}", { tool });
    case "tool.completed": return t("Finished: {tool}", { tool });
    case "tool.failed": return t("Failed: {tool}", { tool });
    case "activity.incomplete": return t("Some activity events are unavailable.");
    case "proposal.saved": return t("Proposal saved for review");
    case "turn.completed": return t("Creator run finished");
    case "turn.failed": return t("Creator run did not succeed");
    default: return t("Creator outcome could not yet be confirmed");
  }
}

export function CreatorActivity({ target, pending }: { target: CreatorActivityTarget | null; pending: boolean }) {
  const t = useStudioText();
  const id = useId();
  const toggle = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLOListElement>(null);
  const follow = useRef(true);
  const [open, setOpen] = useState(false);
  const [feed, setFeed] = useState<Feed>();
  const connection = useRef<EventSource | undefined>(undefined);
  const current = feed?.target === target ? feed : undefined;

  useEffect(() => {
    if (!target || typeof EventSource === "undefined") return;
    const url = `/api/creator-sessions/${encodeURIComponent(target.sessionId)}/activity?` +
      new URLSearchParams({ requestId: target.requestId });
    const source = new EventSource(url);
    connection.current = source;
    setFeed({ target, rows: [], status: "connecting" });
    const update = (fn: (old: Feed) => Feed) => {
      if (connection.current === source) setFeed(old => old?.target === target ? fn(old) : old);
    };
    source.onopen = () => update(old => ({ ...old, status: "live" }));
    source.onerror = () => update(old => old.status === "complete" ? old :
      { ...old, status: source.readyState === EventSource.CLOSED ? "incomplete" : "interrupted" });
    source.addEventListener("activity-end", () => {
      source.close();
      update(old => old.status === "complete" ? old : { ...old, status: "incomplete" });
    });
    source.addEventListener("activity", (event: MessageEvent<string>) => {
      let row: ActivityRow;
      try { row = JSON.parse(event.data); } catch { return; }
      if (!row || !kinds.has(row.kind) || (row.tool !== undefined && typeof row.tool !== "string") || !Number.isInteger(row.sequence) || row.sequence < 1 || row.sequence > 256) return;
      const done = terminal.has(row.kind);
      update(old => row.sequence <= (old.rows.at(-1)?.sequence ?? 0) ? old :
        { ...old, rows: [...old.rows, row], status: done ? "complete" : "live" });
      if (done) source.close();
    });
    return () => {
      connection.current = undefined;
      source.close();
    };
  }, [target]);

  useEffect(() => {
    const source = connection.current;
    if (pending || !source) return;
    // The POST is authoritative. Leave a brief window to receive any
    // final observation, then stop reconnecting even if none exists (replay).
    const timer = window.setTimeout(() => {
      if (connection.current !== source) return;
      source.close();
      setFeed(old => old?.target === target && old.status !== "complete" ? { ...old, status: "incomplete" } : old);
    }, 2000);
    return () => window.clearTimeout(timer);
  }, [pending, target]);

  useLayoutEffect(() => {
    follow.current = true;
  }, [target, open]);
  useLayoutEffect(() => {
    const el = list.current;
    if (el && follow.current) el.scrollTop = el.scrollHeight;
  }, [target, open, current?.rows.length]);

  function collapse() {
    setOpen(false);
    toggle.current?.focus();
  }

  return <div className="studio-run-activity">
    {open && <section className="studio-run-events" id={id} aria-label={t("Run activity")}
      onKeyDown={ev => { if (ev.key === "Escape") { ev.stopPropagation(); collapse(); } }}>
      <header><h3>{t("Run activity")}</h3>
        <button type="button" className="ed-button" aria-label={t("Close run activity")} onClick={collapse}><X size={15} /></button>
      </header>
      {current?.status === "interrupted" && <p className="ed-status" role="status">{t("Activity connection interrupted. The creator request is unchanged.")}</p>}
      {current?.status === "incomplete" && <p className="ed-status" role="status">{t("Activity ended without a confirmed result. See the chat for the request outcome.")}</p>}
      {(!current?.rows.length) ? (current?.status === "incomplete" ? null :
        <p className="ed-status">{t(pending ? "Waiting for activity…" : "No activity for this turn.")}</p>)
        : <ol aria-label={t("Run timeline")} tabIndex={0} ref={list} onScroll={event => {
            const el = event.currentTarget;
            follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 24;
          }}>
          {current.rows.map(row => <li key={row.sequence} data-activity-kind={row.kind}>
            <span>{eventLabel(row, t)}</span>
            {row.tool && Object.hasOwn(toolLabels, row.tool) && <code>{row.tool}</code>}
          </li>)}
        </ol>}
    </section>}
    <button type="button" className="ed-button studio-run-toggle" ref={toggle}
      aria-expanded={open} aria-controls={open ? id : undefined} aria-label={t("Run activity")}
      title={t("Run activity")} onClick={() => setOpen(value => !value)}>
      <Activity size={17} aria-hidden="true" />
      <span>{t("Run activity")}</span>
      {pending && <i aria-hidden="true" />}
    </button>
  </div>;
}
