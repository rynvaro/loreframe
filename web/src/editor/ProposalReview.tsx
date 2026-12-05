// Proposal review (D5 sections 6-7). The diff comes from the
// server, never from model claims. Apply and reject are explicit,
// empty-body calls against the exact durable proposal ID; the
// candidate is never regenerated at approval. A first apply against
// a stale head commits pending -> conflicted with no new revision
// (409 stale_revision); the panel refetches the authoritative
// proposal status instead of trusting a cached pending status.
// Apply is gated on a clean buffer (the dirty guard runs first),
// so the buffer is never cleared by an apply. A lost apply/reject
// response refetches the proposal authoritatively: a terminal
// status is handled as terminal, a still-pending status keeps the
// action frozen for an explicit retry against the same proposal ID.

import { useEffect, useRef, useState } from "react";
import {
  ApiError,
  describeApiError,
  freezeProposalAction,
  LoreFrameClient,
  TransportError,
  type FrozenRequest,
  type ProposalDetail,
} from "../api";
import type { HeadOperation, RetrySignal } from "./domain/head-operation";

export interface ProposalReviewProps {
  client: LoreFrameClient;
  proposal: ProposalDetail;
  /** The work this proposal belongs to, for binding callbacks to the operation that started them. */
  workId: string;
  /**
   * The workbench generation this panel was rendered under. An
   * action captures it when it starts and passes it back with
   * every callback, so a late callback from a superseded
   * generation (A -> B -> A while a request was pending) is
   * ignored instead of writing into the new session.
   */
  generation: number;
  dirty: boolean;
  /** Require save/discard before rejecting (reject is head-independent). */
  onDirtyGuard: (proceed: (baseRevisionId: string) => void) => void;
  /**
   * Require a clean buffer before applying. Unlike reject, applying
   * pins the proposal's base revision, so this guard must not offer
   * "Save and continue": saving first advances the head past that
   * base and the server rejects the apply as stale (marking the
   * proposal conflicted). Only discard-and-apply or cancel.
   */
  onDirtyGuardApply: (proceed: (baseRevisionId: string) => void) => void;
  /**
   * The generation and work are the ones captured when the action
   * started, not the workbench's current ones: the parent ignores
   * a callback whose generation no longer matches. The token is
   * the one the action acquired when it started: the parent holds
   * it for the follow-up head refresh and releases it there.
   */
  onApplied: (
    gen: number,
    workId: string,
    appliedRevisionId: string,
    token: object,
  ) => void;
  onRejected: (gen: number, workId: string) => void;
  onRefreshed: (gen: number, workId: string, proposal: ProposalDetail) => void;
  onPreview: (proposalId: string) => void;
  /** True while another head-changing operation holds the exclusive admission token. */
  busy: boolean;
  /**
   * True while the workbench holds any unresolved head operation
   * (or a sync-required marker): no new head write may start.
   */
  recoveryActive: boolean;
  /**
   * The workbench-owned unresolved action for this proposal, if
   * any. The panel never owns the retry handle itself: switching
   * proposals or closing the panel cannot drop it.
   */
  retainedOperation: Extract<
    HeadOperation,
    { kind: "apply" | "reject" }
  > | null;
  /** Report a lost action to the workbench before releasing the token. */
  onActionLost: (operation: HeadOperation) => void;
  /** Report that an action's outcome is established (success, terminal refetch, definitive error). */
  onActionResolved: (operation: HeadOperation, syncReason?: string) => void;
  /**
   * A parent-initiated retry of the retained operation: the panel
   * runs it when the nonce changes and the operation matches this
   * proposal.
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

function prettyJson(value: unknown): string {
  if (value === undefined) return "—";
  return JSON.stringify(value, null, 2);
}

/** Two proposal actions are the same retry target: same frozen request for the same proposal. */
function sameProposalAction(
  a: Extract<HeadOperation, { kind: "apply" | "reject" }>,
  b: Extract<HeadOperation, { kind: "apply" | "reject" }>,
): boolean {
  return (
    a.kind === b.kind &&
    a.proposalId === b.proposalId &&
    a.frozen.requestId === b.frozen.requestId &&
    a.frozen.method === b.frozen.method &&
    a.frozen.url === b.frozen.url &&
    a.frozen.body === b.frozen.body
  );
}

export function ProposalReview({
  client,
  proposal,
  workId,
  generation,
  dirty,
  onDirtyGuard,
  onDirtyGuardApply,
  onApplied,
  onRejected,
  onRefreshed,
  onPreview,
  busy,
  recoveryActive,
  retainedOperation,
  onActionLost,
  onActionResolved,
  retrySignal,
  onAcquireMutation,
  onReleaseMutation,
}: ProposalReviewProps) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // A retry signalled by the workbench recovery notice runs here,
  // in the panel that owns the request execution: the nonce guard
  // keeps one signal from running twice, and the proposal-id check
  // keeps a retry from landing on another proposal.
  const lastRetryNonceRef = useRef(0);
  useEffect(() => {
    if (!retrySignal || !retainedOperation) return;
    if (retrySignal.nonce === lastRetryNonceRef.current) return;
    lastRetryNonceRef.current = retrySignal.nonce;
    const op = retrySignal.operation;
    if (op.kind !== "apply" && op.kind !== "reject") return;
    if (op.proposalId !== proposal.proposalId) return;
    if (!sameProposalAction(op, retainedOperation)) return;
    // Route through apply()/reject() (not doApply/doReject
    // directly) so the clean-buffer gate still applies.
    if (op.kind === "apply") {
      apply(op.frozen);
    } else {
      reject(op.frozen);
    }
    // apply/reject are intentionally not dependencies: the nonce
    // guard above is what prevents a repeated run, and the effect
    // re-runs only when a new signal arrives.
  }, [retrySignal, retainedOperation, proposal.proposalId]);

  const refresh = async (gen: number, wid: string) => {
    try {
      onRefreshed(gen, wid, await client.getProposal(proposal.proposalId));
    } catch (err) {
      setError(describeApiError(err));
    }
  };

  // A lost apply/reject response is reconciled against the
  // authoritative proposal, never assumed: terminal means the
  // action landed (handled as terminal); still pending means the
  // action stays unresolved in the workbench recovery for an
  // explicit retry of the same proposal ID with the same frozen
  // request. The outcome is reported to the workbench before the
  // caller releases the token. Returns true when the token was
  // handed off to onApplied (the parent holds it for the
  // follow-up head refresh); the caller must not release it then.
  const reconcileLost = async (
    action: "apply" | "reject",
    frozen: FrozenRequest,
    gen: number,
    wid: string,
    token: object,
  ): Promise<boolean> => {
    const operation: HeadOperation = {
      kind: action,
      workId: wid,
      generation: gen,
      proposalId: proposal.proposalId,
      frozen,
    };
    try {
      const detail = await client.getProposal(proposal.proposalId);
      onRefreshed(gen, wid, detail);
      if (detail.status === "pending") {
        onActionLost(operation);
        setError(
          `The ${action} response was lost; the proposal is still pending. Retry the same ${action} to replay it against the exact proposal ID.`,
        );
        return false;
      } else if (detail.status === "applied" && detail.appliedRevisionId) {
        onActionResolved(operation);
        onApplied(gen, wid, detail.appliedRevisionId, token);
        return true;
      } else if (detail.status === "rejected") {
        onActionResolved(operation);
        onRejected(gen, wid);
        return false;
      } else {
        onActionResolved(operation, "The proposal became terminal; reload the authoritative head.");
        setError(
          `The ${action} response was lost; the proposal is now ${detail.status}. No revision was created by this ${action}.`,
        );
        return false;
      }
    } catch (err) {
      onActionLost(operation);
      setError(
        `The ${action} response was lost and the proposal could not be refetched: ${describeApiError(err)} Retry the same ${action}.`,
      );
      return false;
    }
  };

  const doApply = async (frozenArg?: FrozenRequest) => {
    // Bind the operation at its start: the generation and work
    // captured here travel with every callback below, so a late
    // response cannot write into a newer session. Exclusive
    // admission first: a second head mutation cannot start while
    // one is in flight, including the clean path (which used to
    // bypass the dirty guard entirely), and no head write may
    // start while an unrelated operation is unresolved — except
    // the exact retry of the retained operation. The buttons are
    // disabled while busy or unresolved; this synchronous refusal
    // is the backstop.
    const gen = generation;
    const wid = workId;
    const frozen =
      frozenArg ?? freezeProposalAction(proposal.proposalId, "apply");
    const operation: HeadOperation = {
      kind: "apply",
      workId: wid,
      generation: gen,
      proposalId: proposal.proposalId,
      frozen,
    };
    const token = onAcquireMutation(frozenArg ? operation : undefined);
    if (!token) {
      setError(
        "A head operation is in progress or its outcome is unresolved; resolve it before starting another action.",
      );
      return;
    }
    // The token is handed to the parent's follow-up head refresh
    // when the apply lands; only then must this finally skip
    // releasing it.
    let handedOff = false;
    setPending(true);
    setError(null);
    try {
      const outcome = await client.applyProposal(frozen);
      if (outcome.appliedRevisionId) {
        onActionResolved(operation);
        handedOff = true;
        onApplied(gen, wid, outcome.appliedRevisionId, token);
      } else {
        await refresh(gen, wid);
      }
    } catch (err) {
      if (err instanceof TransportError) {
        handedOff = await reconcileLost("apply", frozen, gen, wid, token);
      } else if (err instanceof ApiError && err.code === "stale_revision") {
        // The head moved: the server committed pending ->
        // conflicted with no new revision. The outcome is
        // definitive, so the retained operation resolves.
        // Refetch the authoritative status; the dirty buffer is
        // untouched.
        onActionResolved(operation, "The proposal base is stale; reload the authoritative head.");
        setError(
          `Stale base: ${describeApiError(err)} The proposal is now conflicted; no revision was created.`,
        );
        await refresh(gen, wid);
      } else if (err instanceof ApiError && err.code === "proposal_terminal") {
        onActionResolved(operation, "The proposal is terminal; reload the authoritative head.");
        setError(`Already terminal: ${describeApiError(err)}`);
        await refresh(gen, wid);
      } else {
        if (frozenArg && err instanceof ApiError) {
          onActionResolved(operation, "The retained proposal request could not be replayed; reconcile the head.");
        }
        setError(describeApiError(err));
      }
    } finally {
      if (!handedOff) onReleaseMutation(token);
      setPending(false);
    }
  };

  const apply = (frozenOverride?: FrozenRequest) => {
    // While an action is unresolved, no normal or opposite
    // apply/reject may start: only the workbench-notice retry may
    // run, and it reuses the frozen request and respects the
    // clean-buffer gate.
    if (retainedOperation && retainedOperation.kind !== "apply") return;
    const frozen = frozenOverride ?? retainedOperation?.frozen;
    if (dirty) {
      // The apply pins the proposal's base revision: the guard
      // offers discard-and-apply or cancel, never save-and-apply
      // (saving first would make the proposal stale).
      onDirtyGuardApply(() => void doApply(frozen));
      return;
    }
    void doApply(frozen);
  };

  const doReject = async (frozenArg?: FrozenRequest) => {
    // Same exclusive admission as apply: a second head mutation
    // cannot start while one is in flight, and no head write may
    // start while an unrelated operation is unresolved — except
    // the exact retry of the retained operation.
    const gen = generation;
    const wid = workId;
    const frozen =
      frozenArg ?? freezeProposalAction(proposal.proposalId, "reject");
    const operation: HeadOperation = {
      kind: "reject",
      workId: wid,
      generation: gen,
      proposalId: proposal.proposalId,
      frozen,
    };
    const token = onAcquireMutation(frozenArg ? operation : undefined);
    if (!token) {
      setError(
        "A head operation is in progress or its outcome is unresolved; resolve it before starting another action.",
      );
      return;
    }
    // A lost reject reconciles to applied only when another actor
    // applied the proposal meanwhile; then the token is handed to
    // the parent's follow-up head refresh, as in doApply.
    let handedOff = false;
    setPending(true);
    setError(null);
    try {
      await client.rejectProposal(frozen);
      onActionResolved(operation);
      onRejected(gen, wid);
    } catch (err) {
      if (err instanceof TransportError) {
        handedOff = await reconcileLost("reject", frozen, gen, wid, token);
      } else if (err instanceof ApiError && err.code === "proposal_terminal") {
        onActionResolved(operation, "The proposal is terminal; reload the authoritative head.");
        setError(`Already terminal: ${describeApiError(err)}`);
        await refresh(gen, wid);
      } else {
        if (frozenArg && err instanceof ApiError) {
          onActionResolved(operation, "The retained proposal request could not be replayed; reconcile the head.");
        }
        setError(describeApiError(err));
      }
    } finally {
      if (!handedOff) onReleaseMutation(token);
      setPending(false);
    }
  };

  const reject = (frozenOverride?: FrozenRequest) => {
    if (retainedOperation && retainedOperation.kind !== "reject") return;
    const frozen = frozenOverride ?? retainedOperation?.frozen;
    if (dirty) {
      onDirtyGuard(() => void doReject(frozen));
      return;
    }
    void doReject(frozen);
  };

  const isPending = proposal.status === "pending";
  return (
    <div className="ed-panel">
      <h2>Proposal review</h2>
      <p className="ed-status">
        Proposal {proposal.proposalId} — status{" "}
        <strong>{proposal.status}</strong>
        {proposal.appliedRevisionId
          ? `, applied as ${proposal.appliedRevisionId}`
          : ""}
      </p>
      <p className="ed-status">
        Base revision {proposal.baseRevisionId}; source run{" "}
        {proposal.sourceRunId}; request {proposal.requestId}.
      </p>
      {proposal.diff.changes.length === 0 &&
      proposal.diff.elementOrder.length === 0 ? (
        <p className="ed-status">No changes in this candidate.</p>
      ) : null}
      <div className="ed-diff">
        {proposal.diff.changes.map((change, index) => (
          <div key={index} className="ed-diff-change">
            <span className="ed-diff-kind">
              {change.kind} {change.id ?? ""}
              {change.pageId ? ` (page ${change.pageId})` : ""}
            </span>{" "}
            <span className={`ed-diff-${change.status}`}>{change.status}</span>
            {change.fields && change.fields.length > 0 ? (
              <div>Fields: {change.fields.join(", ")}</div>
            ) : null}
            {change.unchangedActionId ? (
              <div>Unchanged action: {change.unchangedActionId}</div>
            ) : null}
            {change.before !== undefined ? (
              <pre>Before: {prettyJson(change.before)}</pre>
            ) : null}
            {change.after !== undefined ? (
              <pre>After: {prettyJson(change.after)}</pre>
            ) : null}
          </div>
        ))}
        {proposal.diff.elementOrder.map((order) => (
          <div key={order.pageId} className="ed-diff-change">
            <span className="ed-diff-kind">
              Element order on page {order.pageId}
            </span>
            <pre>Before: {JSON.stringify(order.before)}</pre>
            <pre>After: {JSON.stringify(order.after)}</pre>
          </div>
        ))}
      </div>
      <p className="ed-status">
        {proposal.operations.length} operation(s); validation{" "}
        {proposal.validation.valid ? "passed" : "failed"}.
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
          onClick={() => onPreview(proposal.proposalId)}
        >
          Preview candidate
        </button>
        <button
          type="button"
          className="ed-button ed-button-primary"
          disabled={
            pending || busy || !isPending || retainedOperation !== null || recoveryActive
          }
          onClick={() => apply()}
        >
          {pending ? "Applying…" : "Apply proposal"}
        </button>
        <button
          type="button"
          className="ed-button ed-button-danger"
          disabled={
            pending || busy || !isPending || retainedOperation !== null || recoveryActive
          }
          onClick={() => reject()}
        >
          {pending ? "Rejecting…" : "Reject proposal"}
        </button>
      </div>
      {retainedOperation ? (
        <p className="ed-status">
          The {retainedOperation.kind} response was lost. Retry it from
          the notice above, or abandon it there.
        </p>
      ) : null}
      {!isPending ? (
        <p className="ed-status">
          This proposal is terminal; it cannot be applied or rejected again.
        </p>
      ) : null}
    </div>
  );
}
