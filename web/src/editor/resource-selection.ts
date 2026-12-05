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
