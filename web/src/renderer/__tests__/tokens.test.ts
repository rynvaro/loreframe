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

  it("makes canvas targets fill their authored rect without intercepting input", () => {
    const styles = readCss("renderer.css");
    // The positioned wrapper must not intercept input: only the
    // interactive child re-enables pointer events.
    expect(styles).toMatch(/\.lf-element\s*\{[^}]*pointer-events:\s*none/s);
    expect(styles).toMatch(
      /\.lf-element\s+\.lf-button,\s*\.lf-element\s+\.lf-hotspot\s*\{[^}]*pointer-events:\s*auto/s,
    );
    // Canvas buttons and hotspots fill the wrapper exactly (box
    // sizing). An optional pseudo-element supplies the transparent
    // expansion, never intrinsic text or padding.
    const canvasBox = styles.match(
      /\.lf-scene\s+\.lf-element\s*>\s*:is\(\.lf-button,\s*\.lf-hotspot\)\s*\{([^}]*)\}/,
    )?.[1];
    expect(canvasBox).toMatch(/\bwidth:\s*100%/);
    expect(canvasBox).toMatch(/\bheight:\s*100%/);
    expect(canvasBox).toMatch(/box-sizing:\s*border-box/);
    expect(canvasBox).toMatch(/border:\s*0;/);
    expect(canvasBox).toMatch(/padding:\s*0;/);
    // Fallback markers never intercept input.
    expect(styles).toMatch(/\.lf-button-marker\s*\{[^}]*pointer-events:\s*none/s);
    expect(styles).toMatch(/\.lf-hotspot-marker\s*\{[^}]*pointer-events:\s*none/s);
    // Flow fallback buttons have a real >=44px hit area.
    expect(styles).toMatch(
      /\.lf-flow\s+\.lf-button,\s*\.lf-flow\s+\.lf-hotspot\s*\{[^}]*min-height:\s*44px/s,
    );
    expect(styles).toMatch(
      /\.lf-flow\s+\.lf-button,\s*\.lf-flow\s+\.lf-hotspot\s*\{[^}]*min-width:\s*44px/s,
    );
  });

  it("keeps authored text readable over scene artwork", () => {
    const styles = readCss("renderer.css");
    // Canvas text sits on a themed surface chip, never directly on
    // arbitrary artwork, in both themes.
    expect(styles).toMatch(
      /\.lf-text-element-canvas\s*\{[^}]*background:\s*var\(--lf-surface-elevated\)/s,
    );
  });
});
