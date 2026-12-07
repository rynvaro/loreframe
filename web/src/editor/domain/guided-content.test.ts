import { describe, expect, it } from "vitest";
import type { LibraryAsset, WorkDefinition } from "../../api";
import { applyOperations, serializeOperations } from "../operations";
import { mapDraftProblems } from "./draft-validation";
import { planGuidedContent } from "./guided-content";

const definition: WorkDefinition = {
  schemaVersion: 1, title: "Story", entryPageId: "chat", opening: { characterId: "mira", text: "Hello" },
  characters: { mira: { name: "Mira", persona: "Guide" }, other: { name: "Other", persona: "Guest" } },
  variables: { score: { type: "number", default: 0 } },
  pages: {
    chat: { title: "Messages", layout: { kind: "chat", characterId: "mira" }, elements: [] },
    room: { title: "Room", layout: { kind: "scene", backgroundAssetId: "art", aspectRatio: 2 }, elements: [] },
  },
  worldbook: {}, actions: { greet: { effects: [{ kind: "notify", text: "Hello" }] } },
  assets: { art: { kind: "image", catalogId: "cabinet" } },
};
const asset = { catalogId: "cabinet", kind: "image", scope: { kind: "system" },
  width: 100, height: 200, aspectRatio: 0.5 } as LibraryAsset;

describe("guided content plans", () => {
  it("never binds a chat page to an incompatible character", () => {
    expect(planGuidedContent(definition, "work", { kind: "chat", title: "Later", characterId: "other" })).toBeNull();
    expect(planGuidedContent(definition, "work", { kind: "chat", title: "Later", characterId: "mira" })?.operations)
      .toEqual([expect.objectContaining({ page: { title: "Later", layout: { kind: "chat", characterId: "mira" } } })]);
  });

  it("reuses an asset, derives bounded geometry, and rejects an image from a foreign story", () => {
    const plan = planGuidedContent(definition, "work", { kind: "image", pageId: "room", asset })!;
    expect(plan.operations).toHaveLength(1);
    expect(plan.operations[0].element).toMatchObject({
      kind: "image", assetId: "art", rect: { x: 0.45, y: 0.3, width: 0.1, height: 0.4 },
    });
    const chat = planGuidedContent(definition, "work", { kind: "image", pageId: "chat", asset })!;
    expect(chat.operations[0].element?.rect).toBeUndefined();
    expect(planGuidedContent(definition, "work", { kind: "image", pageId: "room",
      asset: { ...asset, scope: { kind: "story", workId: "other" } } })).toBeNull();
  });

  it("does not mutate shared actions, and carries exact numeric text in a dependent batch", () => {
    const reused = planGuidedContent(definition, "work", { kind: "interaction", pageId: "room",
      control: "hotspot", label: "Greet", placement: "bottom", action: { kind: "reuse", id: "greet" } })!;
    expect(reused.operations).toHaveLength(1);
    expect(reused.operations[0].element?.actionId).toBe("greet");
    expect(applyOperations(definition, reused.operations).actions).toEqual(definition.actions);
    const typed = planGuidedContent(definition, "work", { kind: "interaction", pageId: "chat",
      control: "button", label: "Score", placement: "center", action: { kind: "set", variable: "score", literal: "1e-2" } })!;
    expect(typed.operations.map(op => op.op)).toEqual(["upsert_action", "upsert_element"]);
    expect(serializeOperations(typed.operations)).toContain('"value":1e-2');
    expect(typed.operations[1].element?.actionId).toBe(typed.operations[0].id);
    expect(planGuidedContent(definition, "work", { kind: "interaction", pageId: "chat",
      control: "hotspot", label: "Greet", placement: "center", action: { kind: "reuse", id: "greet" } })).toBeNull();
  });

  it("maps server projected-index and submitted-index paths to the same stable element", () => {
    const plan = planGuidedContent(definition, "work", {
      kind: "text", pageId: "room", text: "A caption", placement: "top",
    })!;
    const projected = applyOperations(definition, plan.operations);
    const paths = ["pages.room.elements[0].rect", "operations[0].element.rect", "operations[2].element.text"];
    expect(mapDraftProblems(paths.map(path => ({ path, code: "invalid_geometry" })), projected, plan.operations))
      .toEqual(paths.slice(0, 2).map(path => ({ path, code: "invalid_geometry", resource: plan.selection, field: "rect" })));
  });
});
