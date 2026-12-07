import { useCallback } from "react";
import { useLocale } from "../application/locale";
import type { HeadOperation } from "./domain/head-operation";
import { zhStudio } from "./studio-zh";

export type StudioText = (source: string, values?: Record<string, string | number>) => string;
function interpolate(value: string, fields?: Record<string, string | number>): string {
  return fields ? value.replace(/\{([a-zA-Z]+)\}/g, (match, key: string) =>
    Object.hasOwn(fields, key) ? String(fields[key]) : match) : value;
}

export const englishStudioText: StudioText = interpolate;
export function useStudioText(): StudioText {
  const { locale } = useLocale();
  return useCallback<StudioText>((source, values) =>
    interpolate(locale === "zh-CN" && Object.hasOwn(zhStudio, source) ? zhStudio[source] : source, values), [locale]);
}

export function studioOperation(t: StudioText, op: HeadOperation): string {
  switch (op.kind) {
    case "save": return t("save for work {work} (base {id})", { work: op.workId, id: op.baseRevisionId });
    case "restore": return t("restore of {id} in work {work}", { id: op.targetRevisionId, work: op.workId });
    case "apply": return t("apply for proposal {id}", { id: op.proposalId });
    case "reject": return t("reject for proposal {id}", { id: op.proposalId });
  }
}

export function proposalLifecycleLabel(status: string, t: StudioText): string {
  switch (status) {
    case "pending": return t("Pending approval");
    case "applied": return t("Applied");
    case "rejected": return t("Rejected");
    case "conflicted": return t("Conflicted");
    default: return t("Status unavailable");
  }
}

// Only an uncomplicated, acknowledged revision write belongs in the
// transient toolbar. Head changes, read failures and other notices stay inline.
export function revisionReceiptLabel(notice: string): string | null {
  if (/^Saved as revision \S+\.$/.test(notice)) return "Changes saved";
  if (/^Proposal applied as revision \S+\.$/.test(notice)) return "Proposal applied";
  if (/^Restored as new head revision \S+\.$/.test(notice)) return "Version restored";
  return null;
}

type Values = Record<string, string>;
type Template = [RegExp, string, (match: RegExpExecArray, t: StudioText) => Values];
const id = (match: RegExpExecArray): Values => ({ id: match[1] });
const detail = (match: RegExpExecArray): Values => ({ detail: match[1] });
const versions = (match: RegExpExecArray): Values => ({ id: match[1], head: match[2] });

// Only application-authored templates are translated here. Inserted values,
// including raw JSON and diagnostics, are not interpreted as copy keys.
const templates: readonly Template[] = [
  [/^Saved as revision (\S+)\.$/, "Saved as revision {id}.", id],
  [/^Restored as new head revision (\S+)\.$/, "Restored as new head revision {id}.", id],
  [/^Proposal applied as revision (\S+)\.$/, "Proposal applied as revision {id}.", id],
  [/^Reloaded head (\S+)\.$/, "Reloaded head {id}.", id],
  [/^Saved as revision (\S+); the head has since advanced to (\S+)\.$/, "Saved as revision {id}; the head has since advanced to {head}.", versions],
  [/^Saved as revision (\S+), but the head has since advanced to (\S+); the requested follow-up did not run\. Reload the head and try it again\.$/, "Saved as revision {id}, but the head has since advanced to {head}; the requested follow-up did not run. Reload the head and try it again.", versions],
  [/^Proposal applied as revision (\S+); the head is now (\S+)\.$/, "Proposal applied as revision {id}; the head is now {head}.", versions],
  [/^Restored as new head revision (\S+); the head is now (\S+)\.$/, "Restored as new head revision {id}; the head is now {head}.", versions],
  [/^The current head is (\S+); your edits are still based on (\S+)\. Discard the buffer to work from the new head\.$/, "The current head is {id}; your edits are still based on {head}. Discard the buffer to work from the new head.", versions],
  [/^Closed the (creator|play) session (\S+)\.$/, "Closed the {kind} session {id}.", (m, t) => ({ kind: t(m[1]), id: m[2] })],
  [/^not a JSON number: (.+)$/s, "not a JSON number: {detail}", detail],
  [/^not valid JSON: (.+)$/s, "not valid JSON: {detail}", detail],
  [/^expected a finite number, got (.+)$/s, "expected a finite number, got {detail}", detail],
  [/^expected a safe integer, got (.+)$/s, "expected a safe integer, got {detail}", detail],
  [/^expected a boolean, got (.+)$/s, "expected a boolean, got {detail}", detail],
  [/^expected a string, got (.+)$/s, "expected a string, got {detail}", detail],
  [/^expected (boolean|string), got a number$/, "expected {kind}, got a number", (m, t) => ({ kind: t(m[1]) })],
  [/^expected a scalar (boolean|string|number|integer|value), got (.+)$/s, "expected a scalar {kind}, got {detail}",
    (m, t) => ({ kind: t(m[1]), detail: m[2] })],
];

export function studioStatus(t: StudioText, source: string): string {
  if (t === englishStudioText) return source;
  const exact = t(source);
  if (exact !== source) return exact;
  for (const [pattern, key, values] of templates) {
    const match = pattern.exec(source);
    if (match) return t(key, values(match, t));
  }
  for (const prefix of ["Saved as revision", "Proposal applied as revision", "Restored as new head revision"]) {
    const start = prefix + " ";
    const marker = ", but the head could not be reloaded: ";
    const end = ". The revision is committed; reload the head to see it.";
    if (!source.startsWith(start)) continue;
    const markerAt = source.indexOf(marker, start.length);
    const endAt = source.lastIndexOf(end);
    if (markerAt < 0 || endAt <= markerAt) continue;
    const revision = source.slice(start.length, markerAt);
    if (!/^\S+$/.test(revision)) continue;
    const raw = source.slice(markerAt + marker.length, endAt);
    const tail = source.slice(endAt + end.length);
    return t(prefix + " {id}, but the head could not be reloaded: {detail}. The revision is committed; reload the head to see it.", {
      id: revision, detail: studioStatus(t, raw),
    }) + (tail === " The requested follow-up did not run." ? t(tail) : tail);
  }
  const operation = /^(?:save for work (\S+) \(base (\S+)\)|restore of (\S+) in work (\S+)|(apply|reject) for proposal (\S+))$/.exec(source);
  if (operation) {
    if (operation[1]) return t("save for work {work} (base {id})", { work: operation[1], id: operation[2] });
    if (operation[3]) return t("restore of {id} in work {work}", { work: operation[4], id: operation[3] });
    return t(operation[5] + " for proposal {id}", { id: operation[6] });
  }
  const lost = /^The (.+) response was lost\. Retry the same (save|restore|apply|reject) or abandon it before (saving again|starting another action|discarding the buffer|leaving this work|reloading the head)\.$/.exec(source);
  if (lost) return t("The {operation} response was lost. Retry the same {kind} or abandon it before {action}.", {
    operation: studioStatus(t, lost[1]), kind: t(lost[2]), action: t(lost[3]),
  });
  const abandoned = /^Abandoned the (.+) request\. The server may have committed it; reload the head to reconcile\.$/.exec(source);
  if (abandoned) return t("Abandoned the {operation} request. The server may have committed it; reload the head to reconcile.", {
    operation: studioStatus(t, abandoned[1]),
  });
  const typed = /^([a-z_]+): (.+)$/s.exec(source);
  if (typed && t(typed[1]) !== typed[1]) return `${t(typed[1])} (${typed[1]}): ${typed[2]}`;
  for (const prefix of ["Capabilities unavailable:", "Asset catalog unavailable:", "Stale base:",
    "Could not close the previous session:", "Could not close the play session:", "Already terminal:"]) {
    if (source.startsWith(prefix) && t(prefix) !== prefix) {
      return t(prefix) + " " + studioStatus(t, source.slice(prefix.length).trimStart());
    }
  }
  return source;
}
