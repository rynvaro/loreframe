import { useEffect, useImperativeHandle, useRef, useState, type Ref } from "react";
import type { InitialWorldbookEntry } from "../../api";
import type { DraftCopy } from "./copy";

const maxTriggers = 5;
type Edit = { slot: number; changed: boolean };
type Problem = "limit" | "composition";

function commitKeywords(words: string[], edit: Edit): string[] {
  if (!edit.changed) return words;
  const before = words.slice(0, edit.slot);
  const after = words.slice(edit.slot + 1);
  const seen = new Set([...before, ...after].map(word => word.toLowerCase()));
  const added = (words[edit.slot] ?? "").split(/[,，、;；\r\n]+/u).map(word => word.trim()).filter(word => {
    const key = word.toLowerCase();
    if (!word || seen.has(key)) return false;
    seen.add(key);
    return true;
  });
  return [...before, ...added, ...after];
}

export type WorldbookEditor = { commit: () => boolean };

export function WorldbookFields({ entries, onChange, t, field, ref }: {
  entries: InitialWorldbookEntry[]; onChange: (rows: InitialWorldbookEntry[]) => void; t: DraftCopy;
  field?: string; ref: Ref<WorldbookEditor>;
}) {
  const [expanded, setExpanded] = useState(entries.length > 0);
  const [focusNew, setFocusNew] = useState(false);
  // Stable keys for up to three rows. Moving a removed key to the end keeps
  // remaining inputs (including uncommitted edits) attached to their rows.
  const [keys, setKeys] = useState([0, 1, 2]);
  const [edits, setEdits] = useState<Record<number, Edit | undefined>>({});
  const [problems, setProblems] = useState<Record<number, Problem | undefined>>({});
  const composing = useRef(new Set<number>());
  const inputs = useRef(new Map<number, HTMLInputElement>());
  const updateRow = (index: number, next: InitialWorldbookEntry) =>
    onChange(entries.map((row, i) => i === index ? next : row));
  useEffect(() => {
    if (focusNew) {
      inputs.current.get(keys[entries.length - 1])?.focus();
      setFocusNew(false);
    }
  }, [entries.length, focusNew, keys]);

  function commit(index?: number) {
    const errors: Record<number, Problem | undefined> = {};
    const next = entries.map((row, i) => {
      if (index !== undefined && i !== index) return row;
      const key = keys[i];
      const edit = edits[key];
      if (composing.current.has(key)) errors[key] = "composition";
      if (!edit?.changed || errors[key]) return row;
      const keywords = commitKeywords(row.keywords ?? [], edit);
      if (keywords.length > maxTriggers) {
        errors[key] = "limit";
        return row;
      }
      return { ...row, keywords };
    });
    setProblems(previous => index === undefined ? errors : { ...previous, [keys[index]]: errors[keys[index]] });
    const first = entries.findIndex((_, i) => !!errors[keys[i]]);
    if (first !== -1) {
      inputs.current.get(keys[first])?.focus();
      return false;
    }
    setEdits(previous => index === undefined ? {} : { ...previous, [keys[index]]: undefined });
    if (next.some((row, i) => row !== entries[i])) onChange(next);
    return true;
  }

  useImperativeHandle(ref, () => ({ commit: () => commit() }));
  const visible = expanded || entries.length > 0 || !!field?.includes("initialWorldbook");

  return <section className="lf-draft-worldbook" aria-labelledby="lf-draft-worldbook">
    <div className="lf-draft-section-head"><h3 id="lf-draft-worldbook">{t.worldbook}</h3><span>{t.optional} · {entries.length}/3</span></div>
    {visible && <div>
      <p className="lf-draft-hint">{t.worldsHint}</p>
      {entries.map((row, i) => {
        const key = keys[i];
        const edit = edits[key];
        const hints = row.keywords ?? [];
        const pending = edit ? hints[edit.slot] ?? "" : "";
        const setEdit = (value?: Edit) => setEdits(previous => ({ ...previous, [key]: value }));
        const clearProblem = () => setProblems(previous => ({ ...previous, [key]: undefined }));
        const setPending = (value: string) => {
          const slot = edit?.slot ?? hints.length;
          const keywords = [...hints];
          keywords[slot] = value;
          // Keep uncommitted text in the single draft buffer. Only edited
          // slots are split, never saved literal phrases on other rows.
          setEdit({ slot, changed: true });
          clearProblem();
          updateRow(i, { ...row, keywords });
        };
        return <fieldset key={key} className="lf-draft-entry" aria-invalid={field?.includes(`initialWorldbook[${i}]`) || undefined}>
          <legend>{t.row} {i + 1}</legend>
          <div className="lf-draft-triggers">
            <div>{t.trigger}</div>
            <ul aria-label={t.trigger}>
              {hints.map((word, j) => j === edit?.slot ? null : <li key={j}>
                <button type="button" disabled={edit?.changed} onClick={() => setEdit({ slot: j, changed: false })}>{word || t.trigger}</button>
                <button type="button" aria-label={`${t.removeTrigger}: ${word || j + 1}`} onClick={() => {
                  clearProblem();
                  if (edit && j < edit.slot) setEdit({ ...edit, slot: edit.slot - 1 });
                  updateRow(i, { ...row, keywords: hints.filter((_, k) => k !== j) });
                }}>×</button>
              </li>)}
            </ul>
            <div className="lf-draft-trigger-entry">
              <input ref={element => { if (element) inputs.current.set(key, element); else inputs.current.delete(key); }}
                aria-label={t.trigger} aria-invalid={!!problems[key] || undefined}
                placeholder={t.triggerHint} value={pending} disabled={!edit && hints.length >= maxTriggers}
                onCompositionStart={() => { composing.current.add(key); }}
                onCompositionEnd={() => { composing.current.delete(key); clearProblem(); }}
                onChange={event => setPending(event.currentTarget.value)}
                onPaste={event => {
                  const text = event.clipboardData.getData("text/plain");
                  if (!/[\r\n]/u.test(text) || composing.current.has(key)) return;
                  event.preventDefault();
                  const input = event.currentTarget;
                  setPending(pending.slice(0, input.selectionStart ?? 0) +
                    text.replace(/[\r\n]+/gu, "、") + pending.slice(input.selectionEnd ?? pending.length));
                }}
                onKeyDown={event => {
                  if (event.key !== "Enter" || event.nativeEvent.isComposing || composing.current.has(key)) return;
                  event.preventDefault();
                  commit(i);
                }} />
              <button type="button" disabled={!edit || !pending.trim()} onClick={() => commit(i)}>{t.addTrigger}</button>
            </div>
            {problems[key] && <small role="alert">{problems[key] === "limit" ? t.triggerLimit : t.triggerComposition}</small>}
          </div>
          <label>{t.setting}<textarea rows={2} value={row.content}
            onChange={e => updateRow(i, { ...row, content: e.target.value })} /></label>
          <button type="button" className="lf-product-button" aria-label={`${t.remove} ${i + 1}`} onClick={() => {
            setEdit();
            clearProblem();
            composing.current.delete(key);
            setKeys(previous => [...previous.filter(k => k !== key), key]);
            onChange(entries.filter((_, j) => j !== i));
          }}>{t.remove}</button>
        </fieldset>;
      })}
    </div>}
    <button type="button" className="lf-product-button" disabled={entries.length >= 3}
      onClick={() => { setExpanded(true); onChange([...entries, { content: "", keywords: [] }]); setFocusNew(true); }}>{t.add}</button>
  </section>;
}
