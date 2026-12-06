import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createMapResolver } from "../assets";
import { PageRenderer } from "../PageRenderer";
import chatFixture from "../fixtures/chat.json";
import shopFixture from "../fixtures/shop.json";
import marketFixture from "../fixtures/market-stall.json";
import nookFixture from "../fixtures/reading-nook.json";
import previewManualFixture from "../fixtures/preview-manual.json";
import previewProposalFixture from "../fixtures/preview-proposal.json";

const demoResolver = createMapResolver({
  shop_art: { src: "data:image/svg+xml,shop", width: 1500, height: 1000 },
  parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
  nook_art: { src: "data:image/svg+xml,nook", width: 1200, height: 900 },
  teacup_art: { src: "data:image/svg+xml,teacup", width: 200, height: 200 },
});

// Controllable ResizeObserver: the scene layout measures its canvas
// through it, so tests set the reported width per case.
let mockWidth = 1280;
class MockResizeObserver {
  private callback: ResizeObserverCallback;

  constructor(callback: ResizeObserverCallback) {
    this.callback = callback;
  }

  observe(): void {
    this.callback(
      [{ contentRect: { width: mockWidth, height: mockWidth / 1.5 } } as ResizeObserverEntry],
      this as unknown as ResizeObserver,
    );
  }

  unobserve(): void {}
  disconnect(): void {}
}

beforeEach(() => {
  mockWidth = 1280;
  vi.stubGlobal("ResizeObserver", MockResizeObserver);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

// Fire a successful load on the scene background image, with
// intrinsic geometry matching the approved metadata the resolver
// returned (jsdom never loads images on its own).
function fireBackgroundLoad(): void {
  const img = document.querySelector(
    ".lf-scene-background",
  ) as HTMLImageElement | null;
  expect(img).not.toBeNull();
  Object.defineProperty(img, "naturalWidth", {
    value: Number(img?.getAttribute("width")),
    configurable: true,
  });
  Object.defineProperty(img, "naturalHeight", {
    value: Number(img?.getAttribute("height")),
    configurable: true,
  });
  fireEvent.load(img as HTMLImageElement);
}

describe("PageRenderer", () => {
  it("renders the chat fixture and dispatches activation", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    render(
      <PageRenderer
        view={chatFixture}
        assetResolver={demoResolver}
        onActivate={onActivate}
        conversation={<p>Keeper: Welcome to the shop.</p>}
        composer={<input aria-label="Message" />}
      />,
    );
    expect(screen.getByText("Messages")).toBeInTheDocument();
    expect(screen.getByText("Avery")).toBeInTheDocument();
    expect(screen.getByText("Keeper: Welcome to the shop.")).toBeInTheDocument();
    expect(screen.getByLabelText("Message")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Visit the shop" }));
    expect(onActivate).toHaveBeenCalledTimes(1);
    expect(onActivate).toHaveBeenCalledWith("visit");
  });

  it("activates buttons by keyboard", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    render(
      <PageRenderer
        view={chatFixture}
        assetResolver={demoResolver}
        onActivate={onActivate}
      />,
    );
    const button = screen.getByRole("button", { name: "Visit the shop" });
    button.focus();
    await user.keyboard("{Enter}");
    expect(onActivate).toHaveBeenCalledWith("visit");
    await user.keyboard(" ");
    expect(onActivate).toHaveBeenCalledTimes(2);
  });

  it("never dispatches a disabled target in player mode", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    render(
      <PageRenderer
        view={marketFixture}
        assetResolver={demoResolver}
        onActivate={onActivate}
      />,
    );
    const buy = screen.getByRole("button", { name: "Buy a loaf" });
    expect(buy).toBeDisabled();
    await user.click(buy);
    expect(onActivate).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Ask about the jam" }));
    expect(onActivate).toHaveBeenCalledWith("ask");
  });

  it("renders the scene fixture with positioned geometry", () => {
    render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    expect(screen.getByText("Bookshop")).toBeInTheDocument();
    const background = document.querySelector(
      ".lf-scene-background",
    ) as HTMLImageElement | null;
    expect(background?.getAttribute("src")).toBe("data:image/svg+xml,shop");
    const hotspot = screen.getByRole("button", { name: "Leave parcel" });
    expect(hotspot).toBeDisabled();
    expect(hotspot.closest(".lf-element")).toHaveStyle({
      left: "30%",
      top: "55%",
      width: "40%",
      height: "20%",
    });
    const scene = document.querySelector(".lf-scene");
    expect(scene).toHaveStyle({ aspectRatio: "1.5" });
  });

  it("renders independent fixtures with the same renderer (R-10)", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    const { rerender } = render(
      <PageRenderer
        view={nookFixture}
        assetResolver={demoResolver}
        onActivate={onActivate}
      />,
    );
    expect(screen.getByText("Reading Nook")).toBeInTheDocument();
    fireBackgroundLoad();
    expect(screen.getByText(/quiet corner/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Switch on the lamp" }));
    expect(onActivate).toHaveBeenCalledWith("lamp");
    rerender(
      <PageRenderer
        view={marketFixture}
        assetResolver={demoResolver}
        onActivate={onActivate}
      />,
    );
    expect(screen.getByText("Market Stall")).toBeInTheDocument();
    expect(screen.getByText("Mira")).toBeInTheDocument();
  });

  it("omits hidden elements", () => {
    const view = structuredClone(chatFixture);
    view.page.elements.push({
      id: "secret",
      kind: "button",
      label: "Secret door",
      visible: false,
      enabled: true,
    });
    render(<PageRenderer view={view} assetResolver={demoResolver} />);
    expect(screen.queryByRole("button", { name: "Secret door" })).toBeNull();
  });

  it("surfaces an invalid view as a controlled error", () => {
    const grid = { ...chatFixture, page: { ...chatFixture.page, layout: { kind: "grid" } } };
    const { rerender } = render(
      <PageRenderer view={grid} assetResolver={demoResolver} />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/unsupported layout kind/);
    const withAction = structuredClone(chatFixture);
    (withAction.page.elements[0] as Record<string, unknown>).actionId = "go_shop";
    rerender(<PageRenderer view={withAction} assetResolver={demoResolver} />);
    expect(screen.getByRole("alert")).toHaveTextContent(/actionId/);
  });

  it("fails clearly on a missing background without misleading hotspots", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    const resolver = createMapResolver({
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    render(
      <PageRenderer
        view={shopFixture}
        assetResolver={resolver}
        onActivate={onActivate}
      />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/background unavailable/);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    // The flow button does not overlay the missing art, so it stays.
    await user.click(screen.getByRole("button", { name: "Return to messages" }));
    expect(onActivate).toHaveBeenCalledWith("return");
  });

  it("reports a missing image asset with a placeholder", () => {
    const resolver = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop", width: 1500, height: 1000 },
    });
    render(<PageRenderer view={shopFixture} assetResolver={resolver} />);
    fireBackgroundLoad();
    expect(screen.getByText("Image unavailable")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
  });

  it("selects disabled elements in editor mode instead of activating", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    const onSelect = vi.fn();
    render(
      <PageRenderer
        view={marketFixture}
        mode="editor"
        assetResolver={demoResolver}
        onActivate={onActivate}
        onSelect={onSelect}
        composer={<input aria-label="Message" />}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Buy a loaf" }));
    expect(onSelect).toHaveBeenCalledWith("buy");
    expect(onActivate).not.toHaveBeenCalled();
    expect(screen.queryByLabelText("Message")).toBeNull();
  });

  it("expands a phone hotspot without another actionable control", async () => {
    mockWidth = 360;
    const user = userEvent.setup();
    const onActivate = vi.fn();
    const tinyView = {
      schemaVersion: 1,
      revisionId: "rev_9",
      stateSequence: 0,
      page: {
        id: "tiny",
        title: "Tiny targets",
        layout: { kind: "scene", backgroundAssetId: "shop_art", aspectRatio: 1.5 },
        elements: [
          {
            id: "tiny",
            kind: "hotspot",
            label: "Tiny spot",
            rect: { x: 0.05, y: 0.05, width: 0.1, height: 0.1 },
            visible: true,
            enabled: true,
          },
          {
            id: "counter",
            kind: "hotspot",
            label: "Leave parcel",
            rect: { x: 0.3, y: 0.55, width: 0.4, height: 0.2 },
            visible: true,
            enabled: true,
          },
        ],
      },
      assets: {
        shop_art: {
          catalogId: "bookshop_v1",
          kind: "image",
          width: 1500,
          height: 1000,
          aspectRatio: 1.5,
        },
      },
    };
    render(
      <PageRenderer
        view={tinyView}
        assetResolver={demoResolver}
        onActivate={onActivate}
      />,
    );
    fireBackgroundLoad();
    expect(document.querySelector(".lf-hotspot-marker")).toBeNull();
    const tiny = screen.getByRole("button", { name: "Tiny spot" });
    expect(tiny.closest(".lf-expanded-target")).not.toBeNull();
    expect(tiny.closest(".lf-flow")).toBeNull();
    await user.click(tiny);
    expect(onActivate).toHaveBeenCalledWith("tiny");
    // The usable hotspot stays positioned and interactive.
    await user.click(screen.getByRole("button", { name: "Leave parcel" }));
    expect(onActivate).toHaveBeenCalledWith("counter");
  });

  it("expands a disabled target without activating it or considering hidden neighbors", async () => {
    mockWidth = 300;
    const view = structuredClone(shopFixture);
    view.page.elements.push({
      id: "hidden-neighbor", kind: "hotspot", label: "Hidden neighbor",
      rect: { x: 0.40, y: 0.535, width: 0.10, height: 0.01 },
      visible: false, enabled: true,
    });
    const onActivate = vi.fn();
    render(<PageRenderer view={view} assetResolver={demoResolver} onActivate={onActivate} />);
    fireBackgroundLoad();
    const disabled = screen.getByRole("button", { name: "Leave parcel" });
    expect(disabled.closest(".lf-expanded-target")).not.toBeNull();
    expect(disabled).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Hidden neighbor" })).toBeNull();
    await userEvent.click(disabled);
    expect(onActivate).not.toHaveBeenCalled();
  });

  it("keeps small targets positioned at desktop width", () => {
    const tinyView = {
      schemaVersion: 1,
      revisionId: "rev_9",
      stateSequence: 0,
      page: {
        id: "tiny",
        title: "Tiny targets",
        layout: { kind: "scene", backgroundAssetId: "shop_art", aspectRatio: 1.5 },
        elements: [
          {
            id: "tiny",
            kind: "hotspot",
            label: "Tiny spot",
            rect: { x: 0.05, y: 0.05, width: 0.1, height: 0.1 },
            visible: true,
            enabled: true,
          },
        ],
      },
      assets: {
        shop_art: {
          catalogId: "bookshop_v1",
          kind: "image",
          width: 1500,
          height: 1000,
          aspectRatio: 1.5,
        },
      },
    };
    render(
      <PageRenderer view={tinyView} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    expect(document.querySelector(".lf-hotspot-marker")).toBeNull();
    expect(document.querySelector(".lf-flow")?.children.length).toBe(0);
    expect(screen.getByRole("button", { name: "Tiny spot" })).toBeInTheDocument();
  });

  it("fails safe to flow buttons when the container width cannot be measured", () => {
    vi.unstubAllGlobals();
    render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    // Without ResizeObserver and without a measurable width the
    // renderer cannot prove a positioned target is large enough, so
    // it fails safe: a non-interactive marker in the scene and an
    // accessible flow button with the same identity.
    expect(document.querySelector(".lf-hotspot-marker")).not.toBeNull();
    const fallback = screen.getByRole("button", { name: "Leave parcel" });
    expect(fallback.closest(".lf-flow")).not.toBeNull();
    expect(fallback).toBeDisabled();
    expect(screen.getByRole("button", { name: "Return to messages" })).toBeInTheDocument();
  });

  it("hides positioned activation until the background actually loads", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    render(
      <PageRenderer
        view={shopFixture}
        assetResolver={demoResolver}
        onActivate={onActivate}
      />,
    );
    // A resolved URL is not proof of a loaded image (R-09): no
    // positioned target may be actionable while the art is loading.
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Return to messages" }));
    expect(onActivate).toHaveBeenCalledWith("return");
  });

  it("reports a background load failure and hides positioned activation", async () => {
    const user = userEvent.setup();
    const onActivate = vi.fn();
    render(
      <PageRenderer
        view={shopFixture}
        assetResolver={demoResolver}
        onActivate={onActivate}
      />,
    );
    const background = document.querySelector(
      ".lf-scene-background",
    ) as HTMLImageElement;
    fireEvent.error(background);
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    // A flow button does not overlay the missing art, so it stays.
    await user.click(screen.getByRole("button", { name: "Return to messages" }));
    expect(onActivate).toHaveBeenCalledWith("return");
  });

  it("rejects a background whose loaded geometry disagrees with approved metadata", () => {
    render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    const background = document.querySelector(
      ".lf-scene-background",
    ) as HTMLImageElement;
    Object.defineProperty(background, "naturalWidth", {
      value: 800,
      configurable: true,
    });
    Object.defineProperty(background, "naturalHeight", {
      value: 600,
      configurable: true,
    });
    fireEvent.load(background);
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
  });

  it("recovers when the background source changes after a failure", () => {
    const brokenResolver = createMapResolver({
      shop_art: { src: "data:image/svg+xml,broken", width: 1500, height: 1000 },
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    const { rerender } = render(
      <PageRenderer view={shopFixture} assetResolver={brokenResolver} />,
    );
    fireEvent.error(
      document.querySelector(".lf-scene-background") as HTMLImageElement,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    rerender(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    // A new source clears the failure and loads again; the stale
    // error never leaks into the new scene.
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
  });

  it("shows a placeholder when an element image actually fails to load", () => {
    render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    const parcel = document.querySelector(
      ".lf-image-element",
    ) as HTMLImageElement;
    expect(parcel).not.toBeNull();
    fireEvent.error(parcel);
    expect(screen.getByText("Image unavailable")).toBeInTheDocument();
    expect(document.querySelector(".lf-image-element")).toBeNull();
  });

  it("expands a small positioned button through the same native control", async () => {
    mockWidth = 360;
    const user = userEvent.setup();
    const onActivate = vi.fn();
    const tinyButtonView = {
      schemaVersion: 1,
      revisionId: "rev_9",
      stateSequence: 0,
      page: {
        id: "tiny",
        title: "Tiny targets",
        layout: { kind: "scene", backgroundAssetId: "shop_art", aspectRatio: 1.5 },
        elements: [
          {
            id: "tiny-btn",
            kind: "button",
            label: "Tiny button",
            rect: { x: 0.05, y: 0.05, width: 0.1, height: 0.1 },
            visible: true,
            enabled: true,
          },
        ],
      },
      assets: {
        shop_art: {
          catalogId: "bookshop_v1",
          kind: "image",
          width: 1500,
          height: 1000,
          aspectRatio: 1.5,
        },
      },
    };
    render(
      <PageRenderer
        view={tinyButtonView}
        assetResolver={demoResolver}
        onActivate={onActivate}
      />,
    );
    fireBackgroundLoad();
    expect(document.querySelector(".lf-button-marker")).toBeNull();
    const button = screen.getByRole("button", { name: "Tiny button" });
    expect(button.closest(".lf-expanded-target")).not.toBeNull();
    expect(button.closest(".lf-flow")).toBeNull();
    await user.click(button);
    expect(onActivate).toHaveBeenCalledWith("tiny-btn");
  });

  it("renders unsaved previews in editor mode and rejects them in player mode", () => {
    const { rerender } = render(
      <PageRenderer
        view={previewManualFixture}
        mode="editor"
        assetResolver={demoResolver}
      />,
    );
    expect(screen.getByText("Manual Page Title")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Say hi" })).toBeInTheDocument();
    rerender(
      <PageRenderer view={previewManualFixture} assetResolver={demoResolver} />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/revisionId/);
    rerender(
      <PageRenderer
        view={previewProposalFixture}
        mode="editor"
        assetResolver={demoResolver}
      />,
    );
    expect(screen.getByRole("button", { name: "Say hi" })).toBeInTheDocument();
  });

  it("renders the character avatar with a safe fallback", () => {
    const avatarView = structuredClone(chatFixture);
    (avatarView.character as Record<string, unknown>).avatarAssetId = "keeper_avatar";
    (avatarView as Record<string, unknown>).assets = {
      keeper_avatar: {
        catalogId: "keeper_v1",
        kind: "image",
        width: 200,
        height: 200,
        aspectRatio: 1,
      },
    };
    const avatarResolver = createMapResolver({
      keeper_avatar: { src: "data:image/svg+xml,keeper", width: 200, height: 200 },
    });
    const { rerender } = render(
      <PageRenderer view={avatarView} assetResolver={avatarResolver} />,
    );
    const avatar = document.querySelector(".lf-avatar") as HTMLImageElement;
    expect(avatar?.getAttribute("src")).toBe("data:image/svg+xml,keeper");
    // Broken avatar bytes fall back to the initial.
    fireEvent.error(avatar);
    expect(document.querySelector(".lf-avatar-fallback")).toHaveTextContent("A");
    // An approved avatar without bytes falls back the same way.
    rerender(
      <PageRenderer view={avatarView} assetResolver={createMapResolver({})} />,
    );
    expect(document.querySelector(".lf-avatar")).toBeNull();
    expect(document.querySelector(".lf-avatar-fallback")).toHaveTextContent("A");
  });

  it("keeps scene text readable over artwork in both themes", () => {
    render(
      <PageRenderer view={nookFixture} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    const text = screen.getByText(/quiet corner/);
    expect(text.className).toContain("lf-text-element-canvas");
  });

  it("does not activate positioned targets when navigating back to a still-loading source", () => {
    const resolverB = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop-b", width: 1500, height: 1000 },
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    const { rerender } = render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
    // Navigate to B: still loading, no positioned activation.
    rerender(<PageRenderer view={shopFixture} assetResolver={resolverB} />);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    // Navigate back to A without loading it: the previous
    // generation's success must not activate the new mount.
    rerender(<PageRenderer view={shopFixture} assetResolver={demoResolver} />);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
  });

  it("recovers when navigating back to a previously failed source", () => {
    const resolverB = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop-b", width: 1500, height: 1000 },
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    const { rerender } = render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireEvent.error(
      document.querySelector(".lf-scene-background") as HTMLImageElement,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    rerender(<PageRenderer view={shopFixture} assetResolver={resolverB} />);
    expect(screen.queryByRole("alert")).toBeNull();
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
    // Back to A: the stale failure must not pin the error; A mounts
    // and retries instead.
    rerender(<PageRenderer view={shopFixture} assetResolver={demoResolver} />);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
  });

  it("hides the small-target fallback when a loaded background later errors", () => {
    mockWidth = 40;
    const tinyView = {
      schemaVersion: 1,
      revisionId: "rev_9",
      stateSequence: 0,
      page: {
        id: "tiny",
        title: "Tiny targets",
        layout: { kind: "scene", backgroundAssetId: "shop_art", aspectRatio: 1.5 },
        elements: [
          {
            id: "tiny",
            kind: "hotspot",
            label: "Tiny spot",
            rect: { x: 0.05, y: 0.05, width: 0.1, height: 0.1 },
            visible: true,
            enabled: true,
          },
        ],
      },
      assets: {
        shop_art: {
          catalogId: "bookshop_v1",
          kind: "image",
          width: 1500,
          height: 1000,
          aspectRatio: 1.5,
        },
      },
    };
    render(
      <PageRenderer view={tinyView} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Tiny spot" })).toBeInTheDocument();
    fireEvent.error(
      document.querySelector(".lf-scene-background") as HTMLImageElement,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    // The fallback is an activation path over the scene: it must
    // not stay actionable over the error screen.
    expect(screen.queryByRole("button", { name: "Tiny spot" })).toBeNull();
  });

  it("reloads when the same source gains new approved metadata", () => {
    // Same bytes, new approved geometry: 800x600 with matching
    // metadata and layout ratios, so the view itself is valid.
    const smallView = structuredClone(shopFixture);
    (smallView.assets as Record<string, Record<string, unknown>>).shop_art = {
      catalogId: "bookshop_v1",
      kind: "image",
      width: 800,
      height: 600,
      aspectRatio: 800 / 600,
    };
    (smallView.page.layout as Record<string, unknown>).aspectRatio = 800 / 600;
    const smallResolver = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop", width: 800, height: 600 },
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    const { rerender } = render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
    // Same src, new metadata: the new generation must load and
    // verify against the new geometry before activating anything.
    rerender(<PageRenderer view={smallView} assetResolver={smallResolver} />);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
  });

  it("fails closed when the resolver dimensions disagree with approved metadata", () => {
    const wrongDimsResolver = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop", width: 800, height: 600 },
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    render(
      <PageRenderer view={shopFixture} assetResolver={wrongDimsResolver} />,
    );
    // The approved metadata says 1500x1000; the resolver claims
    // 800x600, so the bytes cannot be the approved art.
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
  });

  it("stays pending when the background resolver goes missing and returns", () => {
    const missingResolver = createMapResolver({
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    const { rerender } = render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
    // The resolver goes missing: the canvas unmounts and the
    // background is unavailable.
    rerender(<PageRenderer view={shopFixture} assetResolver={missingResolver} />);
    expect(screen.getByRole("alert")).toHaveTextContent(/background unavailable/);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    // The resolver returns: the new mount must load again before
    // activating anything; the old generation's success must not
    // leak into it.
    rerender(<PageRenderer view={shopFixture} assetResolver={demoResolver} />);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
  });

  it("retries a failed background when the resolver goes missing and returns", () => {
    const missingResolver = createMapResolver({
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    const { rerender } = render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireEvent.error(
      document.querySelector(".lf-scene-background") as HTMLImageElement,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    rerender(<PageRenderer view={shopFixture} assetResolver={missingResolver} />);
    expect(screen.getByRole("alert")).toHaveTextContent(/background unavailable/);
    // The resolver returns: the stale failure must not pin the
    // error; the new mount loads again and can recover.
    rerender(<PageRenderer view={shopFixture} assetResolver={demoResolver} />);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
  });

  it("hides positioned targets and their fallback when resolver dimensions change", () => {
    // A scene smaller than the minimum uses a flow fallback.
    // Both the fallback and marker disappear on a geometry mismatch.
    mockWidth = 40;
    const tinyView = {
      schemaVersion: 1,
      revisionId: "rev_9",
      stateSequence: 0,
      page: {
        id: "tiny",
        title: "Tiny targets",
        layout: { kind: "scene", backgroundAssetId: "shop_art", aspectRatio: 1.5 },
        elements: [
          {
            id: "tiny",
            kind: "hotspot",
            label: "Tiny spot",
            rect: { x: 0.05, y: 0.05, width: 0.1, height: 0.1 },
            visible: true,
            enabled: true,
          },
        ],
      },
      assets: {
        shop_art: {
          catalogId: "bookshop_v1",
          kind: "image",
          width: 1500,
          height: 1000,
          aspectRatio: 1.5,
        },
      },
    };
    const wrongDimsResolver = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop", width: 800, height: 600 },
    });
    const { rerender } = render(
      <PageRenderer view={tinyView} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Tiny spot" })).toBeInTheDocument();
    // Same src and approved dimensions, but the resolver now
    // claims different dimensions: no positioned target and no
    // fallback may stay actionable.
    rerender(<PageRenderer view={tinyView} assetResolver={wrongDimsResolver} />);
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    expect(screen.queryByRole("button", { name: "Tiny spot" })).toBeNull();
  });

  it("requires a new load when mismatched resolver dimensions are corrected", () => {
    const wrongDimsResolver = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop", width: 800, height: 600 },
      parcel_art: { src: "data:image/svg+xml,parcel", width: 300, height: 250 },
    });
    const { rerender } = render(
      <PageRenderer view={shopFixture} assetResolver={wrongDimsResolver} />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(/failed to load/);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    // The resolver is corrected with the same src: the stale
    // failure must not pin the error; the new mount must load
    // before activating anything.
    rerender(<PageRenderer view={shopFixture} assetResolver={demoResolver} />);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(/Loading scene/);
    expect(screen.queryByRole("button", { name: "Leave parcel" })).toBeNull();
    fireBackgroundLoad();
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
  });

  it("retries an element image when navigating back to a previously failed source", () => {
    const parcelBResolver = createMapResolver({
      shop_art: { src: "data:image/svg+xml,shop", width: 1500, height: 1000 },
      parcel_art: { src: "data:image/svg+xml,parcel-b", width: 300, height: 250 },
    });
    const { rerender } = render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    fireBackgroundLoad();
    fireEvent.error(
      document.querySelector(".lf-image-element") as HTMLImageElement,
    );
    expect(screen.getByText("Image unavailable")).toBeInTheDocument();
    rerender(<PageRenderer view={shopFixture} assetResolver={parcelBResolver} />);
    expect(document.querySelector(".lf-image-element")).not.toBeNull();
    // Back to the failed source: it mounts and retries instead of
    // pinning the placeholder.
    rerender(<PageRenderer view={shopFixture} assetResolver={demoResolver} />);
    expect(document.querySelector(".lf-image-element")).not.toBeNull();
    expect(screen.queryByText("Image unavailable")).toBeNull();
  });

  it("retries the avatar when navigating back to a previously failed source", () => {
    const avatarView = structuredClone(chatFixture);
    (avatarView.character as Record<string, unknown>).avatarAssetId = "keeper_avatar";
    (avatarView as Record<string, unknown>).assets = {
      keeper_avatar: {
        catalogId: "keeper_v1",
        kind: "image",
        width: 200,
        height: 200,
        aspectRatio: 1,
      },
    };
    const avatarAResolver = createMapResolver({
      keeper_avatar: { src: "data:image/svg+xml,keeper-a", width: 200, height: 200 },
    });
    const avatarBResolver = createMapResolver({
      keeper_avatar: { src: "data:image/svg+xml,keeper-b", width: 200, height: 200 },
    });
    const { rerender } = render(
      <PageRenderer view={avatarView} assetResolver={avatarAResolver} />,
    );
    fireEvent.error(document.querySelector(".lf-avatar") as HTMLImageElement);
    expect(document.querySelector(".lf-avatar-fallback")).toHaveTextContent("A");
    rerender(<PageRenderer view={avatarView} assetResolver={avatarBResolver} />);
    expect(document.querySelector(".lf-avatar")).not.toBeNull();
    // Back to the failed source: it mounts and retries instead of
    // pinning the fallback.
    rerender(<PageRenderer view={avatarView} assetResolver={avatarAResolver} />);
    expect(document.querySelector(".lf-avatar")).not.toBeNull();
    expect(document.querySelector(".lf-avatar-fallback")).toBeNull();
  });
});
