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
  LoreFrameClient,
  TransportError,
  type ProposalDetail,
} from "./api";

export interface ProposalReviewProps {
  client: LoreFrameClient;
  proposal: ProposalDetail;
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
  onApplied: (appliedRevisionId: string) => void;
  onRejected: () => void;
  onRefreshed: (proposal: ProposalDetail) => void;
  onPreview: (proposalId: string) => void;
}

function prettyJson(value: unknown): string {
  if (value === undefined) return "—";
  return JSON.stringify(value, null, 2);
}

export function ProposalReview({
  client,
  proposal,
  dirty,
  onDirtyGuard,
  onDirtyGuardApply,
  onApplied,
  onRejected,
  onRefreshed,
  onPreview,
}: ProposalReviewProps) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [lostAction, setLostAction] = useState<"apply" | "reject" | null>(null);

  const refresh = async () => {
    try {
      onRefreshed(await client.getProposal(proposal.proposalId));
    } catch (err) {
      setError(describeApiError(err));
    }
  };

  // A lost apply/reject response is reconciled against the
  // authoritative proposal, never assumed: terminal means the
  // action landed (handled as terminal); still pending means the
  // action is frozen for an explicit retry of the same proposal ID.
  const reconcileLost = async (action: "apply" | "reject") => {
    try {
      const detail = await client.getProposal(proposal.proposalId);
      onRefreshed(detail);
      if (detail.status === "pending") {
        setLostAction(action);
        setError(
          `The ${action} response was lost; the proposal is still pending. Retry the same ${action} to replay it against the exact proposal ID.`,
        );
      } else if (detail.status === "applied" && detail.appliedRevisionId) {
        setLostAction(null);
        onApplied(detail.appliedRevisionId);
      } else if (detail.status === "rejected") {
        setLostAction(null);
        onRejected();
      } else {
        setLostAction(null);
        setError(
          `The ${action} response was lost; the proposal is now ${detail.status}. No revision was created by this ${action}.`,
        );
      }
    } catch (err) {
      setLostAction(action);
      setError(
        `The ${action} response was lost and the proposal could not be refetched: ${describeApiError(err)} Retry the same ${action}.`,
      );
    }
  };

  const doApply = async () => {
    setPending(true);
    setError(null);
    setLostAction(null);
    try {
      const outcome = await client.applyProposal(proposal.proposalId);
      if (outcome.appliedRevisionId) {
        onApplied(outcome.appliedRevisionId);
      } else {
        await refresh();
      }
    } catch (err) {
      if (err instanceof TransportError) {
        await reconcileLost("apply");
      } else if (err instanceof ApiError && err.code === "stale_revision") {
        // The head moved: the server committed pending ->
        // conflicted with no new revision. Refetch the
        // authoritative status; the dirty buffer is untouched.
        setError(
          `Stale base: ${describeApiError(err)} The proposal is now conflicted; no revision was created.`,
        );
        await refresh();
      } else if (err instanceof ApiError && err.code === "proposal_terminal") {
        setError(`Already terminal: ${describeApiError(err)}`);
        await refresh();
      } else {
        setError(describeApiError(err));
      }
    } finally {
      setPending(false);
    }
  };

  const apply = () => {
    if (dirty) {
      // The apply pins the proposal's base revision: the guard
      // offers discard-and-apply or cancel, never save-and-apply
      // (saving first would make the proposal stale).
      onDirtyGuardApply(() => void doApply());
      return;
    }
    void doApply();
  };

  const doReject = async () => {
    setPending(true);
    setError(null);
    setLostAction(null);
    try {
      await client.rejectProposal(proposal.proposalId);
      onRejected();
    } catch (err) {
      if (err instanceof TransportError) {
        await reconcileLost("reject");
      } else if (err instanceof ApiError && err.code === "proposal_terminal") {
        setError(`Already terminal: ${describeApiError(err)}`);
        await refresh();
      } else {
        setError(describeApiError(err));
      }
    } finally {
      setPending(false);
    }
  };

  const reject = () => {
    if (dirty) {
      onDirtyGuard(() => void doReject());
      return;
    }
    void doReject();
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
          disabled={pending || !isPending}
          onClick={apply}
        >
          {pending ? "Applying…" : "Apply proposal"}
        </button>
        <button
          type="button"
          className="ed-button ed-button-danger"
          disabled={pending || !isPending}
          onClick={reject}
        >
          {pending ? "Rejecting…" : "Reject proposal"}
        </button>
        {lostAction ? (
          <button
            type="button"
            className="ed-button"
            disabled={pending}
            onClick={() =>
              lostAction === "apply" ? void doApply() : void doReject()
            }
          >
            Retry the same {lostAction}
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
