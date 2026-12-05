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

import { useState } from "react";
import {
  ApiError,
  describeApiError,
  freezeProposalAction,
  LoreFrameClient,
  TransportError,
  type FrozenRequest,
  type ProposalDetail,
} from "./api";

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
   * a callback whose generation no longer matches.
   */
  onApplied: (gen: number, workId: string, appliedRevisionId: string) => void;
  onRejected: (gen: number, workId: string) => void;
  onRefreshed: (gen: number, workId: string, proposal: ProposalDetail) => void;
  onPreview: (proposalId: string) => void;
  /** Engage/release the workbench-level mutation gate around a head mutation. */
  onMutationStart: () => void;
  onMutationEnd: () => void;
}

function prettyJson(value: unknown): string {
  if (value === undefined) return "—";
  return JSON.stringify(value, null, 2);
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
  onMutationStart,
  onMutationEnd,
}: ProposalReviewProps) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // A lost action keeps the exact frozen request (same URL, same
  // empty body) and the proposal ID it targeted, so a retry
  // resends the same request against the same proposal. The panel
  // is keyed by proposalId, so opening another proposal remounts
  // it and a stale lost action cannot be retried against the new
  // proposal; the proposalId check below is the second guard.
  const [lostAction, setLostAction] = useState<{
    action: "apply" | "reject";
    proposalId: string;
    frozen: FrozenRequest;
  } | null>(null);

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
  // action is frozen for an explicit retry of the same proposal ID
  // with the same frozen request.
  const reconcileLost = async (
    action: "apply" | "reject",
    frozen: FrozenRequest,
    gen: number,
    wid: string,
  ) => {
    try {
      const detail = await client.getProposal(proposal.proposalId);
      onRefreshed(gen, wid, detail);
      if (detail.status === "pending") {
        setLostAction({ action, proposalId: proposal.proposalId, frozen });
        setError(
          `The ${action} response was lost; the proposal is still pending. Retry the same ${action} to replay it against the exact proposal ID.`,
        );
      } else if (detail.status === "applied" && detail.appliedRevisionId) {
        setLostAction(null);
        onApplied(gen, wid, detail.appliedRevisionId);
      } else if (detail.status === "rejected") {
        setLostAction(null);
        onRejected(gen, wid);
      } else {
        setLostAction(null);
        setError(
          `The ${action} response was lost; the proposal is now ${detail.status}. No revision was created by this ${action}.`,
        );
      }
    } catch (err) {
      setLostAction({ action, proposalId: proposal.proposalId, frozen });
      setError(
        `The ${action} response was lost and the proposal could not be refetched: ${describeApiError(err)} Retry the same ${action}.`,
      );
    }
  };

  const doApply = async (frozenArg?: FrozenRequest) => {
    // Bind the operation at its start: the generation and work
    // captured here travel with every callback below, so a late
    // response cannot write into a newer session.
    const gen = generation;
    const wid = workId;
    const frozen =
      frozenArg ?? freezeProposalAction(proposal.proposalId, "apply");
    setPending(true);
    setError(null);
    setLostAction(null);
    onMutationStart();
    try {
      const outcome = await client.applyProposal(frozen);
      if (outcome.appliedRevisionId) {
        onApplied(gen, wid, outcome.appliedRevisionId);
      } else {
        await refresh(gen, wid);
      }
    } catch (err) {
      if (err instanceof TransportError) {
        await reconcileLost("apply", frozen, gen, wid);
      } else if (err instanceof ApiError && err.code === "stale_revision") {
        // The head moved: the server committed pending ->
        // conflicted with no new revision. Refetch the
        // authoritative status; the dirty buffer is untouched.
        setError(
          `Stale base: ${describeApiError(err)} The proposal is now conflicted; no revision was created.`,
        );
        await refresh(gen, wid);
      } else if (err instanceof ApiError && err.code === "proposal_terminal") {
        setError(`Already terminal: ${describeApiError(err)}`);
        await refresh(gen, wid);
      } else {
        setError(describeApiError(err));
      }
    } finally {
      onMutationEnd();
      setPending(false);
    }
  };

  const apply = () => {
    // While a lost action is unresolved, no normal or opposite
    // apply/reject may start: only the retry below may run, and
    // it reuses the frozen request and respects the clean-buffer
    // gate.
    if (lostAction && lostAction.action !== "apply") return;
    if (dirty) {
      // The apply pins the proposal's base revision: the guard
      // offers discard-and-apply or cancel, never save-and-apply
      // (saving first would make the proposal stale).
      onDirtyGuardApply(() => void doApply(lostAction?.frozen));
      return;
    }
    void doApply(lostAction?.frozen);
  };

  const doReject = async (frozenArg?: FrozenRequest) => {
    const gen = generation;
    const wid = workId;
    const frozen =
      frozenArg ?? freezeProposalAction(proposal.proposalId, "reject");
    setPending(true);
    setError(null);
    setLostAction(null);
    onMutationStart();
    try {
      await client.rejectProposal(frozen);
      onRejected(gen, wid);
    } catch (err) {
      if (err instanceof TransportError) {
        await reconcileLost("reject", frozen, gen, wid);
      } else if (err instanceof ApiError && err.code === "proposal_terminal") {
        setError(`Already terminal: ${describeApiError(err)}`);
        await refresh(gen, wid);
      } else {
        setError(describeApiError(err));
      }
    } finally {
      onMutationEnd();
      setPending(false);
    }
  };

  const reject = () => {
    if (lostAction && lostAction.action !== "reject") return;
    if (dirty) {
      onDirtyGuard(() => void doReject(lostAction?.frozen));
      return;
    }
    void doReject(lostAction?.frozen);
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
          disabled={pending || !isPending || lostAction !== null}
          onClick={apply}
        >
          {pending ? "Applying…" : "Apply proposal"}
        </button>
        <button
          type="button"
          className="ed-button ed-button-danger"
          disabled={pending || !isPending || lostAction !== null}
          onClick={reject}
        >
          {pending ? "Rejecting…" : "Reject proposal"}
        </button>
        {lostAction && lostAction.proposalId === proposal.proposalId ? (
          <button
            type="button"
            className="ed-button"
            disabled={pending}
            onClick={() =>
              lostAction.action === "apply" ? apply() : reject()
            }
          >
            Retry the same {lostAction.action}
          </button>
        ) : null}
      </div>
      {!isPending ? (
        <p className="ed-status">
          This proposal is terminal; it cannot be applied or rejected again.
        </p>
      ) : null}
    </div>
  );
}
