import type { AssetRef, AssetSummary, Character } from "../../api";
import { Field, AssetKeySelect } from "./fields";

export function CharacterForm({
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
