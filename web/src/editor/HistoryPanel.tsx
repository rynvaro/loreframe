// Revision history and restoration (D5 section 9, D7 section 3).
// Every committed save or applied proposal is an independently
// playable revision. Restoring an older snapshot creates a new
// revision with the current head as parent; it never mutates a
// historical revision or moves the head backwards. A stale restore
// is rejected without silently rebasing; the dirty buffer is kept.
//
// The restore is built against an explicitly resolved base (the
// dirty-guard continuation's saved base, or the head when clean),
// never a pre-save head captured before the guard ran. A lost
// restore response keeps its frozen request for an explicit retry;
// ordinary restores are blocked until it is replayed or
// deliberately abandoned.

import { useEffect, useState } from "react";
import {
  ApiError,
  describeApiError,
  freezeRestore,
  LoreFrameClient,
  TransportError,
  type FrozenRequest,
  type RevisionDetail,
  type RevisionSummary,
} from "./api";

export interface HistoryPanelProps {
  client: LoreFrameClient;
  workId: string;
  /** The workbench generation this panel was rendered under; a restore captures it when it starts. */
  generation: number;
  headRevisionId: string;
  dirty: boolean;
  /** Require save/discard before restoring (the restore pins the head). */
  onDirtyGuard: (proceed: (baseRevisionId: string) => void) => void;
  onPreviewRevision: (revisionId: string) => void;
  onPlayRevision: (revisionId: string) => void;
  /** The generation and work are the ones captured when the restore started. */
  onRestored: (gen: number, workId: string, revisionId: string, token: object) => void;
  /** True while another head-changing operation holds the exclusive admission token. */
  busy: boolean;
  /**
   * Exclusive admission for a head-changing operation: returns
   * the token when the gate is free, null when another operation
   * owns it (a refusal, not a queue).
   */
  onAcquireMutation: () => object | null;
  /** Release a token acquired here; drops only that exact token. */
  onReleaseMutation: (token: object) => void;
}

const LIST_PAGE_SIZE = 20;

export function HistoryPanel({
  client,
  workId,
  generation,
  headRevisionId,
  dirty,
  onDirtyGuard,
  onPreviewRevision,
  onPlayRevision,
  onRestored,
  busy,
  onAcquireMutation,
  onReleaseMutation,
}: HistoryPanelProps) {
  const [revisions, setRevisions] = useState<RevisionSummary[]>([]);
  const [revisionsCursor, setRevisionsCursor] = useState<string | undefined>(undefined);
  const [revisionsHasMore, setRevisionsHasMore] = useState(false);
  const [selected, setSelected] = useState<RevisionDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [lostFrozen, setLostFrozen] = useState<FrozenRequest | null>(null);
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    client
      .listRevisions(workId, LIST_PAGE_SIZE)
      .then((page) => {
        if (!cancelled) {
          setRevisions(page.items);
          setRevisionsCursor(page.nextCursor);
          setRevisionsHasMore(Boolean(page.nextCursor));
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setError(describeApiError(err));
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [client, workId, headRevisionId]);

  const loadMoreRevisions = async () => {
    if (!revisionsCursor) return;
    setLoading(true);
    try {
      const page = await client.listRevisions(workId, LIST_PAGE_SIZE, revisionsCursor);
      setRevisions((prev) => [...prev, ...page.items]);
      setRevisionsCursor(page.nextCursor);
      setRevisionsHasMore(Boolean(page.nextCursor));
    } catch (err) {
      setError(describeApiError(err));
    } finally {
      setLoading(false);
    }
  };

  const inspect = async (revisionId: string) => {
    setError(null);
    try {
      setSelected(await client.getRevision(workId, revisionId));
    } catch (err) {
      setError(describeApiError(err));
    }
  };

  const restore = async (frozen?: FrozenRequest, baseRevisionId?: string) => {
    if (!selected) return;
    // Bind the operation at its start: the generation and work
    // captured here travel with the restored callback, so a late
    // response cannot write into a newer session. Exclusive
    // admission first: a second head mutation cannot start while
    // one is in flight, including the clean path (which used to
    // call restore directly, bypassing the dirty guard) and the
    // lost-restore retry. The buttons are disabled while busy;
    // this synchronous refusal is the backstop.
    const token = onAcquireMutation();
    if (!token) {
      setError(
        "A save, apply or restore is still in progress; wait for it to finish before starting another action.",
      );
      return;
    }
    const gen = generation;
    const wid = workId;
    // The token is handed to the parent's follow-up head refresh
    // when the restore lands; only then must this finally skip
    // releasing it.
    let handedOff = false;
    setPending(true);
    setError(null);
    setNotice(null);
    const request =
      frozen ??
      freezeRestore(workId, baseRevisionId ?? headRevisionId, selected.revisionId);
    try {
      const result = await client.restoreRevision(workId, request);
      setLostFrozen(null);
      handedOff = true;
      onRestored(gen, wid, result.revisionId, token);
    } catch (err) {
      if (err instanceof TransportError) {
        setLostFrozen(request);
        setError(
          "The restore response was lost. Retry with the same request to replay the committed revision.",
        );
      } else if (err instanceof ApiError && err.code === "stale_revision") {
        // Definitive: the request is spent, not lost.
        setLostFrozen(null);
        setError(
          `Stale base: ${describeApiError(err)} The head moved; reload the work and reconcile explicitly. The dirty buffer is kept.`,
        );
      } else {
        setLostFrozen(null);
        setError(describeApiError(err));
      }
    } finally {
      if (!handedOff) onReleaseMutation(token);
      setPending(false);
    }
  };

  const requestRestore = () => {
    if (lostFrozen) return;
    if (dirty) {
      onDirtyGuard((base) => void restore(undefined, base));
      return;
    }
    void restore(undefined, headRevisionId);
  };

  return (
    <div className="ed-panel">
      <h2>History</h2>
      {loading ? <p className="ed-status">Loading revisions…</p> : null}
      <ul className="ed-list">
        {revisions.map((revision) => (
          <li key={revision.revisionId}>
            <span>
              {revision.title} — {revision.source}
              {revision.revisionId === headRevisionId ? " (head)" : ""}
              <br />
              <span className="ed-status">{revision.createdAt}</span>
            </span>
            <span className="ed-spacer" />
            <button
              type="button"
              className="ed-button"
              onClick={() => void inspect(revision.revisionId)}
            >
              Inspect
            </button>
          </li>
        ))}
      </ul>
      {revisionsHasMore ? (
        <button
          type="button"
          className="ed-button"
          disabled={loading}
          onClick={() => void loadMoreRevisions()}
        >
          Load more revisions
        </button>
      ) : null}
      {selected ? (
        <div>
          <h3>
            {selected.title} ({selected.revisionId})
          </h3>
          <p className="ed-status">
            Source {selected.source}; parent{" "}
            {selected.parentRevisionId ?? "none"}; created{" "}
            {selected.createdAt}.
          </p>
          <p className="ed-status">
            {Object.keys(selected.definition.characters).length} character(s),{" "}
            {Object.keys(selected.definition.pages).length} page(s),{" "}
            {Object.keys(selected.definition.actions).length} action(s),{" "}
            {Object.keys(selected.definition.worldbook).length} worldbook
            entries.
          </p>
          {error ? (
            <p className="ed-status ed-status-error" role="alert">
              {error}
            </p>
          ) : null}
          {notice ? (
            <p className="ed-status ed-status-success" role="status">
              {notice}
            </p>
          ) : null}
          <div className="ed-actions">
            <button
              type="button"
              className="ed-button"
              onClick={() => onPreviewRevision(selected.revisionId)}
            >
              Preview this revision
            </button>
            <button
              type="button"
              className="ed-button"
              onClick={() => onPlayRevision(selected.revisionId)}
            >
              Play this revision
            </button>
            <button
              type="button"
              className="ed-button ed-button-primary"
              disabled={pending || busy || lostFrozen !== null || selected.revisionId === headRevisionId}
              onClick={requestRestore}
            >
              {pending ? "Restoring…" : "Restore as new head"}
            </button>
            {lostFrozen ? (
              <>
                <button
                  type="button"
                  className="ed-button"
                  disabled={pending || busy}
                  onClick={() => void restore(lostFrozen)}
                >
                  Retry the same restore
                </button>
                <button
                  type="button"
                  className="ed-button"
                  disabled={pending}
                  onClick={() => {
                    setLostFrozen(null);
                    setError(null);
                    // Discarding the frozen restore is an explicit
                    // abandonment: say so, so the author knows the
                    // lost outcome was dropped on purpose.
                    setNotice(
                      "Lost restore discarded. The next restore builds a fresh request.",
                    );
                  }}
                >
                  Discard lost restore
                </button>
              </>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  );
}
