import { MIN_TOUCH_TARGET_PX } from "./geometry";
import type { Rect } from "./types";

export type SceneSize = { width: number; height: number };
export type SceneTarget = { id: string; rect: Rect };
export type SceneTargetPlan =
  | { kind: "authored" }
  | { kind: "expanded"; rect: Rect }
  | { kind: "fallback" };

const fallback: SceneTargetPlan = { kind: "fallback" };
const authored: SceneTargetPlan = { kind: "authored" };

function expand(rect: Rect, scene: SceneSize): SceneTargetPlan {
  const width = Math.max(rect.width, MIN_TOUCH_TARGET_PX / scene.width);
  const height = Math.max(rect.height, MIN_TOUCH_TARGET_PX / scene.height);
  if (width === rect.width && height === rect.height) return authored;
  // Both changed axes keep their original interval even when shifted
  // inward at an edge. An adequate axis is left untouched.
  const start = (position: number, size: number, expanded: number) =>
    expanded === size
      ? position
      : Math.max(0, Math.min(1 - expanded, position - (expanded - size) / 2));
  return {
    kind: "expanded",
    rect: {
      x: start(rect.x, rect.width, width),
      y: start(rect.y, rect.height, height),
      width,
      height,
    },
  };
}

function overlaps(a: Rect, b: Rect): boolean {
  // A shared edge is not an overlap. Ignore floating-point dust in
  // normalized coordinates (far below a CSS pixel).
  const epsilon = 1e-9;
  return (
    Math.min(a.x + a.width, b.x + b.width) - Math.max(a.x, b.x) > epsilon &&
    Math.min(a.y + a.height, b.y + b.height) - Math.max(a.y, b.y) > epsilon
  );
}

/**
 * Plan one activation target for each visible positioned control.
 * Caller includes visible disabled controls to protect their authored
 * area, but never includes hidden or decorative elements.
 */
export function planSceneHitTargets(
  targets: readonly SceneTarget[],
  scene: SceneSize | undefined,
): Map<string, SceneTargetPlan> {
  if (
    !scene ||
    !Number.isFinite(scene.width) ||
    !Number.isFinite(scene.height) ||
    scene.width < MIN_TOUCH_TARGET_PX ||
    scene.height < MIN_TOUCH_TARGET_PX
  ) {
    return new Map(targets.map(({ id }) => [id, fallback]));
  }
  const plan = new Map<string, SceneTargetPlan>();
  const candidates: SceneTarget[] = [];
  for (const { id, rect } of targets) {
    const outcome = expand(rect, scene);
    if (outcome.kind === "expanded") {
      // Do not try to resolve authored stacking by growing a target
      // into a different control. Preserve original hit regions.
      if (targets.some((other) => other.id !== id && overlaps(outcome.rect, other.rect))) {
        plan.set(id, fallback);
      } else {
        plan.set(id, outcome);
        candidates.push({ id, rect: outcome.rect });
      }
    } else {
      plan.set(id, outcome);
    }
  }
  // Compare the full candidate set so the result does not depend on
  // iteration order, including chains of expansion-only collisions.
  for (const candidate of candidates) {
    if (candidates.some((other) =>
      candidate.id !== other.id && overlaps(candidate.rect, other.rect),
    )) {
      plan.set(candidate.id, fallback);
    }
  }
  return plan;
}

/** CSS inset relative to the unchanged authored wrapper. */
export function expandedHitInset(original: Rect, hit: Rect): string {
  const percent = (fraction: number) => `${Number((Math.min(0, fraction) * 100).toFixed(8))}%`;
  return [
    (hit.y - original.y) / original.height,
    (original.x + original.width - hit.x - hit.width) / original.width,
    (original.y + original.height - hit.y - hit.height) / original.height,
    (hit.x - original.x) / original.width,
  ].map(percent).join(" ");
}
