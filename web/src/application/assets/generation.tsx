import { LoaderCircle } from "lucide-react";
import { useEffect, useId, useRef, useState, type FormEvent, type ChangeEvent } from "react";
import { ApiError, assetLibraryBase, freezeJson, newRequestId, type FrozenRequest, type GenerationFailure, type GenerationStatus,
  type LibraryAsset, type LoreFrameClient } from "../../api";
import type { Navigation } from "../navigation";
import { roles, useAssetCopy } from "./copy";
import { useGenerationCopy } from "./generation-copy";
import { generationDefaults, type GenerationDefaults } from "./generation-defaults";

type Draft = {
  brief: string;
  disableThinking?: true;
  constraints: {
    width: number; height: number; anchorNames: string[];
    metadata: { name: string; role: string; category?: string; style?: string; description?: string; tags?: string[]; aliases?: string[] };
  };
};
type Operation = { id: string; request?: FrozenRequest; draft?: Draft };
type View = "active" | "pending" | "inactive" | "unknown" | "missing" | "cancelled" | "refused";
type Refusal = "invalid" | "unavailable" | "quota" | "busy" | "libraryFull" | "historyFull" | "conflict" | "tooLong" | "thinkingUnsupported";
const refusalCodes: Partial<Record<string, Refusal>> = {
  generation_thinking_unsupported: "thinkingUnsupported",
  generation_unavailable: "unavailable", capacity_exceeded: "quota", invalid_input: "invalid",
  generation_busy: "busy", generation_library_full: "libraryFull", generation_history_full: "historyFull",
  malformed_request: "invalid", asset_operation_conflict: "conflict", generation_input_too_large: "tooLong",
};
const safeId = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
const safeAnchor = /^[\p{L}\p{N}][\p{L}\p{N}\p{M}_-]{0,63}$/u;
type MetadataField = "name" | "category" | "style" | "description";
type FormProblem =
  | { field: "name" | "brief"; code: "empty" }
  | { field: "width" | "height"; code: "dimension" }
  | { field: MetadataField | "brief"; code: "length"; max: number }
  | { field: MetadataField | "brief" | "tags" | "aliases"; code: "control" }
  | { field: "category" | "style"; code: "facet" }
  | { field: "tags" | "aliases" | "marks"; code: "limit" }
  | { field: "marks"; code: "invalid" | "duplicate"; name: string };

const controlOrSurrogate = /[\p{Cc}\p{Cs}]/u;
const scalarLength = (value: string) => Array.from(value).length;
const trimSpace = (value: string) => value.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "");

function imageNameProblem(raw: string): FormProblem | undefined {
  const value = trimSpace(raw);
  if (controlOrSurrogate.test(raw)) return { field: "name", code: "control" };
  if (!value) return { field: "name", code: "empty" };
  if (scalarLength(value) > 80) return { field: "name", code: "length", max: 80 };
}

function facetFits(value: string): boolean {
  // Check common compatibility and case-fold expansions locally; the
  // server remains authoritative for its full Unicode case-fold table.
  const folded = value.normalize("NFKC").replace(/[ßẞ]/gu, "ss").toUpperCase().toLowerCase().normalize("NFKC");
  const normalized = trimSpace(folded);
  return !controlOrSurrogate.test(normalized) && scalarLength(normalized) <= 64;
}

function splitList(value: string): string[] {
  return value.split(/[,，、]/u).map(name => trimSpace(name).normalize("NFC")).filter(Boolean);
}

function marksFromInput(value: string): string[] {
  const names = splitList(value);
  const last = names.at(-1);
  // A single sentence-ending period on the pasted list is not a group
  // name character. Leave internal punctuation and empty names invalid.
  if (last) names[names.length - 1] = last.replace(/[。．.]$/u, "").trimEnd() || last;
  return names;
}

export function AssetGeneration({ client, navigation, workId, storyTitle, onLocked, onUploaded, manageDeparture = true, canStart }: {
  client: LoreFrameClient; navigation: Navigation; workId?: string; storyTitle?: string;
  onLocked: (locked: boolean) => void; onUploaded: (asset: LibraryAsset) => void;
  manageDeparture?: boolean; canStart?: () => boolean;
}) {
  const copy = useGenerationCopy();
  const fields = useAssetCopy();
  const [brief, setBrief] = useState("");
  const [thinking, setThinking] = useState(true);
  const [overrides, setOverrides] = useState<Partial<GenerationDefaults>>({});
  const defaults = generationDefaults(brief, copy.untitled);
  const effective = { ...defaults, ...overrides };
  const editableForm = useRef<HTMLFormElement>(null);
  const advanced = useRef<HTMLDetailsElement>(null);
  const briefing = useRef<HTMLTextAreaElement>(null);
  const reviewRegion = useRef<HTMLDivElement>(null);
  const [review, setReview] = useState<Draft | null>(null);
  const [operation, setOperation] = useState<Operation | null>(null);
  const [view, setView] = useState<View | null>(null);
  const inputId = useId();
  const [formProblems, setFormProblems] = useState<FormProblem[]>([]);
  const [refusal, setRefusal] = useState<Refusal | null>(null);
  const [posting, setPosting] = useState(false);
  const [retryExhausted, setRetryExhausted] = useState(false);
  const [failure, setFailure] = useState<GenerationFailure | null>(null);
  const [checking, setChecking] = useState(false);
  const [recoverId, setRecoverId] = useState("");
  const current = useRef<Operation | null>(null);
  const submissionEpoch = useRef(0);
  const submitting = useRef(false);
  const readingStatus = useRef(false);
  const operationLocked = useRef(false);
  const blocked = useRef(false);
  const generations = `${assetLibraryBase(workId)}/generations`;

  useEffect(() => { if (review) reviewRegion.current?.focus(); }, [review]);

  useEffect(() => manageDeparture ? navigation.register({
    warnOnUnload: () => blocked.current,
    prepare: () => proceed => { if (!blocked.current) proceed(() => !blocked.current); },
  }) : undefined, [navigation, manageDeparture]);

  function syncLock() {
    const next = operationLocked.current || readingStatus.current;
    blocked.current = next;
    onLocked(next);
  }

  function lock(value: boolean) {
    operationLocked.current = value;
    syncLock();
  }

  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (review || operation || canStart?.() === false) return;
    const form = new FormData(event.currentTarget);
    const raw = (key: string) => String(form.get(key) ?? "");
    const text = (key: string) => trimSpace(raw(key));
    const brief = raw("brief");
    const anchorNames = marksFromInput(raw("marks"));
    const tags = splitList(raw("tags"));
    const aliases = splitList(raw("aliases"));
    const invalidMark = anchorNames.find(name => !safeAnchor.test(name));
    const duplicateMark = anchorNames.find((name, index) => anchorNames.indexOf(name) < index);
    const width = Number(raw("width"));
    const height = Number(raw("height"));
    const validSide = (side: number) => Number.isInteger(side) && side >= 1 && side <= 1600;
    const problems: FormProblem[] = [];
    if (controlOrSurrogate.test(brief.replace(/[\r\n\t]/gu, ""))) problems.push({ field: "brief", code: "control" });
    else if (!trimSpace(brief)) problems.push({ field: "brief", code: "empty" });
    else if (scalarLength(brief) > 2000) problems.push({ field: "brief", code: "length", max: 2000 });
    const nameProblem = imageNameProblem(raw("name"));
    if (nameProblem) problems.push(nameProblem);
    for (const [field, max] of [["category", 64], ["style", 64], ["description", 400]] as const) {
      const value = text(field);
      if (controlOrSurrogate.test(raw(field))) problems.push({ field, code: "control" });
      else if (scalarLength(value) > max) problems.push({ field, code: "length", max });
      else if ((field === "category" || field === "style") && !facetFits(value)) problems.push({ field, code: "facet" });
    }
    if (!validSide(width)) problems.push({ field: "width", code: "dimension" });
    if (!validSide(height)) problems.push({ field: "height", code: "dimension" });
    for (const [field, items] of [["tags", tags], ["aliases", aliases]] as const) {
      if (controlOrSurrogate.test(raw(field))) problems.push({ field, code: "control" });
      else if (items.length > 12 || items.some(item => scalarLength(item) > 64)) problems.push({ field, code: "limit" });
    }
    if (anchorNames.length > 16) problems.push({ field: "marks", code: "limit" });
    else if (invalidMark) problems.push({ field: "marks", code: "invalid", name: invalidMark });
    else if (duplicateMark) problems.push({ field: "marks", code: "duplicate", name: duplicateMark });
    setFormProblems(problems);
    if (problems.some(problem => problem.field !== "brief") && advanced.current) advanced.current.open = true;
    const first = problems[0];
    if (first) {
      const control = event.currentTarget.elements.namedItem(first.field);
      if (control instanceof HTMLElement) control.focus();
      return;
    }
    setView(null);
    setRefusal(null);
    setReview({ brief, ...(!thinking ? { disableThinking: true as const } : {}), constraints: { width, height,
      anchorNames, metadata: { name: text("name"), role: text("role"), category: text("category"),
        style: text("style"), description: text("description"), tags, aliases } } });
    lock(true);
  }

  function accept(op: Operation, value: GenerationStatus) {
    if (current.current !== op) return;
    if (value.outcome.state === "pending") {
      setRetryExhausted(value.outcome.retryExhausted === true);
      if (value.outcome.failure) setFailure(value.outcome.failure);
    } else {
      setRetryExhausted(false);
      setFailure(null);
    }
    switch (value.outcome.state) {
      case "committed":
        current.current = null;
        lock(false);
        onUploaded(value.outcome.asset);
        break;
      case "cancelled":
        current.current = null;
        setRefusal(null);
        setView("cancelled");
        lock(false);
        break;
      case "pending":
        setView(value.outcome.attempt === "active" ? "pending" : "inactive");
        lock(true);
    }
  }

  async function start(op: Operation, fresh = false) {
    if (!op.request || retryExhausted || submitting.current || current.current !== op) return;
    const prior = view;
    submissionEpoch.current++;
    submitting.current = true;
    setView("active");
    setRefusal(null);
    setFailure(null);
    setPosting(true);
    lock(true);
    try {
      const status = await client.generateAsset(op.request, workId);
      accept(op, status);
    } catch (error) {
      if (current.current !== op) return;
      const reason = error instanceof ApiError ? refusalCodes[error.code] : undefined;
      if (error instanceof ApiError && error.code === "generation_attempts_exhausted") {
        setRetryExhausted(true);
        setView("inactive");
        lock(true);
      } else if (reason) {
        setRefusal(reason);
        if (fresh) {
          setView("refused");
          lock(false);
        } else {
          // Refusing a retry does not terminate the durable operation.
          // A prior absence is not evidence about this submission.
          setView(state => (state === "pending" || state === "inactive") ? state
            : prior === "inactive" ? "inactive" : "unknown");
          lock(true);
        }
      } else {
        setView("unknown");
        lock(true);
      }
    } finally {
      submitting.current = false;
      setPosting(false);
    }
  }

  function confirmReview(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!review) return;
    const name = String(new FormData(event.currentTarget).get("name") ?? "");
    const problem = imageNameProblem(name);
    if (problem) {
      setFormProblems([problem]);
      event.currentTarget.querySelector("input")?.focus();
      return;
    }
    setFormProblems([]);
    const { constraints } = review;
    begin({ ...review, constraints: { ...constraints, metadata: { ...constraints.metadata, name: trimSpace(name) } } });
  }

  function begin(draft: Draft) {
    if (current.current || canStart?.() === false) return;
    const id = newRequestId();
    const op = { id, draft, request: freezeJson("POST", generations, id, { generationOperationId: id, ...draft }) };
    current.current = op;
    setOperation(op);
    setReview(null);
    void start(op, true);
  }

  async function recover(op: Operation, cancel: boolean) {
    if (readingStatus.current || current.current !== op) return;
    // Retain the visible recovery owner from the first status read, not just after a pending receipt.
    readingStatus.current = true;
    syncLock();
    const overlap = submitting.current;
    const submission = submissionEpoch.current;
    setChecking(true);
    try {
      const status = cancel ? await client.generateAsset(freezeJson("POST",
        `${generations}/${encodeURIComponent(op.id)}/cancel`, op.id, {}), workId)
        : await client.generationStatus(op.id, workId);
      // Terminal receipts are authoritative even during submission.
      // A nonterminal read during submission cannot replace the POST state.
      if (status.outcome.state !== "pending" || (!overlap && submission === submissionEpoch.current)) {
        accept(op, status);
      }
    } catch (error) {
      // A pre-admission 404 says nothing about the in-flight POST.
      // This check uses the launch state, not completion order.
      if (current.current !== op || overlap || submission !== submissionEpoch.current) return;
      if (error instanceof ApiError && error.code === "asset_operation_not_found") {
        setView("missing");
        lock(false);
      } else {
        setView("unknown");
        lock(true);
      }
    } finally {
      readingStatus.current = false;
      syncLock();
      setChecking(false);
    }
  }

  function editReview(openSettings: boolean) {
    setReview(null);
    setFormProblems([]);
    lock(false);
    if (openSettings && advanced.current) advanced.current.open = true;
    requestAnimationFrame(() => {
      if (openSettings) advanced.current?.querySelector("summary")?.focus();
      else briefing.current?.focus();
    });
  }

  function suggestedInput(key: keyof GenerationDefaults) {
    return {
      value: effective[key],
      onChange: (event: ChangeEvent<HTMLInputElement>) => {
        const value = event.currentTarget.value;
        setOverrides(previous => ({ ...previous, [key]: value }));
      },
    };
  }

  function problemText(problem: FormProblem) {
    switch (problem.code) {
      case "empty": return problem.field === "name" ? copy.nameRequired : copy.briefRequired;
      case "dimension": return copy.dimensionInvalid(problem.field === "width" ? copy.width : copy.height);
      case "control": return problem.field === "description" ? copy.descriptionSingleLine : copy.controlInvalid;
      case "length": return copy.lengthInvalid(problem.max);
      case "facet": return copy.facetInvalid;
      case "limit": return problem.field === "marks" ? copy.markLimit : copy.listLimit;
      case "duplicate": return copy.markDuplicate(problem.name);
      case "invalid": return copy.markInvalid(problem.name);
    }
  }
  const errorId = (name: FormProblem["field"]) => `${inputId}-${name}-error`;
  const problemFor = (name: FormProblem["field"]) => formProblems.find(problem => problem.field === name);
  const inputStatus = (name: FormProblem["field"], helpId?: string) => ({
    "aria-invalid": !!problemFor(name) || undefined,
    "aria-describedby": [helpId, problemFor(name) ? errorId(name) : undefined].filter(Boolean).join(" ") || undefined,
  });
  const errorFor = (name: FormProblem["field"]) => {
    const problem = problemFor(name);
    return problem && <small id={errorId(name)} className="lf-generation-field-error ed-status-error" role="alert">
      {problemText(problem)}
    </small>;
  };
  const canReset = !posting && !checking && view !== "active" && view !== "pending" && view !== "inactive" && view !== "unknown";
  const target = workId ? `${copy.story}${storyTitle ? ` (${storyTitle})` : ""}` : copy.local;
  const confirmed = review ?? operation?.draft;
  const dimensions = confirmed?.constraints;
  const metadata = dimensions?.metadata;
  const metadataRows = metadata ? [
    [fields.category, metadata.category],
    [fields.style, metadata.style],
    [fields.description, metadata.description],
    [fields.tags, metadata.tags?.join(", ")],
    [fields.aliases, metadata.aliases?.join(", ")],
  ].filter(([, value]) => value) : [];
  const shape = dimensions && (dimensions.width === dimensions.height ? copy.square
    : dimensions.width > dimensions.height ? copy.landscape : copy.portrait);
  return <section className="ed-panel lf-asset-form" aria-label={copy.generate}>
    <form ref={editableForm} className="lf-generation-form" noValidate onSubmit={prepare} hidden={!!(review || operation)} onChange={event => {
      const edited = formProblems.find(problem => event.target === event.currentTarget.elements.namedItem(problem.field));
      if (edited) setFormProblems(previous => previous.filter(problem => problem.field !== edited.field));
    }}>
      <p>{copy.destination}: <strong>{target}</strong></p>
      <p>{copy.quickHelp}</p>
      <div><label>{copy.brief}<textarea ref={briefing} name="brief" required rows={4}
        value={brief} onChange={event => setBrief(event.currentTarget.value)} {...inputStatus("brief")} /></label>{errorFor("brief")}</div>
      <div>
        <label className="lf-generation-thinking">
          <input type="checkbox" checked={thinking} onChange={event => setThinking(event.currentTarget.checked)}
            aria-describedby={`${inputId}-thinking-help`} />
          {copy.thinking}
        </label>
        <small id={`${inputId}-thinking-help`}>{copy.thinkingHelp}</small>
      </div>
      <details ref={advanced} className="lf-generation-advanced">
        <summary>{copy.advanced}</summary>
        <p>{copy.limits}</p>
        <div className="lf-library-fields">
          <div><label>{fields.name}<input name="name" required {...suggestedInput("name")} {...(!review ? inputStatus("name") : {})} /></label>{!review && errorFor("name")}</div>
          <label>{fields.role}<select name="role" defaultValue="background">{roles.map(role => <option value={role} key={role}>{fields[role]}</option>)}</select></label>
          <div><label>{copy.width}<input name="width" type="number" min={1} max={1600} step={1} required {...suggestedInput("width")} {...inputStatus("width")} /></label>{errorFor("width")}</div>
          <div><label>{copy.height}<input name="height" type="number" min={1} max={1600} step={1} required {...suggestedInput("height")} {...inputStatus("height")} /></label>{errorFor("height")}</div>
          <div><label>{fields.category}<input name="category" {...inputStatus("category")} /></label>{errorFor("category")}</div>
          <div><label>{fields.style}<input name="style" {...inputStatus("style")} /></label>{errorFor("style")}</div>
          <div><label>{fields.tags}<input name="tags" {...inputStatus("tags")} /></label>{errorFor("tags")}</div>
          <div><label>{fields.aliases}<input name="aliases" {...inputStatus("aliases")} /></label>{errorFor("aliases")}</div>
        </div>
        <div>
          <label>{fields.description}<textarea name="description" {...inputStatus("description", `${inputId}-description-help`)} /></label>
          <small id={`${inputId}-description-help`}>{copy.descriptionHelp}</small>
          {errorFor("description")}
        </div>
        <div>
          <label>{copy.marks}<input name="marks" {...suggestedInput("marks")} {...inputStatus("marks", `${inputId}-marks-help`)} /></label>
          <small id={`${inputId}-marks-help`}>{copy.labels}</small>
          {errorFor("marks")}
        </div>
        {Object.keys(overrides).length > 0 && <button className="lf-product-button" type="button" onClick={() => {
          setOverrides({});
          setFormProblems(previous => previous.filter(p => !Object.hasOwn(overrides, p.field)));
        }}>{copy.resetSuggestions}</button>}
      </details>
      {refusal && <p role="alert">{copy[refusal]}</p>}
      <button className="lf-product-button lf-product-primary" type="submit">{copy.review}</button>
    </form>
    {(review || operation) && <div ref={reviewRegion} tabIndex={-1} className="lf-generation-review">
      <header className="lf-generation-review-head">
        <p>{review ? copy.reviewTitle : copy.runTitle}</p>
        {review ? <form id={`${inputId}-confirm`} className="lf-generation-review-name" noValidate onSubmit={confirmReview}>
          <label>{fields.name}<input name="name" required {...suggestedInput("name")} {...inputStatus("name")}
            onChange={event => {
              suggestedInput("name").onChange(event);
              setFormProblems([]);
            }} /></label>
          {errorFor("name")}
        </form> : dimensions && <h3>{dimensions.metadata.name}</h3>}
      </header>
      {confirmed && dimensions && <div className="lf-generation-review-grid">
        <div className="lf-generation-review-brief">
          <h4>{copy.brief}</h4>
          <p>{confirmed.brief}</p>
        </div>
        <div className="lf-generation-review-spec">
          <h4>{copy.summary}</h4>
          <dl>
            <div><dt>{copy.destination}</dt><dd>{target}</dd></div>
            <div><dt>{copy.canvas}</dt><dd>{dimensions.width} × {dimensions.height} · {shape}</dd></div>
            <div><dt>{copy.assetType}</dt><dd>{fields[dimensions.metadata.role as keyof typeof fields]}</dd></div>
            <div><dt>{copy.thinkingLabel}</dt><dd>{confirmed.disableThinking ? copy.thinkingDisabled : copy.thinkingDefault}</dd></div>
            {dimensions.anchorNames.length > 0 && <div>
              <dt>{copy.reviewMarks}</dt><dd>{dimensions.anchorNames.join(", ")}</dd>
            </div>}
          </dl>
        </div>
      </div>}
      {metadataRows.length > 0 && <details className="lf-generation-advanced lf-generation-review-spec">
        <summary>{copy.reviewMetadata}</summary>
        <dl>{metadataRows.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
      </details>}
      {review && <footer className="lf-generation-review-footer">
        <p>{copy.consent}</p>
        <div className="lf-generation-review-actions">
          <div className="lf-library-actions">
            <button type="button" className="lf-product-button" onClick={() => editReview(false)}>{copy.back}</button>
            <button type="button" className="lf-product-button" onClick={() => editReview(true)}>{copy.editSettings}</button>
          </div>
          <button type="submit" className="lf-product-button lf-product-primary" form={`${inputId}-confirm`}>{copy.confirm}</button>
        </div>
      </footer>}
      {operation && <footer className="lf-generation-review-footer">
        {view && view !== "refused" && <p className="lf-generation-status" role={view === "unknown" ? "alert" : "status"}>
          {(view === "active" || view === "pending") &&
            <LoaderCircle className="lf-generation-spinner" aria-hidden="true" size={18} />}
          {view === "inactive" && retryExhausted ? copy.exhausted : copy[view]}
        </p>}
        {view === "inactive" && failure && <p className="ed-status">{copy.failures[failure]}</p>}
        {refusal && <p role="alert">{copy[refusal]}</p>}
        <div className="lf-library-actions">
          {current.current && <>
            <button type="button" className="lf-product-button" disabled={checking}
              onClick={() => void recover(operation, false)}>{copy.status}</button>
            <button type="button" className="lf-product-button" disabled={checking}
              onClick={() => void recover(operation, true)}>{copy.cancel}</button>
            {operation.request && !retryExhausted && (view === "inactive" || view === "missing") &&
              <button type="button" className="lf-product-button" disabled={checking || posting}
                onClick={() => void start(operation)}>{copy.retry}</button>}
          </>}
          {canReset && <button type="button" className="lf-product-button" onClick={() => {
            current.current = null; setOperation(null); setView(null); setRefusal(null); setRetryExhausted(false); setFailure(null);
            if (view !== "refused") {
              editableForm.current?.reset();
              setBrief(""); setThinking(true); setOverrides({}); setRecoverId("");
            }
            setFormProblems([]); lock(false);
            requestAnimationFrame(() => briefing.current?.focus());
          }}>{view === "refused" ? copy.back : copy.other}</button>}
        </div>
        <p className="lf-generation-reference">{copy.reference}: <code>{operation.id}</code></p>
      </footer>}
    </div>}
    {!operation && !review && <details className="lf-generation-advanced">
      <summary>{copy.recoverySettings}</summary>
      <form onSubmit={event => {
        event.preventDefault();
        if (!safeId.test(recoverId) || canStart?.() === false) return;
        const op = { id: recoverId };
        current.current = op;
        setOperation(op);
        setRefusal(null);
        void recover(op, false);
      }}>
        <label>{copy.reference}<input value={recoverId} onChange={event => setRecoverId(event.target.value.trim())} maxLength={64} /></label>
        <button type="submit" className="lf-product-button" disabled={!safeId.test(recoverId)}>{copy.recover}</button>
      </form>
    </details>}
  </section>;
}
