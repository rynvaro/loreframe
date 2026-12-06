import { useEffect, useRef, useState, type FormEvent } from "react";
import { ApiError, assetLibraryBase, freezeJson, newRequestId, type FrozenRequest, type GenerationStatus,
  type LibraryAsset, type LoreFrameClient } from "../../api";
import type { Navigation } from "../navigation";
import { roles, useAssetCopy } from "./copy";
import { useGenerationCopy } from "./generation-copy";

type Draft = {
  brief: string;
  constraints: {
    width: number; height: number; anchorNames: string[];
    metadata: { name: string; role: string; category?: string; style?: string; description?: string; tags?: string[]; aliases?: string[] };
  };
};
type Operation = { id: string; request?: FrozenRequest };
type View = "active" | "pending" | "inactive" | "unknown" | "missing" | "cancelled" | "invalid" | "unavailable" | "quota" | "conflict";
const safeId = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
const safeAnchor = /^[\p{L}\p{N}][\p{L}\p{N}\p{M}_-]{0,63}$/u;

export function AssetGeneration({ client, navigation, workId, storyTitle, onLocked, onUploaded }: {
  client: LoreFrameClient; navigation: Navigation; workId?: string; storyTitle?: string;
  onLocked: (locked: boolean) => void; onUploaded: (asset: LibraryAsset) => void;
}) {
  const copy = useGenerationCopy();
  const fields = useAssetCopy();
  const [review, setReview] = useState<Draft | null>(null);
  const [operation, setOperation] = useState<Operation | null>(null);
  const [view, setView] = useState<View | null>(null);
  const [posting, setPosting] = useState(false);
  const [checking, setChecking] = useState(false);
  const [recoverId, setRecoverId] = useState("");
  const current = useRef<Operation | null>(null);
  const latest = useRef(0);
  const blocked = useRef(false);
  const generations = `${assetLibraryBase(workId)}/generations`;

  useEffect(() => navigation.register({
    warnOnUnload: () => blocked.current,
    prepare: () => proceed => { if (!blocked.current) proceed(() => !blocked.current); },
  }), [navigation]);

  function lock(value: boolean) {
    blocked.current = value;
    onLocked(value);
  }

  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const raw = (key: string) => String(form.get(key) ?? "");
    const text = (key: string) => raw(key).trim();
    const split = (key: string) => text(key).split(/[,，、]/).map(n => n.trim().normalize("NFC")).filter(Boolean);
    const brief = raw("brief");
    const anchorNames = split("marks");
    if (!brief.trim() || !text("name") || anchorNames.length > 16 || new Set(anchorNames).size !== anchorNames.length ||
      anchorNames.some(x => !safeAnchor.test(x))) {
      setView("invalid");
      return;
    }
    setView(null);
    setReview({ brief, constraints: { width: Number(raw("width")), height: Number(raw("height")),
      anchorNames, metadata: { name: text("name"), role: text("role"), category: text("category"),
        style: text("style"), description: text("description"), tags: split("tags"), aliases: split("aliases") } } });
    lock(true);
  }

  function accept(op: Operation, value: GenerationStatus) {
    if (current.current !== op) return;
    switch (value.outcome.state) {
      case "committed":
        current.current = null;
        lock(false);
        onUploaded(value.outcome.asset);
        break;
      case "cancelled":
        current.current = null;
        setView("cancelled");
        lock(false);
        break;
      case "pending":
        setView(value.outcome.attempt === "active" ? "pending" : "inactive");
        lock(true);
    }
  }

  async function start(op: Operation) {
    if (!op.request || posting || current.current !== op) return;
    const sequence = ++latest.current;
    setView("active");
    setPosting(true);
    lock(true);
    try {
      const status = await client.generateAsset(op.request, workId);
      if (current.current === op && (sequence === latest.current || status.outcome.state !== "pending")) accept(op, status);
    } catch (error) {
      if (sequence !== latest.current || current.current !== op) return;
      const codes: Record<string, View> = {
        generation_unavailable: "unavailable", capacity_exceeded: "quota",
        invalid_input: "invalid", malformed_request: "invalid", asset_operation_conflict: "conflict",
      };
      const recognized = error instanceof ApiError ? codes[error.code] : undefined;
      setView(recognized ?? "unknown");
      if (recognized) {
        // Keep the ID visible for recovery, but a typed refusal need
        // not trap the user on the page.
        lock(false);
      }
    } finally {
      setPosting(false);
    }
  }

  function begin(draft: Draft) {
    if (current.current) return;
    const id = newRequestId();
    const op = { id, request: freezeJson("POST", generations, id, { generationOperationId: id, ...draft }) };
    current.current = op;
    setOperation(op);
    setReview(null);
    void start(op);
  }

  async function recover(op: Operation, cancel: boolean) {
    if (checking || current.current !== op) return;
    const sequence = ++latest.current;
    setChecking(true);
    try {
      const status = cancel ? await client.generateAsset(freezeJson("POST",
        `${generations}/${encodeURIComponent(op.id)}/cancel`, op.id, {}), workId)
        : await client.generationStatus(op.id, workId);
      if (sequence === latest.current) accept(op, status);
    } catch (error) {
      if (sequence !== latest.current || current.current !== op) return;
      if (error instanceof ApiError && error.code === "asset_operation_not_found") {
        setView("missing");
        if (!posting) lock(false);
      } else {
        setView("unknown");
      }
    } finally {
      setChecking(false);
    }
  }

  const canReset = !posting && !checking && view !== "active" && view !== "pending" && view !== "inactive" && view !== "unknown";
  const target = workId ? `${copy.story}${storyTitle ? ` (${storyTitle})` : ""}` : copy.local;
  return <section className="ed-panel lf-asset-form" aria-label={copy.generate}>
    {!operation && <form onSubmit={prepare} hidden={!!review}>
      <p>{copy.destination}: <strong>{target}</strong></p>
      <p>{copy.limits}</p>
      <div className="lf-library-fields">
        <label>{fields.name}<input name="name" maxLength={80} required /></label>
        <label>{fields.role}<select name="role">{roles.map(role => <option value={role} key={role}>{fields[role]}</option>)}</select></label>
        <label>{copy.width}<input name="width" type="number" min={1} max={1600} step={1} defaultValue={640} required /></label>
        <label>{copy.height}<input name="height" type="number" min={1} max={1600} step={1} defaultValue={400} required /></label>
        <label>{fields.category}<input name="category" maxLength={64} /></label>
        <label>{fields.style}<input name="style" maxLength={64} /></label>
        <label>{fields.tags}<input name="tags" maxLength={780} /></label>
        <label>{fields.aliases}<input name="aliases" maxLength={780} /></label>
      </div>
      <label>{fields.description}<textarea name="description" maxLength={400} /></label>
      <label>{copy.marks}<input name="marks" placeholder={copy.labels} maxLength={1040} /></label>
      <label>{copy.brief}<textarea name="brief" maxLength={2000} required rows={4} /></label>
      {view === "invalid" && <p role="alert">{copy.invalid}</p>}
      <button className="lf-product-button lf-product-primary" type="submit">{copy.review}</button>
    </form>}
    {review && <div>
      <h3>{review.constraints.metadata.name} · {review.constraints.width} × {review.constraints.height}</h3>
      <p>{copy.destination}: <strong>{target}</strong></p>
      <p>{fields[review.constraints.metadata.role as keyof typeof fields]}</p>
      <p style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{review.brief}</p>
      {review.constraints.anchorNames.length > 0 && <p>{review.constraints.anchorNames.join(", ")}</p>}
      <p>{copy.consent}</p>
      <div className="lf-library-actions">
        <button type="button" className="lf-product-button lf-product-primary" onClick={() => begin(review)}>{copy.confirm}</button>
        <button type="button" className="lf-product-button" onClick={() => { setReview(null); lock(false); }}>{copy.back}</button>
      </div>
    </div>}
    {operation && <div>
      <p>{copy.reference}: <code>{operation.id}</code></p>
      {view && <p role={view === "unknown" ? "alert" : "status"}>{copy[view]}</p>}
      <div className="lf-library-actions">
        {current.current && <>
          <button type="button" className="lf-product-button" disabled={checking}
            onClick={() => void recover(operation, false)}>{copy.status}</button>
          <button type="button" className="lf-product-button" disabled={checking}
            onClick={() => void recover(operation, true)}>{copy.cancel}</button>
          {operation.request && (view === "inactive" || view === "missing") &&
            <button type="button" className="lf-product-button" disabled={checking || posting}
              onClick={() => void start(operation)}>{copy.retry}</button>}
        </>}
        {canReset && <button type="button" className="lf-product-button" onClick={() => {
          current.current = null; setOperation(null); setView(null); lock(false);
        }}>{copy.other}</button>}
      </div>
    </div>}
    {!operation && !review && <form onSubmit={event => {
      event.preventDefault();
      if (!safeId.test(recoverId)) return;
      const op = { id: recoverId };
      current.current = op;
      setOperation(op);
      void recover(op, false);
    }}>
      <label>{copy.reference}<input value={recoverId} onChange={event => setRecoverId(event.target.value.trim())} maxLength={64} /></label>
      <button type="submit" className="lf-product-button" disabled={!safeId.test(recoverId)}>{copy.recover}</button>
    </form>}
  </section>;
}
