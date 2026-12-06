import type { WorkDefinition } from "../api";
import { englishStudioText, type StudioText } from "./studio-copy";
import type { ResourceSelection } from "./domain/editor-contracts";

export function selectionKey(selection: ResourceSelection): string {
  switch (selection.kind) {
    case "work":
    case "opening":
    case "entryPage":
      return selection.kind;
    case "element":
      return `element:${selection.pageId}:${selection.id}`;
    default:
      return `${selection.kind}:${selection.id}`;
  }
}

export function selectionLabel(selection: ResourceSelection, t: StudioText = englishStudioText): string {
  switch (selection.kind) {
    case "work":
      return t("Work title");
    case "character":
      return t("Character {id}", { id: selection.id });
    case "opening":
      return t("Opening");
    case "entryPage":
      return t("Entry page");
    case "page":
      return t("Page {id}", { id: selection.id });
    case "element":
      return t("Element {id} (page {page})", { id: selection.id, page: selection.pageId });
    case "action":
      return t("Action {id}", { id: selection.id });
    case "variable":
      return t("Variable {id}", { id: selection.id });
    case "worldbook":
      return t("Worldbook entry {id}", { id: selection.id });
    case "asset":
      return t("Asset {id}", { id: selection.id });
  }
}

export function namedResource<T>(resources: Record<string, T>, id: string, name: (value: T) => string, fallback: string, t: StudioText): string {
  const keyLabel = (key: string) => resources[key] ? name(resources[key]).trim() || fallback : fallback;
  const label = keyLabel(id);
  const peers = Object.keys(resources).filter(key => keyLabel(key) === label).sort();
  return peers.length > 1 && peers.includes(id) ? t("{name} ({number})", { name: label, number: peers.indexOf(id) + 1 }) : label;
}

/** The same effect summary identifies an action in the inspector, picker and Advanced. */
export function actionChoiceLabels(
  actions: WorkDefinition["actions"], pages: WorkDefinition["pages"], t: StudioText, showReference = false,
): Record<string, string> {
  const entries = Object.entries(actions).map(([id, action]) => {
    const visible = action.effects.slice(0, 2).map(effect => {
      switch (effect.kind) {
        case "navigate":
          return effect.pageId && pages[effect.pageId] ? t("Navigate to {name}", {
            name: namedResource(pages, effect.pageId, page => page.title, t("Untitled page"), t),
          }) : t("Navigate (no page)");
        case "set":
          return effect.variable ? t("Set {name}", { name: effect.variable }) : t("Set variable");
        case "notify": {
          const text = effect.text?.replace(/\s+/g, " ").trim().slice(0, 48);
          return text ? t("Notify: {text}", { text }) : t("Notify");
        }
      }
    });
    const label = visible.join(" · ") || t("Unnamed action");
    return [id, action.effects.length > visible.length ? t("{name} +{number} more", {
      name: label, number: action.effects.length - visible.length,
    }) : label] as const;
  });
  const counts = new Map<string, number>();
  for (const [, label] of entries) counts.set(label, (counts.get(label) ?? 0) + 1);
  return Object.fromEntries(entries.map(([id, label]) => [
    id, showReference || (counts.get(label) ?? 0) > 1 ? t("{name} [{id}]", { name: label, id }) : label,
  ]));
}

export function contextualSelectionLabel(selection: ResourceSelection, definition: WorkDefinition, t: StudioText): string {
  switch (selection.kind) {
    case "character":
      return namedResource(definition.characters, selection.id, character => character.name, t("Unnamed character"), t);
    case "page":
      return namedResource(definition.pages, selection.id, page => page.title, t("Untitled page"), t);
    case "action":
      return actionChoiceLabels(definition.actions, definition.pages, t, true)[selection.id] ?? selectionLabel(selection, t);
    case "worldbook":
      return namedResource(definition.worldbook, selection.id, entry => entry.keywords.map(keyword => keyword.trim()).filter(Boolean).slice(0, 2).join(" / "), t("Untitled worldbook entry"), t);
    case "element": {
      const elements = definition.pages[selection.pageId]?.elements ?? [];
      return namedResource(Object.fromEntries(elements.map(element => [element.id, element])), selection.id,
        element => t(element.kind) + (element.label || element.alt || element.text ? ": " + (element.label || element.alt || element.text)?.slice(0, 48) : ""),
        t("Unnamed element"), t);
    }
    default:
      return selectionLabel(selection, t);
  }
}
