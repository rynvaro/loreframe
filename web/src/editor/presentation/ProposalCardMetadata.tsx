import type { ProposalSummary } from "../../api";
import { useLocale } from "../../application/locale";
import { proposalLifecycleLabel, useStudioText } from "../studio-copy";

export function ProposalCardMetadata({ proposal }: { proposal?: ProposalSummary }) {
  const t = useStudioText();
  const { locale } = useLocale();
  const headline = proposal?.headline;
  const timestamp = proposal?.createdAt ? new Date(proposal.createdAt) : null;
  const title = headline ? t("{change} {resource}", {
    change: t(headline.status), resource: t(headline.kind),
  }) + (headline.label ? ": " + headline.label : "") : t("Proposal");
  return <>
    <strong>{title}</strong>
    <div className="studio-proposal-meta">
      <span className="studio-source-label">{proposal ? proposalLifecycleLabel(proposal.status, t) : t("Proposal saved")}</span>
      {timestamp && Number.isFinite(timestamp.valueOf()) && <time dateTime={proposal?.createdAt}>
        {new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" }).format(timestamp)}
      </time>}
    </div>
  </>;
}
