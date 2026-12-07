import { useEffect, useRef, useState, type FormEvent } from "react";
import { ApiError, newRequestId, type AssetRole, type FrozenAssetUpload, type LibraryAsset, type LoreFrameClient } from "../../api";
import type { Navigation } from "../navigation";
import { AnnotationFields, validMark, type Mark } from "./annotation";
import { roles, useAssetCopy } from "./copy";

type Failure = "invalidBox" | "rejected" | "size" | "quota" | "conflict" | "unsupported";

export function AssetUpload({ client, navigation, workId, onUploaded, onLocked, manageDeparture = true, canStart }: {
  client: LoreFrameClient; navigation: Navigation; workId?: string;
  onUploaded: (asset: LibraryAsset) => void; onLocked: (locked: boolean) => void;
  manageDeparture?: boolean; canStart?: () => boolean;
}) {
  const copy = useAssetCopy();
  const [file, setFile] = useState<File | null>(null);
  const [src, setSrc] = useState("");
  const [imageError, setImageError] = useState(false);
  const [marks, setMarks] = useState<Mark[]>([]);
  const [state, setState] = useState<"idle" | "pending" | "unknown">("idle");
  const [issue, setIssue] = useState<Failure | null>(null);
  const frozen = useRef<FrozenAssetUpload | null>(null);
  const sending = useRef(false);

  useEffect(() => {
    if (!file) { setSrc(""); return; }
    const url = URL.createObjectURL(file);
    setSrc(url);
    return () => URL.revokeObjectURL(url);
  }, [file]);
  useEffect(() => manageDeparture ? navigation.register({
    warnOnUnload: () => frozen.current !== null,
    prepare: () => proceed => { if (!frozen.current) proceed(() => frozen.current === null); },
  }) : undefined, [navigation, manageDeparture]);

  async function submit(upload: FrozenAssetUpload) {
    if (sending.current) return;
    sending.current = true;
    const wasUnknown = frozen.current !== null;
    frozen.current = upload;
    onLocked(true);
    setState("pending");
    setIssue(null);
    try {
      const { asset } = await client.uploadAsset(upload);
      frozen.current = null;
      setState("idle");
      onLocked(false);
      onUploaded(asset);
    } catch (error) {
      const typed: Partial<Record<string, Failure>> = {
        invalid_input: "rejected", malformed_request: "rejected", request_too_large: "size",
        capacity_exceeded: "quota", asset_operation_conflict: "conflict", unsupported_media_type: "unsupported",
        forbidden: "rejected",
      };
      const known = error instanceof ApiError ? typed[error.code] : undefined;
      if (known && (!wasUnknown || known === "conflict")) {
        frozen.current = null;
        setIssue(known);
        setState("idle");
        onLocked(false);
      } else {
        setState("unknown");
      }
    } finally {
      sending.current = false;
    }
  }

  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (canStart?.() === false) return;
    if (!file || frozen.current || imageError) return;
    if (file.size > 8 * 1024 * 1024) { setIssue("size"); return; }
    const entries = marks.map(({ name, rect }) => [name.trim().normalize("NFC"), rect] as const);
    if (new Set(entries.map(([name]) => name)).size !== entries.length ||
      entries.some(([name, rect]) => !/^[\p{L}\p{N}][\p{L}\p{N}\p{M}_-]{0,63}$/u.test(name) || !validMark(rect))) {
      setIssue("invalidBox");
      return;
    }
    const form = new FormData(event.currentTarget);
    const text = (key: string) => String(form.get(key) ?? "").trim();
    const words = (key: string) => text(key).split(/[,，]/).map(tag => tag.trim()).filter(Boolean);
    const metadata = JSON.stringify({
      name: text("name"), role: text("role") as AssetRole, category: text("category"),
      style: text("style"), description: text("description"), tags: words("tags"), aliases: words("aliases"),
      anchors: Object.fromEntries(entries),
    });
    void submit(Object.freeze({ requestId: newRequestId(), metadata, file, workId }));
  }

  return <form className="ed-panel lf-asset-form" onSubmit={prepare}>
    <fieldset disabled={state !== "idle"}>
      <legend>{copy.upload}</legend>
      <label>{copy.file}<input name="image" type="file" accept="image/png,image/jpeg" required onChange={event => {
        const next = event.target.files?.[0] ?? null;
        setImageError(false);
        setMarks([]);
        setIssue(next && next.size > 8 * 1024 * 1024 ? "size" : null);
        setFile(next && next.size <= 8 * 1024 * 1024 ? next : null);
      }} /></label>
      <p>{copy.limits}</p>
      <div className="lf-library-fields">
        <label>{copy.name}<input name="name" required maxLength={80} /></label>
        <label>{copy.role}<select name="role">{roles.map(role => <option value={role} key={role}>{copy[role]}</option>)}</select></label>
        <label>{copy.category}<input name="category" maxLength={64} /></label>
        <label>{copy.style}<input name="style" maxLength={64} /></label>
        <label>{copy.tags}<input name="tags" maxLength={780} /></label>
        <label>{copy.aliases}<input name="aliases" maxLength={780} /></label>
      </div>
      <label>{copy.description}<textarea name="description" maxLength={400} /></label>
      {file && src && <AnnotationFields key={src} src={src} marks={marks} onChange={setMarks}
        onImageError={() => setImageError(true)} disabled={state !== "idle"} />}
      {imageError && <p role="alert">{copy.imageFailed}</p>}
      <button className="lf-product-button lf-product-primary" disabled={!file || imageError}>{copy.upload}</button>
    </fieldset>
    {issue && <p role="alert">{copy[issue]}</p>}
    {state === "pending" && <p role="status">{copy.uploading}</p>}
    {state === "unknown" && <div role="alert">
      <p>{copy.pending}</p>
      <button type="button" className="lf-product-button" onClick={() => {
        if (frozen.current) void submit(frozen.current);
      }}>{copy.retryUpload}</button>
    </div>}
  </form>;
}
