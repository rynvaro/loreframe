import { AssistantMarkdown } from "./AssistantMarkdown";
import { useStudioText } from "./studio-copy";

export function AssistantReply({ text }: { text: string }) {
  const t = useStudioText();
  // Split on Unicode code points so the short excerpt never cuts a surrogate pair.
  const characters = Array.from(text);
  if (characters.length <= 360 && text.split("\n").length <= 7) {
    return <AssistantMarkdown text={text} />;
  }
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
