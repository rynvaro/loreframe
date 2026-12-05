import { describe, expect, it } from "vitest";
import { createMapResolver, createViewAssetResolver } from "../assets";
import { parsePageView } from "../validate";
import shopFixture from "../fixtures/shop.json";

describe("asset resolution", () => {
  it("resolves entries from an explicit map and misses unknown ids", () => {
    const resolve = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop", width: 1500, height: 1000 },
    });
    expect(resolve("shop_art")).toEqual({
      src: "data:image/svg+xml,shop",
      width: 1500,
      height: 1000,
    });
    expect(resolve("missing_art")).toBeUndefined();
  });

  it("resolves view assets from metadata plus a byte source", () => {
    const view = parsePageView(shopFixture);
    const resolve = createViewAssetResolver(
      view,
      (catalogId) => `data:image/svg+xml,${catalogId}`,
    );
    expect(resolve("parcel_art")).toEqual({
      src: "data:image/svg+xml,parcel_v1",
      width: 300,
      height: 250,
    });
    expect(resolve("shop_art")).toEqual({
      src: "data:image/svg+xml,bookshop_v1",
      width: 1500,
      height: 1000,
    });
    expect(resolve("unknown_art")).toBeUndefined();
  });

  it("reports missing bytes as a missing asset", () => {
    const view = parsePageView(shopFixture);
    const resolve = createViewAssetResolver(view, () => undefined);
    expect(resolve("shop_art")).toBeUndefined();
    const emptyView = parsePageView({
      schemaVersion: 1,
      revisionId: "rev_1",
      stateSequence: 0,
      page: {
        id: "chat",
        title: "Messages",
        layout: { kind: "chat", characterId: "keeper" },
        elements: [],
      },
      character: { id: "keeper", name: "Avery" },
    });
    expect(createViewAssetResolver(emptyView, () => "x")("any")).toBeUndefined();
  });
});
