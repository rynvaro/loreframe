import { studioStatus, useStudioText } from "../studio-copy";
import { useEffect, useState } from "react";
import type { Condition, Predicate, Variable } from "../../api";
import { literalText, parseLiteral } from "../operations";
import { useReportValidity, type ValidityReport } from "./fields";

export function ConditionEditor({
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
  const t = useStudioText();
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
            ? t("No condition: always true.")
            : t("{count} predicate(s); all must match.", { count: predicates.length })}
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
        {t("Add predicate")}</button>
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
  const t = useStudioText();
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
        {t("Variable")}<select
          value={predicate.variable}
          onChange={(event) =>
            onChange({ ...predicate, variable: event.target.value })
          }
        >
          <option value="">{t("Select a variable")}</option>
          {variableIds.map((id) => (
            <option key={id} value={id}>
              {id} ({t(variables[id].type)})
            </option>
          ))}
        </select>
      </label>
      <label>
        {t("Equals (JSON literal)")}<input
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
      {error ? <span className="ed-field-error">{studioStatus(t, error)}</span> : null}
      <button type="button" className="ed-button" onClick={onRemove}>
        {t("Remove predicate")}</button>
    </div>
  );
}
