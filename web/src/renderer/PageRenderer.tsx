// Top-level renderer (D3 sections 1, 3, 6 and 8). The browser
// renders the PageView the backend derived and dispatches interaction
// intents; it does not evaluate gameplay conditions, mutate game
// variables, execute effects or interpret authored code. The same
// renderer serves the editor preview and the player: preview never
// creates or mutates a live play session, and in editor mode a click
// selects an element instead of dispatching its action. Invalid
// views surface a controlled error; never silently substitute
// another kind.

import { identityRendererText, RendererCopy, type RendererText } from "./copy";
import type { ReactNode } from "react";
import type { AssetResolver } from "./assets";
import type { RenderMode } from "./components/ElementComponents";
import { getLayoutRenderer } from "./registry";
import { PageViewError, parsePageView } from "./validate";

export interface PageRendererProps {
  /** The PageView to render; untrusted JSON is strictly decoded. */
  view: unknown;
  mode?: RenderMode;
  assetResolver: AssetResolver;
  onActivate?: (elementId: string) => void;
  onSelect?: (elementId: string) => void;
  selectedId?: string;
  /** Conversation feed content (chat layout, controller-owned). */
  conversation?: ReactNode;
  /** Composer control (chat layout, player mode only). */
  composer?: ReactNode;
  text?: RendererText;
}

export function PageRenderer({
  view,
  mode = "player",
  assetResolver,
  onActivate,
  onSelect,
  selectedId,
  conversation,
  composer,
  text = identityRendererText,
}: PageRendererProps) {
  let parsed;
  try {
    // Editor mode is the explicit candidate-preview context: it may
    // render unsaved manual/proposal previews that omit revisionId
    // (D7 section 7). Player mode always requires a saved revision.
    parsed = parsePageView(view, {
      allowMissingRevisionId: mode === "editor",
    });
  } catch (error) {
    const message =
      error instanceof PageViewError
        ? error.message
        : "invalid PageView";
    return (
      <div className="lf-error" role="alert">
        {text("Cannot render this page:")} {message}
      </div>
    );
  }

  const Layout = getLayoutRenderer(parsed.page.layout.kind);
  if (!Layout) {
    return (
      <div className="lf-error" role="alert">
        {text("Cannot render this page:")} {text("unsupported layout")}{" "}
        {JSON.stringify(parsed.page.layout.kind)}
      </div>
    );
  }

  return (
    <RendererCopy.Provider value={text}>
      <div className="lf-page">
        <Layout
          view={parsed}
          mode={mode}
          assetResolver={assetResolver}
          onActivate={onActivate}
          onSelect={onSelect}
          selectedId={selectedId}
          conversation={conversation}
          composer={composer}
        />
      </div>
    </RendererCopy.Provider>
  );
}
