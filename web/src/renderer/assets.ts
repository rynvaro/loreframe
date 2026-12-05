// Display asset resolution (D3 section 5). The renderer consumes
// resolved display data through an injected resolver, never
// filesystem paths, model-provided URLs or direct HTTP calls. A
// work-local asset ID resolves to controlled display bytes plus
// intrinsic geometry; a missing asset resolves to undefined and the
// renderer reports a controlled placeholder/error state instead of
// exposing a misleading interactive target. The real resolver (T09)
// serves approved catalog bytes over a controlled route; fixtures
// and tests inject their own resolver.

import type { PageView } from "./types";

/** One resolved display asset: controlled bytes plus geometry. */
export interface ResolvedAsset {
  /** Controlled display reference (server route or bundled data URI). */
  src: string;
  width: number;
  height: number;
}

/** Maps a work-local asset ID to its display data, or undefined. */
export type AssetResolver = (assetId: string) => ResolvedAsset | undefined;

/** Build a resolver from an explicit asset-id map (tests, demos). */
export function createMapResolver(
  entries: Record<string, ResolvedAsset>,
): AssetResolver {
  return (assetId: string) => entries[assetId];
}

/**
 * Build a resolver from a PageView's resolved asset metadata plus a
 * source for the controlled display bytes. The metadata (catalog
 * identity, intrinsic dimensions) comes from the view; the bytes
 * come from the injected source. An asset without metadata or
 * without bytes is missing.
 */
export function createViewAssetResolver(
  view: PageView,
  srcForCatalogId: (catalogId: string) => string | undefined,
): AssetResolver {
  return (assetId: string) => {
    const display = view.assets?.[assetId];
    if (!display) {
      return undefined;
    }
    const src = srcForCatalogId(display.catalogId);
    if (src === undefined) {
      return undefined;
    }
    return { src, width: display.width, height: display.height };
  };
}
