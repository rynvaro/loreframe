// Shared layout props (D3 sections 2 and 8). Layouts receive the
// validated PageView, the render mode, the injected asset resolver
// and the callbacks; they never fetch data, evaluate conditions or
// mutate state. Chat content (conversation feed, composer) is
// supplied by the session/application controller separately from
// authored elements.

import type { ReactNode } from "react";
import type { AssetResolver } from "../assets";
import type { RenderMode } from "../components/ElementComponents";
import type { PageView } from "../types";

export interface LayoutProps {
  view: PageView;
  mode: RenderMode;
  assetResolver: AssetResolver;
  onActivate?: (elementId: string) => void;
  onSelect?: (elementId: string) => void;
  selectedId?: string;
  /** Conversation feed content (chat layout, controller-owned). */
  conversation?: ReactNode;
  /** Composer control (chat layout, player mode only). */
  composer?: ReactNode;
}
