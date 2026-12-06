import { Eye, FileCheck2 } from "lucide-react";
import type { ResourceChange } from "../api";
import { proposalLifecycleLabel, studioStatus, useStudioText } from "./studio-copy";
import { useProposalActions, type ProposalReviewProps } from "./use-proposal-actions";

export type { ProposalReviewProps } from "./use-proposal-actions";

function prettyJson(value: unknown): string {
  if (value === undefined) return "—";
  return JSON.stringify(value, null, 2);
}

function changeLabel(change: ResourceChange): string | undefined {
  const value = change.after ?? change.before;
  if (typeof value !== "object" || value === null) return undefined;
  for (const field of ["title", "name", "label", "alt"] as const) {
    const label = (value as Record<string, unknown>)[field];
    if (typeof label === "string" && label.trim()) return label;
  }
  return undefined;
}

export function ProposalReview(props: ProposalReviewProps) {
  const t = useStudioText();
  const { proposal, onPreview, busy, recoveryActive, retainedOperation } = props;
  const { pending, error, apply, reject } = useProposalActions(props);
  const isPending = proposal.status === "pending";
  return (
    <section className="studio-proposal-focus" aria-label={t("Proposal review")}>
      <div className="studio-proposal-top">
        <div><span className="studio-eyebrow"><FileCheck2 size={15} aria-hidden /> {proposalLifecycleLabel(proposal.status, t)}</span>
          <h2>{t("Proposal review")}</h2></div>
        <span className="studio-source-label">{t(proposal.validation.valid ? "Validated" : "Validation failed")}</span>
      </div>
      {isPending && <p className="ed-status">{t("Not applied to the saved story.")}</p>}
      <ul className="studio-change-summary">
        {proposal.diff.changes.slice(0, 5).map((change, index) => <li key={index}>
          <strong>{t(change.status)}</strong> {t(change.kind)}{changeLabel(change) ? ": " + changeLabel(change) : ""}
        </li>)}
      </ul>
      <details className="studio-proposal-diff">
        <summary>{t("View changes")}</summary>
      <p className="ed-status">
        {t("Proposal") + " "}{proposal.proposalId} {" " + t("— status")}{" "}
        <strong>{t(proposal.status)}</strong>
        {proposal.appliedRevisionId
          ? `, applied as ${proposal.appliedRevisionId}`
          : ""}
      </p>
      <p className="ed-status">
        {t("Base revision") + " "}{proposal.baseRevisionId}{t("; source run")}{" "}
        {proposal.sourceRunId}{t("; request") + " "}{proposal.requestId}.
      </p>
      {proposal.diff.changes.length === 0 &&
      proposal.diff.elementOrder.length === 0 ? (
        <p className="ed-status">{t("No changes in this candidate.")}</p>
      ) : null}
      <div className="ed-diff">
        {proposal.diff.changes.map((change, index) => (
          <div key={index} className="ed-diff-change">
            <span className="ed-diff-kind">
              {t(change.kind)} {change.id ?? ""}
              {change.pageId ? ` (page ${change.pageId})` : ""}
            </span>{" "}
            <span className={`ed-diff-${change.status}`}>{t(change.status)}</span>
            {change.fields && change.fields.length > 0 ? (
              <div>{t("Fields:") + " "}{change.fields.join(", ")}</div>
            ) : null}
            {change.unchangedActionId ? (
              <div>{t("Unchanged action:") + " "}{change.unchangedActionId}</div>
            ) : null}
            {change.before !== undefined ? (
              <pre>{t("Before:") + " "}{prettyJson(change.before)}</pre>
            ) : null}
            {change.after !== undefined ? (
              <pre>{t("After:") + " "}{prettyJson(change.after)}</pre>
            ) : null}
          </div>
        ))}
        {proposal.diff.elementOrder.map((order) => (
          <div key={order.pageId} className="ed-diff-change">
            <span className="ed-diff-kind">
              {t("Element order on page") + " "}{order.pageId}
            </span>
            <pre>{t("Before:") + " "}{JSON.stringify(order.before)}</pre>
            <pre>{t("After:") + " "}{JSON.stringify(order.after)}</pre>
          </div>
        ))}
      </div>
      <p className="ed-status">
        {proposal.operations.length} {" " + t("operation(s); validation")}{" "}
        {proposal.validation.valid ? t("passed") : t("failed")}.
      </p>
      </details>
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          {studioStatus(t, error)}
        </p>
      ) : null}
      <div className="ed-actions">
        <button
          type="button"
          className="ed-button"
          onClick={() => onPreview(proposal.proposalId)}
        >
          <Eye size={16} aria-hidden /> {t("Preview candidate")}</button>
        <button
          type="button"
          className="ed-button ed-button-primary"
          disabled={
            pending || busy || !isPending || retainedOperation !== null || recoveryActive
          }
          onClick={() => apply()}
        >
          {pending ? t("Applying…") : t("Apply proposal")}
        </button>
        <button
          type="button"
          className="ed-button ed-button-danger"
          disabled={
            pending || busy || !isPending || retainedOperation !== null || recoveryActive
          }
          onClick={() => reject()}
        >
          {pending ? t("Rejecting…") : t("Reject proposal")}
        </button>
      </div>
      {retainedOperation ? (
        <p className="ed-status">
          The {t(retainedOperation.kind)} {" " + t("response was lost. Retry it from the notice above, or abandon it there.")}</p>
      ) : null}
      {!isPending ? (
        <p className="ed-status">
          {t("This proposal is terminal; it cannot be applied or rejected again.")}</p>
      ) : null}
    </section>
  );
}
