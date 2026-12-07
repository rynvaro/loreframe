import { ArrowLeft, ExternalLink, History, Save } from "lucide-react";
import { useEffect, useState } from "react";
import { studioStatus, useStudioText } from "../studio-copy";
import type { WorkSummary } from "../../api";

type Receipt = { notice: string; label: string };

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
  savedPlayBlocked: boolean;
  onPreview: () => void;
  viewBlocked: boolean;
  versionsActive: boolean;
  revisionReceipt: Receipt | null;
}

function RevisionReceipt({ receipt, onHistory, disabled, inVersions }: {
  receipt: Receipt; onHistory: () => void; disabled: boolean; inVersions: boolean;
}) {
  const t = useStudioText();
  const [visible, setVisible] = useState(true);
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  useEffect(() => {
    if (!inVersions && (hovered || focused)) return;
    const timer = window.setTimeout(() => setVisible(false), 9000);
    return () => window.clearTimeout(timer);
  }, [hovered, focused, inVersions]);
  if (!visible || inVersions) return null;
  return <div className="studio-revision-receipt" onMouseEnter={() => setHovered(true)} onMouseLeave={() => setHovered(false)}>
    <span role="status" className="studio-visually-hidden">{studioStatus(t, receipt.notice)}</span>
    <span aria-hidden>{t(receipt.label)}</span>
    <button type="button" className="ed-button" disabled={disabled}
      onFocus={() => setFocused(true)} onBlur={() => setFocused(false)}
      onClick={() => { setVisible(false); onHistory(); }}>{t("View versions")}</button>
  </div>;
}

export function WorkbenchToolbar(props: ToolbarProps) {
  const { works, openWorkId, openTitle, workSelectionBlocked, hasHead, dirty, isSaved, saving, saveBlocked, discardBlocked,
    onSwitchWork, onNewWork, onSave, onDiscard, onLibrary, onHistory, playHref, savedPlayBlocked, onPreview, viewBlocked, versionsActive } = props;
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
      {savedPlayBlocked ? <button type="button" disabled className="ed-button studio-play-action"
        aria-label={t("Play saved unavailable while confirming the current version")}
        title={t("Confirm the current version before opening saved play.")}>
        <ExternalLink aria-hidden size={16} /> {t("Play saved")}
      </button> : playHref && <a className="ed-button studio-play-action" href={playHref} target="_blank" rel="noopener"
        aria-label={t("Play saved (opens in a new tab)")} title={t("Open the saved version in a new tab.")}>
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
    {props.revisionReceipt && <RevisionReceipt key={props.revisionReceipt.notice}
      receipt={props.revisionReceipt} onHistory={onHistory} disabled={viewBlocked} inVersions={versionsActive} />}
  </div>;
}
