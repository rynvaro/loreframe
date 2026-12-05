import Markdown from "react-markdown";

// Copilot messages are untrusted. No raw HTML, plugins, embedded images
// or relative/custom-scheme links are allowed to become active content.
function externalURL(value: string): string | undefined {
  if (!/^https?:\/\//i.test(value)) return undefined;
  try {
    const url = new URL(value);
    if ((url.protocol === "https:" || url.protocol === "http:") && !url.username && !url.password) return url.href;
  } catch { /* Render malformed links as text. */ }
  return undefined;
}

export function AssistantMarkdown({ text }: { text: string }) {
  return <div className="studio-markdown">
    <Markdown
      skipHtml
      disallowedElements={["img"]}
      urlTransform={(value, key) => key === "href" ? externalURL(value) : undefined}
      components={{
        a: ({ children, href }) => href
          ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a> : <span>{children}</span>,
        h1: ({ children }) => <strong>{children}</strong>,
        h2: ({ children }) => <strong>{children}</strong>,
        h3: ({ children }) => <strong>{children}</strong>,
      }}
    >
      {text}
    </Markdown>
  </div>;
}
