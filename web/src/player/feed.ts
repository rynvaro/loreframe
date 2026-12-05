import type { FeedEntry, FeedPage } from "./contracts";

export async function readPages<T extends { nextCursor?: string }>(
  load: (cursor?: string) => Promise<T>,
): Promise<T[]> {
  const pages: T[] = [];
  const cursors = new Set<string>();
  let cursor: string | undefined;
  do {
    const page = await load(cursor);
    pages.push(page);
    cursor = page.nextCursor;
    if (cursor && (cursors.has(cursor) || pages.length >= 512)) {
      throw new Error("The server returned invalid pagination.");
    }
    if (cursor) cursors.add(cursor);
  } while (cursor);
  return pages;
}

// Use the server's order and identities, not the game state sequence, to
// distinguish turns. Only publish whole messages after all pages arrive.
export function assembleFeed(pages: FeedPage[]): FeedEntry[] {
  const ordered = new Map<string, FeedEntry>();
  const chunks = new Map<string, Map<number, string>>();
  for (const raw of pages.flatMap((page) => page.entries)) {
    if (raw.kind === "opening") {
      if (!ordered.has("opening")) ordered.set("opening", raw);
      continue;
    }
    if (raw.kind === "action") {
      const key = `action:${raw.event.sequence}:${raw.event.requestId}`;
      if (!ordered.has(key)) ordered.set(key, raw);
      continue;
    }
    // Axiom message IDs are scoped to their Run.
    const key = JSON.stringify([raw.runId, raw.messageId]);
    const first = ordered.get(key);
    const index = raw.chunkIndex ?? 0;
    const total = raw.chunkTotal || 1;
    if (!raw.messageId || !raw.runId || !Number.isSafeInteger(index) ||
        !Number.isSafeInteger(total) || index < 0 || index >= total ||
        (first && (first.kind !== "message" || first.runId !== raw.runId ||
          first.role !== raw.role || first.sequence !== raw.sequence ||
          (first.chunkTotal || 1) !== total))) {
      throw new Error("The committed feed contains inconsistent message chunks.");
    }
    if (!first) ordered.set(key, raw);
    const parts = chunks.get(key) ?? new Map<number, string>();
    if (parts.has(index) && parts.get(index) !== raw.text) {
      throw new Error("The committed feed contains conflicting message chunks.");
    }
    parts.set(index, raw.text);
    chunks.set(key, parts);
  }
  return [...ordered].map(([key, entry]) => {
    if (entry.kind !== "message") return entry;
    const parts = chunks.get(key)!;
    const total = entry.chunkTotal || 1;
    if (parts.size !== total) throw new Error("A committed message is missing chunks.");
    return { ...entry, text: Array.from({ length: total }, (_, index) => parts.get(index)).join(""), chunkIndex: undefined, chunkTotal: undefined };
  });
}
