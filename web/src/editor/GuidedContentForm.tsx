import { useState } from "react";
import type { WorkDefinition } from "../api";
import { validGuidedText, type GuidedAction, type GuidedContent, type Placement } from "./domain/guided-content";
import { Field } from "./forms/fields";
import { parseLiteral } from "./operations";
import { actionChoiceLabels, namedResource } from "./resource-selection";
import { useStudioText } from "./studio-copy";

type ContentMode = "chat" | "text" | "interaction";

export function GuidedContentForm({ mode, definition, pageId, blocked, onEdit, onSubmit }: {
  mode: ContentMode;
  definition: WorkDefinition;
  pageId?: string;
  blocked: boolean;
  onEdit: () => void;
  onSubmit: (input: Exclude<GuidedContent, { kind: "image" }>) => void;
}) {
  const t = useStudioText();
  const [text, setText] = useState("");
  const [characterId, setCharacterId] = useState("");
  const [placement, setPlacement] = useState<Placement>("center");
  const [control, setControl] = useState<"button" | "hotspot">("button");
  const [kind, setKind] = useState<GuidedAction["kind"]>("navigate");
  const [target, setTarget] = useState("");
  const [message, setMessage] = useState("");
  const [literal, setLiteral] = useState("");
  const [submitted, setSubmitted] = useState(false);
  const page = pageId ? definition.pages[pageId] : undefined;
  const scene = page?.layout.kind === "scene";
  const labels = actionChoiceLabels(definition.actions, definition.pages, t);
  const eligible = definition.opening.characterId;
  const variable = Object.hasOwn(definition.variables, target) ? definition.variables[target] : undefined;
  const valueText = variable?.type === "string" ? JSON.stringify(literal) : literal;
  const literalError = variable && parseLiteral(valueText, variable.type).error;
  const textLimit = mode === "text" ? 4096 : 128;
  const textError = submitted && !validGuidedText(text, textLimit) ? t("Enter text within {limit} UTF-8 bytes.", { limit: textLimit }) : null;
  const validCharacter = characterId === eligible && Object.hasOwn(definition.characters, eligible);
  const validTarget = kind === "navigate" ? Object.hasOwn(definition.pages, target)
    : kind === "reuse" ? Object.hasOwn(definition.actions, target) : !!variable;
  const submit = () => {
    setSubmitted(true);
    if (!validGuidedText(text, textLimit)) return;
    if (mode === "chat") {
      if (validCharacter) onSubmit({ kind: "chat", title: text, characterId });
      return;
    }
    if (!pageId || !page) return;
    if (mode === "text") {
      onSubmit({ kind: "text", text, placement, pageId });
      return;
    }
    let action: GuidedAction;
    switch (kind) {
      case "navigate": if (!validTarget) return; action = { kind, pageId: target }; break;
      case "reuse": if (!validTarget) return; action = { kind, id: target }; break;
      case "notify": if (!validGuidedText(message, 4096)) return; action = { kind, text: message }; break;
      case "set": if (!validTarget || literalError) return; action = { kind, variable: target, literal: valueText }; break;
    }
    onSubmit({ kind: "interaction", label: text, pageId, control, placement, action });
  };
  return <form onChangeCapture={onEdit} onSubmit={event => { event.preventDefault(); if (!blocked) submit(); }}>
    <fieldset className="ed-freeze" disabled={blocked}>
      <Field label={t(mode === "chat" ? "Page title" : mode === "text" ? "Text" : "Label")} error={textError}>
        {mode === "text" ? <textarea value={text} onChange={event => setText(event.target.value)} />
          : <input value={text} onChange={event => setText(event.target.value)} />}
      </Field>
      {mode === "chat" && <Field label={t("Character")} hint={t("Chat pages use the story’s opening character.")}
        error={submitted && !validCharacter ? t("Choose the opening character.") : null}>
        <select value={characterId} onChange={event => setCharacterId(event.target.value)}>
          <option value="">{t("Choose a character")}</option>
          {Object.hasOwn(definition.characters, eligible) && <option value={eligible}>
            {namedResource(definition.characters, eligible, item => item.name, t("Unnamed character"), t)}
          </option>}
        </select>
      </Field>}
      {mode === "interaction" && <>
        {scene && <Field label={t("Element kind")}>
          <select value={control} onChange={event => setControl(event.target.value as typeof control)}>
            <option value="button">{t("button")}</option>
            <option value="hotspot">{t("hotspot")}</option>
          </select>
        </Field>}
        <Field label={t("What happens?")}>
          <select value={kind} onChange={event => { setKind(event.target.value as typeof kind); setTarget(""); }}>
            <option value="navigate">{t("Go to a page")}</option>
            <option value="notify">{t("Show a message")}</option>
            <option value="set">{t("Set a variable")}</option>
            <option value="reuse">{t("Reuse an existing action")}</option>
          </select>
        </Field>
        {kind === "notify" ? <Field label={t("Notification text")}
          error={submitted && !validGuidedText(message, 4096) ? t("Enter text within {limit} UTF-8 bytes.", { limit: 4096 }) : null}>
          <textarea value={message} onChange={event => setMessage(event.target.value)} />
        </Field> : <Field label={t(kind === "navigate" ? "Target page" : kind === "set" ? "Variable" : "Action")}
          error={submitted && !validTarget ? t("Choose an existing resource.") : null}>
          <select value={target} onChange={event => { setTarget(event.target.value); if (kind === "set") setLiteral(""); }}>
            <option value="">{t("Choose an existing resource.")}</option>
            {Object.keys(kind === "navigate" ? definition.pages : kind === "set" ? definition.variables : definition.actions).sort().map(id =>
              <option value={id} key={id}>{kind === "navigate"
                ? namedResource(definition.pages, id, item => item.title, t("Untitled page"), t)
                : kind === "reuse" ? labels[id] : id}</option>)}
          </select>
        </Field>}
        {kind === "set" && variable && <Field label={t(variable.type === "boolean" || variable.type === "string" ? "Value" : "Value (JSON literal)")}
          hint={t("Expected type: {type}", { type: t(variable.type) })}
          error={submitted ? literalError : null}>
          {variable.type === "boolean" ? <select value={literal} onChange={event => setLiteral(event.target.value)}>
            <option value="">{t("Choose a value")}</option>
            <option value="true">{t("True")}</option>
            <option value="false">{t("False")}</option>
          </select> : <input value={literal} onChange={event => setLiteral(event.target.value)} />}
        </Field>}
      </>}
      {scene && mode !== "chat" && <Field label={t("Initial placement")}
        hint={t("Fine-tune the position in the inspector after adding.")}>
        <select value={placement} onChange={event => setPlacement(event.target.value as Placement)}>
          <option value="top">{t("Top")}</option>
          <option value="center">{t("Center")}</option>
          <option value="bottom">{t("Bottom")}</option>
        </select>
      </Field>}
      <button className="ed-button" type="submit">{t("Add to draft")}</button>
    </fieldset>
  </form>;
}
