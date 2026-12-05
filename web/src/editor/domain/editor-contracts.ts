export type ResourceSelection =
  | { kind: "work" }
  | { kind: "character"; id: string }
  | { kind: "opening" }
  | { kind: "entryPage" }
  | { kind: "page"; id: string }
  | { kind: "element"; pageId: string; id: string }
  | { kind: "action"; id: string }
  | { kind: "variable"; id: string }
  | { kind: "worldbook"; id: string }
  | { kind: "asset"; id: string };

export type AddKind =
  | "character"
  | "page"
  | "element"
  | "action"
  | "variable"
  | "worldbook"
  | "asset";

export type PreviewChoice =
  | { kind: "revision"; revisionId: string }
  | { kind: "manual" }
  | { kind: "proposal"; proposalId: string };
