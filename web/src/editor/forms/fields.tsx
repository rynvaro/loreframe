import { studioStatus, useStudioText } from "../studio-copy";
import { cloneElement, isValidElement, useEffect, useId, useState } from "react";
import type { AssetRef, AssetSummary } from "../../api";
import { literalText, rawNumber, validateRawNumber, type RawNumber } from "../operations";

export function Field({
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
  const t = useStudioText();
  const detail = useId();
  const input = isValidElement<{ "aria-invalid"?: boolean; "aria-describedby"?: string }>(children) &&
    typeof children.type === "string" && /^(select|textarea|input)$/.test(children.type) && (error || hint)
    ? cloneElement(children, {
        "aria-invalid": error ? true : children.props["aria-invalid"],
        "aria-describedby": [children.props["aria-describedby"], detail].filter(Boolean).join(" "),
      }) : children;
  return (
    <div className="ed-field">
      <label>
        {label}
        {input}
      </label>
      {error ? <span id={detail} className="ed-field-error">{studioStatus(t, error)}</span> : null}
      {hint && !error ? <span id={detail} className="ed-field-hint">{hint}</span> : null}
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

export function useReportValidity(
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
export function AssetKeySelect({
  label,
  value,
  assetRefs,
  catalog,
  allowEmpty,
  emptyLabel,
  feedback,
  onChange,
}: {
  label: string;
  value: string | undefined;
  assetRefs: Record<string, AssetRef>;
  catalog: AssetSummary[];
  allowEmpty: boolean;
  emptyLabel?: string;
  feedback?: string;
  onChange: (value: string | undefined) => void;
}) {
  const t = useStudioText();
  const byCatalogId = new Map(catalog.map((a) => [a.catalogId, a]));
  const keys = Object.keys(assetRefs).sort();
  const known = value !== undefined && value !== "" && keys.includes(value);
  return (
    <Field label={label} error={feedback}>
      <select
        value={value ?? ""}
        onChange={(event) => {
          const next = event.target.value;
          onChange(next === "" ? undefined : next);
        }}
      >
        {allowEmpty ? <option value="">{emptyLabel ?? t("None")}</option> : null}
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
          <option value={value}>{value} {" " + t("(not a declared asset)")}</option>
        ) : null}
      </select>
    </Field>
  );
}

/** A numeric text input that keeps the exact literal the author typed. */
export function NumberField({
  label,
  value,
  onChange,
  hint,
  validityKey,
  feedback,
  onValidityChange,
}: {
  label: string;
  value: number | RawNumber;
  onChange: (value: RawNumber) => void;
  hint?: string;
  validityKey?: string;
  feedback?: string;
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
    <Field label={label} error={error ?? feedback} hint={hint}>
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

export type FieldFeedback = (field: string) => string | undefined;
