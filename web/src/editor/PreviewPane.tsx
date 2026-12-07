import { contextualSelectionLabel } from "./resource-selection";
import { usePlayText } from "../application/play-copy";
import { englishStudioText, proposalLifecycleLabel, studioStatus, useStudioText, type StudioText } from "./studio-copy";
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
// must be the page actually requested, not merely a page that
// exists. The previous PageView is hidden while a new source or
// page loads. Historical and proposal elements are never selected
// into the current edit buffer (allowSelect). A manual preview is
// blocked while a field is invalid: its operations omit the
// invalid draft text.

import { useEffect, useRef, useState } from "react";
import {
  createViewAssetResolver,
  PageRenderer,
  type PageView,
} from "../renderer";
import {
  ApiError, describeApiError, type ApiErrorDetail,
  LoreFrameClient,
  type PreviewResponse,
  workAssetImageURL,
  type PreviewSource,
  type WorkDefinition,
} from "../api";

import type { PreviewChoice } from "./domain/editor-contracts";
export type { PreviewChoice } from "./domain/editor-contracts";

export function previewChoiceLabel(choice: PreviewChoice, t: StudioText = englishStudioText): string {
  switch (choice.kind) {
    case "revision":
      return t("saved revision {id}", { id: choice.revisionId });
    case "manual":
      return t("unsaved manual candidate");
    case "proposal":
      return t("proposal {id}", { id: choice.proposalId });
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
  options?: {
    proposalBase?: string;
    sourceDefinition?: WorkDefinition;
    /** The page id the request actually asked for (entry page fallback applied). */
    effectivePageId?: string;
  },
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
    options?.effectivePageId !== undefined &&
    (typeof viewPageId !== "string" || viewPageId.length === 0)
  ) {
    return "preview is missing its page id";
  }
  if (
    options?.effectivePageId !== undefined &&
    typeof viewPageId === "string" &&
    viewPageId !== options.effectivePageId
  ) {
    // The returned page must be the page actually requested (the
    // entry page when the requested page does not exist), not
    // merely some page that exists: a stale or wrong page that
    // passes an existence check would let a click select an
    // element on the wrong page.
    return `preview page ${viewPageId} does not match the requested page ${options.effectivePageId}`;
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
  selectedPageId?: string;
  initialPageId?: string;
  mode?: "standard" | "candidate" | "historical" | "canvas";
  candidateStatus?: NonNullable<PreviewResponse["source"]["proposalStatus"]>;
  onSelectElement: (pageId: string, elementId: string) => void;
  onManualValidation?: (details: readonly ApiErrorDetail[], base: string, operations: string) => void;
  /**
   * A manual preview omits invalid draft text from its
   * operations, so it is blocked while a field is invalid
   * instead of showing a candidate that disagrees with what the
   * author sees.
   */
  manualBlocked: boolean;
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
  selectedPageId,
  initialPageId,
  mode = "standard",
  candidateStatus,
  onSelectElement,
  onManualValidation,
  manualBlocked,
}: PreviewPaneProps) {
  const t = useStudioText();
  const rendererText = usePlayText();
  const [localPageId, setPageId] = useState<string>(initialPageId ?? definition.entryPageId);
  const pageId = selectedPageId ?? localPageId;
  const [sourceDefinition, setSourceDefinition] =
    useState<WorkDefinition | null>(null);
  const [result, setResult] = useState<{ key: string; response: PreviewResponse } | null>(null);
  const manualOperations = choice.kind === "manual" ? operationsText : undefined;
  const manualBase = choice.kind === "manual" ? baseRevisionId : undefined;
  const blockedManual = choice.kind === "manual" && manualBlocked;
  const previewKey = JSON.stringify([workId, choice, pageId, manualBase, manualOperations]);
  const preview = result?.key === previewKey && !blockedManual ? result.response : null;
  const [failure, setError] = useState<{ key: string; message: string } | null>(null);
  const error = failure?.key === previewKey && !blockedManual ? failure.message : null;
  const [loading, setLoading] = useState(false);

  const choiceKey = JSON.stringify(choice);
  const prevChoiceKeyRef = useRef(choiceKey);
  const prevPageIdRef = useRef(pageId);
  // Only a manual source depends on the working definition; a
  // revision/proposal preview must not refetch on every edit.
  const manualDefinition = choice.kind === "manual" ? definition : null;
  useEffect(() => {
    // A page change hides the old view the same way a source
    // change does: the old PageView must never stay interactive
    // under the new page label, and a click must never use the
    // new page id with the old view.
    const sourceChanged =
      prevChoiceKeyRef.current !== choiceKey ||
      prevPageIdRef.current !== pageId;
    prevChoiceKeyRef.current = choiceKey;
    prevPageIdRef.current = pageId;
    let cancelled = false;
    if (sourceChanged) {
      // Hide the obsolete view while the new source loads: the old
      // PageView must never sit under the new source label.
      setResult(null);
      setError(null);
    }
    if (choice.kind === "manual" && manualBlocked) {
      // A manual preview omits invalid draft text: do not fetch
      // or render one while a field is invalid.
      setResult(null);
      setError(null);
      setLoading(false);
      return;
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
          {
            proposalBase,
            sourceDefinition: sourceDef,
            effectivePageId,
          },
        );
        if (problem !== null) {
          setResult(null);
          setError({ key: previewKey, message: problem });
          return;
        }
        // A successful retry clears the previous error for the
        // same source: the old failure must not linger next to
        // the fresh view.
        setError(null);
        setResult({ key: previewKey, response });
      } catch (err) {
        if (cancelled) return;
        setResult(null);
        setError({ key: previewKey, message: describeApiError(err) });
        if (choice.kind === "manual" && err instanceof ApiError && err.details.length) {
          onManualValidation?.(err.details, baseRevisionId, operationsText ?? "[]");
        }
      } finally {
        if (!cancelled) setLoading(false);
      }
    };
    // Coalesce keystrokes. Each result is tied to its exact source,
    // page and operation bytes before it can be displayed or clicked.
    const timer = mode === "canvas" && choice.kind === "manual" ? window.setTimeout(() => { void run(); }, 120) : null;
    if (timer === null) void run();
    return () => {
      cancelled = true;
      if (timer !== null) window.clearTimeout(timer);
    };
    // choiceKey serializes the choice so the effect refires when the
    // source changes; operationsText is part of the manual source.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    client,
    workId,
    pageId,
    choiceKey,
    manualBase,
    manualOperations,
    manualDefinition,
    blockedManual,
    mode,
  ]);

  // The page list, opening and default page come from the exact
  // source definition, never the working definition.
  const pages = sourceDefinition ?? definition;
  const pageIds = Object.keys(pages.pages).sort();
  const view = preview?.pageView as PageView | undefined;
  const assetResolver = view
    ? createViewAssetResolver(
        view,
        (catalogId) => workAssetImageURL(workId, catalogId),
      )
    : undefined;

  const lifecycle = preview?.source.kind === "proposal" ? preview.source.proposalStatus : candidateStatus;
  return (
    <section className="ed-panel studio-rendered-preview" aria-label={t(mode === "candidate" ? "Candidate preview" : mode === "historical" ? "Saved version preview" : "Preview")}>
      <h2>{t(mode === "candidate" ? "Candidate preview" : mode === "historical" ? "Saved version preview" : "Preview")}</h2>
      {mode !== "standard" && <p className="studio-source-label">
        {t(mode === "candidate" ? "Read only" : mode === "historical" ? "Read-only saved content" :
          choice.kind === "manual" ? "Draft preview" : "Saved preview")}
      </p>}
      {mode === "candidate" && lifecycle && <p className="studio-source-label">{proposalLifecycleLabel(lifecycle, t)}</p>}
      <details className="studio-diagnostics" open={mode === "standard" ? true : undefined}>
      {mode !== "standard" && <summary>{t("Preview source details")}</summary>}
      <p className="ed-preview-source">
        {t("Source:") + " "}<strong>{previewChoiceLabel(choice, t)}</strong>
        {preview?.source.proposalStatus
          ? " " + t("(status: {status})", { status: t(preview.source.proposalStatus) })
          : ""}
        {" — "}{t(allowSelect ? "chat input disabled; clicks select elements for editing." : "Preview is read only.")}</p>
      </details>
      {selectedPageId === undefined && <div className="ed-field">
        <label>
          {t("Page")}<select
            value={pageId}
            disabled={selectedPageId !== undefined}
            onChange={(event) => setPageId(event.target.value)}
          >
            {pageIds.map((id) => (
              <option key={id} value={id}>
                {contextualSelectionLabel({ kind: "page", id }, pages, t)}
              </option>
            ))}
          </select>
        </label>
      </div>}
      {loading ? <p className="ed-status">{t("Loading preview…")}</p> : null}
      {error ? (
        <p className="ed-status ed-status-error" role="alert">
          {t("Preview failed:") + " "}{studioStatus(t, error)}
        </p>
      ) : null}
      {choice.kind === "manual" && manualBlocked ? (
        <p className="ed-status" role="status">
          {t("Fix the invalid field value to preview unsaved edits: the manual candidate would omit the invalid text.")}</p>
      ) : null}
      {preview && view && assetResolver ? (
        <PageRenderer
          view={preview.pageView}
          mode="editor"
          text={rendererText}
          assetResolver={assetResolver}
          selectedId={selectedElementId ?? undefined}
          onSelect={
            allowSelect
              ? // Bind the click to the page actually rendered,
                // not the page select's current value: during a
                // page change the select may already name the new
                // page while the old view is still loading.
                (elementId) => onSelectElement(view.page.id, elementId)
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
    </section>
  );
}
