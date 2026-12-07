import { freezeRaw, newRequestId, type AssetSummary, type ElementKind, type FrozenRequest, type RevisionDetail, type WorkDefinition } from "../../api";
import {
  applyOperations, buildManualSaveBody, serializeOperations, newResourceId, removeElementOp,
  upsertActionOp, upsertAssetOp, upsertCharacterOp, upsertElementOp, upsertPageOp,
  upsertVariableOp, upsertWorldbookOp, type Operation,
} from "../operations";
import type { AddKind, ResourceSelection } from "./editor-contracts";

/** Buffer identity: one operation per target, replaced on re-edit. */
function bufferKey(op: Operation): string {
  switch (op.op) {
    case "set_title":
    case "set_opening":
    case "set_entry_page":
      return op.op;
    case "upsert_element":
      return `${op.op}:${op.pageId ?? ""}:${op.element?.id ?? ""}`;
    case "remove_element":
      return `${op.op}:${op.pageId ?? ""}:${op.elementId ?? ""}`;
    default:
      return `${op.op}:${op.id ?? ""}`;
  }
}

export function replaceBufferOp(buffer: Operation[], op: Operation): Operation[] {
  const key = bufferKey(op);
  const index = buffer.findIndex((item) => bufferKey(item) === key);
  if (index >= 0) {
    const next = [...buffer];
    next[index] = op;
    return next;
  }
  return [...buffer, op];
}

/**
 * Build a manual-save frozen request with a single requestId shared
 * by the body text and the frozen envelope. (A body built with two
 * different IDs would fingerprint as a different request on retry.)
 */
export function buildSaveFrozen(
  workId: string,
  baseRevisionId: string,
  operationsText: string,
): FrozenRequest {
  const requestId = newRequestId();
  return freezeRaw(
    "POST",
    `/api/works/${workId}/revisions`,
    requestId,
    buildManualSaveBody(requestId, baseRevisionId, operationsText),
  );
}

/**
 * The operations text embedded verbatim in a manual-save frozen
 * body (the last field, so a textual slice preserves raw numeric
 * literals that a JSON round-trip would normalize away).
 */
export function frozenOperationsText(frozen: FrozenRequest): string | null {
  const marker = ',"operations":';
  const index = frozen.body.lastIndexOf(marker);
  if (index < 0 || !frozen.body.endsWith("}")) return null;
  return frozen.body.slice(index + marker.length, -1);
}

export function projectDraft(head: RevisionDetail | null, buffer: Operation[], baseDefinition: WorkDefinition | null) {
  if (!head) return { workingDefinition: null, draftError: null };
  try {
    return { workingDefinition: applyOperations(buffer.length ? baseDefinition ?? head.definition : head.definition, buffer), draftError: null };
  } catch (error) {
    return { workingDefinition: head.definition, draftError: `Edit buffer is inconsistent: ${error instanceof Error ? error.message : String(error)}` };
  }
}

export function draftText(buffer: Operation[]) {
  return serializeOperations(buffer);
}

type DraftSource = {
  head: RevisionDetail | null;
  buffer: Operation[];
  workingDefinition: WorkDefinition | null;
  baseDefinition: WorkDefinition | null;
};

function pinIfEmpty({ head, buffer }: DraftSource) {
  return buffer.length ? {} : {
    bufferBase: head?.revisionId ?? null,
    baseDefinition: head?.definition ?? null,
  };
}

export function editDraft(source: DraftSource, operation: Operation) {
  let buffer = replaceBufferOp(source.buffer, operation);
  // Chat layout cannot carry positioned elements. Keep the elements
  // and convert only the inapplicable geometry.
  if (operation.op === "upsert_page" && operation.page?.layout.kind === "chat" && operation.id) {
    for (const element of source.workingDefinition?.pages[operation.id]?.elements ?? []) {
      if (element.rect) buffer = replaceBufferOp(buffer,
        upsertElementOp(operation.id, { ...element, rect: undefined }));
    }
  }
  return { ...pinIfEmpty(source), buffer };
}

/** Commit a related batch in one coordinator publication against one base. */
export function editDraftBatch(source: DraftSource, operations: readonly Operation[]) {
  const buffer = operations.reduce(replaceBufferOp, source.buffer);
  const projected = projectDraft(source.head, buffer, source.baseDefinition);
  if (projected.draftError) return null;
  return { ...pinIfEmpty(source), buffer };
}

export function removeDraftElement(source: DraftSource, pageId: string, elementId: string) {
  const base = source.buffer.length ? source.baseDefinition : source.head?.definition;
  const inBase = base?.pages[pageId]?.elements.some((element) => element.id === elementId);
  const buffer = source.buffer.filter((op) =>
    !(op.op === "upsert_element" && op.pageId === pageId && op.element?.id === elementId));
  // Cancel a local addition rather than sending a removal to a base
  // where it does not exist, even if a newer head reuses that ID.
  return inBase ? { ...pinIfEmpty(source), buffer: [...buffer, removeElementOp(pageId, elementId)] }
    : { buffer };
}

export function makeResource(
  definition: WorkDefinition, assets: readonly AssetSummary[], kind: AddKind, pageId?: string, elementKind: ElementKind = "text",
): { operation: Operation; selection: ResourceSelection } | null {
  switch (kind) {
    case "character": {
      const id = newResourceId("character");
      return { operation: upsertCharacterOp(id, { name: "New character", persona: "" }), selection: { kind, id } };
    }
    case "page": {
      const id = newResourceId("page");
      return { operation: upsertPageOp(id, {
        title: "New page", layout: { kind: "chat", characterId: Object.keys(definition.characters)[0] ?? "" },
      }), selection: { kind, id } };
    }
    case "element": {
      if (!pageId || !definition.pages[pageId]) return null;
      const id = newResourceId("element");
      // Create an editable draft element, without inventing an asset, action or verified position.
      const element = elementKind === "text" ? { id, kind: "text" as const, text: "New text" } :
        elementKind === "button" ? { id, kind: "button" as const, label: "New interaction" } : { id, kind: elementKind };
      return { operation: upsertElementOp(pageId, element), selection: { kind, pageId, id } };
    }
    case "action": {
      const id = newResourceId("action");
      return { operation: upsertActionOp(id, { effects: [{ kind: "notify", text: "" }] }), selection: { kind, id } };
    }
    case "variable": {
      const id = newResourceId("variable");
      return { operation: upsertVariableOp(id, { type: "string", default: "" }), selection: { kind, id } };
    }
    case "worldbook": {
      const id = newResourceId("entry");
      return { operation: upsertWorldbookOp(id, { enabled: true, keywords: [], content: "" }), selection: { kind, id } };
    }
    case "asset": {
      const id = newResourceId("asset");
      return { operation: upsertAssetOp(id, { kind: "image", catalogId: assets[0]?.catalogId ?? "" }), selection: { kind, id } };
    }
  }
}
