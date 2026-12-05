import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// R-12 static contract: one shared stylesheet with semantic tokens
// for both themes. Components must use the tokens, never hard-coded
// theme colors, and artwork must never be darkened with a global
// filter.

const readCss = (name: string): string =>
  readFileSync(
    path.resolve(
      path.dirname(fileURLToPath(import.meta.url)),
      "..",
      name,
    ),
    "utf-8",
  );

const SEMANTIC_TOKENS = [
  "--lf-bg",
  "--lf-surface",
  "--lf-surface-elevated",
  "--lf-text",
  "--lf-text-muted",
  "--lf-border",
  "--lf-accent",
  "--lf-on-accent",
  "--lf-focus",
  "--lf-disabled",
  "--lf-success",
  "--lf-warning",
  "--lf-error",
];

describe("appearance tokens", () => {
  it("defines every semantic token in both themes", () => {
    const tokens = readCss("tokens.css");
    expect(tokens).toContain('html[data-theme="light"]');
    expect(tokens).toContain('html[data-theme="dark"]');
    const [, darkBlock] = tokens.split('html[data-theme="dark"]');
    const lightBlock = tokens.split('html[data-theme="dark"]')[0];
    expect(darkBlock).toBeDefined();
    for (const token of SEMANTIC_TOKENS) {
      expect(lightBlock, `${token} in light theme`).toContain(`${token}:`);
      expect(darkBlock, `${token} in dark theme`).toContain(`${token}:`);
    }
    expect(tokens).toContain("color-scheme: light");
    expect(tokens).toContain("color-scheme: dark");
  });

  it("keeps renderer styles on tokens with no artwork filter", () => {
    const styles = readCss("renderer.css");
    expect(styles).not.toMatch(/filter\s*:/);
    expect(styles).not.toMatch(/#[0-9a-fA-F]{3,8}\b/);
    expect(styles).toContain("var(--lf-");
  });
});
