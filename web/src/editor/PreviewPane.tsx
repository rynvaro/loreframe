// Shared preview controller (D5 section 8, D7 section 7). Preview
// reuses the T11 PageRenderer in editor mode and never creates a
// play session or writes a revision. The source identity is
// validated against the actual envelope before rendering: a saved
// revision requires the matching revisionId; manual and proposal
// candidates omit it and carry base/proposal identity instead. A
// mismatch is an error, never a silently rendered wrong source.
// Chat input is always disabled in preview; element clicks select
// the element for editing instead of dispatching gameplay.

import { useEffect, useState } from "react";
import {
  createViewAssetResolver,
  PageRenderer,
  type PageView,
} from "../renderer";
import {
  LoreFrameClient,
  type PreviewResponse,
  type PreviewSource,
  type WorkDefinition,
} from "./api";

export type PreviewChoice =
  | { kind: "revision"; revisionId: string }
  | { kind: "manual" }
  | { kind: "proposal"; proposalId: string };

export function previewChoiceLabel(choice: PreviewChoice): string {
  switch (choice.kind) {
    case "revision":
      return `saved revision ${choice.revisionId}`;
    case "manual":
      return "unsaved manual candidate";
    case "proposal":
      return `proposal ${choice.proposalId}`;
  }
}

/**
 * Validate the preview envelope against the requested source (D7
 * section 7). Returns an error message, or null when the identity
 * matches. No fake revision ID is ever accepted for unsaved content.
 */
export function validatePreviewIdentity(
  requested: PreviewChoice,
  baseRevisionId: string,
  response: PreviewResponse,
): string | null {
  const source = response.source;
  const viewRevisionId = (response.pageView as { revisionId?: unknown })
    .revisionId;
  switch (requested.kind) {
    case "revision":
      if (source.kind !== "revision") {
        return `preview source is ${source.kind}, expected revision`;
      }
      if (source.revisionId !== requested.revisionId) {
        return `preview revision ${source.revisionId ?? "missing"} does not match requested ${requested.revisionId}`;
      }
      if (viewRevisionId !== requested.revisionId) {
        return "preview PageView revision does not match the requested revision";
      }
      return null;
    case "manual":
      if (source.kind !== "manual") {
        return `preview source is ${source.kind}, expected manual`;
      }
      if (source.revisionId !== undefined) {
        return "manual preview must not carry a revisionId";
      }
      if (viewRevisionId !== undefined) {
        return "manual preview PageView must not carry a revisionId";
      }
      if (source.baseRevisionId !== baseRevisionId) {
        return `manual preview base ${source.baseRevisionId ?? "missing"} does not match ${baseRevisionId}`;
      }
      return null;
    case "proposal":
      if (source.kind !== "proposal") {
        return `preview source is ${source.kind}, expected proposal`;
      }
      if (source.revisionId !== undefined) {
        return "proposal preview must not carry a revisionId";
      }
      if (viewRevisionId !== undefined) {
        return "proposal preview PageView must not carry a revisionId";
      }
      if (source.proposalId !== requested.proposalId) {
        return `preview proposal ${source.proposalId ?? "missing"} does not match requested ${requested.proposalId}`;
      }
      if (!source.proposalStatus) {
        return "proposal preview must carry the proposal status";
      }
      return null;
  }
}

export interface PreviewPaneProps {
  client: LoreFrameClient;
  workId: string;
  definition: WorkDefinition;
  choice: PreviewChoice;
  baseRevisionId: string;
  /** Raw operations text for a manual source (never re-serialized). */
  operationsText: string | null;
  selectedElementId: string | null;
  onSelectElement: (pageId: string, elementId: string) => void;
}

export function PreviewPane({
  client,
  workId,
  definition,
  choice,
  baseRevisionId,
  operationsText,
  selectedElementId,
  onSelectElement,
}: PreviewPaneProps) {
  const [pageId, setPageId] = useState<string>(definition.entryPageId);
  const [preview, setPreview] = useState<PreviewResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  const choiceKey = JSON.stringify(choice);
  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    const source: PreviewSource =
      choice.kind === "revision"
        ? { kind: "revision", revisionId: choice.revisionId }
        : choice.kind === "manual"
          ? {
              kind: "manual",
              baseRevisionId,
              operationsText: operationsText ?? "[]",
            }
          : { kind: "proposal", proposalId: choice.proposalId };
    client
      .preview(workId, pageId, source)
      .then((response) => {
        if (cancelled) return;
        const problem = validatePreviewIdentity(
          choice,
          baseRevisionId,
          response,
        );
        if (problem !== null) {
          setPreview(null);
          setError(problem);
          return;
        }
        setPreview(response);
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setPreview(null);
        setError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
    // choiceKey serializes the choice so the effect refires when the
    // source changes; operationsText is part of the manual source.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [client, workId, pageId, choiceKey, baseRevisionId, operationsText]);

  const pageIds = Object.keys(definition.pages).sort();
  const view = preview?.pageView as PageView | undefined;
  const assetResolver = view
    ? createViewAssetResolver(
        view,
        (catalogId) => `/api/assets/${catalogId}`,
      )
    : undefined;

  return (
    <div className="ed-panel">
      <h2>Preview</h2>
      <p className="ed-preview-source">
        Source: <strong>{previewChoiceLabel(choice)}</strong>
        {preview?.source.proposalStatus
          ? ` (status: ${preview.source.proposalStatus})`
          : ""}
        {" — "}chat input disabled; clicks select elements for editing.
      </p>
      <div className="ed-field">
        <label>
          Page
          <select
            value={pageId}
            onChange={(event) => setPageId(event.target.value)}
          >
            {pageIds.map((id) => (
              <option key={id} value={id}>
                {definition.pages[id].title} ({id})
              </option>
            ))}
          </select>
        </label>
      </div>
      {loading ? <p className="ed-status">Loading preview…</p> : null}
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          Preview failed: {error}
        </p>
      ) : null}
      {preview && view && assetResolver ? (
        <PageRenderer
          view={preview.pageView}
          mode="editor"
          assetResolver={assetResolver}
          selectedId={selectedElementId ?? undefined}
          onSelect={(elementId) => onSelectElement(pageId, elementId)}
          conversation={
            view.page.layout.kind === "chat" && definition.opening.text ? (
              <p>
                {definition.opening.text}
              </p>
            ) : undefined
          }
        />
      ) : null}
    </div>
  );
}
