import type { LibraryCard } from "../../api";

export function AssetCard({ item, disabled = false, onSelect }: { item: LibraryCard; disabled?: boolean; onSelect: (trigger: HTMLButtonElement) => void }) {
  return <li className="lf-shelf-card">
    <div className="lf-catalog-preview">
      <img src={item.imageUrl} alt={item.description || ""} loading="lazy" />
    </div>
    <div className="lf-shelf-card-body">
      <h3><button type="button" className="lf-product-button" disabled={disabled} onClick={event => onSelect(event.currentTarget)}>
        {item.name || item.catalogId}
      </button></h3>
      <p>{[item.category, item.style, `${item.width} × ${item.height}`].filter(Boolean).join(" · ")}</p>
    </div>
  </li>;
}
