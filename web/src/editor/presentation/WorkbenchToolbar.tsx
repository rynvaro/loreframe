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
  onPlay: () => void;
  playBlocked: boolean;
}

export function WorkbenchToolbar({
  works, openWorkId, openTitle, workSelectionBlocked, hasHead, dirty, isSaved, saving, saveBlocked, discardBlocked,
  onSwitchWork, onNewWork, onSave, onDiscard, onLibrary, onHistory, onPlay, playBlocked,
}: ToolbarProps) {
  const t = useStudioText();
  return (
    <>
      <label htmlFor="work-select">{t("Work:")} </label>
      <select
        id="work-select"
        value={openWorkId ?? ""}
        disabled={workSelectionBlocked}
        onChange={(event) => {
          if (event.target.value) onSwitchWork(event.target.value);
        }}
      >
        <option value="">{t("Select a work")}</option>
        {openWorkId && openTitle && !works.some(work => work.workId === openWorkId)
          ? <option value={openWorkId}>{openTitle}</option> : null}
        {works.map((work) => (
          <option key={work.workId} value={work.workId}>
            {work.title}
          </option>
        ))}
      </select>{" "}
      <button
        type="button"
        className="ed-button"
        disabled={workSelectionBlocked}
        onClick={onNewWork}
      >
        {t("New work")}
      </button>
      {hasHead ? (
        <>
          <button
            type="button"
            className="ed-button ed-button-primary"
            disabled={saveBlocked}
            onClick={onSave}
          >
            {t(saving ? "Saving…" : "Save")}
          </button>
          <button
            type="button"
            className="ed-button"
            disabled={discardBlocked}
            onClick={onDiscard}
          >
            {t("Discard")}
          </button>
          {dirty ? <span className="ed-dirty">{t("● Unsaved edits")}</span> :
            isSaved ? <span className="studio-saved">{t("● Saved")}</span> : null}
          <button type="button" className="ed-button" onClick={onLibrary} disabled={workSelectionBlocked}>
            {t("My stories")}
          </button>
          <button type="button" className="ed-button" onClick={onHistory}>{t("History")}</button>
          <button type="button" className="ed-button studio-play-action" onClick={onPlay}
            title={t("Show how the saved story plays.")} disabled={playBlocked}>{t("Play story")}</button>
        </>
      ) : null}
    </>
  );
}
