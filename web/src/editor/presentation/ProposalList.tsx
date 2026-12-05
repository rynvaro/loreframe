import type { ProposalSummary } from "../../api";
import { useStudioText } from "../studio-copy";

export function ProposalList({ proposals, proposalsHasMore, reviewBlocked, onReview, onMore }: {
  proposals: readonly ProposalSummary[];
  proposalsHasMore: boolean;
  reviewBlocked: boolean;
  onReview: (proposalId: string) => void;
  onMore: () => void;
}) {
  const t = useStudioText();
  if (!proposals.length) return null;
  return (
    <section className="ed-panel">
      <h2>{t("Proposals")}</h2>
      <ul className="ed-nav-list">
        {proposals.map(proposal => (
          <li key={proposal.proposalId} className="studio-proposal-card">
            <strong>{t(proposal.status === "pending" ? "Pending proposal" : "Saved proposal")}</strong>
            <span className="ed-status">{t("{id} — base {revision} — {status}", {
              id: proposal.proposalId, revision: proposal.baseRevisionId, status: t(proposal.status),
            })}</span>
            <div className="ed-actions">
              <button type="button" className="ed-button" disabled={reviewBlocked} onClick={() => onReview(proposal.proposalId)}>
                {t("Review {id}", { id: proposal.proposalId })}
              </button>
            </div>
          </li>
        ))}
      </ul>
      {proposalsHasMore ? <button type="button" className="ed-button" onClick={onMore}>
        {t("Load more proposals")}
      </button> : null}
    </section>
  );
}
