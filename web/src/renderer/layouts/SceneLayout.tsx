// Scene layout (D3 sections 2, 4 and 5): header, scene canvas,
// flow action area. The canvas is a relatively positioned container
// sized to the displayed background image with an invariant aspect
// ratio; positioned elements sit absolutely inside the same content
// rectangle using normalized coordinates. Canvas elements stack in
// authored array order; the background stays below them. A missing
// background fails clearly and exposes no actionable hotspots over
// missing art. When a visible positioned target becomes too small at
// the measured container width, it keeps a non-interactive visual
// marker in the scene and is presented as an accessible flow-area
// button with the same elementId, label and enabled state.

import { useEffect, useRef, useState } from "react";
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
  const containerRef = useRef<HTMLDivElement>(null);
  const [containerWidth, setContainerWidth] = useState<number | undefined>(
    undefined,
  );

  useEffect(() => {
    const element = containerRef.current;
    if (!element || typeof ResizeObserver === "undefined") {
      return;
    }
    const observer = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      if (width !== undefined && width > 0) {
        setContainerWidth(width);
      }
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const visible = view.page.elements.filter((element) => element.visible);
  const positioned = visible.filter((element) => element.rect !== undefined);
  const flow = visible.filter((element) => element.rect === undefined);
  const smallTargets =
    background !== undefined && containerWidth !== undefined
      ? positioned.filter(
          (element) =>
            (element.kind === "button" || element.kind === "hotspot") &&
            element.rect !== undefined &&
            isSmallTarget(element.rect, containerWidth, aspectRatio),
        )
      : [];
  const smallIds = new Set(smallTargets.map((element) => element.id));

  return (
    <div className="lf-scene-layout">
      <header className="lf-page-header">
        <h2 className="lf-page-title">{view.page.title}</h2>
      </header>
      {background === undefined ? (
        <div className="lf-scene-error" role="alert">
          Scene background unavailable. Positioned elements are hidden
          until the background can be displayed.
        </div>
      ) : (
        <div
          ref={containerRef}
          className="lf-scene"
          style={aspectRatioStyle(aspectRatio)}
        >
          <img
            className="lf-scene-background"
            src={background.src}
            width={background.width}
            height={background.height}
            alt=""
          />
          {positioned.map((element) => (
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
          ))}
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
