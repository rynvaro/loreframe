import { useStudioText } from "../studio-copy";
import { useEffect, useState } from "react";
import type { AssetRef, AssetSummary, Variable, VariableType, WorldbookEntry } from "../../api";
import { literalText, parseLiteral } from "../operations";
import { Field, useReportValidity, type ValidityReport } from "./fields";
import { ConditionEditor } from "./conditions";

export function VariableForm({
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
  const t = useStudioText();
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
      <Field label={t("Type")}>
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
        label={t("Default (JSON literal)")}
        error={error}
        hint={t("Numeric literals keep their exact form (1e3 stays 1e3).")}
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

export function WorldbookForm({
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
  const t = useStudioText();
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
      <Field label={t("Enabled")}>
        <input
          type="checkbox"
          checked={entry.enabled}
          onChange={(event) =>
            onChange({ ...entry, enabled: event.target.checked })
          }
        />
      </Field>
      <Field label={t("Keywords (comma-separated)")}>
        <input
          type="text"
          value={keywordText}
          onFocus={() => setEditingKeywords(true)}
          onChange={(event) => setKeywordText(event.target.value)}
          onBlur={commitKeywords}
        />
      </Field>
      <Field label={t("Content")}>
        <textarea
          rows={4}
          value={entry.content}
          onChange={(event) =>
            onChange({ ...entry, content: event.target.value })
          }
        />
      </Field>
      <ConditionEditor
        label={t("Applies when")}
        condition={entry.when}
        variables={variables}
        validityPrefix="worldbook:when"
        onValidityChange={onValidityChange}
        onChange={(condition) => onChange({ ...entry, when: condition })}
      />
    </>
  );
}

export function AssetForm({
  asset,
  catalog,
  onChange,
}: {
  asset: AssetRef;
  catalog: AssetSummary[];
  onChange: (next: AssetRef) => void;
}) {
  const t = useStudioText();
  return (
    <>
      <Field label={t("Kind")}>
        <select
          value={asset.kind}
          onChange={(event) => onChange({ ...asset, kind: event.target.value })}
        >
          <option value="image">{t("image")}</option>
        </select>
      </Field>
      <Field label={t("Catalog asset")}>
        <select
          value={asset.catalogId}
          onChange={(event) =>
            onChange({ ...asset, catalogId: event.target.value })
          }
        >
          {asset.catalogId && !catalog.some(a => a.catalogId === asset.catalogId) &&
            <option value={asset.catalogId}>{asset.catalogId}</option>}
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
