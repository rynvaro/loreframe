import * as Popover from "@radix-ui/react-popover";
import { ChevronDown, ImagePlus, Plus, Sparkles } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { ApiError, type AssetRole, type LibraryAsset, type GlobalLibraryQuery, type LibraryCollection, type LibraryPage, type LoreFrameClient } from "../../api";
import type { Navigation } from "../navigation";
import { useLocale } from "../locale";
import { AssetCard } from "./card";
import { MarkedImage } from "./annotation";
import { roles, useAssetCopy } from "./copy";
import { AssetUpload } from "./upload";
import { AssetGeneration } from "./generation";
import { useGenerationCopy } from "./generation-copy";
import { ShareStoryAsset, StoryCollection } from "./story";

function AssetDetails({ client, navigation, catalogId, workId, locked, onLocked, onClose, onShared }: {
  client: LoreFrameClient; navigation: Navigation; catalogId: string; workId?: string; locked: boolean;
  onLocked: (locked: boolean) => void; onClose: () => void; onShared: (item: LibraryAsset) => void;
}) {
  const copy = useAssetCopy();
  const [detail, setDetail] = useState<LibraryAsset | null>(null);
  const [failed, setFailed] = useState(false);
  const [imageFailed, setImageFailed] = useState(false);
  const [imageAttempt, setImageAttempt] = useState(0);
  const [copied, setCopied] = useState<null | boolean>(null);
  const [retry, setRetry] = useState(0);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus(); }, []);
  useEffect(() => {
    let active = true;
    void client.libraryAsset(catalogId, workId).then(
      item => { if (active) setDetail(item); },
      () => { if (active) setFailed(true); },
    );
    return () => { active = false; };
  }, [client, catalogId, workId, retry]);
  return <section className="ed-panel lf-asset-detail" aria-labelledby="lf-asset-detail-title">
    <div className="lf-library-actions">
      <h2 id="lf-asset-detail-title" tabIndex={-1} ref={heading}>{detail?.name || catalogId}</h2>
      <button className="lf-product-button" disabled={locked} onClick={onClose}>{copy.close}</button>
    </div>
    {failed ? <div role="alert">
      <p>{copy.failed}</p>
      <button className="lf-product-button" disabled={locked} onClick={() => { setFailed(false); setRetry(x => x + 1); }}>{copy.retry}</button>
    </div> : !detail ? <p role="status">{copy.loadingImage}</p> : <>
      {imageFailed ? <div role="alert">
        <p>{copy.imageFailed}</p>
        <button className="lf-product-button" onClick={() => {
          setImageFailed(false); setImageAttempt(n => n + 1);
        }}>{copy.retry}</button>
      </div> : <MarkedImage key={imageAttempt} src={detail.imageUrl} alt={detail.description || detail.name || catalogId}
        marks={Object.entries(detail.anchors).map(([name, rect]) => ({ name, rect }))}
        onError={() => setImageFailed(true)} />}
      {detail.description && <p>{detail.description}</p>}
      <p>{detail.width} × {detail.height}</p>
      {detail.tags.length > 0 && <p>{detail.tags.join(" · ")}</p>}
      {Object.keys(detail.anchors).length > 0
        ? <ul aria-label={copy.marks}>{Object.keys(detail.anchors).map(name => <li key={name}>{name}</li>)}</ul>
        : <p>{copy.noMarks}</p>}
      <div className="lf-library-actions">
        <code>{catalogId}</code>
        <button className="lf-product-button" onClick={async () => {
          try { await navigator.clipboard.writeText(catalogId); setCopied(true); } catch { setCopied(false); }
        }}>{copy.copyId}</button>
      </div>
      {copied !== null && <p role="status">{copied ? copy.copied : copy.copyFailed}</p>}
    </>}
    {workId && detail?.scope.kind === "story" && detail.scope.workId === workId &&
      <ShareStoryAsset client={client} navigation={navigation} workId={workId} asset={detail}
        onLocked={onLocked} onShared={onShared} />}
  </section>;
}

export function AssetLibrary({ client, navigation }: { client: LoreFrameClient; navigation: Navigation }) {
  const copy = useAssetCopy();
  const generationCopy = useGenerationCopy();
  const { copy: appCopy } = useLocale();
  const [query, setQuery] = useState<Omit<GlobalLibraryQuery, "collection" | "workId"> & { collection: LibraryCollection; workId?: string }>({ collection: "system" });
  const [page, setPage] = useState<LibraryPage | null>(null);
  const [phase, setPhase] = useState<"loading" | "ready" | "error">("loading");
  const [refresh, setRefresh] = useState(0);
  const [upload, setUpload] = useState(false);
  const [generation, setGeneration] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [generated, setGenerated] = useState(false);
  const [storyTitle, setStoryTitle] = useState("");
  const [locked, setLocked] = useState(false);
  const [activeId, setActiveId] = useState<string | null>(null);
  const [notice, setNotice] = useState<"uploaded" | "uploadedStory" | "sharedDone" | null>(null);
  const story = query.collection === "story";
  const workId = story ? query.workId : undefined;
  const hasCollection = !story || !!workId;
  const detailTrigger = useRef<HTMLElement | null>(null);
  const collectionTrigger = useRef<HTMLButtonElement>(null);
  const addTrigger = useRef<HTMLButtonElement>(null);
  const toolRegion = useRef<HTMLDivElement>(null);
  const focusTool = useRef(false);

  function openAssetTool(mode: "upload" | "generate") {
    if (locked) return;
    focusTool.current = true;
    setAddOpen(false);
    setActiveId(null);
    setNotice(null);
    setGenerated(false);
    setUpload(mode === "upload");
    setGeneration(mode === "generate");
  }

  function closeAssetTool() {
    if (locked) return;
    setUpload(false);
    setGeneration(false);
    addTrigger.current?.focus();
  }

  useEffect(() => {
    if (query.collection === "story" && !workId) return;
    let active = true;
    void client.searchLibrary(workId
      ? { ...query, collection: "story", workId }
      : { ...query, collection: query.collection === "shared" ? "shared" : "system", workId: undefined }).then(next => {
      if (!active) return;
      setPage(prev => query.cursor && prev ? { ...next, items: [...prev.items, ...next.items] } : next);
      setPhase("ready");
    }, error => {
      if (!active) return;
      if (error instanceof ApiError && error.code === "asset_cursor_invalid" && query.cursor) {
        setPage(null);
        setPhase("loading");
        setQuery(prev => ({ ...prev, cursor: undefined }));
      } else setPhase("error");
    });
    return () => { active = false; };
  }, [client, query, refresh, workId]);

  function change(fields: Partial<typeof query>) {
    setPage(null);
    setPhase("loading");
    setQuery(prev => ({ ...prev, ...fields, cursor: undefined }));
  }
  function selectCollection(collection: LibraryCollection) {
    setAddOpen(false);
    setActiveId(null);
    setUpload(false);
    setGeneration(false);
    setGenerated(false);
    setNotice(null);
    change({ collection, workId: undefined, q: "", role: undefined, category: undefined, style: undefined });
  }

  return <section className="lf-shelf lf-dynamic-library">
    <h1>{appCopy.assets}</h1>
    <div className="lf-library-actions" role="group" aria-label={copy.collections}>
      {(["system", "shared", "story"] as const).map(collection => <button key={collection} type="button"
        ref={collection === query.collection ? collectionTrigger : undefined}
        disabled={locked} className="lf-product-button" aria-pressed={collection === query.collection}
        onClick={() => { if (collection !== query.collection) selectCollection(collection); }}>{copy[collection]}</button>)}
    </div>
    <div className="lf-library-section-head">
      <div>
        <h2>{copy[query.collection]}</h2>
        <p>{story ? copy.storyHelp : query.collection === "system" ? copy.systemHelp : copy.sharedHelp}</p>
      </div>
      {(query.collection === "shared" || workId) && <Popover.Root open={addOpen && !locked} onOpenChange={setAddOpen}>
        <Popover.Trigger asChild>
          <button ref={addTrigger} type="button" disabled={locked} className="lf-product-button lf-product-primary lf-asset-add-trigger">
            <Plus size={17} aria-hidden="true" /> {copy.addAsset} <ChevronDown size={15} aria-hidden="true" />
          </button>
        </Popover.Trigger>
        <Popover.Portal>
          <Popover.Content className="lf-asset-add-popover" align="end" sideOffset={6} aria-label={copy.addAsset}
            onCloseAutoFocus={event => {
              if (!focusTool.current) return;
              focusTool.current = false;
              event.preventDefault();
              requestAnimationFrame(() => {
                (toolRegion.current?.querySelector<HTMLElement>("form :is(textarea, input):not([disabled])") ?? addTrigger.current)?.focus();
              });
            }}>
            <button className="lf-product-button" type="button" onClick={() => openAssetTool("upload")}>
              <ImagePlus size={18} aria-hidden="true" /> {copy.upload}
            </button>
            <button className="lf-product-button" type="button" onClick={() => openAssetTool("generate")}>
              <Sparkles size={18} aria-hidden="true" /> {generationCopy.generateAI}
            </button>
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>}
    </div>
    {story && <StoryCollection client={client} disabled={locked} value={workId ?? ""} onSelect={(id, title) => {
      setAddOpen(false);
      setStoryTitle(title);
      setGeneration(false);
      setGenerated(false);
      setActiveId(null);
      setNotice(null);
      setUpload(false);
      change({ workId: id || undefined, q: "", role: undefined, category: undefined, style: undefined });
    }} />}
    {hasCollection && <div className="lf-library-fields">
      <label>{copy.search}<input type="search" value={query.q ?? ""} maxLength={160}
        onChange={event => change({ q: event.target.value })} /></label>
      <label>{copy.role}<select value={query.role ?? ""} onChange={event => change({ role: event.target.value as AssetRole || undefined })}>
        <option value="">{copy.all}</option>
        {roles.map(role => <option key={role} value={role}>{copy[role]}</option>)}
      </select></label>
      {(["category", "style"] as const).map(key => {
        const options = page?.facets[key === "category" ? "categories" : "styles"] ?? [];
        const selected = query[key];
        return <label key={key}>{copy[key]}<select value={selected ?? ""}
          onChange={event => change({ [key]: event.target.value || undefined })}>
          <option value="">{copy.all}</option>
          {selected && !options.some(row => row.value === selected) && <option value={selected}>{selected}</option>}
          {options.map(row => <option value={row.value} key={row.value}>{row.value} ({row.count})</option>)}
        </select></label>;
      })}
    </div>}
    {(upload || generation) && <div ref={toolRegion} className="lf-library-tool">
      {!locked && <div className="lf-library-tool-actions">
        <button type="button" className="lf-product-button" onClick={closeAssetTool}>
          {upload ? copy.hideUpload : generationCopy.hide}
        </button>
      </div>}
      {upload && <AssetUpload client={client} navigation={navigation} workId={workId} onLocked={setLocked} onUploaded={asset => {
        setUpload(false);
        const owningStory = asset.scope.kind === "story" ? asset.scope.workId : undefined;
        change({ collection: owningStory ? "story" : "shared", workId: owningStory, q: "", role: undefined, category: undefined, style: undefined });
        detailTrigger.current = collectionTrigger.current;
        setActiveId(asset.catalogId);
        setNotice(owningStory ? "uploadedStory" : "uploaded");
      }} />}
      {generation && <AssetGeneration client={client} navigation={navigation} workId={workId} storyTitle={storyTitle}
        onLocked={setLocked} onUploaded={asset => {
          setGeneration(false);
          const owningStory = asset.scope.kind === "story" ? asset.scope.workId : undefined;
          change({ collection: owningStory ? "story" : "shared", workId: owningStory, q: "", role: undefined, category: undefined, style: undefined });
          detailTrigger.current = collectionTrigger.current;
          setActiveId(asset.catalogId);
          setGenerated(true);
        }} />}
    </div>}
    {generated && <p role="status">{generationCopy.recovered}</p>}
    {notice && <p role="status">{copy[notice]}</p>}
    {activeId && <AssetDetails key={`${workId ?? "global"}:${activeId}`} client={client} navigation={navigation}
      catalogId={activeId} workId={workId} locked={locked} onLocked={setLocked}
      onClose={() => { setActiveId(null); (detailTrigger.current?.isConnected ? detailTrigger.current : collectionTrigger.current)?.focus(); }}
      onShared={asset => {
        change({ collection: "shared", workId: undefined, q: "", role: undefined, category: undefined, style: undefined });
        setActiveId(asset.catalogId);
        setNotice("sharedDone");
      }} />}
    {!hasCollection ? <p>{copy.chooseStoryFirst}</p> : <>
    {phase === "loading" && <p role="status">{appCopy.loadingAssets}</p>}
    {phase === "error" && <div role="alert">
      <p>{copy.failed}</p>
      <button className="lf-product-button" onClick={() => { setPhase("loading"); setRefresh(x => x + 1); }}>{copy.retry}</button>
    </div>}
    {phase === "ready" && page?.items.length === 0 && <p>{copy.empty}</p>}
    {page && page.items.length > 0 && <ul className="lf-story-grid">{page.items.map(item =>
      <AssetCard key={item.catalogId} item={item} disabled={locked || upload || generation} onSelect={trigger => {
        detailTrigger.current = trigger;
        setActiveId(item.catalogId);
      }} />
    )}</ul>}
    {page?.nextCursor && <button className="lf-product-button" disabled={phase !== "ready"}
      onClick={() => { setPhase("loading"); setQuery(prev => ({ ...prev, cursor: page.nextCursor })); }}>{copy.loadMore}</button>}
    </>}
  </section>;
}
