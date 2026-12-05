// Shared frontend renderer (D3, T11). The public surface for the
// editor preview and the player: typed PageView contract, strict
// decoding, static registries, geometry, injected asset resolution,
// the appearance controller and the PageRenderer itself. Controllers
// (editor, player, HTTP) live outside the renderer.

export {
  createMapResolver,
  createViewAssetResolver,
  type AssetResolver,
  type ResolvedAsset,
} from "./assets";
export {
  COMPONENT_CAPABILITIES,
  ELEMENT_KINDS,
  findComponentCapability,
  findLayoutCapability,
  isInteractiveKind,
  LAYOUT_CAPABILITIES,
  LAYOUT_KINDS,
  rectRuleFor,
  type ComponentCapability,
  type ComponentInteraction,
  type ComponentLayoutRule,
  type LayoutCapability,
  type RectRule,
} from "./capabilities";
export { ElementRenderer } from "./ElementRenderer";
export {
  aspectRatioStyle,
  isSmallTarget,
  MIN_TOUCH_TARGET_PX,
  rectToStyle,
  targetSizePx,
} from "./geometry";
export { PageRenderer, type PageRendererProps } from "./PageRenderer";
export {
  componentRegistry,
  getComponentRenderer,
  getLayoutRenderer,
  layoutRegistry,
} from "./registry";
export {
  APPEARANCE_PREFERENCES,
  APPEARANCE_STORAGE_KEY,
  createAppearanceController,
  parseAppearancePreference,
  resolveTheme,
  type AppearanceController,
  type AppearanceControllerDeps,
  type AppearancePreference,
  type ResolvedTheme,
} from "./theme";
export {
  PAGE_VIEW_SCHEMA_VERSION,
  type AssetDisplay,
  type CharacterDisplay,
  type ElementKind,
  type LayoutDisplay,
  type LayoutKind,
  type PageView,
  type PageViewPage,
  type Rect,
  type ViewElement,
} from "./types";
export { PageViewError, parsePageView, type ParsePageViewOptions } from "./validate";
export type { RenderMode } from "./components/ElementComponents";
