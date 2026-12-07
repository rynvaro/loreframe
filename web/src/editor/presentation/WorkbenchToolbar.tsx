import { ArrowLeft, ExternalLink, History, Save } from "lucide-react";
import { useStudioText } from "../studio-copy";
import type { WorkSummary } from "../../api";

interface ToolbarProps {
  works: readonly WorkSummary[];
  openWorkId: string | null;
  openTitle?: string;
  workSelectionBlocked: boolean;
  hasHead: boolean;
  dirty: boolean;
  isSaved: boolean;
  saving: boolean;
  saveBlocked: boolean;
  discardBlocked: boolean;
  onSwitchWork: (workId: string) => void;
  onNewWork: () => void;
  onSave: () => void;
  onDiscard: () => void;
  onLibrary: () => void;
  onHistory: () => void;
  playHref?: string;
  onPreview: () => void;
  viewBlocked: boolean;
  versionsActive: boolean;
}

export function WorkbenchToolbar(props: ToolbarProps) {
  const { works, openWorkId, openTitle, workSelectionBlocked, hasHead, dirty, isSaved, saving, saveBlocked, discardBlocked,
    onSwitchWork, onNewWork, onSave, onDiscard, onLibrary, onHistory, playHref, onPreview, viewBlocked, versionsActive } = props;
  const t = useStudioText();
  const workSelector = <>
    <label htmlFor="work-select">{t("Work:")} </label>
    <select id="work-select" value={openWorkId ?? ""} disabled={workSelectionBlocked}
      onChange={event => { if (event.target.value) onSwitchWork(event.target.value); }}>
      <option value="">{t("Select a work")}</option>
      {openWorkId && openTitle && !works.some(work => work.workId === openWorkId)
        ? <option value={openWorkId}>{openTitle}</option> : null}
      {works.map(work => <option key={work.workId} value={work.workId}>{work.title}</option>)}
    </select>
    <button type="button" className="ed-button" disabled={workSelectionBlocked} onClick={onNewWork}>{t("New work")}</button>
  </>;
  if (!hasHead) return workSelector;
  return <div className="studio-work-header">
    <button type="button" className="ed-button studio-return" onClick={onLibrary} disabled={workSelectionBlocked}>
      <ArrowLeft aria-hidden size={16} /> {t("My stories")}
    </button>
    <div className="studio-work-identity">
      <h2>{openTitle}</h2>
      {dirty ? <span className="ed-dirty">{t("● Unsaved edits")}</span> :
        isSaved ? <span className="studio-saved">{t("● Saved")}</span> : null}
    </div>
    <div className="studio-work-actions">
      <button type="button" className="ed-button" aria-pressed={versionsActive} disabled={viewBlocked} onClick={onHistory}>
        <History aria-hidden size={16} /> {t("Versions")}
      </button>
      <button type="button" className="ed-button ed-button-primary" disabled={saveBlocked} onClick={onSave}>
        <Save aria-hidden size={16} /> {t(saving ? "Saving…" : "Save")}
      </button>
      {playHref && <a className="ed-button studio-play-action" href={playHref} target="_blank" rel="noopener" aria-label={t("Play saved (opens in a new tab)")}
        title={t("Open the saved version in a new tab.")}>
        <ExternalLink aria-hidden size={16} /> {t("Play saved")}
      </a>}
      <details className="studio-work-tools">
        <summary>{t("Work tools")}</summary>
        <div className="studio-work-tools-body">
          {workSelector}
          <button type="button" className="ed-button" disabled={viewBlocked} onClick={onPreview}>{t("Preview")}</button>
          <button type="button" className="ed-button" disabled={discardBlocked} onClick={onDiscard}>{t("Discard")}</button>
        </div>
      </details>
    </div>
  </div>;
}
