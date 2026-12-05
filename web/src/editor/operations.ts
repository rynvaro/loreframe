// Domain operations for the editor (D5 section 4). The edit buffer
// holds structured operations for the property forms; the save body
// is serialized exactly once and frozen (see api.ts). The hard rule
// is numeric literal identity: a user-typed number such as 1e3 or
// 1.0 must reach the server as that literal and must survive an
// uncertain retry byte-for-byte. JSON.parse + JSON.stringify would
// normalize 1e3 to 1000 and 1.0 to 1, so numeric literals entered in
// forms are kept as RawNumber values and emitted verbatim by
// serializeOperations, and the frozen save body text is never
// re-serialized.
//
// applyOperations is a display-only local apply used to show the
// edited definition in the forms and the manual-candidate preview
// label. The server remains the only authority: save and preview
// validate the exact operations against the exact base revision.

import type {
  Action,
  AssetRef,
  Character,
  Layout,
  Opening,
  Operation,
  Variable,
  WorkDefinition,
  WorkElement,
  WorldbookEntry,
} from "./api";

export type { Operation } from "./api";

// ---------------------------------------------------------------------------
// Raw numeric literals
// ---------------------------------------------------------------------------

/** A JSON numeric literal kept as its exact source text. */
export interface RawNumber {
  readonly raw: string;
  readonly __rawNumber: true;
}

/** The JSON number grammar (same as the Go validator): no leading zeros. */
export const JSON_NUMBER_PATTERN =
  /^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$/;

/** Validate one numeric literal; returns an error message or null. */
export function validateRawNumber(text: string): string | null {
  const trimmed = text.trim();
  if (trimmed === "") {
    return "a number is required";
  }
  if (trimmed.length > 64) {
    return "number is too long";
  }
  if (!JSON_NUMBER_PATTERN.test(trimmed)) {
    return `not a JSON number: ${trimmed}`;
  }
  // Mirror the Go exact-number bound (MaxJSONNumberExponent = 9999):
  // an exponent magnitude beyond it cannot be an exact value.
  const exponent = trimmed.match(/[eE]([+-]?[0-9]+)$/);
  if (exponent && Math.abs(Number(exponent[1])) > 9999) {
    return "number exponent is out of range";
  }
  return null;
}

/**
 * Wrap a validated numeric literal. Throws on an invalid literal so
 * callers cannot smuggle an unvalidated value into a frozen body.
 */
export function rawNumber(text: string): RawNumber {
  const trimmed = text.trim();
  const problem = validateRawNumber(trimmed);
  if (problem !== null) {
    throw new Error(problem);
  }
  return { raw: trimmed, __rawNumber: true };
}

/** One fresh stable resource ID (matches the server ID rule). */
export function newResourceId(prefix: string): string {
  const suffix =
    typeof crypto !== "undefined" &&
    typeof crypto.randomUUID === "function"
      ? crypto.randomUUID().slice(0, 8)
      : Math.floor(Math.random() * 0xffffffff).toString(16);
  return `${prefix}_${suffix}`;
}

export function isRawNumber(value: unknown): value is RawNumber {
  return (
    typeof value === "object" &&
    value !== null &&
    (value as RawNumber).__rawNumber === true &&
    typeof (value as RawNumber).raw === "string"
  );
}

// ---------------------------------------------------------------------------
// Serialization (raw-number preserving)
// ---------------------------------------------------------------------------

function stringifyValue(value: unknown): string {
  if (isRawNumber(value)) {
    return value.raw;
  }
  if (value === undefined) {
    throw new Error("cannot serialize an undefined operation value");
  }
  if (value === null || typeof value !== "object") {
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) {
    return `[${value.map((item) => stringifyValue(item)).join(",")}]`;
  }
  const entries = Object.entries(value as Record<string, unknown>).filter(
    ([, item]) => item !== undefined,
  );
  return `{${entries
    .map(([key, item]) => `${JSON.stringify(key)}:${stringifyValue(item)}`)
    .join(",")}}`;
}

/**
 * Serialize one operation batch to its canonical JSON text. Raw
 * numeric literals are emitted verbatim; every other value goes
 * through JSON.stringify. The result is the operations array text
 * the save body embeds; it is built once and frozen.
 */
export function serializeOperations(operations: Operation[]): string {
  return `[${operations.map((op) => stringifyValue(op)).join(",")}]`;
}

/**
 * Build the exact manual-save body text: requestId, base revision
 * and the raw operations array. The operations text is embedded
 * verbatim, never parsed and re-serialized.
 */
export function buildManualSaveBody(
  requestId: string,
  baseRevisionId: string,
  operationsText: string,
): string {
  return `{"requestId":${JSON.stringify(requestId)},"baseRevisionId":${JSON.stringify(baseRevisionId)},"operations":${operationsText}}`;
}

// ---------------------------------------------------------------------------
// Operation builders (one per D5 section 4 operation)
// ---------------------------------------------------------------------------

export function setTitleOp(title: string): Operation {
  return { op: "set_title", title };
}

export function upsertCharacterOp(id: string, character: Character): Operation {
  return { op: "upsert_character", id, character };
}

export function setOpeningOp(opening: Opening): Operation {
  return { op: "set_opening", opening };
}

export function setEntryPageOp(pageId: string): Operation {
  return { op: "set_entry_page", pageId };
}

export function upsertVariableOp(id: string, variable: Variable): Operation {
  return { op: "upsert_variable", id, variable };
}

export function upsertPageOp(
  id: string,
  page: { title: string; layout: Layout },
): Operation {
  return { op: "upsert_page", id, page };
}

export function upsertElementOp(pageId: string, element: WorkElement): Operation {
  return { op: "upsert_element", pageId, element };
}

export function removeElementOp(pageId: string, elementId: string): Operation {
  return { op: "remove_element", pageId, elementId };
}

export function upsertActionOp(id: string, action: Action): Operation {
  return { op: "upsert_action", id, action };
}

export function upsertWorldbookOp(
  id: string,
  entry: WorldbookEntry,
): Operation {
  return { op: "upsert_worldbook_entry", id, entry };
}

export function upsertAssetOp(id: string, asset: AssetRef): Operation {
  return { op: "upsert_asset", id, asset };
}

// ---------------------------------------------------------------------------
// Display-only local apply (forms show the edited definition; the
// server validates on save/preview). Throws on an unknown operation
// or an out-of-range target so a corrupt buffer fails loudly
// instead of silently displaying stale data.
// ---------------------------------------------------------------------------

function cloneDefinition(definition: WorkDefinition): WorkDefinition {
  return JSON.parse(JSON.stringify(definition)) as WorkDefinition;
}

/**
 * Materialize raw numeric literals to plain JS numbers for display:
 * the working definition shown in forms and previews carries values,
 * while the wire keeps the exact literal the author typed. The
 * buffer keeps the original operations; only the display copy is
 * materialized, so a save still serializes the frozen literal.
 */
function materializeNumbers(value: unknown): unknown {
  if (isRawNumber(value)) {
    return Number(value.raw);
  }
  if (Array.isArray(value)) {
    return value.map((item) => materializeNumbers(item));
  }
  if (value !== null && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [key, item] of Object.entries(value as Record<string, unknown>)) {
      out[key] = materializeNumbers(item);
    }
    return out;
  }
  return value;
}

function cloneElement(element: WorkElement): WorkDefinition["pages"][string]["elements"][number] {
  return JSON.parse(JSON.stringify(element)) as WorkElement;
}

export function applyOperations(
  base: WorkDefinition,
  operations: Operation[],
): WorkDefinition {
  const next = cloneDefinition(base);
  for (const rawOp of operations) {
    // Display only: raw literals become plain numbers here; the
    // buffer keeps the originals for the frozen save body.
    const op = materializeNumbers(rawOp) as Operation;
    switch (op.op) {
      case "set_title":
        next.title = op.title ?? "";
        break;
      case "upsert_character":
        if (!op.id || !op.character) {
          throw new Error("upsert_character requires id and character");
        }
        next.characters[op.id] = JSON.parse(
          JSON.stringify(op.character),
        ) as Character;
        break;
      case "set_opening":
        if (!op.opening) {
          throw new Error("set_opening requires opening");
        }
        next.opening = JSON.parse(JSON.stringify(op.opening)) as Opening;
        break;
      case "set_entry_page":
        next.entryPageId = op.pageId ?? "";
        break;
      case "upsert_variable":
        if (!op.id || !op.variable) {
          throw new Error("upsert_variable requires id and variable");
        }
        next.variables[op.id] = JSON.parse(
          JSON.stringify(op.variable),
        ) as Variable;
        break;
      case "upsert_page": {
        if (!op.id || !op.page) {
          throw new Error("upsert_page requires id and page");
        }
        const existing = next.pages[op.id];
        next.pages[op.id] = {
          title: op.page.title,
          layout: JSON.parse(JSON.stringify(op.page.layout)) as Layout,
          elements: existing ? existing.elements : [],
        };
        break;
      }
      case "upsert_element": {
        if (!op.pageId || !op.element) {
          throw new Error("upsert_element requires pageId and element");
        }
        const page = next.pages[op.pageId];
        if (!page) {
          throw new Error(`upsert_element targets missing page ${op.pageId}`);
        }
        const element = cloneElement(op.element);
        const index = page.elements.findIndex((e) => e.id === element.id);
        if (index >= 0) {
          page.elements[index] = element;
        } else {
          page.elements.push(element);
        }
        break;
      }
      case "remove_element": {
        if (!op.pageId || !op.elementId) {
          throw new Error("remove_element requires pageId and elementId");
        }
        const page = next.pages[op.pageId];
        if (!page) {
          throw new Error(`remove_element targets missing page ${op.pageId}`);
        }
        page.elements = page.elements.filter((e) => e.id !== op.elementId);
        break;
      }
      case "upsert_action":
        if (!op.id || !op.action) {
          throw new Error("upsert_action requires id and action");
        }
        next.actions[op.id] = JSON.parse(JSON.stringify(op.action)) as Action;
        break;
      case "upsert_worldbook_entry":
        if (!op.id || !op.entry) {
          throw new Error("upsert_worldbook_entry requires id and entry");
        }
        next.worldbook[op.id] = JSON.parse(
          JSON.stringify(op.entry),
        ) as WorldbookEntry;
        break;
      case "upsert_asset":
        if (!op.id || !op.asset) {
          throw new Error("upsert_asset requires id and asset");
        }
        next.assets[op.id] = JSON.parse(JSON.stringify(op.asset)) as AssetRef;
        break;
      default:
        throw new Error(`unknown operation ${(op as Operation).op}`);
    }
  }
  return next;
}
