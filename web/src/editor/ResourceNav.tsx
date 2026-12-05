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
  onSelect: (selection: ResourceSelection) => void;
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
}: ResourceNavProps) {
  const sorted = (ids: string[]) => [...ids].sort();
  return (
    <div className="ed-panel">
      <h2>Resources</h2>
      <p className="ed-nav-kind">Work</p>
      <ul className="ed-nav-list">
        <Item
          label="Title"
          selected={isSelected(selection, { kind: "work" })}
          onSelect={() => onSelect({ kind: "work" })}
        />
        <Item
          label="Opening"
          selected={isSelected(selection, { kind: "opening" })}
          onSelect={() => onSelect({ kind: "opening" })}
        />
        <Item
          label="Entry page"
          selected={isSelected(selection, { kind: "entryPage" })}
          onSelect={() => onSelect({ kind: "entryPage" })}
        />
      </ul>

      <p className="ed-nav-kind">Characters</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.characters)).map((id) => (
          <Item
            key={id}
            label={`${definition.characters[id].name} (${id})`}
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
        Add character
      </button>

      <p className="ed-nav-kind">Pages</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.pages)).map((id) => (
          <Item
            key={id}
            label={`${definition.pages[id].title} (${id})`}
            selected={isSelected(selection, { kind: "page", id })}
            onSelect={() => onSelect({ kind: "page", id })}
          />
        ))}
      </ul>
      <button
        type="button"
        className="ed-button"
        onClick={() => onAdd("page")}
      >
        Add page
      </button>
      {sorted(Object.keys(definition.pages)).map((pageId) => (
        <div key={pageId}>
          <p className="ed-nav-kind">
            Elements — {definition.pages[pageId].title}
          </p>
          <ul className="ed-nav-list">
            {definition.pages[pageId].elements.map((element) => (
              <Item
                key={element.id}
                label={`${element.kind}: ${element.label ?? element.text ?? element.id}`}
                selected={isSelected(selection, {
                  kind: "element",
                  pageId,
                  id: element.id,
                })}
                onSelect={() =>
                  onSelect({ kind: "element", pageId, id: element.id })
                }
              />
            ))}
          </ul>
          <button
            type="button"
            className="ed-button"
            onClick={() => onAdd("element", pageId)}
          >
            Add element to {pageId}
          </button>
        </div>
      ))}

      <p className="ed-nav-kind">Actions</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.actions)).map((id) => (
          <Item
            key={id}
            label={id}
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
        Add action
      </button>

      <p className="ed-nav-kind">Variables</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.variables)).map((id) => (
          <Item
            key={id}
            label={`${id} (${definition.variables[id].type})`}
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
        Add variable
      </button>

      <p className="ed-nav-kind">Worldbook</p>
      <ul className="ed-nav-list">
        {sorted(Object.keys(definition.worldbook)).map((id) => (
          <Item
            key={id}
            label={id}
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
        Add worldbook entry
      </button>

      <p className="ed-nav-kind">Assets</p>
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
        Add asset
      </button>
    </div>
  );
}
