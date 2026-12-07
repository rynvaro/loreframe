import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AssistantMarkdown } from "./AssistantMarkdown";

describe("Studio assistant Markdown", () => {
  it("renders structured writing and explicitly safe web links", () => {
    render(<AssistantMarkdown text={"# Proposal\n\n- **Add a page**\n- `library`\n\n[Design notes](https://example.com/notes)"} />);
    expect(screen.getByRole("heading", { name: "Proposal" })).toBeVisible();
    expect(screen.getByRole("list")).toHaveTextContent("Add a page");
    expect(screen.getByText("library").tagName).toBe("CODE");
    const link = screen.getByRole("link", { name: "Design notes" });
    expect(link).toHaveAttribute("href", "https://example.com/notes");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("does not mount raw markup, load external images, or activate unsafe links", () => {
    const { container } = render(<AssistantMarkdown text={[
      "Before <button onclick='doNotRun()'>raw control</button>",
      "",
      "![Remote image](https://example.com/image.png)",
      "",
      "[unsafe link](javascript:ignored) [inline data](data:text/plain,ignored) [relative](/api/works)",
    ].join("\n")} />);
    expect(container.querySelector("button, img, a")).toBeNull();
    expect(screen.getByText("unsafe link")).toBeVisible();
    expect(screen.getByText("relative")).toBeVisible();
  });
});
