import { useEffect, useRef, useState } from "react";
import { ApiError, assetLibraryBase, freezeJson, newRequestId, type FrozenRequest, type LibraryAsset, type LoreFrameClient, type WorkSummary } from "../../api";
import type { Navigation } from "../navigation";
import { useAssetCopy } from "./copy";

export function StoryCollection({ client, value, disabled, onSelect }: {
  client: LoreFrameClient; value: string; disabled: boolean; onSelect: (id: string, title: string) => void;
}) {
  const copy = useAssetCopy();
  const [works, setWorks] = useState<WorkSummary[]>([]);
  const [next, setNext] = useState<string>();
  const [phase, setPhase] = useState<"loading" | "ready" | "error">("loading");
  const [request, setRequest] = useState<{ cursor?: string }>({});
  useEffect(() => {
    let current = true;
    void client.listWorks(20, request.cursor).then(result => {
      if (!current) return;
      setWorks(rows => request.cursor ? [...rows, ...result.items.filter(item => !rows.some(row => row.workId === item.workId))] : result.items);
      setNext(result.nextCursor);
      setPhase("ready");
    }, () => {
      if (current) setPhase("error");
    });
    return () => { current = false; };
  }, [client, request]);

  return <div className="lf-library-fields">
    <label>{copy.chooseStory}<select value={value} disabled={disabled || !works.length} onChange={e => onSelect(e.target.value, e.target.selectedOptions[0]?.text ?? "")}>
      <option value="">{copy.chooseStoryFirst}</option>
      {works.map(work => <option key={work.workId} value={work.workId}>{work.title}</option>)}
    </select></label>
    {phase === "loading" && <p role="status">{copy.loadingImage}</p>}
    {phase === "ready" && !works.length && <p>{copy.emptyStories}</p>}
    {phase === "error" && <div role="alert">
      <p>{copy.failed}</p>
      <button type="button" disabled={disabled} className="lf-product-button" onClick={() => {
        setPhase("loading"); setRequest({ ...request });
      }}>{copy.retry}</button>
    </div>}
    {next && <button type="button" disabled={disabled || phase !== "ready"} className="lf-product-button" onClick={() => {
      setPhase("loading"); setRequest({ cursor: next });
    }}>{copy.moreStories}</button>}
  </div>;
}

export function ShareStoryAsset({ client, navigation, workId, asset, onLocked, onShared }: {
  client: LoreFrameClient; navigation: Navigation; workId: string; asset: LibraryAsset;
  onLocked: (locked: boolean) => void; onShared: (item: LibraryAsset) => void;
}) {
  const copy = useAssetCopy();
  const [phase, setPhase] = useState<"idle" | "confirm" | "pending" | "unknown" | "error">("idle");
  const request = useRef<FrozenRequest | null>(null);
  const active = useRef(false);
  useEffect(() => navigation.register({
    warnOnUnload: () => request.current !== null,
    prepare: () => proceed => { if (!request.current) proceed(() => request.current === null); },
  }), [navigation]);

  async function submit() {
    if (active.current) return;
    const wasUnknown = request.current !== null;
    if (!request.current) {
      const requestId = newRequestId();
      const url = `${assetLibraryBase(workId)}/items/${encodeURIComponent(asset.catalogId)}/share`;
      request.current = freezeJson("POST", url, requestId, { requestId });
    }
    active.current = true;
    setPhase("pending");
    onLocked(true);
    try {
      const { asset: shared } = await client.shareAsset(request.current, asset.catalogId);
      request.current = null;
      onLocked(false);
      onShared(shared);
    } catch (error) {
      const known = error instanceof ApiError && (
        error.code === "asset_operation_conflict" ||
        (!wasUnknown && [400, 403, 404, 409].includes(error.status) && error.code !== "unknown_error")
      );
      if (known) {
        request.current = null;
        onLocked(false);
        setPhase("error");
      } else setPhase("unknown");
    } finally {
      active.current = false;
    }
  }

  return <div>
    {(phase === "idle" || phase === "error") &&
      <button type="button" className="lf-product-button" onClick={() => setPhase("confirm")}>{copy.share}</button>}
    {phase === "error" && <p role="alert">{copy.shareFailed}</p>}
    {phase === "confirm" && <div>
      <p>{copy.shareExplainer}</p>
      <div className="lf-library-actions">
        <button type="button" className="lf-product-button lf-product-primary" onClick={() => void submit()}>{copy.confirmShare}</button>
        <button type="button" className="lf-product-button" onClick={() => setPhase("idle")}>{copy.cancelShare}</button>
      </div>
    </div>}
    {phase === "pending" && <p role="status">{copy.sharing}</p>}
    {phase === "unknown" && <div role="alert">
      <p>{copy.shareUnknown}</p>
      <button type="button" className="lf-product-button" onClick={() => void submit()}>{copy.retryShare}</button>
    </div>}
  </div>;
}
