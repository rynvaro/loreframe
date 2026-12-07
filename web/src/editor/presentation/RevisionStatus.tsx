import { studioOperation, studioStatus, useStudioText } from "../studio-copy";
import type { ReactNode } from "react";
import type { RevisionDetail } from "../../api";
import type { CleanupFailure } from "../../sessions/cleanup";
import type { EditorSnapshot } from "../domain/workbench-state";

type Status = Pick<EditorSnapshot,
  "recovery" | "bufferBase" | "notice" | "error" | "inspectedHead" | "committedRevisionId" |
  "staleHead" | "busy" | "formInvalid">;

interface RevisionStatusProps extends Status {
  head: RevisionDetail;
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
  head, recovery, bufferBase, notice, error, inspectedHead, committedRevisionId,
  staleHead, busy, formInvalid, cleanupFailure, abandonArmed, onSetAbandonArmed, onRetryRecovery,
  onAbandonRecovery, onRetryCleanup, onReload, children,
}: RevisionStatusProps) {
  const t = useStudioText();
  return (
    <div className="studio-revision-notices">
      {notice ? (
        <p className="ed-status ed-status-success" role="status">
          {studioStatus(t, notice)}
        </p>
      ) : null}
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          {studioStatus(t, error)}
        </p>
      ) : null}
      {inspectedHead ? (
        <p className="ed-status" role="status">
          {t("Current head is") + " "}{inspectedHead}{t("; your edits are based on")}{" "}
          {bufferBase ?? head.revisionId}.
        </p>
      ) : null}
      {recovery.kind === "unknown" ? (
        <p className="ed-status ed-status-error" role="alert">
          {t("Unresolved") + " "}{studioOperation(t, recovery.operation)}{t(": the response was lost. The outcome is unknown — the request may have committed. Retry the exact request, or abandon it. Abandoning does not roll it back; reload the head to reconcile.")}{" "}
          <button
            type="button"
            className="ed-button"
            disabled={busy}
            onClick={onRetryRecovery}
          >
            {t("Retry the same") + " "}{t(recovery.operation.kind)}
          </button>{" "}
          {abandonArmed ? (
            <>
              <span>
                {t("The server may have committed this request. Abandoning drops the retry handle.")}{" "}
              </span>
              <button
                type="button"
                className="ed-button"
                disabled={busy}
                onClick={onAbandonRecovery}
              >
                {t("Confirm abandon")}</button>{" "}
              <button
                type="button"
                className="ed-button"
                onClick={() => onSetAbandonArmed(false)}
              >
                {t("Cancel")}</button>
            </>
          ) : (
            <button
              type="button"
              className="ed-button"
              disabled={busy}
              onClick={() => onSetAbandonArmed(true)}
            >
              {t("Abandon")}</button>
          )}
        </p>
      ) : null}
      {recovery.kind === "sync-required" ? (
        <p className="ed-status" role="status">
          {t("Head sync required:") + " "}{studioStatus(t, recovery.reason)}
        </p>
      ) : null}
      {committedRevisionId ? (
        <p className="ed-status" role="status">
          {t("Committed revision") + " "}{committedRevisionId} {" " + t("is saved; reload the head to see it.")}</p>
      ) : null}
      {cleanupFailure ? (
        <p className="ed-status ed-status-error" role="alert">
          {t("Could not close the") + " "}{t(cleanupFailure.kind)} {" " + t("session")}{" "}
          {cleanupFailure.sessionId}: {studioStatus(t, cleanupFailure.message)}{t(". The session may still be alive on the server.")}{" "}
          <button
            type="button"
            className="ed-button"
            onClick={onRetryCleanup}
          >
            {t("Retry close")}</button>
        </p>
      ) : null}
      {staleHead || committedRevisionId || recovery.kind === "sync-required" ? (
        <button
          type="button"
          className="ed-button"
          disabled={busy || recovery.kind === "unknown" || formInvalid}
          onClick={onReload}
        >
          {t("Reload head")}{staleHead ? ` ${staleHead}` : ""}
        </button>
      ) : null}
      {children}
    </div>
  );
}

export function RevisionDetails({ head, operationCount, bufferBase, recovery }: Pick<RevisionStatusProps,
  "head" | "bufferBase" | "recovery"> & { operationCount: number }) {
  const t = useStudioText();
  return (
    <details className="studio-diagnostics">
      <summary>{t("Revision details")}</summary>
      <p className="ed-status">
        {recovery.kind === "sync-required" ? t("Last loaded revision") : t("Head revision")} {head.revisionId} ({t(head.source)});{" "}
        {operationCount} {" " + t("buffered operation(s).")}{operationCount > 0 && bufferBase && bufferBase !== head.revisionId
          ? " " + t("Buffer is based on {id}; the head has advanced.", { id: bufferBase })
          : ""}
      </p>
    </details>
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
  const t = useStudioText();
  return (
    <div
      className="ed-confirm"
      role="alertdialog"
      aria-label={t("Unsaved edits")}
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
            {t("Save and continue")}</button>
        ) : null}
        <button
          type="button"
          className="ed-button"
          disabled={discardBlocked}
          onClick={onDiscard}
        >
          {t("Discard and continue")}</button>
        <button
          type="button"
          className="ed-button"
          onClick={onCancel}
        >
          {t("Cancel")}</button>
      </div>
    </div>
  );
}
