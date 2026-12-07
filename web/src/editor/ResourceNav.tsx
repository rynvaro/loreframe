import { BookOpen, ChevronDown, Files, ListTree, Plus, Settings, Users } from "lucide-react";
import { useId, useRef, useState, type ReactNode } from "react";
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

type ResourceAction = { label: string; run: () => void };

function ResourceGroup({ label, icon, actions = [], addLabel, children, onToggle, open }: {
  label: string; icon: ReactNode; actions?: ResourceAction[]; addLabel?: string; children: ReactNode;
  onToggle: () => void; open: boolean;
}) {
  const id = useId();
  const [showActions, setShowActions] = useState(false);
  const addButton = useRef<HTMLButtonElement>(null);
  const actionLabel = actions.length === 1 ? actions[0].label : addLabel ?? label;
  const closeActions = () => {
    setShowActions(false);
    addButton.current?.focus();
  };
  return <section className="studio-resource-group" onKeyDown={event => {
    if (event.key === "Escape" && showActions) {
      event.stopPropagation();
      closeActions();
    }
  }} onBlur={event => {
    if (!event.currentTarget.contains(event.relatedTarget)) setShowActions(false);
  }}>
    <div className="studio-resource-group-heading">
      <button type="button" className="studio-resource-toggle" aria-expanded={open} aria-controls={id}
        onClick={() => { setShowActions(false); onToggle(); }}>
        <ChevronDown size={14} aria-hidden />{icon}<span>{label}</span>
      </button>
      {actions.length > 0 && <div className="studio-resource-action">
        <button ref={addButton} type="button" aria-label={actionLabel} className="studio-resource-add"
          aria-expanded={actions.length > 1 ? showActions : undefined}
          aria-controls={actions.length > 1 ? `${id}-actions` : undefined}
          onClick={actions.length === 1 ? actions[0].run : () => setShowActions(visible => !visible)}>
          <Plus size={16} aria-hidden />
        </button>
        {!showActions && <span className="studio-resource-tip" aria-hidden>{actionLabel}</span>}
      </div>}
    </div>
    {actions.length > 1 && <div id={`${id}-actions`} hidden={!showActions} className="studio-resource-choices">
      {actions.map(action => <button key={action.label} type="button" className="ed-button"
        onClick={() => { closeActions(); action.run(); }}>{action.label}</button>)}
    </div>}
    <ul id={id} hidden={!open} className="ed-nav-list studio-resource-items">{children}</ul>
  </section>;
}

export function ResourceNav({
  definition, selection, onSelect, onAdd, onAddScene, onAddChat, onAdvanced,
}: ResourceNavProps) {
  const t = useStudioText();
  const id = useId();
  const [treeOpen, setTreeOpen] = useState(true);
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(() => new Set());
  const [previousSelection, setPreviousSelection] = useState(selection);
  if (selection !== previousSelection) {
    setPreviousSelection(selection);
    if (selection) {
      const group = selection.kind === "character" ? "characters" : selection.kind === "worldbook" ? "worldbook"
        : selection.kind === "page" || selection.kind === "element" ? "pages"
        : ["work", "opening", "entryPage"].includes(selection.kind) ? "settings" : undefined;
      if (group) {
        setTreeOpen(true);
        setCollapsed(previous => new Set([...previous].filter(key => key !== group)));
      }
    }
  }
  const group = (key: string) => ({
    open: !collapsed.has(key),
    onToggle: () => setCollapsed(previous => {
      const next = new Set(previous);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    }),
  });
  const item = (candidate: ResourceSelection, label?: string) => <Item
    key={"id" in candidate ? candidate.id : candidate.kind}
    label={label ?? contextualSelectionLabel(candidate, definition, t)}
    selected={isSelected(selection, candidate)} onSelect={() => onSelect(candidate)} />;
  return (
    <div className="studio-resource-tree">
      <h2><button type="button" className="studio-resource-toggle studio-tree-toggle"
        aria-expanded={treeOpen} aria-controls={id} onClick={() => setTreeOpen(open => !open)}>
        <ChevronDown size={14} aria-hidden /><ListTree size={17} aria-hidden /><span>{t("Story structure")}</span>
      </button></h2>
      <div id={id} hidden={!treeOpen} className="studio-resource-groups">
        <ResourceGroup {...group("settings")} label={t("Story settings")} icon={<Settings size={15} aria-hidden />}>
          {item({ kind: "work" }, t("Title"))}
          {item({ kind: "opening" }, t("Opening"))}
          {item({ kind: "entryPage" }, t("Entry page"))}
        </ResourceGroup>
        <ResourceGroup {...group("characters")} label={t("Characters")} icon={<Users size={15} aria-hidden />}
          actions={[{ label: t("Add character"), run: () => onAdd("character") }]}>
          {Object.keys(definition.characters).sort().map(id => item({ kind: "character", id }))}
        </ResourceGroup>
        <ResourceGroup {...group("pages")} label={t("Pages & scenes")} icon={<Files size={15} aria-hidden />}
          addLabel={t("Add page or scene")} actions={[
            { label: t(onAddChat ? "Add chat page" : "Add page"), run: onAddChat ?? (() => onAdd("page")) },
            ...(onAddScene ? [{ label: t("Add scene"), run: onAddScene }] : []),
          ]}>
          {Object.keys(definition.pages).sort().map(id => item({ kind: "page", id }))}
        </ResourceGroup>
        <ResourceGroup {...group("worldbook")} label={t("Worldbook")} icon={<BookOpen size={15} aria-hidden />}
          actions={[{ label: t("Add worldbook entry"), run: () => onAdd("worldbook") }]}>
          {Object.keys(definition.worldbook).sort().map(id => item({ kind: "worldbook", id }))}
        </ResourceGroup>
      </div>
      {onAdvanced && <button type="button" className="ed-button studio-advanced-entry" onClick={onAdvanced}>{t("Advanced")}</button>}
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
