import { useRendererText } from "../copy";
// Element renderers (D3 sections 2 and 4). Native accessible
// buttons for interactive targets; display-only image/text never
// dispatch. Disabled targets never dispatch actions in player mode;
// in editor mode a click selects the element instead (D3 section 8).
// All renderers receive typed display props plus callbacks; none
// evaluates conditions, mutates state or fetches data.

import { useState } from "react";
import type { AssetResolver } from "../assets";
import type { ViewElement } from "../types";

export type RenderMode = "player" | "editor";

export interface ElementCallbacks {
  onActivate?: (elementId: string) => void;
  onSelect?: (elementId: string) => void;
  selected?: boolean;
}

export interface ElementRendererProps extends ElementCallbacks {
  element: ViewElement;
  mode: RenderMode;
  assetResolver: AssetResolver;
  /** "flow" renders in the flow area; "canvas" positions in the scene. */
  presentation: "flow" | "canvas";
  /**
   * Render an interactive element as a non-interactive visual marker
   * (small-target fallback): the accessible activation path is the
   * flow-area button with the same elementId.
   */
  markerOnly?: boolean;
}

function useActivation(
  element: ViewElement,
  mode: RenderMode,
  callbacks: ElementCallbacks,
): { disabled: boolean; onClick: (() => void) | undefined } {
  // The parser guarantees a boolean enabled for every visible
  // interactive target (validate.ts); a missing value fails closed
  // to disabled rather than defaulting to enabled.
  const enabled = element.enabled === true;
  if (mode === "editor") {
    return {
      disabled: false,
      onClick: callbacks.onSelect
        ? () => callbacks.onSelect?.(element.id)
        : undefined,
    };
  }
  return {
    disabled: !enabled,
    onClick: enabled
      ? () => callbacks.onActivate?.(element.id)
      : undefined,
  };
}

export function ButtonElement({
  element,
  mode,
  onActivate,
  onSelect,
  selected,
  presentation,
  markerOnly,
}: ElementRendererProps) {
  if (markerOnly) {
    return (
      <span className="lf-button-marker" aria-hidden="true">
        <span className="lf-hotspot-label">{element.label}</span>
      </span>
    );
  }
  const { disabled, onClick } = useActivation(element, mode, {
    onActivate,
    onSelect,
  });
  return (
    <button
      type="button"
      className={`lf-button${selected ? " lf-selected" : ""}`}
      disabled={mode === "player" ? disabled : false}
      aria-label={element.label}
      onClick={onClick}
    >
      {presentation === "canvas"
        ? <span className="lf-canvas-button-label">{element.label}</span>
        : element.label}
    </button>
  );
}

export function HotspotElement({
  element,
  mode,
  onActivate,
  onSelect,
  selected,
  markerOnly,
}: ElementRendererProps) {
  if (markerOnly) {
    return (
      <span className="lf-hotspot-marker" aria-hidden="true">
        <span className="lf-hotspot-label">{element.label}</span>
      </span>
    );
  }
  const { disabled, onClick } = useActivation(element, mode, {
    onActivate,
    onSelect,
  });
  return (
    <button
      type="button"
      className={`lf-hotspot${selected ? " lf-selected" : ""}`}
      disabled={mode === "player" ? disabled : false}
      aria-label={element.label}
      onClick={onClick}
    >
      <span className="lf-hotspot-label">{element.label}</span>
    </button>
  );
}

export function ImageElement({
  element,
  assetResolver,
}: ElementRendererProps) {
  const t = useRendererText();
  const resolved = element.assetId
    ? assetResolver(element.assetId)
    : undefined;
  // Failure belongs to the mounted source: a changed source
  // clears a previous failure during render, so the new source
  // mounts and retries instead of pinning the placeholder. The
  // image is keyed by source so a superseded load can never
  // deliver its error to the new mount.
  const [failedSrc, setFailedSrc] = useState<string | undefined>(undefined);
  if (failedSrc !== undefined && failedSrc !== resolved?.src) {
    setFailedSrc(undefined);
  }
  const loadFailed = resolved !== undefined && failedSrc === resolved.src;
  if (!resolved || loadFailed) {
    return (
      <div
        className="lf-missing"
        role="img"
        aria-label={element.alt ?? t("Image unavailable")}
      >
        {t("Image unavailable")}
      </div>
    );
  }
  return (
    <img
      key={resolved.src}
      className="lf-image-element"
      src={resolved.src}
      width={resolved.width}
      height={resolved.height}
      alt={element.alt ?? ""}
      onError={() => setFailedSrc(resolved.src)}
    />
  );
}

export function TextElement({ element, presentation }: ElementRendererProps) {
  // Authored text over scene artwork sits on a themed surface chip
  // so its contrast never depends on the art underneath, in either
  // theme; flow text uses the same chip treatment.
  return (
    <p
      className={`lf-text-element${
        presentation === "canvas"
          ? " lf-text-element-canvas"
          : " lf-text-element-flow"
      }`}
    >
      {element.text}
    </p>
  );
}
