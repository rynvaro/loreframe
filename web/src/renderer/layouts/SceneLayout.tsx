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
// leave an actionable fallback over the error screen. When a
// visible positioned target becomes too small at the measured
// container width, it keeps a non-interactive visual marker in the
// scene and is presented as an accessible flow-area button with the
// same elementId, label and enabled state. When the container width
// cannot be measured at all the renderer fails safe the same way
// instead of assuming targets are usable.

import { useCallback, useEffect, useRef, useState } from "react";
import type { SyntheticEvent } from "react";
import type { AssetResolver, ResolvedAsset } from "../assets";
import { ElementRenderer } from "../ElementRenderer";
import {
  ButtonElement,
  type RenderMode,
} from "../components/ElementComponents";
import { aspectRatioStyle, isSmallTarget, rectToStyle } from "../geometry";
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
  smallTargets: ViewElement[];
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
  smallTargets,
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
      {smallTargets.map((element) => (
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
  const [containerWidth, setContainerWidth] = useState<number | undefined>(
    undefined,
  );

  const observerRef = useRef<ResizeObserver | null>(null);

  // The canvas mounts only once a background resolves, and may
  // appear later when assets become available; a callback ref
  // (re)attaches the observer whenever the canvas appears instead
  // of a mount-only effect. An immediate clientWidth read covers
  // environments without ResizeObserver. The measurement belongs
  // to the mounted canvas: it resets when the canvas disappears
  // or becomes zero-width, so a later canvas never inherits a
  // width it did not measure.
  const setContainerRef = useCallback((element: HTMLDivElement | null) => {
    observerRef.current?.disconnect();
    observerRef.current = null;
    if (!element) {
      setContainerWidth(undefined);
      return;
    }
    const initialWidth = element.clientWidth;
    setContainerWidth(initialWidth > 0 ? initialWidth : undefined);
    if (typeof ResizeObserver === "undefined") {
      return;
    }
    const observer = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      setContainerWidth(
        width !== undefined && width > 0 ? width : undefined,
      );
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

  const visible = view.page.elements.filter((element) => element.visible);
  const positioned = visible.filter((element) => element.rect !== undefined);
  const positionedInteractive = positioned.filter(
    (element) => element.kind === "button" || element.kind === "hotspot",
  );
  // Until the correct image loads there is no fallback either: the
  // fallback is an activation path over the scene. When the width
  // cannot be measured the renderer fails safe and treats every
  // positioned interactive target as too small.
  const smallTargets = loaded
    ? positionedInteractive.filter(
        (element) =>
          element.rect !== undefined &&
          (containerWidth === undefined ||
            isSmallTarget(element.rect, containerWidth, aspectRatio)),
      )
    : [];
  const smallIds = new Set(smallTargets.map((element) => element.id));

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
          smallTargets={[]}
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
          positioned.map((element) => (
            <div
              key={element.id}
              className="lf-element"
              style={element.rect ? rectToStyle(element.rect) : undefined}
            >
              <ElementRenderer
                element={element}
                mode={mode}
                assetResolver={assetResolver}
                presentation="canvas"
                markerOnly={smallIds.has(element.id)}
                onActivate={onActivate}
                onSelect={onSelect}
                selected={selectedId === element.id}
              />
            </div>
          ))
        )}
      </div>
      <FlowArea
        view={view}
        mode={mode}
        assetResolver={assetResolver}
        onActivate={onActivate}
        onSelect={onSelect}
        selectedId={selectedId}
        smallTargets={smallTargets}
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
            smallTargets={[]}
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
            smallTargets={[]}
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
