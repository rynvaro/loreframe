import type { ReactNode } from "react";
import { Image, MousePointerClick, Type } from "lucide-react";
import type { ElementKind, WorkDefinition } from "../api";
import type { ResourceSelection } from "./domain/editor-contracts";
import { contextualSelectionLabel } from "./resource-selection";
import { useStudioText } from "./studio-copy";

export function SceneTools({ definition, pageId, selection, blocked, onSelect, onAdd, onBackground, children }: {
  definition: WorkDefinition;
  pageId: string;
  selection: ResourceSelection | null;
  blocked: boolean;
  onSelect: (selection: ResourceSelection) => void;
  onAdd: (kind: ElementKind) => void;
  onBackground?: () => void;
  children: ReactNode;
}) {
  const t = useStudioText();
  const page = definition.pages[pageId];
  if (!page) return null;
  const pageLabel = contextualSelectionLabel({ kind: "page", id: pageId }, definition, t);
  return <>
    <header className="studio-canvas-toolbar">
      <div><span className="studio-eyebrow">{t(page.layout.kind === "scene" ? "Scene canvas" : "Chat page")}</span>
        <h2>{pageLabel}</h2></div>
      <div className="ed-actions">
        {page.layout.kind === "scene" && <button className="ed-button" type="button" disabled={blocked}
          onClick={onBackground ?? (() => onSelect({ kind: "page", id: pageId }))}><Image size={16} aria-hidden /> {t(onBackground ? "Replace background" : "Background")}</button>}
        {page.layout.kind === "scene" && <button className="ed-button" type="button" disabled={blocked} onClick={() => onAdd("image")}>
          <Image size={16} aria-hidden /> {t("Add image")}
        </button>}
        <button className="ed-button" type="button" disabled={blocked} onClick={() => onAdd("text")}
          aria-label={t("Add text to {page}", { page: pageLabel })}><Type size={16} aria-hidden /> {t("Add text")}</button>
        <button className="ed-button" type="button" disabled={blocked} onClick={() => onAdd("button")}>
          <MousePointerClick size={16} aria-hidden /> {t("Add interaction")}
        </button>
      </div>
    </header>
    {children}
    <section className="studio-element-list" aria-label={t("Page elements")}>
      <h3>{t("Page elements")}</h3>
      {page.elements.length ? <ul className="ed-nav-list">
        {page.elements.map(element => {
          const item = { kind: "element" as const, pageId, id: element.id };
          const selected = selection?.kind === "element" && selection.pageId === pageId && selection.id === element.id;
          return <li key={element.id}>
            <button type="button" className="ed-nav-item" disabled={blocked} aria-current={selected} onClick={() => onSelect(item)}>
              <MousePointerClick size={15} aria-hidden /> {contextualSelectionLabel(item, definition, t)}
            </button>
          </li>;
        })}
      </ul> : <p className="ed-status">{t("No elements on this page yet.")}</p>}
    </section>
  </>;
}
