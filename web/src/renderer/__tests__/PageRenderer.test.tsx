import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createMapResolver } from "../assets";
import { PageRenderer } from "../PageRenderer";
import chatFixture from "../fixtures/chat.json";
import shopFixture from "../fixtures/shop.json";
import marketFixture from "../fixtures/market-stall.json";
import nookFixture from "../fixtures/reading-nook.json";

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
      [{ contentRect: { width: mockWidth } } as ResizeObserverEntry],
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

  it("renders a flow-area fallback for a too-small target at phone width", async () => {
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
    // The tiny target keeps a non-interactive marker in the scene and
    // gains an accessible flow button with the same identity.
    expect(document.querySelector(".lf-hotspot-marker")).not.toBeNull();
    const fallback = screen.getByRole("button", { name: "Tiny spot" });
    expect(fallback.closest(".lf-flow")).not.toBeNull();
    await user.click(fallback);
    expect(onActivate).toHaveBeenCalledWith("tiny");
    // The usable hotspot stays positioned and interactive.
    await user.click(screen.getByRole("button", { name: "Leave parcel" }));
    expect(onActivate).toHaveBeenCalledWith("counter");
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
    expect(document.querySelector(".lf-hotspot-marker")).toBeNull();
    expect(document.querySelector(".lf-flow")?.children.length).toBe(0);
    expect(screen.getByRole("button", { name: "Tiny spot" })).toBeInTheDocument();
  });

  it("renders without ResizeObserver and without a fallback", () => {
    vi.unstubAllGlobals();
    render(
      <PageRenderer view={shopFixture} assetResolver={demoResolver} />,
    );
    expect(screen.getByRole("button", { name: "Leave parcel" })).toBeInTheDocument();
    expect(document.querySelector(".lf-hotspot-marker")).toBeNull();
  });
});
