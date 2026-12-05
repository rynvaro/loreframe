import type { Character, Opening, WorkDefinition } from "../../api";
import { Field } from "./fields";

export function WorkTitleForm({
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

export function OpeningForm({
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

export function EntryPageForm({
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
