import type { ReactNode } from "react";
import { Archive, Clock3, ExternalLink } from "lucide-react";
import { playPath } from "../application/navigation";
import { studioStatus, useStudioText } from "./studio-copy";
import { useRevisionHistory, type HistoryPanelProps } from "./use-revision-history";

export type { HistoryPanelProps } from "./use-revision-history";

export function HistoryPanel(props: HistoryPanelProps & { renderPreview?: (revisionId: string) => ReactNode }) {
  const t = useStudioText();
  const { headRevisionId, onPreviewRevision, workId, busy, recoveryActive, retainedOperation } = props;
  const { revisions, revisionsHasMore, selected, error, pending, loading, loadMoreRevisions, inspect, requestRestore } = useRevisionHistory(props);
  return (
    <section className="studio-versions" aria-label={t("Versions")}>
      <div className="ed-panel studio-version-list">
      <span className="studio-eyebrow"><Clock3 size={15} aria-hidden /> {t("Saved history")}</span>
      <h2>{t("Versions")}</h2>
      <p className="ed-status">{t("Inspect earlier saved versions. Restoring creates a new saved version.")}</p>
      {loading ? <p className="ed-status">{t("Loading revisions…")}</p> : null}
      <ul className="ed-list">
        {revisions.map((revision, index) => (
          <li key={revision.revisionId} data-selected={selected?.revisionId === revision.revisionId}>
            <span>
              <strong>{t("Version {number}", { number: index + 1 })}</strong><br />
              {revision.title} — {t(revision.source)}
              {revision.revisionId === headRevisionId ? " " + t("(head)") : ""}
              <br />
              <span className="ed-status">{revision.createdAt}</span>
            </span>
            <span className="ed-spacer" />
            <button
              type="button"
              className="ed-button"
              onClick={() => void inspect(revision.revisionId)}
            >
              {t("Inspect")}</button>
          </li>
        ))}
      </ul>
      {revisionsHasMore ? (
        <button
          type="button"
          className="ed-button"
          disabled={loading}
          onClick={() => void loadMoreRevisions()}
        >
          {t("Load more revisions")}</button>
      ) : null}
      {error && !selected ? <p className="ed-status ed-status-error" role="alert">{studioStatus(t, error)}</p> : null}
      </div>
      {selected ? (
        <section className="ed-panel studio-version-detail" aria-label={t("Selected version")}>
          <span className="studio-eyebrow">{t(selected.revisionId === headRevisionId ? "Current saved version" : "Historical version")} · {t("Read only")}</span>
          <h3>{selected.title}</h3>
          <p className="ed-status">{t(selected.source)} · <time dateTime={selected.createdAt}>{selected.createdAt}</time></p>
          <details className="studio-diagnostics">
            <summary>{t("Version identifiers")}</summary>
            <p className="ed-status">{selected.revisionId}{t("; parent")} {selected.parentRevisionId ?? t("none")}</p>
          </details>
          <p className="ed-status">
            {Object.keys(selected.definition.characters).length} {" " + t("character(s),")}{" "}
            {Object.keys(selected.definition.pages).length} {" " + t("page(s),")}{" "}
            {Object.keys(selected.definition.actions).length} {" " + t("action(s),")}{" "}
            {Object.keys(selected.definition.worldbook).length} {" " + t("worldbook entries.")}</p>
          {error ? (
            <p className="ed-status ed-status-error" role="alert">
              {studioStatus(t, error)}
            </p>
          ) : null}
          <div className="ed-actions">
            <button
              type="button"
              className="ed-button"
              onClick={() => onPreviewRevision(selected.revisionId)}
            >
              {t("Preview this revision")}</button>
            <a className="ed-button" href={playPath(workId, selected.revisionId)} target="_blank" rel="noopener" aria-label={t("Play this revision (opens in a new tab)")}>
              <ExternalLink aria-hidden size={16} /> {t("Play this revision")}
            </a>
            <button
              type="button"
              className="ed-button ed-button-primary"
              disabled={
                pending ||
                busy ||
                retainedOperation !== null ||
                recoveryActive ||
                selected.revisionId === headRevisionId
              }
              onClick={requestRestore}
            >
              {pending ? t("Restoring…") : t("Restore as new head")}
            </button>
            {retainedOperation ? (
              <p className="ed-status">
                {t("The restore response was lost. Retry it from the notice above, or abandon it there.")}</p>
            ) : null}
          </div>
          {props.renderPreview?.(selected.revisionId)}
        </section>
      ) : <section className="ed-panel studio-workspace-empty">
        <Archive size={24} aria-hidden />
        <h3>{t("Inspect a saved version")}</h3>
        <p>{t("Select a version to see its details, preview it, or play it without changing this story.")}</p>
      </section>}
    </section>
  );
}
