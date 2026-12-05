// Typed property forms for every authored resource form in D5/FR-02:
// work title, characters, opening, entry page, pages, elements,
// actions (with conditions and effects), variables, worldbook entries
// and assets. Each form edits a local draft of the selected resource
// from the working definition and emits one domain operation per
// valid change; the workbench replaces the matching buffer operation,
// so typing never floods the buffer with duplicate operations.
// Invalid input shows an inline error and emits nothing, and the
// form reports its validity upward so the workbench can block save,
// preview and navigation while any field is invalid. Numeric
// literals the author types (aspect ratio, rect coordinates, raw
// JSON values) are kept as RawNumber values so the frozen save body
// carries the exact literal; see operations.ts. Asset references
// are work-local keys (D2 section 2.2), resolved against the
// declared assets with their catalog metadata shown; only the asset
// form itself chooses catalog IDs.

import { useCallback, useEffect, useState } from "react";
import type {
  Action,
  AssetRef,
  AssetSummary,
  CapabilitySet,
  Character,
  Condition,
  Effect,
  EffectKind,
  ElementKind,
  Layout,
  Opening,
  Operation,
  Predicate,
  Variable,
  VariableType,
  WorkDefinition,
  WorkElement,
  WorldbookEntry,
} from "../api";
import {
  isRawNumber,
  literalText,
  parseLiteral,
  rawNumber,
  setEntryPageOp,
  setOpeningOp,
  setTitleOp,
  upsertActionOp,
  upsertAssetOp,
  upsertCharacterOp,
  upsertElementOp,
  upsertPageOp,
  upsertVariableOp,
  upsertWorldbookOp,
  validateRawNumber,
  type RawNumber,
} from "./operations";

export type ResourceSelection =
  | { kind: "work" }
  | { kind: "character"; id: string }
  | { kind: "opening" }
  | { kind: "entryPage" }
  | { kind: "page"; id: string }
  | { kind: "element"; pageId: string; id: string }
  | { kind: "action"; id: string }
  | { kind: "variable"; id: string }
  | { kind: "worldbook"; id: string }
  | { kind: "asset"; id: string };

export function selectionKey(selection: ResourceSelection): string {
  switch (selection.kind) {
    case "work":
    case "opening":
    case "entryPage":
      return selection.kind;
    case "element":
      return `element:${selection.pageId}:${selection.id}`;
    default:
      return `${selection.kind}:${selection.id}`;
  }
}

export function selectionLabel(selection: ResourceSelection): string {
  switch (selection.kind) {
    case "work":
      return "Work title";
    case "character":
      return `Character ${selection.id}`;
    case "opening":
      return "Opening";
    case "entryPage":
      return "Entry page";
    case "page":
      return `Page ${selection.id}`;
    case "element":
      return `Element ${selection.id} (page ${selection.pageId})`;
    case "action":
      return `Action ${selection.id}`;
    case "variable":
      return `Variable ${selection.id}`;
    case "worldbook":
      return `Worldbook entry ${selection.id}`;
    case "asset":
      return `Asset ${selection.id}`;
  }
}

// ---------------------------------------------------------------------------
// Small field helpers
// ---------------------------------------------------------------------------

function Field({
  label,
  children,
  error,
  hint,
}: {
  label: string;
  children: React.ReactNode;
  error?: string | null;
  hint?: string;
}) {
  return (
    <div className="ed-field">
      <label>
        {label}
        {children}
      </label>
      {error ? <span className="ed-field-error">{error}</span> : null}
      {hint && !error ? <span className="ed-field-hint">{hint}</span> : null}
    </div>
  );
}

/**
 * A field reports its validity under a stable key; PropertyForms
 * aggregates the keys and tells the workbench whether the whole
 * form is valid. Invalid draft input therefore blocks save,
 * preview and navigation instead of being silently dropped, and a
 * remount reports its fresh validity to the parent.
 */
export type ValidityReport = (key: string, valid: boolean) => void;

function useReportValidity(
  key: string,
  valid: boolean,
  report?: ValidityReport,
) {
  useEffect(() => {
    report?.(key, valid);
    // Unregister on unmount: a removed field (a deleted predicate
    // row, a removed rectangle) must not keep its invalid key in
    // the form's set forever and block the save permanently. The
    // cleanup also runs before the effect re-reports a changed key
    // or validity, so a key that moves (a predicate index shifting
    // after a removal) is re-registered under its new key.
    return () => {
      report?.(key, true);
    };
  }, [key, valid, report]);
}

/**
 * One select over the work's declared asset keys (D2 section 2.2):
 * an authored resource references a work-local key, never a
 * catalog ID directly; the option shows the resolved catalog
 * metadata so the author picks by key and sees what it resolves
 * to. A value that is not a declared key (older or hand-edited
 * data) is shown as-is so it is never silently dropped.
 */
function AssetKeySelect({
  label,
  value,
  assetRefs,
  catalog,
  allowEmpty,
  emptyLabel,
  onChange,
}: {
  label: string;
  value: string | undefined;
  assetRefs: Record<string, AssetRef>;
  catalog: AssetSummary[];
  allowEmpty: boolean;
  emptyLabel?: string;
  onChange: (value: string | undefined) => void;
}) {
  const byCatalogId = new Map(catalog.map((a) => [a.catalogId, a]));
  const keys = Object.keys(assetRefs).sort();
  const known = value !== undefined && value !== "" && keys.includes(value);
  return (
    <Field label={label}>
      <select
        value={value ?? ""}
        onChange={(event) => {
          const next = event.target.value;
          onChange(next === "" ? undefined : next);
        }}
      >
        {allowEmpty ? <option value="">{emptyLabel ?? "None"}</option> : null}
        {keys.map((key) => {
          const ref = assetRefs[key];
          const meta = byCatalogId.get(ref.catalogId);
          return (
            <option key={key} value={key}>
              {meta
                ? `${key} → ${ref.catalogId} (${meta.width}x${meta.height})`
                : `${key} → ${ref.catalogId}`}
            </option>
          );
        })}
        {!known && value ? (
          <option value={value}>{value} (not a declared asset)</option>
        ) : null}
      </select>
    </Field>
  );
}

/** A numeric text input that keeps the exact literal the author typed. */
function NumberField({
  label,
  value,
  onChange,
  hint,
  validityKey,
  onValidityChange,
}: {
  label: string;
  value: number | RawNumber;
  onChange: (value: RawNumber) => void;
  hint?: string;
  validityKey?: string;
  onValidityChange?: ValidityReport;
}) {
  const initial = literalText(value);
  const [text, setText] = useState(initial);
  const [error, setError] = useState<string | null>(null);
  useReportValidity(
    validityKey ?? `number:${label}`,
    error === null,
    onValidityChange,
  );
  return (
    <Field label={label} error={error} hint={hint}>
      <input
        type="text"
        inputMode="decimal"
        value={text}
        aria-invalid={error !== null}
        onChange={(event) => {
          const next = event.target.value;
          setText(next);
          // validateRawNumber accepts the literal form; a finite
          // value is also required (1e9999 is a valid literal but
          // not a usable number).
          const problem =
            validateRawNumber(next) ??
            (Number.isFinite(Number(next))
              ? null
              : `expected a finite number, got ${next}`);
          setError(problem);
          if (problem === null) {
            onChange(rawNumber(next));
          }
        }}
      />
    </Field>
  );
}

function ConditionEditor({
  label,
  condition,
  variables,
  onChange,
  validityPrefix,
  onValidityChange,
}: {
  label: string;
  condition: Condition | undefined;
  variables: Record<string, Variable>;
  onChange: (condition: Condition | undefined) => void;
  validityPrefix?: string;
  onValidityChange?: ValidityReport;
}) {
  const variableIds = Object.keys(variables).sort();
  const predicates = condition?.all ?? [];
  const replace = (next: Predicate[]) => {
    onChange(next.length > 0 ? { all: next } : undefined);
  };
  return (
    <div>
      <div className="ed-field">
        <span>{label}</span>
        <span className="ed-field-hint">
          {predicates.length === 0
            ? "No condition: always true."
            : `${predicates.length} predicate(s); all must match.`}
        </span>
      </div>
      {predicates.map((predicate, index) => (
        <PredicateRow
          key={index}
          predicate={predicate}
          variableIds={variableIds}
          variables={variables}
          validityKey={`${validityPrefix ?? "predicate"}:${index}`}
          onValidityChange={onValidityChange}
          onChange={(next) => {
            const rows = predicates.map((p, i) => (i === index ? next : p));
            replace(rows);
          }}
          onRemove={() => replace(predicates.filter((_, i) => i !== index))}
        />
      ))}
      <button
        type="button"
        className="ed-button"
        disabled={variableIds.length === 0}
        onClick={() =>
          replace([
            ...predicates,
            { variable: variableIds[0] ?? "", equals: true },
          ])
        }
      >
        Add predicate
      </button>
    </div>
  );
}

function PredicateRow({
  predicate,
  variableIds,
  variables,
  onChange,
  onRemove,
  validityKey,
  onValidityChange,
}: {
  predicate: Predicate;
  variableIds: string[];
  variables: Record<string, Variable>;
  onChange: (next: Predicate) => void;
  onRemove: () => void;
  validityKey?: string;
  onValidityChange?: ValidityReport;
}) {
  const initialText = literalText(predicate.equals);
  const [text, setText] = useState(initialText);
  const [error, setError] = useState<string | null>(null);
  useReportValidity(
    validityKey ?? `predicate:${predicate.variable}`,
    error === null,
    onValidityChange,
  );
  // The expected type follows the selected variable; a literal
  // that does not fit it (a fraction for an integer variable) is
  // invalid here, not silently kept as the previous value.
  const expectedType = variables[predicate.variable]?.type;
  // Re-validate when the selected variable (and therefore the
  // expected type) changes: the typed text may no longer fit.
  useEffect(() => {
    setError(parseLiteral(text, expectedType).error);
    // Only the type change re-validates; text changes are handled
    // by the input handler.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [expectedType]);
  return (
    <div className="ed-field">
      <label>
        Variable
        <select
          value={predicate.variable}
          onChange={(event) =>
            onChange({ ...predicate, variable: event.target.value })
          }
        >
          <option value="">Select a variable</option>
          {variableIds.map((id) => (
            <option key={id} value={id}>
              {id} ({variables[id].type})
            </option>
          ))}
        </select>
      </label>
      <label>
        Equals (JSON literal)
        <input
          type="text"
          value={text}
          aria-invalid={error !== null}
          onChange={(event) => {
            const next = event.target.value;
            setText(next);
            const parsed = parseLiteral(next, expectedType);
            setError(parsed.error);
            if (parsed.error === null) {
              onChange({ ...predicate, equals: parsed.value });
            }
          }}
        />
      </label>
      {error ? <span className="ed-field-error">{error}</span> : null}
      <button type="button" className="ed-button" onClick={onRemove}>
        Remove predicate
      </button>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Forms
// ---------------------------------------------------------------------------

export interface PropertyFormsProps {
  definition: WorkDefinition;
  selection: ResourceSelection;
  assets: AssetSummary[];
  capabilities: CapabilitySet | null;
  onOperation: (op: Operation) => void;
  onRemoveElement: (pageId: string, elementId: string) => void;
  /** Reports whether the whole form is currently valid. */
  onValidityChange?: (valid: boolean) => void;
}

const FALLBACK_EFFECT_KINDS: EffectKind[] = ["set", "navigate", "notify"];
const FALLBACK_VARIABLE_TYPES: VariableType[] = [
  "boolean",
  "integer",
  "number",
  "string",
];

export function PropertyForms({
  definition,
  selection,
  assets,
  capabilities,
  onOperation,
  onRemoveElement,
  onValidityChange,
}: PropertyFormsProps) {
  const effectKinds: EffectKind[] =
    capabilities?.effects.map((e) => e.kind as EffectKind) ??
    FALLBACK_EFFECT_KINDS;
  const variableTypes: VariableType[] =
    capabilities?.variableTypes.map((v) => v.type as VariableType) ??
    FALLBACK_VARIABLE_TYPES;
  // Invalid draft input is tracked per field; the workbench blocks
  // save/preview/navigation while any key is invalid. The set
  // resets with the form (a new selection remounts it), so a
  // previous form's invalid keys never leak into the next one.
  const [invalidKeys, setInvalidKeys] = useState<ReadonlySet<string>>(
    new Set(),
  );
  const reportValidity = useCallback<ValidityReport>((key, valid) => {
    setInvalidKeys((prev) => {
      if (valid === !prev.has(key)) {
        return prev;
      }
      const next = new Set(prev);
      if (valid) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }, []);
  useEffect(() => {
    onValidityChange?.(invalidKeys.size === 0);
  }, [invalidKeys, onValidityChange]);

  switch (selection.kind) {
    case "work": {
      return (
        <WorkTitleForm
          title={definition.title}
          onChange={(title) => onOperation(setTitleOp(title))}
        />
      );
    }
    case "character": {
      const character = definition.characters[selection.id];
      if (!character) return <p>No such character.</p>;
      return (
        <CharacterForm
          character={character}
          assetRefs={definition.assets}
          assets={assets}
          onChange={(next) =>
            onOperation(upsertCharacterOp(selection.id, next))
          }
        />
      );
    }
    case "opening": {
      return (
        <OpeningForm
          opening={definition.opening}
          characters={definition.characters}
          onChange={(next) => onOperation(setOpeningOp(next))}
        />
      );
    }
    case "entryPage": {
      return (
        <EntryPageForm
          entryPageId={definition.entryPageId}
          pages={definition.pages}
          onChange={(pageId) => onOperation(setEntryPageOp(pageId))}
        />
      );
    }
    case "page": {
      const page = definition.pages[selection.id];
      if (!page) return <p>No such page.</p>;
      return (
        <PageForm
          page={page}
          characters={definition.characters}
          assetRefs={definition.assets}
          assets={assets}
          onValidityChange={reportValidity}
          onChange={(next) =>
            onOperation(
              upsertPageOp(selection.id, { title: next.title, layout: next.layout }),
            )
          }
        />
      );
    }
    case "element": {
      const page = definition.pages[selection.pageId];
      const element = page?.elements.find((e) => e.id === selection.id);
      if (!element) return <p>No such element.</p>;
      return (
        <ElementForm
          element={element}
          pageLayout={page.layout.kind}
          actions={definition.actions}
          assetRefs={definition.assets}
          assets={assets}
          variables={definition.variables}
          onValidityChange={reportValidity}
          onChange={(next) =>
            onOperation(upsertElementOp(selection.pageId, next))
          }
          onRemove={() => onRemoveElement(selection.pageId, selection.id)}
        />
      );
    }
    case "action": {
      const action = definition.actions[selection.id];
      if (!action) return <p>No such action.</p>;
      return (
        <ActionForm
          action={action}
          variables={definition.variables}
          pages={definition.pages}
          effectKinds={effectKinds}
          onValidityChange={reportValidity}
          onChange={(next) => onOperation(upsertActionOp(selection.id, next))}
        />
      );
    }
    case "variable": {
      const variable = definition.variables[selection.id];
      if (!variable) return <p>No such variable.</p>;
      return (
        <VariableForm
          variable={variable}
          variableTypes={variableTypes}
          onValidityChange={reportValidity}
          onChange={(next) =>
            onOperation(upsertVariableOp(selection.id, next))
          }
        />
      );
    }
    case "worldbook": {
      const entry = definition.worldbook[selection.id];
      if (!entry) return <p>No such worldbook entry.</p>;
      return (
        <WorldbookForm
          entry={entry}
          variables={definition.variables}
          onValidityChange={reportValidity}
          onChange={(next) =>
            onOperation(upsertWorldbookOp(selection.id, next))
          }
        />
      );
    }
    case "asset": {
      const asset = definition.assets[selection.id];
      if (!asset) return <p>No such asset.</p>;
      return (
        <AssetForm
          asset={asset}
          catalog={assets}
          onChange={(next) => onOperation(upsertAssetOp(selection.id, next))}
        />
      );
    }
  }
}

function WorkTitleForm({
  title,
  onChange,
}: {
  title: string;
  onChange: (title: string) => void;
}) {
  return (
    <Field label="Title">
      <input
        type="text"
        value={title}
        onChange={(event) => onChange(event.target.value)}
      />
    </Field>
  );
}

function CharacterForm({
  character,
  assetRefs,
  assets,
  onChange,
}: {
  character: Character;
  assetRefs: Record<string, AssetRef>;
  assets: AssetSummary[];
  onChange: (next: Character) => void;
}) {
  return (
    <>
      <Field label="Name">
        <input
          type="text"
          value={character.name}
          onChange={(event) =>
            onChange({ ...character, name: event.target.value })
          }
        />
      </Field>
      <Field label="Persona">
        <textarea
          rows={4}
          value={character.persona}
          onChange={(event) =>
            onChange({ ...character, persona: event.target.value })
          }
        />
      </Field>
      <AssetKeySelect
        label="Avatar asset (optional)"
        value={character.avatarAssetId}
        assetRefs={assetRefs}
        catalog={assets}
        allowEmpty
        emptyLabel="No avatar"
        onChange={(value) =>
          onChange({ ...character, avatarAssetId: value })
        }
      />
    </>
  );
}

function OpeningForm({
  opening,
  characters,
  onChange,
}: {
  opening: Opening;
  characters: Record<string, Character>;
  onChange: (next: Opening) => void;
}) {
  return (
    <>
      <Field label="Character">
        <select
          value={opening.characterId}
          onChange={(event) =>
            onChange({ ...opening, characterId: event.target.value })
          }
        >
          {Object.keys(characters)
            .sort()
            .map((id) => (
              <option key={id} value={id}>
                {characters[id].name} ({id})
              </option>
            ))}
        </select>
      </Field>
      <Field label="Opening text">
        <textarea
          rows={4}
          value={opening.text}
          onChange={(event) =>
            onChange({ ...opening, text: event.target.value })
          }
        />
      </Field>
    </>
  );
}

function EntryPageForm({
  entryPageId,
  pages,
  onChange,
}: {
  entryPageId: string;
  pages: Record<string, WorkDefinition["pages"][string]>;
  onChange: (pageId: string) => void;
}) {
  return (
    <Field label="Entry page">
      <select
        value={entryPageId}
        onChange={(event) => onChange(event.target.value)}
      >
        {Object.keys(pages)
          .sort()
          .map((id) => (
            <option key={id} value={id}>
              {pages[id].title} ({id})
            </option>
          ))}
      </select>
    </Field>
  );
}

function PageForm({
  page,
  characters,
  assetRefs,
  assets,
  onChange,
  onValidityChange,
}: {
  page: WorkDefinition["pages"][string];
  characters: Record<string, Character>;
  assetRefs: Record<string, AssetRef>;
  assets: AssetSummary[];
  onChange: (next: WorkDefinition["pages"][string]) => void;
  onValidityChange?: ValidityReport;
}) {
  const layout = page.layout;
  const setLayout = (next: Layout) =>
    onChange({ ...page, layout: next });
  // A RawNumber aspect ratio (author-typed, e.g. 1.5) is preserved
  // as-is; only a missing or non-numeric value falls back to 1.5.
  const aspectRatio =
    typeof layout.aspectRatio === "number" || isRawNumber(layout.aspectRatio)
      ? layout.aspectRatio
      : 1.5;
  return (
    <>
      <Field label="Page title">
        <input
          type="text"
          value={page.title}
          onChange={(event) => onChange({ ...page, title: event.target.value })}
        />
      </Field>
      <Field label="Layout kind">
        <select
          value={layout.kind}
          onChange={(event) => {
            const kind = event.target.value as Layout["kind"];
            setLayout(
              kind === "chat"
                ? {
                    kind,
                    characterId:
                      layout.characterId ?? Object.keys(characters)[0] ?? "",
                  }
                : {
                    kind,
                    backgroundAssetId: layout.backgroundAssetId ?? "",
                    aspectRatio,
                  },
            );
          }}
        >
          <option value="chat">chat</option>
          <option value="scene">scene</option>
        </select>
      </Field>
      {layout.kind === "chat" ? (
        <Field label="Character">
          <select
            value={layout.characterId ?? ""}
            onChange={(event) =>
              setLayout({ ...layout, characterId: event.target.value })
            }
          >
            {Object.keys(characters)
              .sort()
              .map((id) => (
                <option key={id} value={id}>
                  {characters[id].name} ({id})
                </option>
              ))}
          </select>
        </Field>
      ) : (
        <>
          <AssetKeySelect
            label="Background asset"
            value={layout.backgroundAssetId}
            assetRefs={assetRefs}
            catalog={assets}
            allowEmpty
            emptyLabel="Select an approved asset"
            onChange={(value) =>
              setLayout({ ...layout, backgroundAssetId: value })
            }
          />
          <NumberField
            label="Aspect ratio (width / height)"
            value={aspectRatio}
            onChange={(value) =>
              setLayout({ ...layout, aspectRatio: value as unknown as number })
            }
            hint="Must match the background asset's intrinsic ratio."
            validityKey="page:aspectRatio"
            onValidityChange={onValidityChange}
          />
        </>
      )}
    </>
  );
}

function ElementForm({
  element,
  pageLayout,
  actions,
  assetRefs,
  assets,
  variables,
  onChange,
  onRemove,
  onValidityChange,
}: {
  element: WorkElement;
  pageLayout: "chat" | "scene";
  actions: Record<string, Action>;
  assetRefs: Record<string, AssetRef>;
  assets: AssetSummary[];
  variables: Record<string, Variable>;
  onChange: (next: WorkElement) => void;
  onRemove: () => void;
  onValidityChange?: ValidityReport;
}) {
  const setRect = (patch: Partial<Record<"x" | "y" | "width" | "height", RawNumber>>) => {
    const current = element.rect ?? { x: 0, y: 0, width: 0.1, height: 0.1 };
    const next = { ...current, ...patch } as unknown as WorkElement["rect"];
    onChange({ ...element, rect: next });
  };
  // A kind switch builds a fresh payload for the new kind instead
  // of spreading the old one: a text element's text must not
  // survive as a button's stray field, and a button's label and
  // action survive the button<->hotspot conversion because the
  // element and its action identity are the same target. The
  // rectangle is kept when the new kind can carry one; a chat
  // layout never shows a rectangle, so a leftover rect is always
  // removable below instead of being silently kept.
  const switchKind = (kind: ElementKind) => {
    const base = {
      id: element.id,
      ...(element.visibleWhen ? { visibleWhen: element.visibleWhen } : {}),
      ...(element.rect ? { rect: element.rect } : {}),
    };
    switch (kind) {
      case "button":
        onChange({
          ...base,
          kind,
          label: element.label ?? "",
          actionId: element.actionId,
        });
        break;
      case "hotspot":
        onChange({
          ...base,
          kind,
          label: element.label,
          actionId: element.actionId,
        });
        break;
      case "image":
        onChange({
          ...base,
          kind,
          assetId: element.assetId,
          alt: element.alt,
        });
        break;
      case "text":
        onChange({ ...base, kind, text: element.text ?? "" });
        break;
    }
  };
  return (
    <>
      <Field label="Element kind">
        <select
          value={element.kind}
          onChange={(event) => {
            switchKind(event.target.value as ElementKind);
          }}
        >
          <option value="button">button</option>
          <option value="hotspot">hotspot</option>
          <option value="image">image</option>
          <option value="text">text</option>
        </select>
      </Field>
      {(element.kind === "button" || element.kind === "hotspot") && (
        <>
          <Field label="Label">
            <input
              type="text"
              value={element.label ?? ""}
              onChange={(event) =>
                onChange({ ...element, label: event.target.value })
              }
            />
          </Field>
          <Field label="Action">
            <select
              value={element.actionId ?? ""}
              onChange={(event) =>
                onChange({ ...element, actionId: event.target.value })
              }
            >
              <option value="">Select an action</option>
              {Object.keys(actions)
                .sort()
                .map((id) => (
                  <option key={id} value={id}>
                    {id}
                  </option>
                ))}
            </select>
          </Field>
        </>
      )}
      {element.kind === "image" && (
        <>
          <AssetKeySelect
            label="Asset"
            value={element.assetId}
            assetRefs={assetRefs}
            catalog={assets}
            allowEmpty
            emptyLabel="Select an approved asset"
            onChange={(value) => onChange({ ...element, assetId: value })}
          />
          <Field label="Alt text (empty for decorative images)">
            <input
              type="text"
              value={element.alt ?? ""}
              onChange={(event) =>
                onChange({ ...element, alt: event.target.value })
              }
            />
          </Field>
        </>
      )}
      {element.kind === "text" && (
        <Field label="Text">
          <textarea
            rows={3}
            value={element.text ?? ""}
            onChange={(event) =>
              onChange({ ...element, text: event.target.value })
            }
          />
        </Field>
      )}
      {element.rect ? (
        <div>
          <div className="ed-field">
            <span>Rectangle (normalized, 0–1)</span>
            <span className="ed-field-hint">
              x/y nonnegative, width/height positive, x+width and y+height
              at most 1.
              {pageLayout === "chat"
                ? " Chat layout does not use rectangles; remove it to convert."
                : ""}
            </span>
          </div>
          {(["x", "y", "width", "height"] as const).map((field) => (
            <NumberField
              key={field}
              label={field}
              value={
                (element.rect?.[field] as number | RawNumber | undefined) ?? 0
              }
              onChange={(value) => setRect({ [field]: value })}
              validityKey={`element:rect:${field}`}
              onValidityChange={onValidityChange}
            />
          ))}
          <div className="ed-actions">
            <button
              type="button"
              className="ed-button"
              onClick={() => onChange({ ...element, rect: undefined })}
            >
              Remove rectangle
            </button>
          </div>
        </div>
      ) : pageLayout === "scene" ? (
        <div className="ed-actions">
          <button
            type="button"
            className="ed-button"
            onClick={() =>
              onChange({
                ...element,
                rect: { x: 0, y: 0, width: 0.1, height: 0.1 },
              })
            }
          >
            Add rectangle
          </button>
        </div>
      ) : null}
      <ConditionEditor
        label="Visible when"
        condition={element.visibleWhen}
        variables={variables}
        validityPrefix="element:visibleWhen"
        onValidityChange={onValidityChange}
        onChange={(condition) =>
          onChange({ ...element, visibleWhen: condition })
        }
      />
      <div className="ed-actions">
        <button type="button" className="ed-button ed-button-danger" onClick={onRemove}>
          Remove element
        </button>
      </div>
    </>
  );
}

function ActionForm({
  action,
  variables,
  pages,
  effectKinds,
  onChange,
  onValidityChange,
}: {
  action: Action;
  variables: Record<string, Variable>;
  pages: Record<string, WorkDefinition["pages"][string]>;
  effectKinds: EffectKind[];
  onChange: (next: Action) => void;
  onValidityChange?: ValidityReport;
}) {
  const updateEffect = (index: number, next: Effect) => {
    const effects = action.effects.map((e, i) => (i === index ? next : e));
    onChange({ ...action, effects });
  };
  return (
    <>
      <ConditionEditor
        label="Run when"
        condition={action.when}
        variables={variables}
        validityPrefix="action:when"
        onValidityChange={onValidityChange}
        onChange={(condition) => onChange({ ...action, when: condition })}
      />
      <h3>Effects</h3>
      {action.effects.length === 0 ? (
        <p className="ed-status">An action needs at least one effect.</p>
      ) : null}
      {action.effects.map((effect, index) => (
        <div key={index} className="ed-panel">
          <Field label="Effect kind">
            <select
              value={effect.kind}
              onChange={(event) =>
                updateEffect(index, {
                  kind: event.target.value as EffectKind,
                })
              }
            >
              {effectKinds.map((kind) => (
                <option key={kind} value={kind}>
                  {kind}
                </option>
              ))}
            </select>
          </Field>
          {effect.kind === "set" && (
            <>
              <Field label="Variable">
                <select
                  value={effect.variable ?? ""}
                  onChange={(event) =>
                    updateEffect(index, {
                      ...effect,
                      variable: event.target.value,
                    })
                  }
                >
                  <option value="">Select a variable</option>
                  {Object.keys(variables)
                    .sort()
                    .map((id) => (
                      <option key={id} value={id}>
                        {id} ({variables[id].type})
                      </option>
                    ))}
                </select>
              </Field>
              <EffectValueField
                value={effect.value}
                expectedType={
                  effect.variable
                    ? variables[effect.variable]?.type
                    : undefined
                }
                validityKey={`action:effect:${index}`}
                onValidityChange={onValidityChange}
                onChange={(value) =>
                  updateEffect(index, { ...effect, value })
                }
              />
            </>
          )}
          {effect.kind === "navigate" && (
            <Field label="Target page">
              <select
                value={effect.pageId ?? ""}
                onChange={(event) =>
                  updateEffect(index, { ...effect, pageId: event.target.value })
                }
              >
                <option value="">Select a page</option>
                {Object.keys(pages)
                  .sort()
                  .map((id) => (
                    <option key={id} value={id}>
                      {pages[id].title} ({id})
                    </option>
                  ))}
              </select>
            </Field>
          )}
          {effect.kind === "notify" && (
            <Field label="Message">
              <input
                type="text"
                value={effect.text ?? ""}
                onChange={(event) =>
                  updateEffect(index, { ...effect, text: event.target.value })
                }
              />
            </Field>
          )}
          <button
            type="button"
            className="ed-button"
            onClick={() =>
              onChange({
                ...action,
                effects: action.effects.filter((_, i) => i !== index),
              })
            }
          >
            Remove effect
          </button>
        </div>
      ))}
      <div className="ed-actions">
        <button
          type="button"
          className="ed-button"
          onClick={() =>
            onChange({
              ...action,
              effects: [...action.effects, { kind: "set" }],
            })
          }
        >
          Add effect
        </button>
      </div>
    </>
  );
}

function EffectValueField({
  value,
  onChange,
  expectedType,
  validityKey,
  onValidityChange,
}: {
  value: unknown;
  onChange: (value: unknown) => void;
  expectedType?: VariableType;
  validityKey?: string;
  onValidityChange?: ValidityReport;
}) {
  const initial = value === undefined ? "" : literalText(value);
  const [text, setText] = useState(initial);
  const [error, setError] = useState<string | null>(null);
  useReportValidity(
    validityKey ?? "effect:value",
    error === null,
    onValidityChange,
  );
  // Re-validate when the target variable (and therefore the
  // expected type) changes.
  useEffect(() => {
    setError(parseLiteral(text, expectedType).error);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [expectedType]);
  return (
    <Field label="Value (JSON literal)" error={error}>
      <input
        type="text"
        value={text}
        aria-invalid={error !== null}
        onChange={(event) => {
          const next = event.target.value;
          setText(next);
          const parsed = parseLiteral(next, expectedType);
          setError(parsed.error);
          if (parsed.error === null) {
            onChange(parsed.value);
          }
        }}
      />
    </Field>
  );
}

function VariableForm({
  variable,
  variableTypes,
  onChange,
  onValidityChange,
}: {
  variable: Variable;
  variableTypes: VariableType[];
  onChange: (next: Variable) => void;
  onValidityChange?: ValidityReport;
}) {
  const initial =
    variable.default === undefined ? "" : literalText(variable.default);
  const [text, setText] = useState(initial);
  const [error, setError] = useState<string | null>(null);
  useReportValidity("variable:default", error === null, onValidityChange);
  // Re-validate when the declared type changes: the typed text may
  // no longer fit (1e-2 is a valid number default, not an integer).
  useEffect(() => {
    setError(parseLiteral(text, variable.type).error);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [variable.type]);
  return (
    <>
      <Field label="Type">
        <select
          value={variable.type}
          onChange={(event) =>
            onChange({
              ...variable,
              type: event.target.value as VariableType,
            })
          }
        >
          {variableTypes.map((t) => (
            <option key={t} value={t}>
              {t}
            </option>
          ))}
        </select>
      </Field>
      <Field
        label="Default (JSON literal)"
        error={error}
        hint="Numeric literals keep their exact form (1e3 stays 1e3)."
      >
        <input
          type="text"
          value={text}
          aria-invalid={error !== null}
          onChange={(event) => {
            const next = event.target.value;
            setText(next);
            const parsed = parseLiteral(next, variable.type);
            setError(parsed.error);
            if (parsed.error === null) {
              onChange({ ...variable, default: parsed.value });
            }
          }}
        />
      </Field>
    </>
  );
}

function WorldbookForm({
  entry,
  variables,
  onChange,
  onValidityChange,
}: {
  entry: WorldbookEntry;
  variables: Record<string, Variable>;
  onChange: (next: WorldbookEntry) => void;
  onValidityChange?: ValidityReport;
}) {
  // Keywords stay editable text until the author deliberately
  // finishes the field: parsing on every keystroke rejoins the
  // list and eats the trailing comma, so a second keyword can
  // never be typed.
  const [keywordText, setKeywordText] = useState(entry.keywords.join(", "));
  const [editingKeywords, setEditingKeywords] = useState(false);
  useEffect(() => {
    if (!editingKeywords) {
      setKeywordText(entry.keywords.join(", "));
    }
  }, [entry.keywords, editingKeywords]);
  const commitKeywords = () => {
    setEditingKeywords(false);
    const parsed = keywordText
      .split(",")
      .map((k) => k.trim())
      .filter((k) => k !== "");
    if (JSON.stringify(parsed) !== JSON.stringify(entry.keywords)) {
      onChange({ ...entry, keywords: parsed });
    }
  };
  return (
    <>
      <Field label="Enabled">
        <input
          type="checkbox"
          checked={entry.enabled}
          onChange={(event) =>
            onChange({ ...entry, enabled: event.target.checked })
          }
        />
      </Field>
      <Field label="Keywords (comma-separated)">
        <input
          type="text"
          value={keywordText}
          onFocus={() => setEditingKeywords(true)}
          onChange={(event) => setKeywordText(event.target.value)}
          onBlur={commitKeywords}
        />
      </Field>
      <Field label="Content">
        <textarea
          rows={4}
          value={entry.content}
          onChange={(event) =>
            onChange({ ...entry, content: event.target.value })
          }
        />
      </Field>
      <ConditionEditor
        label="Applies when"
        condition={entry.when}
        variables={variables}
        validityPrefix="worldbook:when"
        onValidityChange={onValidityChange}
        onChange={(condition) => onChange({ ...entry, when: condition })}
      />
    </>
  );
}

function AssetForm({
  asset,
  catalog,
  onChange,
}: {
  asset: AssetRef;
  catalog: AssetSummary[];
  onChange: (next: AssetRef) => void;
}) {
  return (
    <>
      <Field label="Kind">
        <select
          value={asset.kind}
          onChange={(event) => onChange({ ...asset, kind: event.target.value })}
        >
          <option value="image">image</option>
        </select>
      </Field>
      <Field label="Catalog asset">
        <select
          value={asset.catalogId}
          onChange={(event) =>
            onChange({ ...asset, catalogId: event.target.value })
          }
        >
          {catalog.map((a) => (
            <option key={a.catalogId} value={a.catalogId}>
              {a.catalogId} ({a.width}x{a.height})
            </option>
          ))}
        </select>
      </Field>
    </>
  );
}
