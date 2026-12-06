import { useEffect, useRef, useState } from "react";
import {
  APPEARANCE_PREFERENCES,
  createAppearanceController,
  createViewAssetResolver,
  PageRenderer,
  parsePageView,
  type AppearanceController,
  type AppearancePreference,
} from ".";
import chatFixture from "./fixtures/chat.json";
import marketFixture from "./fixtures/market-stall.json";
import nookFixture from "./fixtures/reading-nook.json";
import shopFixture from "./fixtures/shop.json";

// Demo harness for the shared renderer (T11): the same PageRenderer
// presents different work fixtures, with an injected asset resolver
// and the shared appearance controller. Not an editor or a player;
// those controllers arrive with their owning tasks. Fixture artwork
// is inline SVG data, standing in for the controlled catalog bytes
// the server will serve (T09).

function svgDataUri(width: number, height: number, label: string, fill: string): string {
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}">` +
    `<rect width="100%" height="100%" fill="${fill}"/>` +
    `<text x="50%" y="50%" dominant-baseline="middle" text-anchor="middle" font-family="sans-serif" font-size="28" fill="#333">${label}</text></svg>`;
  return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

const FIXTURES = [
  { id: "chat", label: "Chat — Messages", view: chatFixture },
  { id: "shop", label: "Scene — Bookshop", view: shopFixture },
  { id: "nook", label: "Scene — Reading Nook", view: nookFixture },
  { id: "market", label: "Chat — Market Stall", view: marketFixture },
] as const;

// The later controls sit above the earlier neighbors. At 400 × 300,
// their planned hit areas stop just short of those neighbors.
const HIT_BOUNDS_FIXTURE = {
  ...nookFixture,
  page: {
    ...nookFixture.page,
    elements: [
      { id: "middle_neighbor", kind: "hotspot", label: "Middle neighbor", enabled: true, visible: true,
        rect: { x: 124 / 400, y: 90 / 300, width: 50 / 400, height: 60 / 300 } },
      { id: "edge_neighbor", kind: "hotspot", label: "Edge neighbor", enabled: true, visible: true,
        rect: { x: 45 / 400, y: 0, width: 50 / 400, height: 60 / 300 } },
      { id: "tiny_button", kind: "button", label: "A long label on the tiny button", enabled: true, visible: true,
        rect: { x: 100 / 400, y: 100 / 300, width: 2 / 400, height: 20 / 300 } },
      { id: "tiny_hotspot", kind: "hotspot", label: "A long label on the edge hotspot", enabled: true, visible: true,
        rect: { x: 0, y: 0, width: 0.5 / 400, height: 0.5 / 300 } },
    ],
  },
};

const CATALOG_SRC: Record<string, string> = {
  bookshop_v1: svgDataUri(1500, 1000, "Bookshop", "#e8dcc8"),
  parcel_v1: svgDataUri(300, 250, "Parcel", "#d8c8a8"),
  nook_v1: svgDataUri(1200, 900, "Reading Nook", "#dfe8dd"),
  teacup_v1: svgDataUri(200, 200, "Teacup", "#e8d8d8"),
};

export default function RendererHarness() {
  const [fixtureId, setFixtureId] = useState<string>("chat");
  const [preference, setPreference] = useState<AppearancePreference>("system");
  const [theme, setTheme] = useState("light");
  const [lastActivated, setLastActivated] = useState<string | null>(null);
  const controllerRef = useRef<AppearanceController | null>(null);

  useEffect(() => {
    const controller = createAppearanceController();
    controllerRef.current = controller;
    setPreference(controller.preference);
    setTheme(controller.theme);
    const unsubscribe = controller.subscribe(() => {
      setPreference(controller.preference);
      setTheme(controller.theme);
    });
    return () => {
      unsubscribe();
      controller.dispose();
      controllerRef.current = null;
    };
  }, []);

  const fixture = FIXTURES.find((f) => f.id === fixtureId) ?? FIXTURES[0];

  // "broken" and "slow" exercise HTTP image loading instead of data URIs.
  // "hit-bounds" puts very small controls beside other authored targets.
  const scenario = new URLSearchParams(window.location.search).get("scenario");
  const fixtureView = scenario === "hit-bounds" && fixture.id === "nook"
    ? HIT_BOUNDS_FIXTURE
    : fixture.view;
  const view = parsePageView(fixtureView);
  const catalogSrc = { ...CATALOG_SRC };
  if (scenario === "broken") {
    catalogSrc.bookshop_v1 = "/__loreframe_test_missing__.png";
  } else if (scenario === "slow") {
    catalogSrc.bookshop_v1 = "/__loreframe_test_slow__.png";
  }
  const assetResolver = createViewAssetResolver(view, (catalogId) => catalogSrc[catalogId]);

  return (
    <main>
      <h1>LoreFrame</h1>
      <p>
        Shared renderer demo. The same renderer presents different work
        fixtures in player and editor modes, in either appearance.
      </p>
      <div>
        <label htmlFor="fixture">Fixture: </label>
        <select
          id="fixture"
          value={fixtureId}
          onChange={(event) => setFixtureId(event.target.value)}
        >
          {FIXTURES.map((f) => (
            <option key={f.id} value={f.id}>
              {f.label}
            </option>
          ))}
        </select>{" "}
        <label htmlFor="appearance">Appearance: </label>
        <select
          id="appearance"
          value={preference}
          onChange={(event) =>
            controllerRef.current?.setPreference(
              event.target.value as AppearancePreference,
            )
          }
        >
          {APPEARANCE_PREFERENCES.map((p) => (
            <option key={p} value={p}>
              {p}
            </option>
          ))}
        </select>{" "}
        <span>
          Resolved theme: <strong>{theme}</strong>
        </span>
      </div>
      <p>
        Last activated: <strong>{lastActivated ?? "nothing yet"}</strong>
      </p>
      <PageRenderer
        view={fixtureView}
        assetResolver={assetResolver}
        onActivate={setLastActivated}
        conversation={
          fixtureId === "chat" ? (
            <p>Keeper: Welcome to the shop.</p>
          ) : undefined
        }
        composer={<input aria-label="Message" placeholder="Say something…" />}
      />
      <p>
        <small>
          Fixtures are the merged T05 PageView projections plus two
          independent works. The resolver is injected; the renderer makes
          no HTTP calls.
        </small>
      </p>
    </main>
  );
}
