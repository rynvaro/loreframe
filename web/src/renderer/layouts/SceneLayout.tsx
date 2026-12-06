import { useRendererText } from "../copy";
// Scene layout (D3 sections 2, 4 and 5): header, scene canvas,
// flow action area. The canvas is a relatively positioned container
// sized to the displayed background image with an invariant aspect
// ratio; positioned elements sit absolutely inside the same content
// rectangle using normalized coordinates. Canvas elements stack in
// authored array order; the background stays below them.
//
// A resolved asset URL is not proof of a loaded background (R-09):
// positioned activation and its flow fallback stay hidden until the
// image for the current source actually loads with intrinsic
// geometry matching the approved metadata. A load failure is a
// controlled error, never actionable hotspots over missing or broken
// art.
//
// The canvas is one mounted generation: the parent validates the
// background's availability and resolved dimensions unconditionally
// and only mounts the scene child when both hold, keyed by source
// plus expected geometry. The child owns the load status,
// measurement and positioned/fallback rendering, so a missing or
// mismatched generation unmounts the state with it — restoring the
// source always starts loading again, a stale load can never
// activate a changed scene, and a stale failure can never pin an
// error the new source could recover from. Loaded and failed are
// mutually exclusive by construction, so a late error can never
// leave an actionable fallback over the error screen. Small targets
// expand transparently where safe; otherwise use a non-interactive
// marker plus one flow button with the same elementId and state.

import { useCallback, useEffect, useRef, useState } from "react";
import type { CSSProperties, SyntheticEvent } from "react";
import type { AssetResolver, ResolvedAsset } from "../assets";
import { ElementRenderer } from "../ElementRenderer";
import {
  ButtonElement,
  type RenderMode,
} from "../components/ElementComponents";
import { aspectRatioStyle, rectToStyle } from "../geometry";
import {
  expandedHitInset,
  planSceneHitTargets,
  type SceneSize,
  type SceneTarget,
} from "../sceneHitTargets";
import type { PageView, ViewElement } from "../types";
import type { LayoutProps } from "./LayoutProps";

/** Load state of one mounted background generation. */
type BackgroundLoadStatus = "loading" | "loaded" | "failed";

/** Shared flow-area props: the layout callbacks plus the mounted
 * generation's small-target fallbacks (none while the background
 * is missing, failed or still loading). */
interface FlowAreaProps {
  view: PageView;
  mode: RenderMode;
  assetResolver: AssetResolver;
  onActivate?: (elementId: string) => void;
  onSelect?: (elementId: string) => void;
  selectedId?: string;
  fallbackTargets: ViewElement[];
}

/** The flow action area: always-rendered flow elements plus the
 * small-target fallbacks of the mounted scene generation. Flow
 * elements never overlay the scene art, so they stay usable when
 * the background is missing or failed. */
function FlowArea({
  view,
  mode,
  assetResolver,
  onActivate,
  onSelect,
  selectedId,
  fallbackTargets,
}: FlowAreaProps) {
  const flow = view.page.elements.filter(
    (element) => element.visible && element.rect === undefined,
  );
  return (
    <div className="lf-flow">
      {flow.map((element) => (
        <ElementRenderer
          key={element.id}
          element={element}
          mode={mode}
          assetResolver={assetResolver}
          presentation="flow"
          onActivate={onActivate}
          onSelect={onSelect}
          selected={selectedId === element.id}
        />
      ))}
      {fallbackTargets.map((element) => (
        <ButtonElement
          key={`fallback-${element.id}`}
          element={element}
          mode={mode}
          assetResolver={assetResolver}
          presentation="flow"
          onActivate={onActivate}
          onSelect={onSelect}
          selected={selectedId === element.id}
        />
      ))}
    </div>
  );
}

/** Props for one mounted scene generation. The parent only mounts
 * this child when the background resolves and its dimensions agree
 * with the approved metadata; the key is the source plus the
 * expected geometry, so any missing or mismatched generation
 * unmounts the child — with its load status and measurement — and
 * restoring it always starts loading again. */
interface SceneCanvasProps {
  view: PageView;
  mode: RenderMode;
  assetResolver: AssetResolver;
  background: ResolvedAsset;
  expectedWidth: number;
  expectedHeight: number;
  aspectRatio: number;
  onActivate?: (elementId: string) => void;
  onSelect?: (elementId: string) => void;
  selectedId?: string;
}

function SceneCanvas({
  view,
  mode,
  assetResolver,
  background,
  expectedWidth,
  expectedHeight,
  aspectRatio,
  onActivate,
  onSelect,
  selectedId,
}: SceneCanvasProps) {
  // Load status is local to the mount: it starts loading, becomes
  // loaded only when this image loads with intrinsic geometry
  // matching the approved metadata, and becomes failed on a load
  // error or geometry disagreement.
  const [status, setStatus] = useState<BackgroundLoadStatus>("loading");
  const [sceneSize, setSceneSize] = useState<SceneSize>();
  const observerRef = useRef<ResizeObserver | null>(null);

  const setContainerRef = useCallback((element: HTMLDivElement | null) => {
    observerRef.current?.disconnect();
    observerRef.current = null;
    if (!element) {
      setSceneSize(undefined);
      return;
    }
    const measure = (width: number, height: number) => {
      setSceneSize(width > 0 && height > 0 ? { width, height } : undefined);
    };
    measure(element.clientWidth, element.clientHeight);
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry) measure(entry.contentRect.width, entry.contentRect.height);
    });
    observer.observe(element);
    observerRef.current = observer;
  }, []);

  useEffect(() => {
    return () => observerRef.current?.disconnect();
  }, []);

  const onBackgroundLoad = (event: SyntheticEvent<HTMLImageElement>): void => {
    const img = event.currentTarget;
    // The loaded bytes must match the approved metadata, not
    // merely the resolver-supplied dimensions; wrong geometry
    // means the bytes are not the approved art.
    if (
      img.naturalWidth !== expectedWidth ||
      img.naturalHeight !== expectedHeight
    ) {
      setStatus("failed");
      return;
    }
    setStatus("loaded");
  };

  const onBackgroundError = (): void => {
    setStatus("failed");
  };

  const t = useRendererText();
  const loaded = status === "loaded";
  const loadFailed = status === "failed";

  const positioned = view.page.elements.filter(
    (element): element is ViewElement & SceneTarget =>
      element.visible && element.rect !== undefined,
  );
  const controls = positioned.filter(
    (element) => element.kind === "button" || element.kind === "hotspot",
  );
  // Do not expose any positioned action or fallback before the art loads.
  const plan = loaded ? planSceneHitTargets(controls, sceneSize) : undefined;
  const fallbackTargets = controls.filter(
    (element) => plan?.get(element.id)?.kind === "fallback",
  );

  if (loadFailed) {
    return (
      <>
        <div className="lf-scene-error" role="alert">
          {t("Scene background failed to load. Positioned elements are hidden until the background can be displayed.")}
        </div>
        <FlowArea
          view={view}
          mode={mode}
          assetResolver={assetResolver}
          onActivate={onActivate}
          onSelect={onSelect}
          selectedId={selectedId}
          fallbackTargets={[]}
        />
      </>
    );
  }

  return (
    <>
      <div
        ref={setContainerRef}
        className="lf-scene"
        style={aspectRatioStyle(aspectRatio)}
      >
        <img
          className="lf-scene-background"
          src={background.src}
          width={background.width}
          height={background.height}
          alt=""
          onLoad={onBackgroundLoad}
          onError={onBackgroundError}
        />
        {!loaded ? (
          <div className="lf-scene-loading" role="status">
            {t("Loading scene background…")}
          </div>
        ) : (
          positioned.map((element) => {
            const target = plan?.get(element.id);
            const style: CSSProperties & { "--lf-hit-inset"?: string } =
              rectToStyle(element.rect);
            const expanded = target?.kind === "expanded";
            if (expanded) {
              style["--lf-hit-inset"] = expandedHitInset(element.rect, target.rect);
            }
            return (
              <div
                key={element.id}
                className={expanded ? "lf-element lf-expanded-target" : "lf-element"}
                style={style}
              >
                <ElementRenderer
                  element={element}
                  mode={mode}
                  assetResolver={assetResolver}
                  presentation="canvas"
                  markerOnly={target?.kind === "fallback"}
                  onActivate={onActivate}
                  onSelect={onSelect}
                  selected={selectedId === element.id}
                />
              </div>
            );
          })
        )}
      </div>
      <FlowArea
        view={view}
        mode={mode}
        assetResolver={assetResolver}
        onActivate={onActivate}
        onSelect={onSelect}
        selectedId={selectedId}
        fallbackTargets={fallbackTargets}
      />
    </>
  );
}

export function SceneLayout({
  view,
  mode,
  assetResolver,
  onActivate,
  onSelect,
  selectedId,
}: LayoutProps) {
  const t = useRendererText();
  const layout = view.page.layout;
  const aspectRatio = layout.aspectRatio ?? 1;
  const background =
    layout.backgroundAssetId !== undefined
      ? assetResolver(layout.backgroundAssetId)
      : undefined;
  // The approved metadata for the background (validateReferences
  // guarantees it for scene layouts). The generation's expected
  // geometry comes from here, never from the resolver alone: the
  // resolved dimensions must agree with the approved metadata, and
  // the loaded bytes must match the approved dimensions.
  const approved =
    layout.backgroundAssetId !== undefined
      ? view.assets?.[layout.backgroundAssetId]
      : undefined;
  const expectedWidth = approved?.width ?? background?.width;
  const expectedHeight = approved?.height ?? background?.height;

  return (
    <div className="lf-scene-layout">
      <header className="lf-page-header">
        <h2 className="lf-page-title">{view.page.title}</h2>
      </header>
      {background === undefined ? (
        <>
          <div className="lf-scene-error" role="alert">
            {t("Scene background unavailable. Positioned elements are hidden until the background can be displayed.")}
          </div>
          <FlowArea
            view={view}
            mode={mode}
            assetResolver={assetResolver}
            onActivate={onActivate}
            onSelect={onSelect}
            selectedId={selectedId}
            fallbackTargets={[]}
          />
        </>
      ) : expectedWidth === undefined ||
        expectedHeight === undefined ||
        background.width !== expectedWidth ||
        background.height !== expectedHeight ? (
        <>
          <div className="lf-scene-error" role="alert">
            {t("Scene background failed to load. Positioned elements are hidden until the background can be displayed.")}
          </div>
          <FlowArea
            view={view}
            mode={mode}
            assetResolver={assetResolver}
            onActivate={onActivate}
            onSelect={onSelect}
            selectedId={selectedId}
            fallbackTargets={[]}
          />
        </>
      ) : (
        <SceneCanvas
          key={`${background.src}#${expectedWidth}x${expectedHeight}`}
          view={view}
          mode={mode}
          assetResolver={assetResolver}
          background={background}
          expectedWidth={expectedWidth}
          expectedHeight={expectedHeight}
          aspectRatio={aspectRatio}
          onActivate={onActivate}
          onSelect={onSelect}
          selectedId={selectedId}
        />
      )}
    </div>
  );
}
