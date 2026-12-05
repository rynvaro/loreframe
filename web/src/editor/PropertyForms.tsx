// Typed property forms for every authored resource form in D5/FR-02:
// work title, characters, opening, entry page, pages, elements,
// actions (with conditions and effects), variables, worldbook entries
// and assets. Each form edits a local draft of the selected resource
// from the working definition and emits one domain operation per
// valid change; the workbench replaces the matching buffer operation,
// so typing never floods the buffer with duplicate operations.
// Invalid input shows an inline error and emits nothing. Numeric
// literals the author types (aspect ratio, rect coordinates, raw
// JSON values) are kept as RawNumber values so the frozen save body
// carries the exact literal; see operations.ts.

import { useState } from "react";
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
} from "./api";
import {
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
 * Parse a raw JSON literal the author typed: a JSON number stays a
 * RawNumber (literal identity preserved); any other valid JSON value
 * is parsed. Returns an error message instead of throwing.
 */
export function parseLiteral(
  text: string,
): { value: unknown; error: string | null } {
  const trimmed = text.trim();
  if (trimmed === "") {
    return { value: undefined, error: "a value is required" };
  }
  if (validateRawNumber(trimmed) === null) {
    return { value: rawNumber(trimmed), error: null };
  }
  try {
    return { value: JSON.parse(trimmed) as unknown, error: null };
  } catch {
    return { value: undefined, error: `not valid JSON: ${trimmed}` };
  }
}

/** A numeric text input that keeps the exact literal the author typed. */
function NumberField({
  label,
  value,
  onChange,
  hint,
}: {
  label: string;
  value: number | RawNumber;
  onChange: (value: RawNumber) => void;
  hint?: string;
}) {
  const initial = typeof value === "number" ? String(value) : value.raw;
  const [text, setText] = useState(initial);
  const [error, setError] = useState<string | null>(null);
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
          const problem = validateRawNumber(next);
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
}: {
  label: string;
  condition: Condition | undefined;
  variables: Record<string, Variable>;
  onChange: (condition: Condition | undefined) => void;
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
}: {
  predicate: Predicate;
  variableIds: string[];
  variables: Record<string, Variable>;
  onChange: (next: Predicate) => void;
  onRemove: () => void;
}) {
  const initialText =
    typeof predicate.equals === "string"
      ? JSON.stringify(predicate.equals)
      : String(predicate.equals ?? "");
  const [text, setText] = useState(initialText);
  const [error, setError] = useState<string | null>(null);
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
            const parsed = parseLiteral(next);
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
}: PropertyFormsProps) {
  const effectKinds: EffectKind[] =
    capabilities?.effects.map((e) => e.kind as EffectKind) ??
    FALLBACK_EFFECT_KINDS;
  const variableTypes: VariableType[] =
    capabilities?.variableTypes.map((v) => v.type as VariableType) ??
    FALLBACK_VARIABLE_TYPES;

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
          assets={assets}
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
          assets={assets}
          variables={definition.variables}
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
  assets,
  onChange,
}: {
  character: Character;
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
      <Field label="Avatar asset (optional)">
        <select
          value={character.avatarAssetId ?? ""}
          onChange={(event) => {
            const value = event.target.value;
            onChange({
              ...character,
              ...(value ? { avatarAssetId: value } : { avatarAssetId: undefined }),
            });
          }}
        >
          <option value="">No avatar</option>
          {assets.map((a) => (
            <option key={a.catalogId} value={a.catalogId}>
              {a.catalogId} ({a.width}x{a.height})
            </option>
          ))}
        </select>
      </Field>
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
  assets,
  onChange,
}: {
  page: WorkDefinition["pages"][string];
  characters: Record<string, Character>;
  assets: AssetSummary[];
  onChange: (next: WorkDefinition["pages"][string]) => void;
}) {
  const layout = page.layout;
  const setLayout = (next: Layout) =>
    onChange({ ...page, layout: next });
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
                    aspectRatio:
                      typeof layout.aspectRatio === "number"
                        ? layout.aspectRatio
                        : 1.5,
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
          <Field label="Background asset">
            <select
              value={layout.backgroundAssetId ?? ""}
              onChange={(event) =>
                setLayout({ ...layout, backgroundAssetId: event.target.value })
              }
            >
              <option value="">Select an approved asset</option>
              {assets.map((a) => (
                <option key={a.catalogId} value={a.catalogId}>
                  {a.catalogId} ({a.width}x{a.height})
                </option>
              ))}
            </select>
          </Field>
          <NumberField
            label="Aspect ratio (width / height)"
            value={
              typeof layout.aspectRatio === "number"
                ? layout.aspectRatio
                : 1.5
            }
            onChange={(value) =>
              setLayout({ ...layout, aspectRatio: value as unknown as number })
            }
            hint="Must match the background asset's intrinsic ratio."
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
  assets,
  variables,
  onChange,
  onRemove,
}: {
  element: WorkElement;
  pageLayout: "chat" | "scene";
  actions: Record<string, Action>;
  assets: AssetSummary[];
  variables: Record<string, Variable>;
  onChange: (next: WorkElement) => void;
  onRemove: () => void;
}) {
  const setRect = (patch: Partial<Record<"x" | "y" | "width" | "height", RawNumber>>) => {
    const current = element.rect ?? { x: 0, y: 0, width: 0.1, height: 0.1 };
    const next = { ...current, ...patch } as unknown as WorkElement["rect"];
    onChange({ ...element, rect: next });
  };
  return (
    <>
      <Field label="Element kind">
        <select
          value={element.kind}
          onChange={(event) => {
            const kind = event.target.value as ElementKind;
            onChange({ ...element, kind });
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
          <Field label="Asset">
            <select
              value={element.assetId ?? ""}
              onChange={(event) =>
                onChange({ ...element, assetId: event.target.value })
              }
            >
              <option value="">Select an approved asset</option>
              {assets.map((a) => (
                <option key={a.catalogId} value={a.catalogId}>
                  {a.catalogId} ({a.width}x{a.height})
                </option>
              ))}
            </select>
          </Field>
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
      {pageLayout === "scene" && (
        <div>
          <div className="ed-field">
            <span>Rectangle (normalized, 0–1)</span>
            <span className="ed-field-hint">
              x/y nonnegative, width/height positive, x+width and y+height
              at most 1.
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
            />
          ))}
        </div>
      )}
      <ConditionEditor
        label="Visible when"
        condition={element.visibleWhen}
        variables={variables}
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
}: {
  action: Action;
  variables: Record<string, Variable>;
  pages: Record<string, WorkDefinition["pages"][string]>;
  effectKinds: EffectKind[];
  onChange: (next: Action) => void;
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
}: {
  value: unknown;
  onChange: (value: unknown) => void;
}) {
  const initial =
    value === undefined
      ? ""
      : typeof value === "string"
        ? JSON.stringify(value)
        : JSON.stringify(value);
  const [text, setText] = useState(initial);
  const [error, setError] = useState<string | null>(null);
  return (
    <Field label="Value (JSON literal)" error={error}>
      <input
        type="text"
        value={text}
        aria-invalid={error !== null}
        onChange={(event) => {
          const next = event.target.value;
          setText(next);
          const parsed = parseLiteral(next);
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
}: {
  variable: Variable;
  variableTypes: VariableType[];
  onChange: (next: Variable) => void;
}) {
  const initial =
    variable.default === undefined
      ? ""
      : typeof variable.default === "string"
        ? JSON.stringify(variable.default)
        : JSON.stringify(variable.default);
  const [text, setText] = useState(initial);
  const [error, setError] = useState<string | null>(null);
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
            const parsed = parseLiteral(next);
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
}: {
  entry: WorldbookEntry;
  variables: Record<string, Variable>;
  onChange: (next: WorldbookEntry) => void;
}) {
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
          value={entry.keywords.join(", ")}
          onChange={(event) =>
            onChange({
              ...entry,
              keywords: event.target.value
                .split(",")
                .map((k) => k.trim())
                .filter((k) => k !== ""),
            })
          }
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
