import type { LibraryAsset, WorkDefinition } from "../../api";
import { newResourceId, upsertAssetOp, upsertPageOp, type Operation } from "../operations";

// Plan the reference and layout together. Replacing a scene background must
// not mutate a shared work-local reference used by another page or element.
export function planScene(def: WorkDefinition, asset: LibraryAsset, workId: string, pageId?: string):
  { operations: Operation[]; pageId: string } | null {
  if (asset.kind !== "image" || !asset.catalogId || !Number.isFinite(asset.aspectRatio) || asset.aspectRatio <= 0 ||
      !Number.isInteger(asset.width) || !Number.isInteger(asset.height) || asset.width < 1 || asset.height < 1 ||
      (asset.scope.kind === "story" && asset.scope.workId !== workId)) return null;
  const prior = pageId ? def.pages[pageId] : undefined;
  if (pageId && prior?.layout.kind !== "scene") return null;
  const currentRef = prior?.layout.kind === "scene" ? prior.layout.backgroundAssetId : undefined;
  const selectedRef = currentRef && def.assets[currentRef]?.catalogId === asset.catalogId
    ? currentRef
    : Object.keys(def.assets).sort().find(id => def.assets[id]?.kind === "image" && def.assets[id]?.catalogId === asset.catalogId);
  const assetId = selectedRef ?? newResourceId("asset");
  const target = pageId ?? newResourceId("page");
  const encoder = new TextEncoder();
  let title = "";
  for (const char of asset.name?.trim() || "New scene") {
    if (encoder.encode(title + char).length > 128) break;
    title += char;
  }
  const operations: Operation[] = selectedRef ? [] : [upsertAssetOp(assetId, { kind: "image", catalogId: asset.catalogId })];
  operations.push(upsertPageOp(target, {
    title: prior?.title ?? title,
    layout: { kind: "scene", backgroundAssetId: assetId, aspectRatio: asset.aspectRatio },
  }));
  return { operations, pageId: target };
}
