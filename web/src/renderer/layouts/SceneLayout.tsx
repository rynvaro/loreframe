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
// art. Load state is keyed by source, so a stale callback from a
// superseded source can never activate a changed scene, and a new
// source recovers from a previous failure. When a visible positioned
// target becomes too small at the measured container width, it keeps
// a non-interactive visual marker in the scene and is presented as
// an accessible flow-area button with the same elementId, label and
// enabled state. When the container width cannot be measured at all
// the renderer fails safe the same way instead of assuming targets
// are usable.

import { useCallback, useEffect, useRef, useState } from "react";
import type { SyntheticEvent } from "react";
import { ElementRenderer } from "../ElementRenderer";
import { ButtonElement } from "../components/ElementComponents";
import { aspectRatioStyle, isSmallTarget, rectToStyle } from "../geometry";
import type { LayoutProps } from "./LayoutProps";

export function SceneLayout({
  view,
  mode,
  assetResolver,
  onActivate,
  onSelect,
  selectedId,
}: LayoutProps) {
  const layout = view.page.layout;
  const aspectRatio = layout.aspectRatio ?? 1;
  const background =
    layout.backgroundAssetId !== undefined
      ? assetResolver(layout.backgroundAssetId)
      : undefined;
  const backgroundSrc = background?.src;
  const [containerWidth, setContainerWidth] = useState<number | undefined>(
    undefined,
  );
  // Load state keyed by the resolved source: the source that
  // actually loaded, and the source that actually failed. A changed
  // source resets both by comparison, so stale callbacks and stale
  // failures never leak into a new scene.
  const [loadedSrc, setLoadedSrc] = useState<string | undefined>(undefined);
  const [failedSrc, setFailedSrc] = useState<string | undefined>(undefined);

  const observerRef = useRef<ResizeObserver | null>(null);

  // The canvas mounts only once a background resolves, and may
  // appear later when assets become available; a callback ref
  // (re)attaches the observer whenever the canvas appears instead
  // of a mount-only effect. An immediate clientWidth read covers
  // environments without ResizeObserver.
  const setContainerRef = useCallback((element: HTMLDivElement | null) => {
    observerRef.current?.disconnect();
    observerRef.current = null;
    if (!element) {
      return;
    }
    const initialWidth = element.clientWidth;
    if (initialWidth > 0) {
      setContainerWidth(initialWidth);
    }
    if (typeof ResizeObserver === "undefined") {
      return;
    }
    const observer = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      if (width !== undefined && width > 0) {
        setContainerWidth(width);
      }
    });
    observer.observe(element);
    observerRef.current = observer;
  }, []);

  useEffect(() => {
    return () => observerRef.current?.disconnect();
  }, []);

  const onBackgroundLoad = (event: SyntheticEvent<HTMLImageElement>): void => {
    const img = event.currentTarget;
    if (!background || img.getAttribute("src") !== background.src) {
      return;
    }
    // The loaded bytes must match the approved metadata; wrong
    // geometry means the bytes are not the approved art.
    if (
      img.naturalWidth !== background.width ||
      img.naturalHeight !== background.height
    ) {
      setFailedSrc(background.src);
      return;
    }
    setLoadedSrc(background.src);
  };

  const onBackgroundError = (
    event: SyntheticEvent<HTMLImageElement>,
  ): void => {
    const img = event.currentTarget;
    if (!background || img.getAttribute("src") !== background.src) {
      return;
    }
    setFailedSrc(background.src);
  };

  const loadFailed = backgroundSrc !== undefined && failedSrc === backgroundSrc;
  const loaded = backgroundSrc !== undefined && loadedSrc === backgroundSrc;

  const visible = view.page.elements.filter((element) => element.visible);
  const positioned = visible.filter((element) => element.rect !== undefined);
  const flow = visible.filter((element) => element.rect === undefined);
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

  return (
    <div className="lf-scene-layout">
      <header className="lf-page-header">
        <h2 className="lf-page-title">{view.page.title}</h2>
      </header>
      {background === undefined || loadFailed ? (
        <div className="lf-scene-error" role="alert">
          {background === undefined
            ? "Scene background unavailable. Positioned elements are hidden until the background can be displayed."
            : "Scene background failed to load. Positioned elements are hidden until the background can be displayed."}
        </div>
      ) : (
        <div
          ref={setContainerRef}
          className="lf-scene"
          style={aspectRatioStyle(aspectRatio)}
        >
          <img
            key={background.src}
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
              Loading scene background…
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
      )}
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
    </div>
  );
}
