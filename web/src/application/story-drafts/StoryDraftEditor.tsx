import { BookOpen, Feather, Sparkles } from "lucide-react";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { type LoreFrameClient, type StoryDraftContent } from "../../api";
import { WorkAssetPicker } from "../assets/picker";
import { RouteLink } from "../chrome";
import { studioWorkPath, type Navigation } from "../navigation";
import { createStoryDraftController } from "./controller";
import { useDraftCopy, type DraftCopy } from "./copy";
import { WorldbookFields, type WorldbookEditor } from "./WorldbookFields";
import { ResumeStoryCreation } from "./ResumeStoryCreation";
import "./story-drafts.css";

type Props = { client: LoreFrameClient; navigation: Navigation };

function errorMessage(t: DraftCopy, code: string, field?: string) {
  if (field?.includes("initialWorldbook") && code === "invalid_input") return t.incomplete;
  switch (code) {
    case "draft_model_unavailable": return t.offline;
    case "draft_generation_busy": return t.generationBusy;
    case "context_too_large": return t.tooLarge;
    case "capacity_exceeded": return t.capacity;
    case "draft_version_conflict": case "draft_not_active": return t.conflict;
    case "invalid_input": case "malformed_request": return t.invalid;
    case "transport": return t.unknown;
    default: return t.failed;
  }
}

export function StoryDraftEditor({ client, navigation, draftId }: Props & { draftId?: string }) {
  const t = useDraftCopy();
  const [draft] = useState(() => createStoryDraftController(client, draftId, navigation.bindStoryCreation()));
  const state = useSyncExternalStore(draft.subscribe, draft.getSnapshot);
  const [mode, setMode] = useState<"ai" | "manual">("ai");
  const [include, setInclude] = useState(false);
  const [picker, showPicker] = useState(false);
  const [departure, setDeparture] = useState(false);
  const worldbook = useRef<WorldbookEditor>(null);
  const [loreEpoch, setLoreEpoch] = useState(0);
  const commitTriggers = () => worldbook.current?.commit() ?? true;
  useEffect(draft.attach, [draft]);
  useEffect(() => navigation.register({
    warnOnUnload: () => draft.busyForDeparture() || draft.warnings(),
    prepare: () => (proceed, isCurrent) => {
      if (draft.busyForDeparture()) { setDeparture(true); return; }
      const checked = draft.getSnapshot();
      const warned = draft.warnings();
      if (warned && !window.confirm(t.leave)) return;
      if (isCurrent()) proceed(() => !draft.busyForDeparture() &&
        (warned ? draft.getSnapshot() === checked : !draft.warnings()));
    },
  }), [draft, navigation, t]);
  useEffect(() => {
    if (!state.busy) setDeparture(false);
  }, [state.busy]);
  const base = state.saved;
  const content = state.content;
  const g = state.generation;
  const active = base?.state === "active" || (!draftId && !base);
  const disabled = !!state.busy || state.cancelling || !!state.unknown;
  const mayWrite = active && !disabled && !state.conflict && !state.needsRead;
  const complete = [content.title, content.characterName, content.characterPersona, content.opening]
    .every(value => value.trim().length > 0);
  const edit = (change: Partial<StoryDraftContent>) => draft.edit({ ...draft.getSnapshot().content, ...change });
  const rows = content.initialWorldbook ?? [];
  const mayGenerate = mayWrite && !g?.resumeIntent && !!content.brief.trim();
  const fieldIs = (field: string) => state.field === field || state.field === `content.${field}`;
  async function end(action: "confirm" | "discard") {
    if (action === "confirm" && !commitTriggers()) return;
    if (action === "discard" && !window.confirm(t.discardConfirm)) return;
    await draft.end(action);
    const result = draft.getSnapshot().saved;
    if (result?.state === "converted" && result.workId) navigation.navigate(studioWorkPath(result.workId));
    if (result?.state === "discarded") navigation.navigate("/studio");
  }
  function resumeGeneration() {
    if (g?.resumeIntent?.includeInitialWorldbook && rows.length && !window.confirm(t.replaceWorlds)) return;
    if (commitTriggers()) void draft.resume();
  }
  function generate() {
    if (!mayGenerate) return;
    if ((content.title.trim() || content.characterName.trim() || content.characterPersona.trim() || content.opening.trim() || content.avatarCatalogId)
        && !window.confirm(t.replaceFields)) return;
    if (include && rows.length > 0 && !window.confirm(t.replaceWorlds)) return;
    if (commitTriggers()) void draft.generate(include);
  }

  return <div className="lf-draft-shell">
    <header className="lf-draft-header">
      <RouteLink path="/studio" navigation={navigation}>{t.back}</RouteLink>
      <h1><BookOpen size={24} aria-hidden="true" /> {t.newTitle}</h1>
      {active && <p aria-live="polite">{state.busy === "allocate" || state.busy === "save" ? t.saving
        : draft.dirty() ? t.unsaved : base ? t.saved : t.newIntro}</p>}
    </header>
    {departure && <p role="status">{t.busyLeave}</p>}
    {state.error && <p role="alert">{errorMessage(t, state.error, state.field)}</p>}
    {draftId && !base && (state.busy ? <p role="status">{t.load}</p> :
      <button type="button" className="lf-product-button" onClick={draft.refresh}>{t.retry}</button>)}
    {base?.state === "discarded" && <p>{t.discarded}</p>}
    {base?.state === "converted" && <div className="lf-draft-panel">
      <p>{t.converted}</p>
      {base.workId && <RouteLink navigation={navigation} path={studioWorkPath(base.workId)} className="lf-product-button lf-product-primary">{t.open}</RouteLink>}
    </div>}
    {state.unknown && <div className="lf-draft-panel" role="status">
      <p>{t.unknown}</p>
      {state.unknown.kind === "generate" && <button type="button" className="lf-product-button" disabled={!!state.busy || state.cancelling} onClick={draft.refresh}>{t.refresh}</button>}
      <button type="button" className="lf-product-button" disabled={!!state.busy || state.cancelling} onClick={draft.retry}>{t.retryOriginal}</button>
    </div>}
    {state.conflict && <section className="lf-draft-panel" aria-label={t.latest}>
      <p role="status">{t.conflict}</p>
      <h2>{t.latest} · {state.conflict.version}</h2>
      <SavedSummary content={state.conflict.content} t={t} />
      <button type="button" className="lf-product-button" disabled={disabled} onClick={() => { draft.acceptLatest(false); setLoreEpoch(value => value + 1); }}>{t.useSaved}</button>
      {state.conflict.state === "active" && <button type="button" className="lf-product-button" disabled={disabled}
        onClick={() => draft.acceptLatest(true)}>{t.keepMine}</button>}
    </section>}
    {state.needsRead && !state.unknown && <button type="button" className="lf-product-button"
      disabled={!!state.busy} onClick={draft.refresh}>{t.refresh}</button>}
    {!draftId && !base && !draft.dirty() && !state.unknown && !state.busy &&
      <ResumeStoryCreation client={client} navigation={navigation} />}
    {active && <>
      <div className="lf-draft-layout">
        <section className="lf-draft-panel lf-draft-idea">
          <div className="lf-draft-mode">
            <button type="button" className="lf-product-button" aria-pressed={mode === "ai"} onClick={() => setMode("ai")}><Sparkles size={16} aria-hidden="true" />{t.ai}</button>
            <button type="button" className="lf-product-button" aria-pressed={mode === "manual"} onClick={() => setMode("manual")}><Feather size={16} aria-hidden="true" />{t.manual}</button>
          </div>
          <label>{t.idea}<textarea rows={5} placeholder={t.ideaHint} disabled={disabled}
            value={content.brief} onChange={e => edit({ brief: e.target.value })} aria-invalid={fieldIs("brief") || undefined} /></label>
          {mode === "ai" && <>
            <label className="lf-draft-check"><input type="checkbox" checked={include} disabled={disabled || g?.status === "pending"}
              onChange={e => setInclude(e.target.checked)} />{t.include}</label>
            <button type="button" className="lf-product-button lf-product-primary" disabled={!mayGenerate} onClick={generate}>
              {state.busy === "generate" ? t.working : t.generate}
            </button>
          </>}
          {(state.busy === "generate" || g) && <div className="lf-draft-outcome" aria-live="polite">
            {state.busy === "generate" && !g && <p>{t.working}</p>}
            {g?.status === "pending" && <>
              <p>{g.interrupted ? t.interrupted : t.pending}</p>
              {g.resumeIntent && <dl className="lf-draft-summary"><div>
                <dt>{t.originalIdea}</dt><dd>{g.resumeIntent.brief}</dd>
              </div></dl>}
              <p>{g.includeInitialWorldbook ? t.originalWorldbookOn : t.originalWorldbookOff}</p>
            </>}
            {g?.status === "succeeded" && <p>{t.succeeded}</p>}
            {g?.status === "cancelled" && <p>{t.cancelled}</p>}
            {g?.status === "failed" && <p>{g.errorCode === "context_too_large" ? t.tooLarge : t.failedGeneration}</p>}
            {g?.status === "stale" && <><p>{t.stale}</p>
              {g.suggestion && <details><summary>{t.suggestion}</summary><SavedSummary content={g.suggestion} t={t} /></details>}
              <button type="button" className="lf-product-button" disabled={!mayWrite}
                onClick={() => { if (g.includeInitialWorldbook) setLoreEpoch(value => value + 1); draft.copySuggestion(); }}>{t.copySuggestion}</button>
            </>}
            {g?.status === "pending" && g.interrupted && g.resumeIntent && g.resumeIntent.expectedVersion !== base?.version && <p>{t.cannotResume}</p>}
            {g?.status === "pending" && g.interrupted && <button type="button" className="lf-product-button"
              disabled={!mayWrite || draft.dirty() || g.resumeIntent?.expectedVersion !== base?.version}
              onClick={resumeGeneration}>{t.resumeGenerate}</button>}
            {(state.busy === "generate" || g?.status === "pending") && <>
              <button type="button" className="lf-product-button" disabled={!draft.mayCancelGeneration()}
                onClick={() => void draft.cancelGeneration()}>{t.cancelGeneration}</button>
              {state.busy !== "generate" && !state.unknown && !state.needsRead && <button type="button" className="lf-product-button" disabled={state.cancelling} onClick={draft.refresh}>{t.refresh}</button>}
            </>}
          </div>}
        </section>
        <section className="lf-draft-panel" aria-labelledby="lf-draft-fields">
          <h2 id="lf-draft-fields">{t.fields}</h2>
          <fieldset disabled={disabled} className="lf-draft-content">
            <div className="lf-draft-field-pair">
              <label>{t.title}<input value={content.title} aria-invalid={fieldIs("title") || undefined} onChange={e => edit({ title: e.target.value })} /></label>
              <label>{t.name}<input value={content.characterName} aria-invalid={fieldIs("characterName") || undefined} onChange={e => edit({ characterName: e.target.value })} /></label>
            </div>
            <label>{t.persona}<textarea rows={3} value={content.characterPersona} onChange={e => edit({ characterPersona: e.target.value })} /></label>
            <label>{t.opening}<textarea rows={4} value={content.opening} onChange={e => edit({ opening: e.target.value })} /></label>
            <section className="lf-draft-avatar">
              <h3>{t.avatar}</h3>
              {content.avatarCatalogId && <>
                <img src={`/api/assets/${encodeURIComponent(content.avatarCatalogId)}`} alt={t.chosen} />
                <button type="button" className="lf-product-button" onClick={() => edit({ avatarCatalogId: undefined })}>{t.removeAvatar}</button>
              </>}
              <button type="button" className="lf-product-button" aria-expanded={picker} onClick={() => showPicker(!picker)}>{picker ? t.closePicker : t.pick}</button>
              {picker && <WorkAssetPicker client={client} role="avatar" disabled={disabled}
                onSelect={item => { edit({ avatarCatalogId: item.catalogId }); showPicker(false); }} />}
            </section>
            <WorldbookFields key={loreEpoch} ref={worldbook} entries={rows} t={t} field={state.field} onChange={initialWorldbook => edit({ initialWorldbook })} />
          </fieldset>
        </section>
      </div>
      <footer className="lf-draft-actions">
        {base && <button type="button" className="lf-product-button lf-draft-discard" disabled={!mayWrite} onClick={() => void end("discard")}>{t.discard}</button>}
        <button type="button" className="lf-product-button" disabled={!mayWrite || !draft.dirty()} onClick={() => { if (commitTriggers()) void draft.save(); }}>{t.save}</button>
        <button type="button" className="lf-product-button lf-product-primary" disabled={!mayWrite || !complete} onClick={() => void end("confirm")}>{t.create}</button>
      </footer>
    </>}
  </div>;
}

function SavedSummary({ content, t }: { content: StoryDraftContent; t: DraftCopy }) {
  return <dl className="lf-draft-summary">
    {(["brief", "title", "characterName", "characterPersona", "opening"] as const).map(key => <div key={key}>
      <dt>{t[({ brief: "idea", title: "title", characterName: "name", characterPersona: "persona", opening: "opening" } as const)[key]]}</dt>
      <dd>{content[key] || "—"}</dd>
    </div>)}
    {content.initialWorldbook?.length ? <div><dt>{t.worldbook}</dt><dd><ul>{content.initialWorldbook.map((entry, i) =>
      <li key={i}>{entry.keywords?.join(" · ")}: {entry.content}</li>)}</ul></dd></div> : null}
  </dl>;
}
