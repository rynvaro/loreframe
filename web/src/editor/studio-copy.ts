import { useLocale } from "../application/locale";
import { zhStudio } from "./studio-zh";

export type StudioText = (source: string, values?: Record<string, string | number>) => string;
function interpolate(value: string, fields?: Record<string, string | number>): string {
  return fields ? value.replace(/\{([a-zA-Z]+)\}/g, (match, key: string) =>
    Object.hasOwn(fields, key) ? String(fields[key]) : match) : value;
}

export const englishStudioText: StudioText = interpolate;
export function useStudioText(): StudioText {
  const { locale } = useLocale();
  return (source, values) => interpolate(locale === "zh-CN" ? zhStudio[source] ?? source : source, values);
}

// Preserve typed backend codes and diagnostic details while localizing
// the author-facing action or the common status that contains an ID.
export function studioStatus(t: StudioText, source: string): string {
  const exact = t(source);
  if (exact !== source) return exact;
  for (const [pattern, key] of [
    [/^Saved as revision (\S+)\.$/, "Saved as revision {id}."],
    [/^Restored as new head revision (\S+)\.$/, "Restored as new head revision {id}."],
    [/^not a JSON number: (.+)$/, "not a JSON number: {detail}"],
    [/^expected a finite number, got (.+)$/, "expected a finite number, got {detail}"],
  ] as const) {
    const match = pattern.exec(source);
    if (match) return t(key, { id: match[1], detail: match[1] });
  }
  const typed = /^([a-z_]+): (.+)$/s.exec(source);
  if (typed && t(typed[1]) !== typed[1]) return `${t(typed[1])} (${typed[1]}): ${typed[2]}`;
  for (const prefix of ["Capabilities unavailable:", "Asset catalog unavailable:", "Stale base:",
    "Could not close the previous session:", "Could not close the play session:"]) {
    if (source.startsWith(prefix) && t(prefix) !== prefix) {
      return t(prefix) + " " + studioStatus(t, source.slice(prefix.length).trimStart());
    }
  }
  return source;
}
