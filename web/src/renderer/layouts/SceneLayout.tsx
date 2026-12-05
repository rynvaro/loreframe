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
// art. Load state belongs to one mounted generation — the current
// source plus its expected metadata — never to a persistent
// last-success/last-failure cache: when the source or its expected
// geometry changes, the generation resets to loading and no status
// from a previous generation can leak into the new mount, so a
// stale load can never activate a changed scene and a stale
// failure can never pin an error the new source could recover
// from. Loaded and failed are mutually exclusive by construction,
// so a late error can never leave an actionable fallback over the
// error screen. When a visible positioned target becomes too small
// at the measured container width, it keeps a non-interactive
// visual marker in the scene and is presented as an accessible
// flow-area button with the same elementId, label and enabled
// state. When the container width cannot be measured at all the
// renderer fails safe the same way instead of assuming targets
// are usable.

import { useCallback, useEffect, useRef, useState } from "react";
import type { SyntheticEvent } from "react";
import { ElementRenderer } from "../ElementRenderer";
import { ButtonElement } from "../components/ElementComponents";
import { aspectRatioStyle, isSmallTarget, rectToStyle } from "../geometry";
import type { LayoutProps } from "./LayoutProps";

/** Load state of one mounted background generation. */
type BackgroundLoadStatus = "loading" | "loaded" | "failed";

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
  const dimsMismatch =
    background !== undefined &&
    approved !== undefined &&
    (background.width !== approved.width ||
      background.height !== approved.height);
  const generationKey =
    backgroundSrc !== undefined &&
    expectedWidth !== undefined &&
    expectedHeight !== undefined
      ? `${backgroundSrc}#${expectedWidth}x${expectedHeight}`
      : undefined;
  const [loadState, setLoadState] = useState<{
    key: string;
    status: BackgroundLoadStatus;
  } | null>(null);
  // Adjusting state during render: a new generation starts loading
  // (or failed when the resolved dimensions already disagree with
  // the approved metadata) in the same commit that mounts it, so
  // no paint ever shows the previous generation's status.
  if (generationKey !== undefined && loadState?.key !== generationKey) {
    setLoadState({
      key: generationKey,
      status: dimsMismatch ? "failed" : "loading",
    });
  }
  const status: BackgroundLoadStatus =
    generationKey === undefined
      ? "loading"
      : loadState?.key === generationKey
        ? loadState.status
        : dimsMismatch
          ? "failed"
          : "loading";
  const loaded = status === "loaded";
  const loadFailed = status === "failed";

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
    if (
      !background ||
      generationKey === undefined ||
      img.getAttribute("src") !== background.src
    ) {
      return;
    }
    // The loaded bytes must match the approved metadata, not
    // merely the resolver-supplied dimensions; wrong geometry
    // means the bytes are not the approved art.
    if (
      expectedWidth === undefined ||
      expectedHeight === undefined ||
      img.naturalWidth !== expectedWidth ||
      img.naturalHeight !== expectedHeight
    ) {
      setLoadState({ key: generationKey, status: "failed" });
      return;
    }
    setLoadState({ key: generationKey, status: "loaded" });
  };

  const onBackgroundError = (
    event: SyntheticEvent<HTMLImageElement>,
  ): void => {
    const img = event.currentTarget;
    if (
      !background ||
      generationKey === undefined ||
      img.getAttribute("src") !== background.src
    ) {
      return;
    }
    setLoadState({ key: generationKey, status: "failed" });
  };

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
            key={generationKey}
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
