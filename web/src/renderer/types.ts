// Typed PageView contract (D3 section 6). These types mirror the Go
// projection in internal/player/view.go exactly: a display-safe read
// projection of one page and one coherent state snapshot. Hidden
// elements are omitted entirely by the server; actionId is never
// present, even for visible interactive elements; assets carry
// catalog metadata only, never filesystem paths. Use parsePageView
// (validate.ts) to decode untrusted JSON into these types.

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export type LayoutKind = "chat" | "scene";

export type ElementKind = "button" | "hotspot" | "image" | "text";

export interface LayoutDisplay {
  kind: LayoutKind;
  characterId?: string;
  backgroundAssetId?: string;
  aspectRatio?: number;
}

export interface ViewElement {
  id: string;
  kind: ElementKind;
  label?: string;
  rect?: Rect;
  assetId?: string;
  alt?: string;
  text?: string;
  visible: boolean;
  enabled?: boolean;
}

export interface AssetDisplay {
  catalogId: string;
  kind: string;
  width: number;
  height: number;
  aspectRatio: number;
}

export interface CharacterDisplay {
  id: string;
  name: string;
  avatarAssetId?: string;
}

export interface PageViewPage {
  id: string;
  title: string;
  layout: LayoutDisplay;
  elements: ViewElement[];
}

export interface PageView {
  schemaVersion: number;
  /**
   * The committed revision this view was projected from. Absent
   * only for unsaved editor/candidate previews (D7 section 7):
   * a missing revisionId is never a fake identity, and the player
   * context always requires a nonempty one.
   */
  revisionId?: string;
  stateSequence: number;
  page: PageViewPage;
  assets?: Record<string, AssetDisplay>;
  character?: CharacterDisplay;
}

/** The schema version of the PageView contract (Go CurrentSchemaVersion). */
export const PAGE_VIEW_SCHEMA_VERSION = 1;
