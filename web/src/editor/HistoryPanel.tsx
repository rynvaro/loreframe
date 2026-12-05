// Revision history and restoration (D5 section 9, D7 section 3).
// Every committed save or applied proposal is an independently
// playable revision. Restoring an older snapshot creates a new
// revision with the current head as parent; it never mutates a
// historical revision or moves the head backwards. A stale restore
// is rejected without silently rebasing; the dirty buffer is kept.

import { useEffect, useState } from "react";
import {
  ApiError,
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
  headRevisionId: string;
  dirty: boolean;
  /** Require save/discard before restoring (the restore pins the head). */
  onDirtyGuard: (proceed: () => void) => void;
  onPreviewRevision: (revisionId: string) => void;
  onPlayRevision: (revisionId: string) => void;
  onRestored: (revisionId: string) => void;
}

export function HistoryPanel({
  client,
  workId,
  headRevisionId,
  dirty,
  onDirtyGuard,
  onPreviewRevision,
  onPlayRevision,
  onRestored,
}: HistoryPanelProps) {
  const [revisions, setRevisions] = useState<RevisionSummary[]>([]);
  const [selected, setSelected] = useState<RevisionDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [lostFrozen, setLostFrozen] = useState<FrozenRequest | null>(null);
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    client
      .listRevisions(workId)
      .then((page) => {
        if (!cancelled) setRevisions(page.items);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : String(err));
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [client, workId, headRevisionId]);

  const inspect = async (revisionId: string) => {
    setError(null);
    try {
      setSelected(await client.getRevision(workId, revisionId));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  };

  const restore = async (frozen?: FrozenRequest) => {
    if (!selected) return;
    setPending(true);
    setError(null);
    setLostFrozen(null);
    const request =
      frozen ?? freezeRestore(workId, headRevisionId, selected.revisionId);
    try {
      const result = await client.restoreRevision(workId, request);
      onRestored(result.revisionId);
    } catch (err) {
      if (err instanceof TransportError) {
        setLostFrozen(request);
        setError(
          "The restore response was lost. Retry with the same request to replay the committed revision.",
        );
      } else if (err instanceof ApiError && err.code === "stale_revision") {
        setError(
          `Stale base: ${err.message} The head moved; reload the work and reconcile explicitly. The dirty buffer is kept.`,
        );
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setPending(false);
    }
  };

  const requestRestore = () => {
    if (dirty) {
      onDirtyGuard(() => void restore());
      return;
    }
    void restore();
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
              disabled={pending || selected.revisionId === headRevisionId}
              onClick={requestRestore}
            >
              {pending ? "Restoring…" : "Restore as new head"}
            </button>
            {lostFrozen ? (
              <button
                type="button"
                className="ed-button"
                disabled={pending}
                onClick={() => void restore(lostFrozen)}
              >
                Retry the same restore
              </button>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  );
}
