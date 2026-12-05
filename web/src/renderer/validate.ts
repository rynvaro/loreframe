// Strict PageView decoding (D3 sections 2, 3 and 6; R-03). A PageView
// is a display-safe projection, never authored data: unknown fields,
// missing required fields, incompatible placements, invalid
// references and unsupported kinds are rejected with a controlled
// error instead of silently substituted. The projection never carries
// actionId, condition definitions, effect arguments or the Work
// definition; an element that carries actionId is rejected. The
// server is authoritative for visibility and enabled state; this
// decoder only checks shape and placement.

import {
  ELEMENT_KINDS,
  findComponentCapability,
  findLayoutCapability,
  LAYOUT_KINDS,
  rectRuleFor,
} from "./capabilities";
import {
  PAGE_VIEW_SCHEMA_VERSION,
  type AssetDisplay,
  type CharacterDisplay,
  type ElementKind,
  type LayoutDisplay,
  type LayoutKind,
  type PageView,
  type PageViewPage,
  type Rect,
  type ViewElement,
} from "./types";

/** A controlled rejection of an invalid PageView, with a JSON path. */
export class PageViewError extends Error {
  readonly code = "invalid_page_view";
  readonly path: string;

  constructor(path: string, message: string) {
    super(`${path}: ${message}`);
    this.name = "PageViewError";
    this.path = path;
  }
}

function fail(path: string, message: string): never {
  throw new PageViewError(path, message);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function checkKeys(
  value: Record<string, unknown>,
  allowed: readonly string[],
  path: string,
): void {
  for (const key of Object.keys(value)) {
    if (!allowed.includes(key)) {
      fail(path, `unknown field ${JSON.stringify(key)}`);
    }
  }
}

function requiredString(
  value: Record<string, unknown>,
  field: string,
  path: string,
): string {
  const fieldValue = value[field];
  if (typeof fieldValue !== "string" || fieldValue === "") {
    fail(`${path}.${field}`, "must be a non-empty string");
  }
  return fieldValue;
}

function optionalString(
  value: Record<string, unknown>,
  field: string,
  path: string,
): string | undefined {
  const fieldValue = value[field];
  if (fieldValue === undefined) {
    return undefined;
  }
  if (typeof fieldValue !== "string") {
    fail(`${path}.${field}`, "must be a string");
  }
  return fieldValue;
}

function isFiniteNumber(value: unknown): value is number {
  return typeof value === "number" && Number.isFinite(value);
}

function parseRect(value: unknown, path: string): Rect {
  if (!isRecord(value)) {
    fail(path, "must be an object");
  }
  checkKeys(value, ["x", "y", "width", "height"], path);
  const rect: Rect = { x: 0, y: 0, width: 0, height: 0 };
  for (const field of ["x", "y", "width", "height"] as const) {
    if (!isFiniteNumber(value[field])) {
      fail(`${path}.${field}`, "must be a finite number");
    }
    rect[field] = value[field];
  }
  if (rect.x < 0 || rect.y < 0) {
    fail(path, "x and y must be non-negative");
  }
  if (rect.width <= 0 || rect.height <= 0) {
    fail(path, "width and height must be positive");
  }
  if (rect.x + rect.width > 1 || rect.y + rect.height > 1) {
    fail(path, "rect must stay inside the unit square");
  }
  return rect;
}

const ELEMENT_FIELDS: Record<ElementKind, readonly string[]> = {
  button: ["id", "kind", "label", "rect", "visible", "enabled"],
  hotspot: ["id", "kind", "label", "rect", "visible", "enabled"],
  image: ["id", "kind", "assetId", "alt", "rect", "visible"],
  text: ["id", "kind", "text", "rect", "visible"],
};

function parseElement(
  value: unknown,
  layoutKind: LayoutKind,
  path: string,
): ViewElement {
  if (!isRecord(value)) {
    fail(path, "must be an object");
  }
  if (typeof value.kind !== "string" || !ELEMENT_KINDS.includes(value.kind as ElementKind)) {
    fail(`${path}.kind`, `unsupported element kind ${JSON.stringify(value.kind)}`);
  }
  const kind = value.kind as ElementKind;
  checkKeys(value, ELEMENT_FIELDS[kind], path);
  const capability = findComponentCapability(kind);
  if (!capability) {
    fail(`${path}.kind`, `unsupported element kind ${JSON.stringify(kind)}`);
  }
  const rule = rectRuleFor(kind, layoutKind);
  if (rule === undefined) {
    fail(path, `element kind ${JSON.stringify(kind)} is not supported in ${JSON.stringify(layoutKind)} layout`);
  }
  const id = requiredString(value, "id", path);
  const element: ViewElement = { id, kind, visible: true };
  if (typeof value.visible !== "boolean") {
    fail(`${path}.visible`, "must be a boolean");
  }
  element.visible = value.visible;
  if (kind === "button" || kind === "hotspot") {
    element.label = requiredString(value, "label", path);
    // The Go projection always sets enabled for interactive kinds
    // (internal/player/view.go BuildPageView); a visible
    // interactive target without a boolean enabled is malformed
    // and fails closed instead of defaulting to enabled. A hidden
    // target is never rendered, so its enabled state is not
    // required; a present value must still be a boolean.
    if (element.visible) {
      if (typeof value.enabled !== "boolean") {
        fail(`${path}.enabled`, "must be a boolean for a visible interactive element");
      }
      element.enabled = value.enabled;
    } else if (value.enabled !== undefined) {
      if (typeof value.enabled !== "boolean") {
        fail(`${path}.enabled`, "must be a boolean");
      }
      element.enabled = value.enabled;
    }
  }
  if (kind === "image") {
    element.assetId = requiredString(value, "assetId", path);
    element.alt = optionalString(value, "alt", path);
  }
  if (kind === "text") {
    element.text = requiredString(value, "text", path);
  }
  if (rule === "prohibited") {
    if (value.rect !== undefined) {
      fail(`${path}.rect`, `rect is prohibited in ${JSON.stringify(layoutKind)} layout`);
    }
  } else if (rule === "required") {
    if (value.rect === undefined) {
      fail(`${path}.rect`, `rect is required for ${kind} in ${JSON.stringify(layoutKind)} layout`);
    }
    element.rect = parseRect(value.rect, `${path}.rect`);
  } else if (value.rect !== undefined) {
    element.rect = parseRect(value.rect, `${path}.rect`);
  }
  return element;
}

function parseLayout(value: unknown, path: string): LayoutDisplay {
  if (!isRecord(value)) {
    fail(path, "must be an object");
  }
  if (typeof value.kind !== "string" || !LAYOUT_KINDS.includes(value.kind as LayoutKind)) {
    fail(`${path}.kind`, `unsupported layout kind ${JSON.stringify(value.kind)}`);
  }
  const kind = value.kind as LayoutKind;
  const capability = findLayoutCapability(kind);
  if (!capability) {
    fail(`${path}.kind`, `unsupported layout kind ${JSON.stringify(kind)}`);
  }
  checkKeys(
    value,
    ["kind", "characterId", "backgroundAssetId", "aspectRatio"],
    path,
  );
  const layout: LayoutDisplay = { kind };
  if (kind === "chat") {
    layout.characterId = requiredString(value, "characterId", path);
    if (value.backgroundAssetId !== undefined || value.aspectRatio !== undefined) {
      fail(path, "chat layout forbids backgroundAssetId and aspectRatio");
    }
  } else {
    layout.backgroundAssetId = requiredString(value, "backgroundAssetId", path);
    if (!isFiniteNumber(value.aspectRatio) || value.aspectRatio <= 0) {
      fail(`${path}.aspectRatio`, "must be a finite positive number");
    }
    layout.aspectRatio = value.aspectRatio;
    if (value.characterId !== undefined) {
      fail(path, "scene layout forbids characterId");
    }
  }
  return layout;
}

function parseAssetDisplay(value: unknown, path: string): AssetDisplay {
  if (!isRecord(value)) {
    fail(path, "must be an object");
  }
  checkKeys(value, ["catalogId", "kind", "width", "height", "aspectRatio"], path);
  const catalogId = requiredString(value, "catalogId", path);
  const kind = requiredString(value, "kind", path);
  if (
    typeof value.width !== "number" ||
    !Number.isInteger(value.width) ||
    value.width <= 0
  ) {
    fail(`${path}.width`, "must be a positive integer");
  }
  if (
    typeof value.height !== "number" ||
    !Number.isInteger(value.height) ||
    value.height <= 0
  ) {
    fail(`${path}.height`, "must be a positive integer");
  }
  if (!isFiniteNumber(value.aspectRatio) || value.aspectRatio <= 0) {
    fail(`${path}.aspectRatio`, "must be a finite positive number");
  }
  return {
    catalogId,
    kind,
    width: value.width,
    height: value.height,
    aspectRatio: value.aspectRatio,
  };
}

function parseCharacter(value: unknown, path: string): CharacterDisplay {
  if (!isRecord(value)) {
    fail(path, "must be an object");
  }
  checkKeys(value, ["id", "name", "avatarAssetId"], path);
  const character: CharacterDisplay = {
    id: requiredString(value, "id", path),
    name: requiredString(value, "name", path),
  };
  const avatarAssetId = optionalString(value, "avatarAssetId", path);
  if (avatarAssetId !== undefined) {
    character.avatarAssetId = avatarAssetId;
  }
  return character;
}

function parsePage(value: unknown, path: string): PageViewPage {
  if (!isRecord(value)) {
    fail(path, "must be an object");
  }
  checkKeys(value, ["id", "title", "layout", "elements"], path);
  const id = requiredString(value, "id", path);
  const title = requiredString(value, "title", path);
  const layout = parseLayout(value.layout, `${path}.layout`);
  if (!Array.isArray(value.elements)) {
    fail(`${path}.elements`, "must be an array");
  }
  const seen = new Set<string>();
  const elements = value.elements.map((element, index) => {
    const parsed = parseElement(element, layout.kind, `${path}.elements[${index}]`);
    if (seen.has(parsed.id)) {
      fail(`${path}.elements[${index}].id`, `duplicate element id ${JSON.stringify(parsed.id)}`);
    }
    seen.add(parsed.id);
    return parsed;
  });
  return { id, title, layout, elements };
}

/**
 * Strict decoding options. The default context is the player (a
 * saved revision): a nonempty revisionId is required. The editor
 * preview context may set allowMissingRevisionId for unsaved
 * manual/proposal candidates, which omit revisionId entirely (D7
 * section 7); an explicitly empty revisionId is rejected in both
 * contexts, and no fake revision identity is ever substituted.
 */
export interface ParsePageViewOptions {
  allowMissingRevisionId?: boolean;
}

/**
 * Cross-reference checks against the parsed view. The Go
 * projection (internal/player/view.go BuildPageView) guarantees
 * them, so a view that violates them is structurally invalid
 * rather than a load problem: the chat character is the layout's
 * character, the scene background and every referenced image or
 * avatar carry approved image metadata in the view's assets.
 * This distinguishes a structurally invalid view (rejected here)
 * from valid metadata whose bytes fail to load (a runtime load
 * error in the layout, not a parse error).
 *
 * Aspect-ratio tolerances, mirroring the Go contracts exactly:
 * internal/assets/catalog.go requires an asset's aspectRatio to
 * match its own dimensions within 0.1% (relative), and
 * internal/work/work.go AspectRatioTolerance (0.01) allows a scene
 * layout aspectRatio to differ from the approved background's
 * intrinsic ratio by at most 1% (relative). The renderer
 * re-checks both so a distorted view fails closed here instead of
 * stretching the art while mapping normalized targets to a
 * different rectangle.
 */
const CATALOG_ASPECT_RATIO_TOLERANCE = 0.001;
const LAYOUT_ASPECT_RATIO_TOLERANCE = 0.01;

function relativeRatioDiff(a: number, b: number): number {
  return Math.abs(a - b) / b;
}

function validateReferences(view: PageView): void {
  // Every approved asset's aspectRatio must match its own
  // dimensions within the catalog tolerance; an inconsistent
  // entry is structurally invalid metadata, not a load problem.
  for (const [assetId, asset] of Object.entries(view.assets ?? {})) {
    const intrinsic = asset.width / asset.height;
    if (
      relativeRatioDiff(asset.aspectRatio, intrinsic) >
      CATALOG_ASPECT_RATIO_TOLERANCE
    ) {
      fail(
        `$.assets.${assetId}.aspectRatio`,
        `does not match dimensions ${asset.width}x${asset.height} within 0.1%`,
      );
    }
  }
  const layout = view.page.layout;
  if (layout.kind === "chat") {
    if (view.character === undefined) {
      fail("$.character", "chat layout requires character display data");
    }
    if (view.character.id !== layout.characterId) {
      fail("$.character.id", "must match the chat layout characterId");
    }
  }
  if (layout.kind === "scene") {
    const backgroundId = layout.backgroundAssetId as string;
    const background = view.assets?.[backgroundId];
    if (!background) {
      fail("$.assets", `scene background ${JSON.stringify(backgroundId)} has no asset metadata`);
    }
    if (background.kind !== "image") {
      fail(`$.assets.${backgroundId}.kind`, "scene background must be an image asset");
    }
    // The layout ratio must match the approved background's
    // intrinsic ratio within the layout tolerance; a view that
    // would stretch the art is rejected instead of rendered.
    // parseLayout guarantees a finite positive aspectRatio for
    // scene layouts.
    const layoutRatio = layout.aspectRatio as number;
    if (
      relativeRatioDiff(layoutRatio, background.aspectRatio) >
      LAYOUT_ASPECT_RATIO_TOLERANCE
    ) {
      fail(
        "$.page.layout.aspectRatio",
        `does not match the background asset ratio ${background.aspectRatio} within 1%`,
      );
    }
  }
  view.page.elements.forEach((element, index) => {
    if (element.kind === "image" && element.assetId !== undefined) {
      const asset = view.assets?.[element.assetId];
      if (!asset) {
        fail(
          `$.page.elements[${index}].assetId`,
          `image element ${JSON.stringify(element.id)} has no asset metadata`,
        );
      }
      if (asset.kind !== "image") {
        fail(
          `$.assets.${element.assetId}.kind`,
          "image element asset must be an image asset",
        );
      }
    }
  });
  if (view.character?.avatarAssetId !== undefined) {
    const avatarId = view.character.avatarAssetId;
    const avatar = view.assets?.[avatarId];
    if (!avatar) {
      fail(
        "$.character.avatarAssetId",
        `avatar ${JSON.stringify(avatarId)} has no asset metadata`,
      );
    }
    if (avatar.kind !== "image") {
      fail(`$.assets.${avatarId}.kind`, "avatar asset must be an image asset");
    }
  }
}

/**
 * Strictly decode untrusted JSON into a PageView. Throws
 * PageViewError on the first violation. Unknown fields, unsupported
 * kinds, missing required fields, invalid rects and incompatible
 * placements are all rejected; nothing is silently substituted.
 */
export function parsePageView(
  value: unknown,
  options: ParsePageViewOptions = {},
): PageView {
  if (!isRecord(value)) {
    fail("$", "must be an object");
  }
  checkKeys(
    value,
    ["schemaVersion", "revisionId", "stateSequence", "page", "assets", "character"],
    "$",
  );
  if (value.schemaVersion !== PAGE_VIEW_SCHEMA_VERSION) {
    fail("$.schemaVersion", `must be ${PAGE_VIEW_SCHEMA_VERSION}`);
  }
  let revisionId: string | undefined;
  if (value.revisionId === undefined) {
    if (!options.allowMissingRevisionId) {
      fail("$.revisionId", "must be a non-empty string");
    }
  } else {
    revisionId = requiredString(value, "revisionId", "$");
  }
  if (
    typeof value.stateSequence !== "number" ||
    !Number.isInteger(value.stateSequence) ||
    value.stateSequence < 0
  ) {
    fail("$.stateSequence", "must be a non-negative integer");
  }
  const page = parsePage(value.page, "$.page");
  const view: PageView = {
    schemaVersion: PAGE_VIEW_SCHEMA_VERSION,
    stateSequence: value.stateSequence,
    page,
  };
  if (revisionId !== undefined) {
    view.revisionId = revisionId;
  }
  if (value.assets !== undefined) {
    if (!isRecord(value.assets)) {
      fail("$.assets", "must be an object");
    }
    const assets: Record<string, AssetDisplay> = {};
    for (const [assetId, asset] of Object.entries(value.assets)) {
      assets[assetId] = parseAssetDisplay(asset, `$.assets.${assetId}`);
    }
    view.assets = assets;
  }
  if (value.character !== undefined) {
    view.character = parseCharacter(value.character, "$.character");
  }
  validateReferences(view);
  return view;
}
