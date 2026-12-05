// Proposal review (D5 sections 6-7). The diff comes from the
// server, never from model claims. Apply and reject are explicit,
// empty-body calls against the exact durable proposal ID; the
// candidate is never regenerated at approval. A first apply against
// a stale head commits pending -> conflicted with no new revision
// (409 stale_revision); the panel refetches the authoritative
// proposal status instead of trusting a cached pending status.

import { useState } from "react";
import {
  ApiError,
  LoreFrameClient,
  type ProposalDetail,
} from "./api";

export interface ProposalReviewProps {
  client: LoreFrameClient;
  proposal: ProposalDetail;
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
  onApplied,
  onRejected,
  onRefreshed,
  onPreview,
}: ProposalReviewProps) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const refresh = async () => {
    try {
      onRefreshed(await client.getProposal(proposal.proposalId));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  };

  const apply = async () => {
    setPending(true);
    setError(null);
    try {
      const outcome = await client.applyProposal(proposal.proposalId);
      if (outcome.appliedRevisionId) {
        onApplied(outcome.appliedRevisionId);
      } else {
        await refresh();
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === "stale_revision") {
        // The head moved: the server committed pending ->
        // conflicted with no new revision. Refetch the
        // authoritative status; the dirty buffer is untouched.
        setError(
          `Stale base: ${err.message} The proposal is now conflicted; no revision was created.`,
        );
        await refresh();
      } else if (err instanceof ApiError && err.code === "proposal_terminal") {
        setError(`Already terminal: ${err.message}`);
        await refresh();
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setPending(false);
    }
  };

  const reject = async () => {
    setPending(true);
    setError(null);
    try {
      await client.rejectProposal(proposal.proposalId);
      onRejected();
    } catch (err) {
      if (err instanceof ApiError && err.code === "proposal_terminal") {
        setError(`Already terminal: ${err.message}`);
        await refresh();
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setPending(false);
    }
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
          onClick={() => void apply()}
        >
          {pending ? "Applying…" : "Apply proposal"}
        </button>
        <button
          type="button"
          className="ed-button ed-button-danger"
          disabled={pending || !isPending}
          onClick={() => void reject()}
        >
          {pending ? "Rejecting…" : "Reject proposal"}
        </button>
      </div>
      {!isPending ? (
        <p className="ed-status">
          This proposal is terminal; it cannot be applied or rejected again.
        </p>
      ) : null}
    </div>
  );
}
