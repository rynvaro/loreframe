// Shared preview controller (D5 section 8, D7 section 7). Preview
// reuses the T11 PageRenderer in editor mode and never creates a
// play session or writes a revision. The source identity is
// validated against the actual envelope before rendering: a saved
// revision requires the matching revisionId; manual and proposal
// candidates omit it and carry base/proposal identity instead. A
// mismatch is an error, never a silently rendered wrong source.
// Chat input is always disabled in preview; element clicks select
// the element for editing instead of dispatching gameplay.
//
// The preview is built from the exact source definition (review
// fix): a revision preview uses the revision's own snapshot, a
// proposal preview uses the durable candidate, and only a manual
// preview uses the working definition. The page list, opening,
// default page and source label all come from that definition, so
// a proposal-added page and a historical-only page preview
// correctly and a historical opening is never replaced by current
// unsaved text. The proposal base is validated against the durable
// detail as well as the source identity, and the returned page ID
// must exist in the source definition. The previous PageView is
// hidden while a new source loads. Historical and proposal elements
// are never selected into the current edit buffer (allowSelect).

import { useEffect, useRef, useState } from "react";
import {
  createViewAssetResolver,
  PageRenderer,
  type PageView,
} from "../renderer";
import {
  describeApiError,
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
 * When the durable proposal base and the exact source definition
 * are provided, the envelope's base and returned page ID are
 * validated against them as well.
 */
export function validatePreviewIdentity(
  requested: PreviewChoice,
  baseRevisionId: string,
  response: PreviewResponse,
  options?: { proposalBase?: string; sourceDefinition?: WorkDefinition },
): string | null {
  const source = response.source;
  const viewRevisionId = (response.pageView as { revisionId?: unknown })
    .revisionId;
  const viewPageId = (response.pageView as { page?: { id?: unknown } }).page
    ?.id;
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
      break;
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
      break;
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
      if (
        options?.proposalBase !== undefined &&
        source.baseRevisionId !== options.proposalBase
      ) {
        return `proposal preview base ${source.baseRevisionId ?? "missing"} does not match durable base ${options.proposalBase}`;
      }
      break;
  }
  if (
    typeof viewPageId === "string" &&
    options?.sourceDefinition &&
    !options.sourceDefinition.pages[viewPageId]
  ) {
    return `preview page ${viewPageId} does not exist in the ${requested.kind} source definition`;
  }
  return null;
}

export interface PreviewPaneProps {
  client: LoreFrameClient;
  workId: string;
  definition: WorkDefinition;
  choice: PreviewChoice;
  baseRevisionId: string;
  /** Raw operations text for a manual source (never re-serialized). */
  operationsText: string | null;
  /** Whether a clicked element may be selected into the edit buffer. */
  allowSelect: boolean;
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
  allowSelect,
  selectedElementId,
  onSelectElement,
}: PreviewPaneProps) {
  const [pageId, setPageId] = useState<string>(definition.entryPageId);
  const [sourceDefinition, setSourceDefinition] =
    useState<WorkDefinition | null>(null);
  const [preview, setPreview] = useState<PreviewResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  const choiceKey = JSON.stringify(choice);
  const prevChoiceKeyRef = useRef(choiceKey);
  // Only a manual source depends on the working definition; a
  // revision/proposal preview must not refetch on every edit.
  const manualDefinition = choice.kind === "manual" ? definition : null;
  useEffect(() => {
    const sourceChanged = prevChoiceKeyRef.current !== choiceKey;
    prevChoiceKeyRef.current = choiceKey;
    let cancelled = false;
    if (sourceChanged) {
      // Hide the obsolete view while the new source loads: the old
      // PageView must never sit under the new source label.
      setPreview(null);
      setError(null);
    }
    setLoading(true);
    const run = async () => {
      try {
        let sourceDef: WorkDefinition;
        let proposalBase: string | undefined;
        if (choice.kind === "revision") {
          sourceDef = (
            await client.getRevision(workId, choice.revisionId)
          ).definition;
        } else if (choice.kind === "proposal") {
          const detail = await client.getProposal(choice.proposalId);
          sourceDef = detail.candidate;
          proposalBase = detail.baseRevisionId;
        } else {
          sourceDef = manualDefinition ?? definition;
        }
        if (cancelled) return;
        const effectivePageId = sourceDef.pages[pageId]
          ? pageId
          : sourceDef.entryPageId;
        if (effectivePageId !== pageId) setPageId(effectivePageId);
        setSourceDefinition(sourceDef);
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
        const response = await client.preview(
          workId,
          effectivePageId,
          source,
        );
        if (cancelled) return;
        const problem = validatePreviewIdentity(
          choice,
          baseRevisionId,
          response,
          { proposalBase, sourceDefinition: sourceDef },
        );
        if (problem !== null) {
          setPreview(null);
          setError(problem);
          return;
        }
        setPreview(response);
      } catch (err) {
        if (cancelled) return;
        setPreview(null);
        setError(describeApiError(err));
      } finally {
        if (!cancelled) setLoading(false);
      }
    };
    void run();
    return () => {
      cancelled = true;
    };
    // choiceKey serializes the choice so the effect refires when the
    // source changes; operationsText is part of the manual source.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    client,
    workId,
    pageId,
    choiceKey,
    baseRevisionId,
    operationsText,
    manualDefinition,
  ]);

  // The page list, opening and default page come from the exact
  // source definition, never the working definition.
  const pages = sourceDefinition ?? definition;
  const pageIds = Object.keys(pages.pages).sort();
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
                {pages.pages[id].title} ({id})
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
          onSelect={
            allowSelect
              ? (elementId) => onSelectElement(pageId, elementId)
              : undefined
          }
          conversation={
            view.page.layout.kind === "chat" && pages.opening.text ? (
              <p>
                {pages.opening.text}
              </p>
            ) : undefined
          }
        />
      ) : null}
    </div>
  );
}
