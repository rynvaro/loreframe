import { describe, expect, it } from "vitest";
import { expandedHitInset, planSceneHitTargets } from "../sceneHitTargets";

const table = { id: "table", rect: { x: 0.39, y: 0.66, width: 0.22, height: 0.10 } };

describe("scene hit target plan", () => {
  it.each([360, 390])("expands only the table height at %ipx", (width) => {
    const height = width / 1.5;
    const target = planSceneHitTargets([table], { width, height }).get(table.id);
    expect(target?.kind).toBe("expanded");
    if (target?.kind !== "expanded") throw new Error("Expected expanded hit rect");
    expect(target.rect.x).toBe(table.rect.x);
    expect(target.rect.width).toBe(table.rect.width);
    expect(target.rect.height * height).toBeCloseTo(44);
    expect(target.rect.y + target.rect.height / 2).toBeCloseTo(0.71);
    expect(expandedHitInset(table.rect, target.rect)).toMatch(/^-[\d.]+% 0% -[\d.]+% 0%$/);
  });

  it("keeps normal and exact-threshold controls unchanged", () => {
    for (const width of [660, 900, 1440]) {
      expect(planSceneHitTargets([table], { width, height: width / 1.5 }).get(table.id))
        .toEqual({ kind: "authored" });
    }
  });

  it("expands both axes and shifts inward at the edges", () => {
    const a = { id: "a", rect: { x: 0.97, y: 0, width: 0.03, height: 0.03 } };
    const hit = planSceneHitTargets([a], { width: 400, height: 200 }).get(a.id);
    expect(hit).toEqual({ kind: "expanded", rect: { x: 0.89, y: 0, width: 0.11, height: 0.22 } });
  });

  it("falls back when dimensions are unavailable or the scene is too shallow", () => {
    for (const size of [undefined, { width: 400, height: 0 }, { width: 400, height: 43.9 }]) {
      expect(planSceneHitTargets([table], size).get(table.id)).toEqual({ kind: "fallback" });
    }
  });

  it("does not take any part of another control's authored rect", () => {
    const a = { id: "a", rect: { x: 0.2, y: 0.5, width: 0.06, height: 0.05 } };
    const b = { id: "b", rect: { x: 0.28, y: 0.44, width: 0.2, height: 0.3 } };
    const result = planSceneHitTargets([a, b], { width: 400, height: 250 });
    expect(result.get(a.id)).toEqual({ kind: "fallback" });
    expect(result.get(b.id)).toEqual({ kind: "authored" });
  });

  it("falls back for both expansion-only collisions regardless of order", () => {
    const a = { id: "a", rect: { x: 0.2, y: 0.2, width: 0.04, height: 0.04 } };
    const b = { id: "b", rect: { x: 0.28, y: 0.2, width: 0.04, height: 0.04 } };
    for (const targets of [[a, b], [b, a]]) {
      const result = planSceneHitTargets(targets, { width: 400, height: 400 });
      expect(result.get(a.id)).toEqual({ kind: "fallback" });
      expect(result.get(b.id)).toEqual({ kind: "fallback" });
    }
  });
});
