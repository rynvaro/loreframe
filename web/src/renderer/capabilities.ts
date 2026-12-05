// Static capability matrix (D3 section 3, R-11). These values mirror
// the authoritative Go descriptors in internal/work/capabilities.go:
// the same layouts, component kinds and rect treatment per layout.
// One deliberate difference: the Go descriptors list actionId as a
// required field for button and hotspot, but actionId belongs to
// authored WorkDefinition elements, never to the player projection
// (D3 section 6), so it is absent here. The frontend implements the
// corresponding discriminated TypeScript types and mappings; the
// contract test (capabilities.test.ts) pins this agreement. Adding a
// kind requires a descriptor, validation and tests on both sides; do
// not introduce cross-language code generation or dynamic plugin
// loading for these four kinds.

import type { ElementKind, LayoutKind } from "./types";

export type RectRule = "prohibited" | "optional" | "required";

export interface LayoutCapability {
  kind: LayoutKind;
  description: string;
  requiredFields: string[];
  forbiddenFields: string[];
  flowOnly: boolean;
}

export interface ComponentLayoutRule {
  layout: LayoutKind;
  rect: RectRule;
}

export type ComponentInteraction = "action" | "display";

export interface ComponentCapability {
  kind: ElementKind;
  description: string;
  requiredFields: string[];
  optionalFields: string[];
  interaction: ComponentInteraction;
  layouts: ComponentLayoutRule[];
}

export const LAYOUT_CAPABILITIES: LayoutCapability[] = [
  {
    kind: "chat",
    description:
      "Chat page: character binding, standard conversation feed and composer. Positioned elements are not allowed.",
    requiredFields: ["characterId"],
    forbiddenFields: ["backgroundAssetId", "aspectRatio"],
    flowOnly: true,
  },
  {
    kind: "scene",
    description:
      "Scene page: responsive background image with positioned elements and a flow action area.",
    requiredFields: ["backgroundAssetId", "aspectRatio"],
    forbiddenFields: ["characterId"],
    flowOnly: false,
  },
];

export const COMPONENT_CAPABILITIES: ComponentCapability[] = [
  {
    kind: "button",
    description:
      "Interactive button that activates an action. Flow in chat; flow or canvas in scene.",
    requiredFields: ["label"],
    optionalFields: ["rect"],
    interaction: "action",
    layouts: [
      { layout: "chat", rect: "prohibited" },
      { layout: "scene", rect: "optional" },
    ],
  },
  {
    kind: "hotspot",
    description:
      "Spatial hotspot over a scene background that activates an action. Scene canvas only.",
    requiredFields: ["label", "rect"],
    optionalFields: [],
    interaction: "action",
    layouts: [{ layout: "scene", rect: "required" }],
  },
  {
    kind: "image",
    description:
      "Display-only image from an approved asset. Flow in chat; canvas in scene.",
    requiredFields: ["assetId"],
    optionalFields: ["alt", "rect"],
    interaction: "display",
    layouts: [
      { layout: "chat", rect: "prohibited" },
      { layout: "scene", rect: "required" },
    ],
  },
  {
    kind: "text",
    description: "Display-only text. Flow in chat; canvas in scene.",
    requiredFields: ["text"],
    optionalFields: ["rect"],
    interaction: "display",
    layouts: [
      { layout: "chat", rect: "prohibited" },
      { layout: "scene", rect: "required" },
    ],
  },
];

/** The supported layout kinds. */
export const LAYOUT_KINDS: LayoutKind[] = ["chat", "scene"];

/** The supported element kinds. */
export const ELEMENT_KINDS: ElementKind[] = [
  "button",
  "hotspot",
  "image",
  "text",
];

export function findLayoutCapability(
  kind: string,
): LayoutCapability | undefined {
  return LAYOUT_CAPABILITIES.find((l) => l.kind === kind);
}

export function findComponentCapability(
  kind: string,
): ComponentCapability | undefined {
  return COMPONENT_CAPABILITIES.find((c) => c.kind === kind);
}

/**
 * The rect treatment for a component kind in a layout, and whether
 * that combination is supported at all. Returns undefined when the
 * kind does not support the layout.
 */
export function rectRuleFor(
  kind: ElementKind,
  layout: LayoutKind,
): RectRule | undefined {
  const capability = findComponentCapability(kind);
  if (!capability) {
    return undefined;
  }
  return capability.layouts.find((r) => r.layout === layout)?.rect;
}

/** Whether an element kind is an interactive target (button, hotspot). */
export function isInteractiveKind(kind: ElementKind): boolean {
  return findComponentCapability(kind)?.interaction === "action";
}
