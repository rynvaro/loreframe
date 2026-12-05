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

export function selectionLabel(selection: ResourceSelection): string {
  switch (selection.kind) {
    case "work":
      return "Work title";
    case "character":
      return `Character ${selection.id}`;
    case "opening":
      return "Opening";
    case "entryPage":
      return "Entry page";
    case "page":
      return `Page ${selection.id}`;
    case "element":
      return `Element ${selection.id} (page ${selection.pageId})`;
    case "action":
      return `Action ${selection.id}`;
    case "variable":
      return `Variable ${selection.id}`;
    case "worldbook":
      return `Worldbook entry ${selection.id}`;
    case "asset":
      return `Asset ${selection.id}`;
  }
}
