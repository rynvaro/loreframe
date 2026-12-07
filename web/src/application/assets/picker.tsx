import { useEffect, useState } from "react";
import { ApiError, workAssetImageURL, type AssetRole, type CreatorMessageResponse, type LibraryAsset, type LibraryQuery, type WorkLibraryQuery, type LibraryPage, type LoreFrameClient } from "../../api";
import { AssetCard } from "./card";
import { MarkedImage } from "./annotation";
import { useAssetCopy } from "./copy";

type WorkAssetPickerProps = {
  client: LoreFrameClient;
  workId?: string;
  role?: AssetRole;
  disabled?: boolean;
  onSelect: (item: LibraryAsset) => void;
};

// Work pickers receive their host work explicitly. A pre-work picker
// can browse only System/Shared and never creates a placeholder work.
export function WorkAssetPicker(props: WorkAssetPickerProps) {
  return <Picker key={`${props.workId ?? "pre-work"}:${props.role}`} {...props} />;
}

function Picker({ client, workId, role, disabled, onSelect }: WorkAssetPickerProps) {
  const copy = useAssetCopy();
  const collections = workId ? (["available", "story", "shared", "system"] as const) : (["system", "shared"] as const);
  const [filters, setFilters] = useState<Omit<WorkLibraryQuery, "workId">>({
    role, collection: workId ? "available" : "system",
  });
  const [page, setPage] = useState<LibraryPage | null>(null);
  const [status, setStatus] = useState<"loading" | "ready" | "failed" | "stale">("loading");
  const [refresh, setRefresh] = useState(0);
  const [candidate, setCandidate] = useState<string | null>(null);

  useEffect(() => {
    let current = true;
    const query: LibraryQuery = workId
      ? { ...filters, workId }
      : { ...filters, collection: filters.collection === "shared" ? "shared" : "system" };
    void client.searchLibrary(query).then(result => {
      if (!current) return;
      setPage(old => (query.cursor && old ? { ...result, items: [...old.items, ...result.items] } : result));
      setStatus("ready");
    }, error => {
      if (current) setStatus(error instanceof ApiError && error.code === "asset_cursor_invalid" ? "stale" : "failed");
    });
    return () => { current = false; };
  }, [client, filters, refresh, workId]);

  function change(patch: Partial<typeof filters>) {
    setStatus("loading");
    setPage(null);
    setCandidate(null);
    setFilters(now => ({ ...now, ...patch, cursor: undefined }));
  }

  return <section aria-label={copy.picker} className="lf-shelf lf-dynamic-library">
    <h3>{copy.picker}</h3>
    <div className="lf-library-actions">
      {collections.map(collection => <button type="button" key={collection}
        className="lf-product-button" aria-pressed={filters.collection === collection} disabled={disabled}
        onClick={() => { if (collection !== filters.collection) change({ collection, q: undefined, category: undefined, style: undefined }); }}>{copy[collection]}</button>)}
    </div>
    <p>{copy.pickerPrompt}</p>
    <div className="lf-library-fields">
      <label>{copy.search}<input type="search" maxLength={160} value={filters.q ?? ""} disabled={disabled}
        onChange={e => change({ q: e.target.value })} /></label>
      {(["category", "style"] as const).map(key => {
        const options = page?.facets[key === "category" ? "categories" : "styles"] ?? [];
        const selected = filters[key];
        return <label key={key}>{copy[key]}<select value={selected ?? ""} disabled={disabled}
          onChange={e => change({ [key]: e.target.value || undefined })}>
          <option value="">{copy.all}</option>
          {selected && !options.some(f => f.value === selected) && <option value={selected}>{selected}</option>}
          {options.map(f => <option key={f.value} value={f.value}>{f.value} ({f.count})</option>)}
        </select></label>;
      })}
    </div>
    {status === "loading" && <p role="status">{copy.loadingImage}</p>}
    {(status === "failed" || status === "stale") && <div role="alert">
      <p>{copy.failed}</p>
      <button type="button" className="lf-product-button" disabled={disabled} onClick={() => {
        if (status === "stale") change({});
        else { setStatus("loading"); setRefresh(n => n + 1); }
      }}>{copy.retry}</button>
    </div>}
    {status === "ready" && page?.items.length === 0 && <p>{copy.empty}</p>}
    {page && page.items.length > 0 && <ul className="lf-story-grid">
      {page.items.map(item => <AssetCard key={item.catalogId} item={item} disabled={disabled}
        onSelect={() => setCandidate(item.catalogId)} />)}
    </ul>}
    {page?.nextCursor && <button type="button" className="lf-product-button" disabled={disabled || status !== "ready"}
      onClick={() => { setStatus("loading"); setFilters(now => ({ ...now, cursor: page.nextCursor })); }}>{copy.loadMore}</button>}
    {candidate && <PickerPreview key={candidate} client={client} workId={workId} catalogId={candidate}
      role={role} disabled={disabled} onSelect={onSelect} />}
  </section>;
}

function PickerPreview({ client, workId, catalogId, role, disabled, onSelect }: WorkAssetPickerProps & { catalogId: string }) {
  const copy = useAssetCopy();
  const [asset, setAsset] = useState<LibraryAsset | null>(null);
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    let current = true;
    void client.libraryAsset(catalogId, workId).then(result => {
      if (!current) return;
      if (result.catalogId !== catalogId || (role !== undefined && result.role !== role) ||
          (result.scope.kind === "story" && result.scope.workId !== workId)) setFailed(true);
      else setAsset(result);
    }, () => { if (current) setFailed(true); });
    return () => { current = false; };
  }, [client, catalogId, role, workId, retry]);

  return <section aria-label={asset?.name || copy.picker} className="ed-panel lf-asset-detail">
    {failed ? <div role="alert"><p>{copy.imageFailed}</p>
      <button type="button" className="lf-product-button" disabled={disabled} onClick={() => {
        setAsset(null); setFailed(false); setRetry(n => n + 1);
      }}>{copy.retry}</button>
    </div> : asset ? <>
      <MarkedImage src={asset.imageUrl} alt={asset.name || asset.catalogId}
        marks={Object.entries(asset.anchors).map(([name, rect]) => ({ name, rect }))}
        onError={() => setFailed(true)} />
      <p>{asset.width} × {asset.height}</p>
      <button type="button" className="lf-product-button lf-product-primary" disabled={disabled}
        onClick={() => onSelect(asset)}>{copy.pick}</button>
    </> : <p role="status">{copy.loadingImage}</p>}
  </section>;
}

// The component displays only server-supplied answer cards. Clicking
// calls the host; it neither sends an ordinary turn nor edits a work.
export function CreatorAssetChoiceCards({ answer, workId, sessionId, disabled, onChoose }: {
  answer: CreatorMessageResponse; workId: string; sessionId: string; disabled?: boolean;
  onChoose: (catalogId: string) => void;
}) {
  const copy = useAssetCopy();
  if (answer.outcome !== "answer" || answer.runStatus !== "completed" || answer.runRef.sessionId !== sessionId ||
    !answer.assetChoices?.length) return null;
  const cards = answer.assetChoices.filter(choice => /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(choice.catalogId));
  return cards.length > 0 ? <section aria-label={copy.choices} className="lf-shelf">
    <h3>{copy.choices}</h3>
    <ul className="lf-story-grid">
      {cards.map((choice, index) => {
        const disambiguator = cards.some((other, i) => i !== index && other.name === choice.name) ? ` (${index + 1})` : "";
        return <li className="lf-shelf-card" key={choice.catalogId}>
          <div className="lf-catalog-preview">
            <img src={workAssetImageURL(workId, choice.catalogId)} alt="" loading="lazy" />
          </div>
          <div className="lf-shelf-card-body">
            <h4>{choice.name}</h4>
            {choice.style && <p>{choice.style}</p>}
            <button type="button" disabled={disabled} className="lf-product-button"
              aria-label={`${copy.pick}: ${choice.name}${disambiguator}`}
              onClick={() => onChoose(choice.catalogId)}>{copy.pick}{disambiguator}</button>
          </div>
        </li>;
      })}
    </ul>
  </section> : null;
}
