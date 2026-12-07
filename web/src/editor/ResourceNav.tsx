import { actionChoiceLabels, contextualSelectionLabel } from "./resource-selection";
import { useStudioText } from "./studio-copy";
// Resource explorer (D5 section 1): locate and modify existing
// resources, not merely generate new works. Groups are the authored
// resource forms in D5/FR-02: work, characters, opening, entry page,
// pages (with elements), actions, variables, worldbook and assets.
// Adding a resource emits its upsert operation into the edit buffer
// immediately; nothing is saved until the author saves.

import type { WorkDefinition } from "../api";
import type { ResourceSelection } from "./domain/editor-contracts";

import type { AddKind } from "./domain/editor-contracts";
export type { AddKind } from "./domain/editor-contracts";

export interface ResourceNavProps {
  definition: WorkDefinition;
  selection: ResourceSelection | null;
  onAdvanced?: () => void;
  onSelect: (selection: ResourceSelection) => void;
  onAddChat?: () => void;
  onAddScene?: () => void;
  onAdd: (kind: AddKind, pageId?: string) => void;
}

function isSelected(
  selection: ResourceSelection | null,
  candidate: ResourceSelection,
): boolean {
  if (!selection || selection.kind !== candidate.kind) return false;
  switch (candidate.kind) {
    case "work":
    case "opening":
    case "entryPage":
      return true;
    case "element":
      return (
        selection.kind === "element" &&
        selection.pageId === candidate.pageId &&
        selection.id === candidate.id
      );
    default:
      return (
        selection.kind === candidate.kind &&
        (selection as { id: string }).id ===
          (candidate as { id: string }).id
      );
  }
}

function Item({
  label,
  selected,
  onSelect,
}: {
  label: string;
  selected: boolean;
  onSelect: () => void;
}) {
  return (
    <li>
      <button
        type="button"
        className="ed-nav-item"
        aria-current={selected}
        onClick={onSelect}
      >
        {label}
      </button>
    </li>
  );
}

export function ResourceNav({
  definition,
  selection,
  onSelect,
  onAdd,
  onAddScene,
  onAddChat,
  onAdvanced,
}: ResourceNavProps) {
  const t = useStudioText();
  const label = (item: ResourceSelection) => contextualSelectionLabel(item, definition, t);
  const sorted = (ids: string[]) => [...ids].sort();
  return (
    <div className="ed-panel">
      <h2>{t("Story structure")}</h2>
      <p className="ed-nav-kind">{t("Story settings")}</p>
      <ul className="ed-nav-list">
        <Item
          label={t("Title")}
          selected={isSelected(selection, { kind: "work" })}
          onSelect={() => onSelect({ kind: "work" })}
        />
        <Item
          label={t("Opening")}
          selected={isSelected(selection, { kind: "opening" })}
          onSelect={() => onSelect({ kind: "opening" })}
        />
        <Item
          label={t("Entry page")}
          selected={isSelected(selection, { kind: "entryPage" })}
          onSelect={() => onSelect({ kind: "entryPage" })}
        />
      </ul>

      <p className="ed-nav-kind">{t("Characters")}</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.characters)).map((id) => (
          <Item
            key={id}
            label={label({ kind: "character", id })}
            selected={isSelected(selection, { kind: "character", id })}
            onSelect={() => onSelect({ kind: "character", id })}
          />
        ))}
      </ul>
      <button
        type="button"
        className="ed-button"
        onClick={() => onAdd("character")}
      >
        {t("Add character")}</button>

      <p className="ed-nav-kind">{t("Pages & scenes")}</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.pages)).map((id) => (
          <Item
            key={id}
            label={label({ kind: "page", id })}
            selected={isSelected(selection, { kind: "page", id })}
            onSelect={() => onSelect({ kind: "page", id })}
          />
        ))}
      </ul>
      <button
        type="button"
        className="ed-button"
        onClick={onAddChat ?? (() => onAdd("page"))}
      >
        {t(onAddChat ? "Add chat page" : "Add page")}</button>
      {onAddScene && <button type="button" className="ed-button" onClick={onAddScene}>{t("Add scene")}</button>}
      <p className="ed-nav-kind">{t("Worldbook")}</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.worldbook)).map((id) => (
          <Item
            key={id}
            label={label({ kind: "worldbook", id })}
            selected={isSelected(selection, { kind: "worldbook", id })}
            onSelect={() => onSelect({ kind: "worldbook", id })}
          />
        ))}
      </ul>
      <button
        type="button"
        className="ed-button"
        onClick={() => onAdd("worldbook")}
      >
        {t("Add worldbook entry")}</button>

      <button type="button" className="ed-button studio-advanced-entry" onClick={onAdvanced}>{t("Advanced")}</button>
    </div>
  );
}

export function AdvancedResources({ definition, selection, onSelect, onAdd }: ResourceNavProps) {
  const t = useStudioText();
  const actions = actionChoiceLabels(definition.actions, definition.pages, t, true);
  const sorted = (ids: string[]) => [...ids].sort();
  return (
    <section className="ed-panel studio-advanced-resources" aria-label={t("Advanced resources")}>
      <h2>{t("Advanced resources")}</h2>
      <p className="ed-status">{t("Edit asset references, actions and variables directly.")}</p>
      <p className="ed-nav-kind">{t("Interactions")}</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.actions)).map((id) => (
          <Item
            key={id}
            label={actions[id]}
            selected={isSelected(selection, { kind: "action", id })}
            onSelect={() => onSelect({ kind: "action", id })}
          />
        ))}
      </ul>
      <button
        type="button"
        className="ed-button"
        onClick={() => onAdd("action")}
      >
        {t("Add action")}</button>

      <p className="ed-nav-kind">{t("Game variables")}</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.variables)).map((id) => (
          <Item
            key={id}
            label={`${id} (${t(definition.variables[id].type)})`}
            selected={isSelected(selection, { kind: "variable", id })}
            onSelect={() => onSelect({ kind: "variable", id })}
          />
        ))}
      </ul>
      <button
        type="button"
        className="ed-button"
        onClick={() => onAdd("variable")}
      >
        {t("Add variable")}</button>

      <p className="ed-nav-kind">{t("Assets")}</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.assets)).map((id) => (
          <Item
            key={id}
            label={`${id} → ${definition.assets[id].catalogId}`}
            selected={isSelected(selection, { kind: "asset", id })}
            onSelect={() => onSelect({ kind: "asset", id })}
          />
        ))}
      </ul>
      <button
        type="button"
        className="ed-button"
        onClick={() => onAdd("asset")}
      >
        {t("Add asset")}</button>
    </section>
  );
}
