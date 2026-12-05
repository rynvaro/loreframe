import type { Action, AssetRef, AssetSummary, Character, ElementKind, Layout, Variable, WorkDefinition, WorkElement } from "../../api";
import { isRawNumber, type RawNumber } from "../operations";
import { Field, AssetKeySelect, NumberField, type ValidityReport } from "./fields";
import { ConditionEditor } from "./conditions";

export function PageForm({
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

export function ElementForm({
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
