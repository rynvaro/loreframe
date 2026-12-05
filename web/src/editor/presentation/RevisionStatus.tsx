import type { ReactNode } from "react";
import type { RevisionDetail } from "../../api";
import type { CleanupFailure } from "../../sessions/cleanup";
import { describeHeadOperation } from "../domain/head-operation";
import type { EditorSnapshot } from "../domain/workbench-state";

type Status = Pick<EditorSnapshot,
  "recovery" | "bufferBase" | "notice" | "error" | "inspectedHead" | "committedRevisionId" |
  "staleHead" | "busy" | "formInvalid">;

interface RevisionStatusProps extends Status {
  head: RevisionDetail;
  operationCount: number;
  cleanupFailure: CleanupFailure | null;
  abandonArmed: boolean;
  onSetAbandonArmed: (armed: boolean) => void;
  onRetryRecovery: () => void;
  onAbandonRecovery: () => void;
  onRetryCleanup: () => void;
  onReload: () => void;
  children?: ReactNode;
}

export function RevisionStatus({
  head, operationCount, recovery, bufferBase, notice, error, inspectedHead, committedRevisionId,
  staleHead, busy, formInvalid, cleanupFailure, abandonArmed, onSetAbandonArmed, onRetryRecovery,
  onAbandonRecovery, onRetryCleanup, onReload, children,
}: RevisionStatusProps) {
  return (
    <div className="ed-panel">
      <h2>{head.title}</h2>
      <p className="ed-status">
        {recovery.kind === "sync-required" ? "Last loaded revision" : "Head revision"} {head.revisionId} ({head.source});{" "}
        {operationCount} buffered operation(s).
        {operationCount > 0 && bufferBase && bufferBase !== head.revisionId
          ? ` Buffer is based on ${bufferBase}; the head has advanced.`
          : ""}
      </p>
      {notice ? (
        <p className="ed-status ed-status-success" role="status">
          {notice}
        </p>
      ) : null}
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          {error}
        </p>
      ) : null}
      {inspectedHead ? (
        <p className="ed-status" role="status">
          Current head is {inspectedHead}; your edits are based on{" "}
          {bufferBase ?? head.revisionId}.
        </p>
      ) : null}
      {recovery.kind === "unknown" ? (
        <p className="ed-status ed-status-error" role="alert">
          Unresolved {describeHeadOperation(recovery.operation)}: the
          response was lost. The outcome is unknown — the request
          may have committed. Retry the exact request, or abandon
          it. Abandoning does not roll it back; reload the head
          to reconcile.{" "}
          <button
            type="button"
            className="ed-button"
            disabled={busy}
            onClick={onRetryRecovery}
          >
            Retry the same {recovery.operation.kind}
          </button>{" "}
          {abandonArmed ? (
            <>
              <span>
                The server may have committed this request.
                Abandoning drops the retry handle.{" "}
              </span>
              <button
                type="button"
                className="ed-button"
                disabled={busy}
                onClick={onAbandonRecovery}
              >
                Confirm abandon
              </button>{" "}
              <button
                type="button"
                className="ed-button"
                onClick={() => onSetAbandonArmed(false)}
              >
                Cancel
              </button>
            </>
          ) : (
            <button
              type="button"
              className="ed-button"
              disabled={busy}
              onClick={() => onSetAbandonArmed(true)}
            >
              Abandon
            </button>
          )}
        </p>
      ) : null}
      {recovery.kind === "sync-required" ? (
        <p className="ed-status" role="status">
          Head sync required: {recovery.reason}
        </p>
      ) : null}
      {committedRevisionId ? (
        <p className="ed-status" role="status">
          Committed revision {committedRevisionId} is saved; reload the
          head to see it.
        </p>
      ) : null}
      {cleanupFailure ? (
        <p className="ed-status ed-status-error" role="alert">
          Could not close the {cleanupFailure.kind} session{" "}
          {cleanupFailure.sessionId}: {cleanupFailure.message}. The
          session may still be alive on the server.{" "}
          <button
            type="button"
            className="ed-button"
            onClick={onRetryCleanup}
          >
            Retry close
          </button>
        </p>
      ) : null}
      {staleHead || committedRevisionId || recovery.kind === "sync-required" ? (
        <button
          type="button"
          className="ed-button"
          disabled={busy || recovery.kind === "unknown" || formInvalid}
          onClick={onReload}
        >
          Reload head{staleHead ? ` ${staleHead}` : ""}
        </button>
      ) : null}
      {children}
    </div>
  );
}

export function DraftConfirmation({ message, saveBlocked, discardBlocked, onSave, onDiscard, onCancel }: {
  message: string;
  saveBlocked: boolean;
  discardBlocked: boolean;
  onSave?: () => void;
  onDiscard: () => void;
  onCancel: () => void;
}) {
  return (
    <div
      className="ed-confirm"
      role="alertdialog"
      aria-label="Unsaved edits"
    >
      <p>{message}</p>
      <div className="ed-actions">
        {onSave ? (
          <button
            type="button"
            className="ed-button ed-button-primary"
            disabled={saveBlocked}
            onClick={onSave}
          >
            Save and continue
          </button>
        ) : null}
        <button
          type="button"
          className="ed-button"
          disabled={discardBlocked}
          onClick={onDiscard}
        >
          Discard and continue
        </button>
        <button
          type="button"
          className="ed-button"
          onClick={onCancel}
        >
          Cancel
        </button>
      </div>
    </div>
  );
}
