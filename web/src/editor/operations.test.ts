// Numeric literal identity and display apply (D5 section 4, D7
// section 4). The frozen save body must carry the exact literals
// the author typed: JSON.parse + JSON.stringify would normalize
// 1e3 to 1000 and 1.0 to 1, so the serializer emits RawNumber
// values verbatim and the frozen text is never re-serialized.

import { describe, expect, it } from "vitest";
import {
  applyOperations,
  buildManualSaveBody,
  rawNumber,
  serializeOperations,
  setTitleOp,
  upsertActionOp,
  upsertAssetOp,
  upsertCharacterOp,
  upsertElementOp,
  upsertPageOp,
  upsertVariableOp,
  upsertWorldbookOp,
  validateRawNumber,
  type Operation,
} from "./operations";
import type { WorkDefinition } from "./api";

function baseDefinition(): WorkDefinition {
  return {
    schemaVersion: 1,
    title: "The Quiet Bookshop",
    characters: {
      keeper: { name: "Mira", persona: "A patient shopkeeper." },
    },
    opening: { characterId: "keeper", text: "Welcome." },
    entryPageId: "shop",
    variables: {
      parcels: { type: "integer", default: 0 },
    },
    pages: {
      shop: {
        title: "Bookshop",
        layout: {
          kind: "scene",
          backgroundAssetId: "shop_art",
          aspectRatio: 1.5,
        },
        elements: [
          {
            id: "counter",
            kind: "hotspot",
            label: "Leave parcel",
            actionId: "deliver",
            rect: { x: 0.3, y: 0.55, width: 0.4, height: 0.2 },
          },
        ],
      },
    },
    actions: {
      deliver: {
        effects: [
          {
            kind: "set",
            variable: "parcels",
            value: 1,
          },
        ],
      },
    },
    worldbook: {},
    assets: {
      shop_art: { kind: "image", catalogId: "bookshop_v1" },
    },
  };
}

describe("raw numeric literals", () => {
  it("preserves 1e3 and 1.0 through serialization", () => {
    const operations: Operation[] = [
      upsertVariableOp("score", {
        type: "number",
        default: rawNumber("1e3"),
      }),
      upsertVariableOp("ratio", {
        type: "number",
        default: rawNumber("1.0"),
      }),
    ];
    const text = serializeOperations(operations);
    expect(text).toContain('"default":1e3');
    expect(text).toContain('"default":1.0');
    // The hazard this exists to prevent: a parse + stringify round
    // trip through plain JS numbers destroys both literals.
    const reparsed = JSON.stringify(JSON.parse(text));
    expect(reparsed).toContain('"default":1000');
    expect(reparsed).not.toContain("1e3");
    expect(reparsed).toContain('"default":1');
    expect(reparsed).not.toContain("1.0");
  });

  it("rejects invalid numeric literals", () => {
    expect(validateRawNumber("01")).not.toBeNull();
    expect(validateRawNumber("1.")).not.toBeNull();
    expect(validateRawNumber("")).not.toBeNull();
    expect(validateRawNumber("1e99999999999999999999")).not.toBeNull();
    expect(() => rawNumber("NaN")).toThrow();
    expect(validateRawNumber("-0.25e+2")).toBeNull();
  });

  it("embeds the operations text verbatim in the save body", () => {
    const operationsText = serializeOperations([
      upsertVariableOp("score", { type: "number", default: rawNumber("1e3") }),
    ]);
    const body = buildManualSaveBody("req_1", "rev_1", operationsText);
    expect(body).toContain('"operations":[{"op":"upsert_variable"');
    expect(body).toContain('"default":1e3');
    // The body is exactly the concatenation the server fingerprints;
    // rebuilding it from parsed operations would change the bytes.
    expect(body).toBe(
      `{"requestId":"req_1","baseRevisionId":"rev_1","operations":${operationsText}}`,
    );
  });
});

describe("applyOperations (display only)", () => {
  it("applies every operation kind and preserves element position", () => {
    const next = applyOperations(baseDefinition(), [
      setTitleOp("New Title"),
      upsertCharacterOp("keeper", {
        name: "Mira",
        persona: "A patient shopkeeper, revised.",
      }),
      upsertVariableOp("mood", { type: "string", default: "calm" }),
      upsertPageOp("nook", {
        title: "Reading Nook",
        layout: { kind: "scene", backgroundAssetId: "nook_v1", aspectRatio: 1.5 },
      }),
      upsertElementOp("shop", {
        id: "counter",
        kind: "hotspot",
        label: "Leave parcel here",
        actionId: "deliver",
        rect: { x: 0.3, y: 0.55, width: 0.4, height: 0.2 },
      }),
      upsertElementOp("shop", {
        id: "bell",
        kind: "button",
        label: "Ring",
        actionId: "ring",
      }),
      upsertActionOp("ring", { effects: [{ kind: "notify", text: "Ding." }] }),
      upsertWorldbookOp("lore_1", {
        enabled: true,
        keywords: ["parcel"],
        content: "Parcels arrive at dusk.",
      }),
      upsertAssetOp("bell_art", { kind: "image", catalogId: "bell_v1" }),
    ]);
    expect(next.title).toBe("New Title");
    expect(next.characters.keeper.persona).toContain("revised");
    expect(next.variables.mood).toEqual({ type: "string", default: "calm" });
    expect(next.pages.nook.elements).toEqual([]);
    // Replacing the counter keeps its position (first); the new
    // button appends after it.
    expect(next.pages.shop.elements.map((e) => e.id)).toEqual([
      "counter",
      "bell",
    ]);
    expect(next.pages.shop.elements[0].label).toBe("Leave parcel here");
    expect(next.actions.ring.effects).toEqual([
      { kind: "notify", text: "Ding." },
    ]);
    expect(next.worldbook.lore_1.content).toContain("dusk");
    expect(next.assets.bell_art).toEqual({
      kind: "image",
      catalogId: "bell_v1",
    });
    // The base is untouched: the buffer is a copy, not a mutation.
    expect(baseDefinition().title).toBe("The Quiet Bookshop");
  });

  it("removes an element and replaces page headers without dropping elements", () => {
    const next = applyOperations(baseDefinition(), [
      upsertPageOp("shop", {
        title: "Bookshop, Renovated",
        layout: {
          kind: "scene",
          backgroundAssetId: "shop_art",
          aspectRatio: 1.5,
        },
      }),
    ]);
    expect(next.pages.shop.title).toBe("Bookshop, Renovated");
    expect(next.pages.shop.elements).toHaveLength(1);
    const removed = applyOperations(baseDefinition(), [
      { op: "remove_element", pageId: "shop", elementId: "counter" },
    ]);
    expect(removed.pages.shop.elements).toEqual([]);
  });

  it("throws on unknown operations and missing targets", () => {
    expect(() =>
      applyOperations(baseDefinition(), [
        { op: "explode" } as unknown as Operation,
      ]),
    ).toThrow("unknown operation");
    expect(() =>
      applyOperations(baseDefinition(), [
        upsertElementOp("missing_page", {
          id: "x",
          kind: "text",
          text: "hi",
        }),
      ]),
    ).toThrow("missing page");
  });
});
