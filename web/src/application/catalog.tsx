import { useEffect, useState } from "react";
import { type AssetSummary, type LoreFrameClient } from "../api";
import { useLocale } from "./locale";

type CatalogState =
  | { kind: "loading" | "error" }
  | { kind: "ready"; items: AssetSummary[] };

export function useBundledCatalog(client: LoreFrameClient) {
  const [state, setState] = useState<CatalogState>({ kind: "loading" });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let current = true;
    void client.listAssets().then(
      page => { if (current) setState({ kind: "ready", items: page.items }); },
      () => { if (current) setState({ kind: "error" }); },
    );
    return () => { current = false; };
  }, [client, attempt]);
  return { state, retry: () => { setState({ kind: "loading" }); setAttempt(value => value + 1); } };
}

export function CatalogStatus({ state, retry }: { state: CatalogState; retry: () => void }) {
  const { copy } = useLocale();
  if (state.kind === "loading") return <p role="status">{copy.loadingAssets}</p>;
  if (state.kind === "error") return <div role="alert" className="ed-panel">
    <p>{copy.catalogFailed}</p>
    <button type="button" className="lf-product-button" onClick={retry}>{copy.retry}</button>
  </div>;
  return null;
}

export function AssetLibrary({ client }: { client: LoreFrameClient }) {
  const { copy } = useLocale();
  const { state, retry } = useBundledCatalog(client);
  return <section className="lf-shelf">
    <h1>{copy.assets}</h1>
    <h2>{copy.systemCatalog}</h2>
    <p>{copy.readOnlyCatalog}</p>
    <CatalogStatus state={state} retry={retry} />
    {state.kind === "ready" && !state.items.length ? <p>{copy.emptyAssets}</p> : null}
    {state.kind === "ready" && state.items.length ? <ul className="lf-story-grid">
      {state.items.map(asset => <li className="lf-shelf-card" key={asset.catalogId}>
        <div className="lf-catalog-preview">
          <img src={`/api/assets/${encodeURIComponent(asset.catalogId)}`}
            alt={asset.description || asset.catalogId} loading="lazy" />
        </div>
        <div className="lf-shelf-card-body">
          <h3>{asset.catalogId}</h3>
          <p>{asset.width} × {asset.height}</p>
        </div>
      </li>)}
    </ul> : null}
  </section>;
}
