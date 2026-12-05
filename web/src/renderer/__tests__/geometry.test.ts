import { describe, expect, it } from "vitest";
import {
  aspectRatioStyle,
  isSmallTarget,
  MIN_TOUCH_TARGET_PX,
  rectToStyle,
  targetSizePx,
} from "../geometry";

describe("scene geometry", () => {
  it("maps normalized rects to percentages", () => {
    expect(rectToStyle({ x: 0.3, y: 0.55, width: 0.4, height: 0.2 })).toEqual({
      left: "30%",
      top: "55%",
      width: "40%",
      height: "20%",
    });
  });

  it("keeps the scene aspect ratio", () => {
    expect(aspectRatioStyle(1.5)).toEqual({ aspectRatio: "1.5" });
  });

  it("measures displayed target sizes from container width", () => {
    // The shop parcel image (0.12 x 0.10) in a 360px wide, 1.5 ratio scene.
    expect(targetSizePx({ x: 0.43, y: 0.58, width: 0.12, height: 0.1 }, 360, 1.5)).toEqual({
      width: 43.2,
      height: 24,
    });
  });

  it("flags targets below the minimum touch size at phone width", () => {
    expect(MIN_TOUCH_TARGET_PX).toBe(44);
    expect(
      isSmallTarget({ x: 0.43, y: 0.58, width: 0.12, height: 0.1 }, 360, 1.5),
    ).toBe(true);
    // The shop counter hotspot (0.4 x 0.2) stays usable at phone width.
    expect(
      isSmallTarget({ x: 0.3, y: 0.55, width: 0.4, height: 0.2 }, 360, 1.5),
    ).toBe(false);
  });

  it("does not flag the same targets at desktop width", () => {
    expect(
      isSmallTarget({ x: 0.43, y: 0.58, width: 0.12, height: 0.1 }, 1280, 1.5),
    ).toBe(false);
  });

  it("treats exactly the minimum size as usable", () => {
    // 44px wide in a 440px container: width exactly 44, height 44.
    expect(
      isSmallTarget({ x: 0, y: 0, width: 0.1, height: 0.1 }, 440, 1),
    ).toBe(false);
  });
});
