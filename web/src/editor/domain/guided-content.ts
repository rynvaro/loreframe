import type { Effect, LibraryAsset, Rect, WorkDefinition, WorkElement } from "../../api";
import { isRawNumber, newResourceId, parseLiteral, upsertActionOp, upsertElementOp, upsertPageOp, type Operation } from "../operations";
import type { ResourceSelection } from "./editor-contracts";
import { planImageReference } from "./guided-scene";

export type Placement = "top" | "center" | "bottom";
export type GuidedAction =
  | { kind: "reuse"; id: string }
  | { kind: "navigate"; pageId: string }
  | { kind: "notify"; text: string }
  | { kind: "set"; variable: string; literal: string };
export type GuidedContent =
  | { kind: "chat"; title: string; characterId: string }
  | { kind: "image"; pageId: string; asset: LibraryAsset }
  | { kind: "text"; pageId: string; text: string; placement: Placement }
  | { kind: "interaction"; pageId: string; control: "button" | "hotspot"; label: string;
      action: GuidedAction; placement: Placement };

export function validGuidedText(text: string, limit: number): boolean {
  return !!text.trim() && new TextEncoder().encode(text).length <= limit;
}

const positions = { top: 0.08, center: 0.5, bottom: 0.92 } as const;
function placed(width: number, height: number, placement: Placement): Rect {
  return { x: (1 - width) / 2, y: Math.max(0, Math.min(1 - height, positions[placement] - height / 2)), width, height };
}

function effect(definition: WorkDefinition, action: Exclude<GuidedAction, { kind: "reuse" }>): Effect | null {
  switch (action.kind) {
    case "navigate": return Object.hasOwn(definition.pages, action.pageId) ? action : null;
    case "notify": return validGuidedText(action.text, 4096) ? action : null;
    case "set": {
      const variable = Object.hasOwn(definition.variables, action.variable) && definition.variables[action.variable];
      if (!variable) return null;
      const parsed = parseLiteral(action.literal, variable.type);
      return parsed.error ? null : { kind: "set", variable: action.variable, value: parsed.value };
    }
  }
}

export function planGuidedContent(definition: WorkDefinition, workId: string, input: GuidedContent):
  { operations: Operation[]; selection: ResourceSelection } | null {
  if (input.kind === "chat") {
    if (!validGuidedText(input.title, 128) || !input.characterId ||
        input.characterId !== definition.opening.characterId || !Object.hasOwn(definition.characters, input.characterId)) return null;
    const id = newResourceId("page");
    return { operations: [upsertPageOp(id, { title: input.title.trim(),
      layout: { kind: "chat", characterId: input.characterId } })], selection: { kind: "page", id } };
  }
  const page = Object.hasOwn(definition.pages, input.pageId) ? definition.pages[input.pageId] : undefined;
  if (!page) return null;
  const scene = page.layout.kind === "scene";
  const operations: Operation[] = [];
  const id = newResourceId("element");
  let element: WorkElement;
  if (input.kind === "image") {
    const reference = planImageReference(definition, input.asset, workId);
    if (!reference) return null;
    let rect;
    if (scene) {
      const aspect = page.layout.aspectRatio;
      const canvasRatio = isRawNumber(aspect) ? Number(aspect.raw) : aspect;
      if (!canvasRatio || !Number.isFinite(canvasRatio) || canvasRatio <= 0) return null;
      const ratio = input.asset.aspectRatio / canvasRatio;
      if (!Number.isFinite(ratio) || ratio <= 0) return null;
      rect = placed(0.4 * Math.min(1, ratio), 0.4 * Math.min(1, 1 / ratio), "center");
      if (rect.width <= 0 || rect.height <= 0) return null;
    }
    operations.push(...reference.operations);
    element = { id, kind: "image", assetId: reference.id, rect };
  } else if (input.kind === "text") {
    if (!validGuidedText(input.text, 4096)) return null;
    element = { id, kind: "text", text: input.text, rect: scene ? placed(0.68, 0.14, input.placement) : undefined };
  } else {
    if (!validGuidedText(input.label, 128) || (input.control === "hotspot" && !scene)) return null;
    let actionId;
    if (input.action.kind === "reuse") {
      actionId = input.action.id;
      if (!Object.hasOwn(definition.actions, actionId)) return null;
    } else {
      const next = effect(definition, input.action);
      if (!next) return null;
      actionId = newResourceId("action");
      operations.push(upsertActionOp(actionId, { effects: [next] }));
    }
    element = { id, kind: input.control, label: input.label.trim(), actionId,
      rect: scene ? placed(0.3, 0.14, input.placement) : undefined };
  }
  operations.push(upsertElementOp(input.pageId, element));
  return { operations, selection: { kind: "element", pageId: input.pageId, id } };
}
