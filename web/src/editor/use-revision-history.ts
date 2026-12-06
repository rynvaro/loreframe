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

import { useEffect, useRef, useState } from "react";
import {
  ApiError,
  describeApiError,
  freezeRestore,
  LoreFrameClient,
  TransportError,
  type FrozenRequest,
  type RevisionDetail,
  type RevisionSummary,
} from "../api";
import { sameHeadOperation, type HeadOperation, type RetrySignal } from "./domain/head-operation";

export interface HistoryPanelProps {
  client: Pick<LoreFrameClient, "listRevisions" | "getRevision" | "restoreRevision">;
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
   * True while the workbench holds any unresolved head operation
   * (or a sync-required marker): no new head write may start.
   */
  recoveryActive: boolean;
  /**
   * The workbench-owned unresolved restore for this work, if any.
   * The panel never owns the retry handle itself: switching works
   * cannot drop it.
   */
  retainedOperation: Extract<HeadOperation, { kind: "restore" }> | null;
  /** Report a lost restore to the workbench before releasing the token. */
  onRestoreLost: (operation: HeadOperation) => void;
  /** Report that a restore's outcome is established. */
  onRestoreResolved: (operation: HeadOperation, syncReason?: string) => void;
  /**
   * A parent-initiated retry of the retained restore: the panel
   * runs it when the nonce changes and the operation matches.
   */
  retrySignal: RetrySignal | null;
  /**
   * Exclusive admission for a head-changing operation: returns
   * the token when the gate is free, null when another operation
   * owns it or an unrelated operation is unresolved (a refusal,
   * not a queue). A retry passes its own operation identity so
   * the exact retained operation is admitted.
   */
  onAcquireMutation: (retryOf?: HeadOperation) => object | null;
  /** Release a token acquired here; drops only that exact token. */
  onReleaseMutation: (token: object) => void;
}

const LIST_PAGE_SIZE = 20;

export function useRevisionHistory({
  client,
  workId,
  generation,
  headRevisionId,
  dirty,
  onDirtyGuard,
  onRestored,
  retainedOperation,
  onRestoreLost,
  onRestoreResolved,
  retrySignal,
  onAcquireMutation,
  onReleaseMutation,
}: HistoryPanelProps) {
  const [revisions, setRevisions] = useState<RevisionSummary[]>([]);
  const [revisionsCursor, setRevisionsCursor] = useState<string | undefined>(undefined);
  const [revisionsHasMore, setRevisionsHasMore] = useState(false);
  const [selected, setSelected] = useState<RevisionDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const [loading, setLoading] = useState(false);
  // A retry signalled by the workbench recovery notice runs here:
  // the nonce guard keeps one signal from running twice, and the
  // target check keeps a retry from landing on another revision.
  const lastRetryNonceRef = useRef(0);
  useEffect(() => {
    if (!retrySignal || !retainedOperation) return;
    if (retrySignal.nonce === lastRetryNonceRef.current) return;
    lastRetryNonceRef.current = retrySignal.nonce;
    const op = retrySignal.operation;
    if (op.kind !== "restore") return;
    if (op.targetRevisionId !== retainedOperation.targetRevisionId) return;
    if (!sameHeadOperation(op, retainedOperation)) return;
    // The retry replays the retained frozen request directly:
    // the clean-buffer gate is vacuous here (a restore starts
    // clean and edits are frozen while it is unresolved).
    void restore(op.frozen);
    // restore is intentionally not a dependency: the nonce guard
    // above is what prevents a repeated run, and the effect
    // re-runs only when a new signal arrives.
  }, [retrySignal, retainedOperation]);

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

  const inspectSequence = useRef(0);
  const inspect = async (revisionId: string) => {
    const sequence = ++inspectSequence.current;
    setError(null);
    setSelected(null);
    try {
      const detail = await client.getRevision(workId, revisionId);
      if (sequence !== inspectSequence.current) return;
      if (detail.workId !== workId || detail.revisionId !== revisionId) {
        setError("The saved version response did not match the selected version.");
        return;
      }
      setSelected(detail);
    } catch (err) {
      if (sequence === inspectSequence.current) setError(describeApiError(err));
    }
  };

  const restore = async (frozen?: FrozenRequest, baseRevisionId?: string) => {
    // A retry replays the retained frozen request, which already
    // encodes its base and target; a fresh restore needs the
    // selected revision. Bind the operation at its start: the
    // generation and work captured here travel with the restored
    // callback, so a late response cannot write into a newer
    // session. Exclusive admission first: a second head mutation
    // cannot start while one is in flight, including the clean
    // path (which used to call restore directly, bypassing the
    // dirty guard) and the lost-restore retry — except the exact
    // retry of the retained operation. The buttons are disabled
    // while busy or unresolved; this synchronous refusal is the
    // backstop.
    const gen = generation;
    const wid = workId;
    const request =
      frozen ??
      (selected
        ? freezeRestore(workId, baseRevisionId ?? headRevisionId, selected.revisionId)
        : null);
    if (!request) return;
    const operation: HeadOperation = {
      kind: "restore",
      workId: wid,
      generation: gen,
      // A retry replays the retained operation's identity, never
      // the currently inspected revision: inspecting another
      // revision while the restore is unresolved must not change
      // what the retry replays.
      baseRevisionId: frozen
        ? (retainedOperation?.baseRevisionId ?? headRevisionId)
        : (baseRevisionId ?? headRevisionId),
      targetRevisionId: frozen
        ? (retainedOperation?.targetRevisionId ?? "")
        : (selected?.revisionId ?? ""),
      frozen: request,
    };
    const token = onAcquireMutation(frozen ? operation : undefined);
    if (!token) {
      setError(
        "A head operation is in progress or its outcome is unresolved; resolve it before starting another action.",
      );
      return;
    }
    // The token is handed to the parent's follow-up head refresh
    // when the restore lands; only then must this finally skip
    // releasing it.
    let handedOff = false;
    setPending(true);
    setError(null);
    try {
      const result = await client.restoreRevision(workId, request);
      onRestoreResolved(operation);
      handedOff = true;
      onRestored(gen, wid, result.revisionId, token);
    } catch (err) {
      if (err instanceof TransportError) {
        // The outcome is unknown: report the operation to the
        // workbench before the finally releases the token.
        onRestoreLost(operation);
        setError(
          "The restore response was lost. Retry with the same request to replay the committed revision.",
        );
      } else if (err instanceof ApiError && err.code === "stale_revision") {
        // Definitive: the request is spent, not lost.
        onRestoreResolved(operation, "The restore base is stale; reload the authoritative head.");
        setError(
          `Stale base: ${describeApiError(err)} The head moved; reload the work and reconcile explicitly. The dirty buffer is kept.`,
        );
      } else {
        onRestoreResolved(operation, frozen
          ? "The retained restore could not be replayed; reconcile the head."
          : undefined);
        setError(describeApiError(err));
      }
    } finally {
      if (!handedOff) onReleaseMutation(token);
      setPending(false);
    }
  };

  const requestRestore = () => {
    if (retainedOperation) return;
    if (dirty) {
      onDirtyGuard((base) => void restore(undefined, base));
      return;
    }
    void restore(undefined, headRevisionId);
  };

  return { revisions, revisionsHasMore, selected, error, pending, loading, loadMoreRevisions, inspect, requestRestore };
}
