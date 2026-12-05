import type { WorkSummary } from "../../api";

interface ToolbarProps {
  works: readonly WorkSummary[];
  openWorkId: string | null;
  workSelectionBlocked: boolean;
  hasHead: boolean;
  dirty: boolean;
  saving: boolean;
  saveBlocked: boolean;
  discardBlocked: boolean;
  onSwitchWork: (workId: string) => void;
  onNewWork: () => void;
  onSave: () => void;
  onDiscard: () => void;
}

export function WorkbenchToolbar({
  works, openWorkId, workSelectionBlocked, hasHead, dirty, saving, saveBlocked, discardBlocked,
  onSwitchWork, onNewWork, onSave, onDiscard,
}: ToolbarProps) {
  return (
    <>
      <label htmlFor="work-select">Work: </label>
      <select
        id="work-select"
        value={openWorkId ?? ""}
        disabled={workSelectionBlocked}
        onChange={(event) => {
          if (event.target.value) onSwitchWork(event.target.value);
        }}
      >
        <option value="">Select a work</option>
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
        New work
      </button>
      {hasHead ? (
        <>
          <button
            type="button"
            className="ed-button ed-button-primary"
            disabled={saveBlocked}
            onClick={onSave}
          >
            {saving ? "Saving…" : "Save"}
          </button>
          <button
            type="button"
            className="ed-button"
            disabled={discardBlocked}
            onClick={onDiscard}
          >
            Discard
          </button>
          {dirty ? <span className="ed-dirty">● Unsaved edits</span> : null}
        </>
      ) : null}
    </>
  );
}
