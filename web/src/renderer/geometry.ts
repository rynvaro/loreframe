// Scene geometry (D3 section 4, R-04). Coordinates are normalized
// relative to the displayed scene rectangle, not the viewport or any
// surrounding letterbox. A rect maps to percentages; the aspect ratio
// is preserved at all viewport widths; no independent object-fit
// cover cropping or transforms that misalign the overlay. These are
// pure functions so responsive behavior is unit-testable without a
// browser layout engine.

import type { CSSProperties } from "react";
import type { Rect } from "./types";

/** Minimum usable touch target edge, in CSS pixels. */
export const MIN_TOUCH_TARGET_PX = 44;

/** Map a normalized rect to absolute percentage positioning. */
export function rectToStyle(rect: Rect): CSSProperties {
  // Round to four decimals so binary float noise never leaks into
  // the stylesheet (0.55 * 100 must read "55%", not "55.00000000000001%").
  const percent = (value: number): string =>
    `${Math.round(value * 100 * 10000) / 10000}%`;
  return {
    left: percent(rect.x),
    top: percent(rect.y),
    width: percent(rect.width),
    height: percent(rect.height),
  };
}

/** The CSS aspect-ratio value for a scene background. */
export function aspectRatioStyle(aspectRatio: number): CSSProperties {
  return { aspectRatio: `${aspectRatio}` };
}

/**
 * The displayed size of a positioned element, in CSS pixels, given
 * the scene container width and the scene aspect ratio
 * (width / height).
 */
export function targetSizePx(
  rect: Rect,
  containerWidthPx: number,
  aspectRatio: number,
): { width: number; height: number } {
  const containerHeightPx = containerWidthPx / aspectRatio;
  // Round to four decimals so binary float noise never leaks into
  // comparisons or styles.
  const round = (value: number): number => Math.round(value * 10000) / 10000;
  return {
    width: round(rect.width * containerWidthPx),
    height: round(rect.height * containerHeightPx),
  };
}

/**
 * Whether a positioned interactive target is too small to use at the
 * given container width: either displayed edge is below the minimum
 * touch target. Such targets keep their visual marker in the scene
 * but are presented as an accessible flow-area button with the same
 * elementId, label and enabled state (D3 section 4).
 */
export function isSmallTarget(
  rect: Rect,
  containerWidthPx: number,
  aspectRatio: number,
  minPx: number = MIN_TOUCH_TARGET_PX,
): boolean {
  const size = targetSizePx(rect, containerWidthPx, aspectRatio);
  return size.width < minPx || size.height < minPx;
}
