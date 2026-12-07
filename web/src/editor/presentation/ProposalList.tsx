import { useState } from "react";
import type { ProposalSummary } from "../../api";
import { useStudioText } from "../studio-copy";
import { ProposalCardMetadata } from "./ProposalCardMetadata";

const PAGE_STEP = 5;

export function ProposalList({ proposals, proposalsHasMore, selectedId, reviewBlocked, onReview, onMore }: {
  proposals: readonly ProposalSummary[];
  proposalsHasMore: boolean;
  selectedId?: string;
  reviewBlocked: boolean;
  onReview: (proposalId: string) => void;
  onMore: () => void;
}) {
  const t = useStudioText();
  const [limit, setLimit] = useState(PAGE_STEP);
  if (!proposals.length) return null;
  return (
    <section className="ed-panel studio-proposal-history" aria-label={t("Proposal history")}>
      <h2>{t("Proposal history")}</h2>
      <ul className="ed-nav-list">
        {proposals.slice(0, limit).map((proposal, index) => (
          <li key={proposal.proposalId} className="studio-proposal-card" data-testid={`proposal-${proposal.proposalId}`}
            data-selected={proposal.proposalId === selectedId}>
            <ProposalCardMetadata proposal={proposal} />
            <details className="studio-diagnostics">
              <summary>{t("Proposal identifiers")}</summary>
              <span className="ed-status">{t("{id} — base {revision} — {status}", {
              id: proposal.proposalId, revision: proposal.baseRevisionId, status: t(proposal.status),
            })}</span>
            </details>
            <div className="ed-actions">
              <button type="button" className="ed-button" disabled={reviewBlocked}
                aria-current={proposal.proposalId === selectedId ? "true" : undefined}
                onClick={() => onReview(proposal.proposalId)}>
                {t("Review proposal {number}", { number: index + 1 })}
              </button>
            </div>
          </li>
        ))}
      </ul>
      {limit < proposals.length || proposalsHasMore ? <button type="button" className="ed-button" onClick={() => {
        if (limit >= proposals.length) onMore();
        setLimit(limit + PAGE_STEP);
      }}>
        {t("Load more proposals")}
      </button> : null}
    </section>
  );
}
