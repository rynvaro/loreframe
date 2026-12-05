import { describe, expect, it } from "vitest";
import { parsePageView, PageViewError } from "../validate";
import chatFixture from "../fixtures/chat.json";
import shopFixture from "../fixtures/shop.json";
import nookFixture from "../fixtures/reading-nook.json";
import marketFixture from "../fixtures/market-stall.json";
import previewRevisionFixture from "../fixtures/preview-revision.json";
import previewManualFixture from "../fixtures/preview-manual.json";
import previewProposalFixture from "../fixtures/preview-proposal.json";

function expectInvalid(
  value: unknown,
  pathFragment: string,
  options?: { allowMissingRevisionId?: boolean },
): void {
  let caught: unknown;
  try {
    parsePageView(value, options);
  } catch (error) {
    caught = error;
  }
  expect(caught).toBeInstanceOf(PageViewError);
  expect((caught as PageViewError).path).toContain(pathFragment);
}

describe("parsePageView", () => {
  it("accepts the merged golden fixtures", () => {
    expect(parsePageView(chatFixture).page.id).toBe("chat");
    expect(parsePageView(shopFixture).page.id).toBe("shop");
  });

  it("accepts the independent fixtures", () => {
    expect(parsePageView(nookFixture).page.id).toBe("nook");
    expect(parsePageView(marketFixture).page.id).toBe("market");
  });

  it("rejects non-objects", () => {
    expectInvalid(null, "$");
    expectInvalid([], "$");
    expectInvalid("chat", "$");
  });

  it("rejects unknown top-level fields and wrong schema versions", () => {
    expectInvalid({ ...chatFixture, debug: true }, "$");
    expectInvalid({ ...chatFixture, schemaVersion: 2 }, "schemaVersion");
  });

  it("rejects missing revision and bad state sequences", () => {
    expectInvalid({ ...chatFixture, revisionId: "" }, "revisionId");
    const { revisionId, ...withoutRevision } = chatFixture;
    void revisionId;
    expectInvalid(withoutRevision, "revisionId");
    expectInvalid({ ...chatFixture, stateSequence: -1 }, "stateSequence");
    expectInvalid({ ...chatFixture, stateSequence: 1.5 }, "stateSequence");
  });

  it("rejects unknown layout kinds and forbidden layout fields", () => {
    const grid = structuredClone(chatFixture);
    (grid.page.layout as { kind: string }).kind = "grid";
    expectInvalid(grid, "layout.kind");
    const chatWithBackground = structuredClone(chatFixture);
    (chatWithBackground.page.layout as Record<string, unknown>).backgroundAssetId = "x";
    expectInvalid(chatWithBackground, "layout");
    const sceneWithCharacter = structuredClone(shopFixture);
    (sceneWithCharacter.page.layout as Record<string, unknown>).characterId = "keeper";
    expectInvalid(sceneWithCharacter, "layout");
  });

  it("rejects scene layouts without a valid aspect ratio", () => {
    const noRatio = structuredClone(shopFixture);
    delete (noRatio.page.layout as Record<string, unknown>).aspectRatio;
    expectInvalid(noRatio, "aspectRatio");
    const zeroRatio = structuredClone(shopFixture);
    (zeroRatio.page.layout as Record<string, unknown>).aspectRatio = 0;
    expectInvalid(zeroRatio, "aspectRatio");
  });

  it("rejects chat layouts without character display data", () => {
    const { character, ...withoutCharacter } = chatFixture;
    void character;
    expectInvalid(withoutCharacter, "character");
  });

  it("rejects unknown element kinds and unknown element fields", () => {
    const video = structuredClone(chatFixture);
    (video.page.elements[0] as Record<string, unknown>).kind = "video";
    expectInvalid(video, "elements[0].kind");
    const extra = structuredClone(chatFixture);
    (extra.page.elements[0] as Record<string, unknown>).foo = 1;
    expectInvalid(extra, "elements[0]");
  });

  it("rejects elements carrying actionId", () => {
    const withAction = structuredClone(chatFixture);
    (withAction.page.elements[0] as Record<string, unknown>).actionId = "go_shop";
    expectInvalid(withAction, "elements[0]");
  });

  it("rejects missing required element fields", () => {
    const noLabel = structuredClone(chatFixture);
    delete (noLabel.page.elements[0] as Record<string, unknown>).label;
    expectInvalid(noLabel, "elements[0].label");
    const noAsset = structuredClone(shopFixture);
    delete (noAsset.page.elements[1] as Record<string, unknown>).assetId;
    expectInvalid(noAsset, "elements[1].assetId");
  });

  it("rejects unsupported kind/layout combinations", () => {
    const hotspotInChat = structuredClone(chatFixture);
    Object.assign(hotspotInChat.page.elements[0], {
      kind: "hotspot",
      rect: { x: 0.1, y: 0.1, width: 0.2, height: 0.2 },
    });
    expectInvalid(hotspotInChat, "elements[0]");
  });

  it("rejects prohibited and missing rects", () => {
    const rectInChat = structuredClone(chatFixture);
    (rectInChat.page.elements[0] as Record<string, unknown>).rect = {
      x: 0.1,
      y: 0.1,
      width: 0.2,
      height: 0.2,
    };
    expectInvalid(rectInChat, "elements[0].rect");
    const noRectHotspot = structuredClone(shopFixture);
    delete (noRectHotspot.page.elements[0] as Record<string, unknown>).rect;
    expectInvalid(noRectHotspot, "elements[0].rect");
  });

  it("rejects invalid rects", () => {
    const cases: Array<Record<string, unknown>> = [
      { x: -0.1, y: 0.1, width: 0.2, height: 0.2 },
      { x: 0.9, y: 0.1, width: 0.2, height: 0.2 },
      { x: 0.1, y: 0.1, width: 0, height: 0.2 },
      { x: 0.1, y: 0.9, width: 0.2, height: 0.2 },
    ];
    for (const rect of cases) {
      const view = structuredClone(shopFixture);
      (view.page.elements[0] as Record<string, unknown>).rect = rect;
      expectInvalid(view, "elements[0].rect");
    }
  });

  it("rejects duplicate element ids and non-boolean visibility", () => {
    const duplicate = structuredClone(shopFixture);
    duplicate.page.elements.push({ ...duplicate.page.elements[2] });
    expectInvalid(duplicate, "elements[3].id");
    const badVisible = structuredClone(chatFixture);
    (badVisible.page.elements[0] as Record<string, unknown>).visible = "yes";
    expectInvalid(badVisible, "elements[0].visible");
  });

  it("rejects enabled on display-only kinds", () => {
    const enabledImage = structuredClone(shopFixture);
    (enabledImage.page.elements[1] as Record<string, unknown>).enabled = true;
    expectInvalid(enabledImage, "elements[1]");
  });

  it("rejects malformed asset metadata", () => {
    const badAsset = structuredClone(shopFixture);
    (badAsset.assets as Record<string, Record<string, unknown>>).shop_art.width = 0;
    expectInvalid(badAsset, "assets.shop_art.width");
  });

  it("accepts a saved revision preview and rejects unsaved previews by default", () => {
    const saved = parsePageView(previewRevisionFixture);
    expect(saved.revisionId).toBe("rev_11111111111111111111111111111111");
    expect(saved.page.id).toBe("chat");
    expectInvalid(previewManualFixture, "revisionId");
    expectInvalid(previewProposalFixture, "revisionId");
  });

  it("accepts unsaved previews only in explicit editor/candidate context", () => {
    const manual = parsePageView(previewManualFixture, {
      allowMissingRevisionId: true,
    });
    expect(manual.revisionId).toBeUndefined();
    expect(manual.page.id).toBe("chat");
    const proposal = parsePageView(previewProposalFixture, {
      allowMissingRevisionId: true,
    });
    expect(proposal.revisionId).toBeUndefined();
    // An explicitly empty revisionId is never a valid omission,
    // even in editor context: no fake revision identities.
    const emptyRevision = structuredClone(previewManualFixture);
    (emptyRevision as Record<string, unknown>).revisionId = "";
    expectInvalid(emptyRevision, "revisionId", {
      allowMissingRevisionId: true,
    });
    // The default context still requires a nonempty revisionId.
    expectInvalid(previewManualFixture, "revisionId");
  });

  it("requires a boolean enabled for visible interactive targets", () => {
    const noEnabled = structuredClone(chatFixture);
    delete (noEnabled.page.elements[0] as Record<string, unknown>).enabled;
    expectInvalid(noEnabled, "elements[0].enabled");
    const noEnabledHotspot = structuredClone(shopFixture);
    delete (noEnabledHotspot.page.elements[0] as Record<string, unknown>).enabled;
    expectInvalid(noEnabledHotspot, "elements[0].enabled");
    const badEnabled = structuredClone(chatFixture);
    (badEnabled.page.elements[0] as Record<string, unknown>).enabled = "yes";
    expectInvalid(badEnabled, "elements[0].enabled");
    // A hidden interactive target is never rendered, so its enabled
    // state is not required; a present value must still be boolean.
    const hidden = structuredClone(chatFixture);
    delete (hidden.page.elements[0] as Record<string, unknown>).enabled;
    (hidden.page.elements[0] as Record<string, unknown>).visible = false;
    expect(parsePageView(hidden).page.elements[0].enabled).toBeUndefined();
  });

  it("rejects a chat character that does not match the layout", () => {
    const mismatch = structuredClone(chatFixture);
    (mismatch.character as Record<string, unknown>).id = "vendor";
    expectInvalid(mismatch, "character.id");
    const renamed = structuredClone(chatFixture);
    (renamed.page.layout as Record<string, unknown>).characterId = "vendor";
    expectInvalid(renamed, "character.id");
  });

  it("requires scene background asset metadata of image kind", () => {
    const noMetadata = structuredClone(shopFixture);
    delete (noMetadata.assets as Record<string, unknown>).shop_art;
    expectInvalid(noMetadata, "assets");
    const wrongKind = structuredClone(shopFixture);
    (wrongKind.assets as Record<string, Record<string, unknown>>).shop_art.kind = "audio";
    expectInvalid(wrongKind, "assets.shop_art.kind");
  });

  it("requires asset metadata for image elements and avatars", () => {
    const noImageMetadata = structuredClone(shopFixture);
    delete (noImageMetadata.assets as Record<string, unknown>).parcel_art;
    expectInvalid(noImageMetadata, "elements[1].assetId");
    const avatarView = structuredClone(chatFixture);
    (avatarView.character as Record<string, unknown>).avatarAssetId = "keeper_avatar";
    expectInvalid(avatarView, "character.avatarAssetId");
    const avatarWithMetadata = structuredClone(avatarView);
    (avatarWithMetadata as Record<string, unknown>).assets = {
      keeper_avatar: {
        catalogId: "keeper_v1",
        kind: "image",
        width: 200,
        height: 200,
        aspectRatio: 1,
      },
    };
    expect(parsePageView(avatarWithMetadata).character?.avatarAssetId).toBe(
      "keeper_avatar",
    );
  });

  it("rejects asset metadata whose aspect ratio disagrees with its dimensions", () => {
    // The catalog tolerance is 0.1% (relative): 1.6 against a
    // 1500x1000 intrinsic ratio of 1.5 is far outside it.
    const badMeta = structuredClone(shopFixture);
    (badMeta.assets as Record<string, Record<string, unknown>>).shop_art.aspectRatio = 1.6;
    expectInvalid(badMeta, "assets.shop_art.aspectRatio");
    // Near tolerance parses: 1.501 against 1.5 is within 0.1%.
    const nearMeta = structuredClone(shopFixture);
    (nearMeta.assets as Record<string, Record<string, unknown>>).shop_art.aspectRatio = 1.501;
    expect(parsePageView(nearMeta).assets?.shop_art.aspectRatio).toBe(1.501);
  });

  it("rejects a scene layout whose aspect ratio disagrees with the background", () => {
    // The layout tolerance is 1% (relative): a layout ratio of 3
    // against the background ratio of 1.5 would stretch the art
    // while mapping normalized targets to a different rectangle.
    const badLayout = structuredClone(shopFixture);
    (badLayout.page.layout as Record<string, unknown>).aspectRatio = 3;
    expectInvalid(badLayout, "layout.aspectRatio");
    // Near tolerance parses: 1.51 against 1.5 is within 1%.
    const nearLayout = structuredClone(shopFixture);
    (nearLayout.page.layout as Record<string, unknown>).aspectRatio = 1.51;
    expect(parsePageView(nearLayout).page.layout.aspectRatio).toBe(1.51);
  });
});
