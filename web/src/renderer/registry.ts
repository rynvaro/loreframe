// Static layout and component registries (D3 sections 3 and 9).
// Keyed by known kinds; the top-level renderer selects an
// implementation rather than adding story-specific branches. Adding a
// kind requires an implementation, descriptor, validation and tests.

import type { ComponentType } from "react";
import {
  ButtonElement,
  HotspotElement,
  ImageElement,
  TextElement,
  type ElementRendererProps,
} from "./components/ElementComponents";
import { ChatLayout } from "./layouts/ChatLayout";
import { SceneLayout } from "./layouts/SceneLayout";
import type { LayoutProps } from "./layouts/LayoutProps";
import type { ElementKind, LayoutKind } from "./types";

export const componentRegistry: Record<
  ElementKind,
  ComponentType<ElementRendererProps>
> = {
  button: ButtonElement,
  hotspot: HotspotElement,
  image: ImageElement,
  text: TextElement,
};

export const layoutRegistry: Record<
  LayoutKind,
  ComponentType<LayoutProps>
> = {
  chat: ChatLayout,
  scene: SceneLayout,
};

export function getComponentRenderer(
  kind: string,
): ComponentType<ElementRendererProps> | undefined {
  return (componentRegistry as Record<string, ComponentType<ElementRendererProps>>)[kind];
}

export function getLayoutRenderer(
  kind: string,
): ComponentType<LayoutProps> | undefined {
  return (layoutRegistry as Record<string, ComponentType<LayoutProps>>)[kind];
}
