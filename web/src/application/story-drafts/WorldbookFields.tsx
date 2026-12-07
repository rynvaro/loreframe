import { useEffect, useRef, useState } from "react";
import type { InitialWorldbookEntry } from "../../api";
import type { DraftCopy } from "./copy";

function TriggerInput({ row, onChange, t }: {
  row: InitialWorldbookEntry; onChange: (row: InitialWorldbookEntry) => void; t: DraftCopy;
}) {
  const composing = useRef(false);
  const hints = row.keywords ?? [];
  // Keep uncommitted trigger text in the parent's draft via a final,
  // editable slot. Enter commits the slot, but never an IME composition.
  const [editing, setEditing] = useState<number>();
  const pending = editing === undefined ? "" : hints[editing] ?? "";
  const [limit, setLimit] = useState(false);
  function finish() {
    if (composing.current || editing === undefined) return;
    const proposed = [
      ...hints.slice(0, editing),
      ...pending.split(/[,，、;；\r\n]+/u).map(word => word.trim()).filter(Boolean),
      ...hints.slice(editing + 1),
    ];
    const unique = proposed.filter((word, index) =>
      proposed.findIndex(other => other.toLowerCase() === word.toLowerCase()) === index);
    if (unique.length > 5) {
      setLimit(true);
      return;
    }
    setLimit(false);
    setEditing(undefined);
    onChange({ ...row, keywords: unique });
  }
  return <div className="lf-draft-triggers">
    <div>{t.trigger}</div>
    <ul aria-label={t.trigger}>
      {hints.map((text, i) => i === editing ? null : <li key={i}>
        <button type="button" onClick={() => setEditing(i)}>{text || t.trigger}</button>
        <button type="button" aria-label={`${t.removeTrigger}: ${text || i + 1}`}
          onClick={() => { setLimit(false); setEditing(undefined); onChange({ ...row, keywords: hints.filter((_, ix) => ix !== i) }); }}>×</button>
      </li>)}
    </ul>
    <div className="lf-draft-trigger-entry">
      <input aria-label={t.trigger} placeholder={t.triggerHint} value={pending}
        disabled={editing === undefined && hints.length >= 5}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        onChange={event => {
          setLimit(false);
          const index = editing ?? hints.length;
          const next = [...hints];
          next[index] = event.currentTarget.value;
          setEditing(index);
          onChange({ ...row, keywords: next });
        }}
        onPaste={event => {
          const text = event.clipboardData.getData("text/plain");
          if (!/[\r\n]/u.test(text) || composing.current) return;
          event.preventDefault();
          const input = event.currentTarget;
          const next = [...hints];
          const index = editing ?? hints.length;
          next[index] = pending.slice(0, input.selectionStart ?? 0) +
            text.replace(/[\r\n]+/gu, "、") + pending.slice(input.selectionEnd ?? pending.length);
          setEditing(index); setLimit(false);
          onChange({ ...row, keywords: next });
        }}
        onKeyDown={event => {
          if (event.key !== "Enter" || event.nativeEvent.isComposing || composing.current) return;
          event.preventDefault();
          finish();
        }} />
      <button type="button" disabled={editing === undefined || !pending.trim()} onClick={finish}>{t.addTrigger}</button>
    </div>
    {limit && <small role="alert">{t.triggerLimit}</small>}
  </div>;
}

export function WorldbookFields({ entries, onChange, t, field }: {
  entries: InitialWorldbookEntry[]; onChange: (rows: InitialWorldbookEntry[]) => void; t: DraftCopy; field?: string;
}) {
  const [expanded, setExpanded] = useState(entries.length > 0);
  const [focusNew, setFocusNew] = useState(false);
  const section = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!focusNew) return;
    const inputs = section.current?.querySelectorAll("input");
    inputs?.[inputs.length - 1]?.focus();
    setFocusNew(false);
  }, [entries.length, focusNew]);
  const visible = expanded || entries.length > 0 || !!field?.includes("initialWorldbook");
  return <section className="lf-draft-worldbook" aria-labelledby="lf-draft-worldbook">
    <div className="lf-draft-section-head"><h3 id="lf-draft-worldbook">{t.worldbook}</h3><span>{t.optional} · {entries.length}/3</span></div>
    {visible && <div ref={section}>
      <p className="lf-draft-hint">{t.worldsHint}</p>
      {entries.map((row, i) => <fieldset key={`${entries.length}:${i}`} className="lf-draft-entry" aria-invalid={field?.includes(`initialWorldbook[${i}]`) || undefined}>
        <legend>{t.row} {i + 1}</legend>
        <TriggerInput row={row} t={t} onChange={next => onChange(entries.map((r, ix) => ix === i ? next : r))} />
        <label>{t.setting}<textarea rows={2} value={row.content}
          onChange={e => onChange(entries.map((r, ix) => ix === i ? { ...r, content: e.target.value } : r))} /></label>
        <button type="button" className="lf-product-button" aria-label={`${t.remove} ${i + 1}`}
          onClick={() => onChange(entries.filter((_, ix) => ix !== i))}>{t.remove}</button>
      </fieldset>)}
    </div>}
    <button type="button" className="lf-product-button" disabled={entries.length >= 3}
      onClick={() => { setExpanded(true); onChange([...entries, { content: "", keywords: [] }]); setFocusNew(true); }}>{t.add}</button>
  </section>;
}
