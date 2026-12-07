import type { ApiErrorDetail, Operation, WorkDefinition } from "../../api";
import type { ResourceSelection } from "./editor-contracts";

export interface DraftProblem extends ApiErrorDetail {
  resource: ResourceSelection;
  field: string;
}

const targets = {
  characters: "character", actions: "action", variables: "variable",
  worldbook: "worldbook", assets: "asset",
} as const;

const payloads: Partial<Record<Operation["op"], typeof targets[keyof typeof targets]>> = {
  upsert_character: "character", upsert_action: "action", upsert_variable: "variable",
  upsert_worldbook_entry: "worldbook", upsert_asset: "asset",
};

function operationTarget(op: Operation, field: string): Pick<DraftProblem, "resource" | "field"> | null {
  const key = op.id;
  switch (op.op) {
    case "set_title": return { resource: { kind: "work" }, field };
    case "set_opening": return { resource: { kind: "opening" }, field: field.replace(/^opening\.?/, "") };
    case "set_entry_page": return { resource: { kind: "entryPage" }, field };
    case "upsert_page": return key ? { resource: { kind: "page", id: key }, field: field.replace(/^page\.?/, "") } : null;
    case "upsert_element": return op.pageId && op.element ?
      { resource: { kind: "element", pageId: op.pageId, id: op.element.id }, field: field.replace(/^element\.?/, "") } : null;
    default: {
      const kind = payloads[op.op];
      return kind && key ? { resource: { kind, id: key }, field: field.replace(/^[^.]+\.?/, "") } : null;
    }
  }
}

export function mapDraftProblems(details: readonly ApiErrorDetail[], definition: WorkDefinition | null,
  submitted: readonly Operation[]): DraftProblem[] {
  const mapped: DraftProblem[] = [];
  if (!definition) return mapped;
  for (const detail of details) {
    const path = detail.path;
    const operation = /^operations\[(\d+)\](?:\.(.*))?$/.exec(path);
    let resolved: Pick<DraftProblem, "resource" | "field"> | null = null;
    if (operation) {
      const op = submitted[Number(operation[1])];
      if (op) resolved = operationTarget(op, operation[2] ?? "");
    } else if (path === "title") {
      resolved = { resource: { kind: "work" }, field: path };
    } else if (path === "entryPageId") {
      resolved = { resource: { kind: "entryPage" }, field: path };
    } else if (path.startsWith("opening.")) {
      resolved = { resource: { kind: "opening" }, field: path.slice(8) };
    } else {
      const match = /^([^.]+)\.([^.[\]]+)(?:\.(.*))?$/.exec(path);
      if (match) {
        const [, group, id, field = ""] = match;
        if (group === "pages" && Object.hasOwn(definition.pages, id)) {
          const page = definition.pages[id];
          const elementPath = /^elements\[(\d+)\](?:\.(.*))?$/.exec(field);
          const element = elementPath ? page.elements[Number(elementPath[1])] : undefined;
          resolved = element
            ? { resource: { kind: "element", pageId: id, id: element.id }, field: elementPath?.[2] ?? "" }
            : { resource: { kind: "page", id }, field };
        } else if (Object.hasOwn(targets, group)) {
          const key = group as keyof typeof targets;
          if (Object.hasOwn(definition[key], id)) resolved = { resource: { kind: targets[key], id }, field };
        }
      }
    }
    if (resolved) mapped.push({ ...detail, ...resolved });
  }
  return mapped;
}
