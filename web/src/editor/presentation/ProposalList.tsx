import type { ProposalSummary } from "../../api";

export function ProposalList({ proposals, proposalsHasMore, reviewBlocked, onReview, onMore }: {
  proposals: readonly ProposalSummary[];
  proposalsHasMore: boolean;
  reviewBlocked: boolean;
  onReview: (proposalId: string) => void;
  onMore: () => void;
}) {
  if (!proposals.length) return null;
  return (
    <div className="ed-panel">
      <h2>Proposals</h2>
      <ul className="ed-list">
        {proposals.map((proposal) => (
          <li key={proposal.proposalId}>
            <span>
              {proposal.proposalId} — base{" "}
              {proposal.baseRevisionId} — {proposal.status}
            </span>
            <span className="ed-spacer" />
            <button
              type="button"
              className="ed-button"
              disabled={reviewBlocked}
              onClick={() => onReview(proposal.proposalId)}
            >
              Review {proposal.proposalId}
            </button>
          </li>
        ))}
      </ul>
      {proposalsHasMore ? (
        <button
          type="button"
          className="ed-button"
          onClick={onMore}
        >
          Load more proposals
        </button>
      ) : null}
    </div>
  );
}
