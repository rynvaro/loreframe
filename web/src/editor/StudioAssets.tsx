import { useState } from "react";
import { AssetGeneration, AssetUpload, WorkAssetPicker } from "../application/assets";
import type { Navigation } from "../application/navigation";
import type { AssetRole, LibraryAsset, LoreFrameClient } from "../api";
import { useStudioText } from "./studio-copy";

export function StudioAssets({ client, navigation, workId, storyTitle, disabled, onLocked, onSelect, anyImage, canStart }: {
  client: LoreFrameClient;
  navigation?: Navigation;
  workId: string;
  storyTitle: string;
  disabled: boolean;
  anyImage?: boolean;
  canStart?: () => boolean;
  onLocked: (locked: boolean) => void;
  onSelect: (asset: LibraryAsset) => void;
}) {
  const t = useStudioText();
  const [role, setRole] = useState<AssetRole | "all">(anyImage ? "all" : "background");
  const [mode, setMode] = useState<"pick" | "upload" | "generate">("pick");
  const [locked, setLocked] = useState(false);
  const [registered, setRegistered] = useState<LibraryAsset | null>(null);
  const lock = (value: boolean) => { setLocked(value); onLocked(value); };
  const registeredAsset = (asset: LibraryAsset) => {
    setRegistered(asset);
    if (!anyImage && asset.role) setRole(asset.role);
    setMode("pick");
  };

  return <section className="ed-panel">
    <h2>{t("Story assets")}</h2>
    <div className="ed-actions">
      {(["pick", "upload", "generate"] as const).filter(item => navigation || item === "pick").map(item =>
        <button key={item} type="button" className="ed-button" aria-pressed={mode === item}
          disabled={disabled || locked} onClick={() => setMode(item)}>
          {t({ pick: "Browse images", upload: "Upload image", generate: "Generate SVG" }[item])}
        </button>)}
    </div>
    {mode === "pick" && <>
      {registered && <p role="status">{t("Saved to story assets: {name}", { name: registered.name ?? registered.catalogId })}</p>}
      <label>{t("Image role")} <select value={role} disabled={disabled} onChange={e => setRole(e.target.value as AssetRole | "all")}>
        {anyImage && <option value="all">{t("All images")}</option>}
        <option value="background">{t("Background")}</option>
        <option value="object">{t("Object image")}</option>
        <option value="avatar">{t("Avatar")}</option>
      </select></label>
      <WorkAssetPicker client={client} workId={workId} role={role === "all" ? undefined : role} disabled={disabled} onSelect={onSelect} />
    </>}
    {mode === "upload" && navigation && <AssetUpload manageDeparture={false} canStart={canStart} client={client} navigation={navigation} workId={workId}
      onUploaded={registeredAsset} onLocked={lock} />}
    {mode === "generate" && navigation && <AssetGeneration manageDeparture={false} canStart={canStart} client={client} navigation={navigation} workId={workId}
      storyTitle={storyTitle} onUploaded={registeredAsset} onLocked={lock} />}
  </section>;
}
