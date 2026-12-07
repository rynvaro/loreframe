import { useStudioText } from "./studio-copy";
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
import type { AssetSummary, CapabilitySet, EffectKind, Operation, VariableType, WorkDefinition } from "../api";
import { setEntryPageOp, setOpeningOp, setTitleOp, upsertActionOp, upsertAssetOp, upsertCharacterOp, upsertElementOp, upsertPageOp, upsertVariableOp, upsertWorldbookOp } from "./operations";
import type { ResourceSelection } from "./domain/editor-contracts";
import type { ValidityReport, FieldFeedback } from "./forms/fields";
import { WorkTitleForm, OpeningForm, EntryPageForm } from "./forms/story";
import { CharacterForm } from "./forms/character";
import { PageForm, ElementForm } from "./forms/page-elements";
import { ActionForm } from "./forms/action-effects";
import { VariableForm, WorldbookForm, AssetForm } from "./forms/story-data";

export interface PropertyFormsProps {
  definition: WorkDefinition;
  selection: ResourceSelection;
  assets: AssetSummary[];
  capabilities: CapabilitySet | null;
  feedback?: FieldFeedback;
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
  feedback,
  onRemoveElement,
  onValidityChange,
}: PropertyFormsProps) {
  const t = useStudioText();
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
      if (!character) return <p>{t("No such character.")}</p>;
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
      if (!page) return <p>{t("No such page.")}</p>;
      return (
        <PageForm
          feedback={feedback}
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
      if (!element) return <p>{t("No such element.")}</p>;
      return (
        <ElementForm
          feedback={feedback}
          element={element}
          pageLayout={page.layout.kind}
          actions={definition.actions}
          pages={definition.pages}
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
      if (!action) return <p>{t("No such action.")}</p>;
      return (
        <ActionForm
          feedback={feedback}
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
      if (!variable) return <p>{t("No such variable.")}</p>;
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
      if (!entry) return <p>{t("No such worldbook entry.")}</p>;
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
      if (!asset) return <p>{t("No such asset.")}</p>;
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
