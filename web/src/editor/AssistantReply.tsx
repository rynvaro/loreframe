import { AssistantMarkdown } from "./AssistantMarkdown";
import { useStudioText } from "./studio-copy";

export function AssistantReply({ text }: { text: string }) {
  const t = useStudioText();
  if (Array.from(text).length <= 360 && text.split("\n").length <= 7) {
    return <AssistantMarkdown text={text} />;
  }
  // Condense blank lines in the plain excerpt only. The full Markdown,
  // including the indentation and empty lines inside code, is unchanged.
  const characters = Array.from(text.replace(/(?:\r?\n[ \t]*){2,}/g, "\n").trim());
  const excerpt = characters.slice(0, 260).join("").trimEnd();
  return <details className="studio-folded-reply">
    <summary>
      <span className="studio-reply-excerpt">{excerpt}{characters.length > 260 ? "…" : ""}</span>
      <span className="studio-expand-reply">{t("Expand full reply")}</span>
      <span className="studio-collapse-reply">{t("Collapse reply")}</span>
    </summary>
    <AssistantMarkdown text={text} />
  </details>;
}
