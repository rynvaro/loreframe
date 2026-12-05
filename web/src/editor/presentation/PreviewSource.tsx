import type { PreviewChoice } from "../domain/editor-contracts";

export function PreviewSource({ choice, revisionId, proposalId, manualBlocked, onChoice }: {
  choice: PreviewChoice;
  revisionId: string;
  proposalId: string | null;
  manualBlocked: boolean;
  onChoice: (choice: PreviewChoice) => void;
}) {
  return (
    <div className="ed-panel">
      <h2>Preview source</h2>
      <div className="ed-actions">
        <button
          type="button"
          className="ed-button"
          aria-pressed={choice.kind === "revision"}
          onClick={() =>
            onChoice({
              kind: "revision",
              revisionId,
            })
          }
        >
          Saved revision
        </button>
        <button
          type="button"
          className="ed-button"
          aria-pressed={choice.kind === "manual"}
          // A manual preview omits invalid draft text from
          // its operations: block it while a field is invalid
          // instead of showing a candidate that disagrees
          // with what the author sees.
          disabled={manualBlocked}
          onClick={() => onChoice({ kind: "manual" })}
        >
          Unsaved edits
        </button>
        <button
          type="button"
          className="ed-button"
          aria-pressed={choice.kind === "proposal"}
          disabled={!proposalId}
          onClick={() =>
            proposalId &&
            onChoice({
              kind: "proposal",
              proposalId,
            })
          }
        >
          Proposal
          {proposalId ? ` ${proposalId}` : ""}
        </button>
      </div>
    </div>
  );
}
