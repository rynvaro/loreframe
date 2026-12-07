import { useStudioText } from "../studio-copy";
import { useEffect, useState } from "react";
import type { Action, Effect, EffectKind, Variable, VariableType, WorkDefinition } from "../../api";
import { literalText, parseLiteral } from "../operations";
import { Field, useReportValidity, type ValidityReport, type FieldFeedback } from "./fields";
import { ConditionEditor } from "./conditions";

export function ActionForm({
  action,
  variables,
  pages,
  effectKinds,
  onChange,
  feedback,
  onValidityChange,
}: {
  action: Action;
  variables: Record<string, Variable>;
  pages: Record<string, WorkDefinition["pages"][string]>;
  effectKinds: EffectKind[];
  feedback?: FieldFeedback;
  onChange: (next: Action) => void;
  onValidityChange?: ValidityReport;
}) {
  const t = useStudioText();
  const updateEffect = (index: number, next: Effect) => {
    const effects = action.effects.map((e, i) => (i === index ? next : e));
    onChange({ ...action, effects });
  };
  return (
    <>
      <ConditionEditor
        label={t("Run when")}
        condition={action.when}
        variables={variables}
        validityPrefix="action:when"
        onValidityChange={onValidityChange}
        onChange={(condition) => onChange({ ...action, when: condition })}
      />
      <h3>{t("Effects")}</h3>
      {action.effects.length === 0 ? (
        <p className="ed-status">{t("An action needs at least one effect.")}</p>
      ) : null}
      {action.effects.map((effect, index) => (
        <div key={index} className="ed-panel">
          <Field label={t("Effect kind")} error={feedback?.(`effects[${index}].kind`)}>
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
              <Field label={t("Variable")} error={feedback?.(`effects[${index}].variable`)}>
                <select
                  value={effect.variable ?? ""}
                  onChange={(event) =>
                    updateEffect(index, {
                      ...effect,
                      variable: event.target.value,
                    })
                  }
                >
                  <option value="">{t("Select a variable")}</option>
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
                feedback={feedback?.(`effects[${index}].value`)}
                onValidityChange={onValidityChange}
                onChange={(value) =>
                  updateEffect(index, { ...effect, value })
                }
              />
            </>
          )}
          {effect.kind === "navigate" && (
            <Field label={t("Target page")} error={feedback?.(`effects[${index}].pageId`)}>
              <select
                value={effect.pageId ?? ""}
                onChange={(event) =>
                  updateEffect(index, { ...effect, pageId: event.target.value })
                }
              >
                <option value="">{t("Select a page")}</option>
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
            <Field label={t("Message")} error={feedback?.(`effects[${index}].text`)}>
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
            {t("Remove effect")}</button>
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
          {t("Add effect")}</button>
      </div>
    </>
  );
}

function EffectValueField({
  value,
  onChange,
  expectedType,
  feedback,
  validityKey,
  onValidityChange,
}: {
  value: unknown;
  onChange: (value: unknown) => void;
  expectedType?: VariableType;
  feedback?: string;
  validityKey?: string;
  onValidityChange?: ValidityReport;
}) {
  const t = useStudioText();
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
    <Field label={t("Value (JSON literal)")} error={error ?? feedback}>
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
