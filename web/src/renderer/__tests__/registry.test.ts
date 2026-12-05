import { describe, expect, it } from "vitest";
import {
  componentRegistry,
  getComponentRenderer,
  getLayoutRenderer,
  layoutRegistry,
} from "../registry";
import { ELEMENT_KINDS, LAYOUT_KINDS } from "../capabilities";

// R-11: the frontend registry implements every declared kind, and
// unknown kinds resolve to nothing instead of a silent substitute.

describe("registries", () => {
  it("implements every declared component kind", () => {
    expect(Object.keys(componentRegistry).sort()).toEqual(
      [...ELEMENT_KINDS].sort(),
    );
    for (const kind of ELEMENT_KINDS) {
      expect(typeof componentRegistry[kind]).toBe("function");
      expect(getComponentRenderer(kind)).toBe(componentRegistry[kind]);
    }
    expect(getComponentRenderer("video")).toBeUndefined();
    expect(getComponentRenderer("")).toBeUndefined();
  });

  it("implements every declared layout kind", () => {
    expect(Object.keys(layoutRegistry).sort()).toEqual(
      [...LAYOUT_KINDS].sort(),
    );
    for (const kind of LAYOUT_KINDS) {
      expect(typeof layoutRegistry[kind]).toBe("function");
      expect(getLayoutRenderer(kind)).toBe(layoutRegistry[kind]);
    }
    expect(getLayoutRenderer("grid")).toBeUndefined();
  });
});
