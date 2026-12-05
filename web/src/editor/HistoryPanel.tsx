import { studioStatus, useStudioText } from "./studio-copy";
import { useRevisionHistory, type HistoryPanelProps } from "./use-revision-history";

export type { HistoryPanelProps } from "./use-revision-history";

export function HistoryPanel(props: HistoryPanelProps) {
  const t = useStudioText();
  const { headRevisionId, onPreviewRevision, onPlayRevision, busy, recoveryActive, retainedOperation } = props;
  const { revisions, revisionsHasMore, selected, error, pending, loading, loadMoreRevisions, inspect, requestRestore } = useRevisionHistory(props);
  return (
    <div className="ed-panel">
      <h2>{t("History")}</h2>
      {loading ? <p className="ed-status">{t("Loading revisions…")}</p> : null}
      <ul className="ed-list">
        {revisions.map((revision) => (
          <li key={revision.revisionId}>
            <span>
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
      {selected ? (
        <div>
          <h3>
            {selected.title} ({selected.revisionId})
          </h3>
          <p className="ed-status">
            {t("Source") + " "}{t(selected.source)}{t("; parent")}{" "}
            {selected.parentRevisionId ?? t("none")}{t("; created")}{" "}
            {selected.createdAt}.
          </p>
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
            <button
              type="button"
              className="ed-button"
              onClick={() => onPlayRevision(selected.revisionId)}
            >
              {t("Play this revision")}</button>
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
        </div>
      ) : null}
    </div>
  );
}
