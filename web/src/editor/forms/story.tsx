import { namedResource } from "../resource-selection";
import { useStudioText } from "../studio-copy";
import type { Character, Opening, WorkDefinition } from "../../api";
import { Field } from "./fields";

export function WorkTitleForm({
  title,
  onChange,
}: {
  title: string;
  onChange: (title: string) => void;
}) {
  const t = useStudioText();
  return (
    <Field label={t("Title")}>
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
  const t = useStudioText();
  return (
    <>
      <Field label={t("Character")}>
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
      <Field label={t("Opening text")}>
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
  const t = useStudioText();
  return (
    <Field label={t("Entry page")}>
      <select
        value={entryPageId}
        onChange={(event) => onChange(event.target.value)}
      >
        {Object.keys(pages)
          .sort()
          .map((id) => (
            <option key={id} value={id}>
              {namedResource(pages, id, page => page.title, t("Untitled page"), t)}
            </option>
          ))}
      </select>
    </Field>
  );
}
