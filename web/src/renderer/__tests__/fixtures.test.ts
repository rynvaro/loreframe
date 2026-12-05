import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { parsePageView } from "../validate";
import chatFixture from "../fixtures/chat.json";
import shopFixture from "../fixtures/shop.json";
import nookFixture from "../fixtures/reading-nook.json";
import marketFixture from "../fixtures/market-stall.json";
import previewRevisionFixture from "../fixtures/preview-revision.json";
import previewManualFixture from "../fixtures/preview-manual.json";
import previewProposalFixture from "../fixtures/preview-proposal.json";

// The web fixture copies are snapshots of the merged Go projection
// (internal/player/testdata/pageview). This test pins the contract:
// the copies must stay deep-equal to the Go originals, so the
// renderer is verified against the canonical display contract, not
// a drifted copy.

const goFixturePath = (name: string): string =>
  path.resolve(
    path.dirname(fileURLToPath(import.meta.url)),
    "..",
    "..",
    "..",
    "..",
    "internal",
    "player",
    "testdata",
    "pageview",
    name,
  );

describe("fixture contract", () => {
  it("matches the merged Go projection for both golden fixtures", () => {
    expect(chatFixture).toEqual(
      JSON.parse(readFileSync(goFixturePath("chat.json"), "utf-8")),
    );
    expect(shopFixture).toEqual(
      JSON.parse(readFileSync(goFixturePath("shop.json"), "utf-8")),
    );
  });

  it("renders independent fixtures without platform changes (R-10)", () => {
    const nook = parsePageView(nookFixture);
    expect(nook.page.layout.kind).toBe("scene");
    expect(nook.page.elements.map((e) => e.kind)).toEqual([
      "hotspot",
      "text",
      "image",
      "button",
    ]);
    const market = parsePageView(marketFixture);
    expect(market.page.layout.kind).toBe("chat");
    expect(market.page.elements.map((e) => e.kind)).toEqual([
      "text",
      "button",
      "button",
    ]);
    // Independent works: different pages, revisions and asset catalogs.
    expect(nook.page.id).not.toBe(shopFixture.page.id);
    expect(nook.revisionId).not.toBe(shopFixture.revisionId);
    expect(Object.keys(nook.assets ?? {})).not.toEqual(
      Object.keys(shopFixture.assets ?? {}),
    );
  });

  it("carries no actionId or authoring data in any fixture", () => {
    const serialized = JSON.stringify([
      chatFixture,
      shopFixture,
      nookFixture,
      marketFixture,
      previewRevisionFixture,
      previewManualFixture,
      previewProposalFixture,
    ]);
    expect(serialized).not.toContain("actionId");
    expect(serialized).not.toContain("visibleWhen");
    expect(serialized).not.toContain("persona");
  });

  it("keeps the cross-PR preview identity contract (T09)", () => {
    // The saved revision preview carries its revisionId; the
    // manual and proposal previews omit it entirely (D7 section 7:
    // no revisionId for unsaved candidates, and no fake one). The
    // three pageViews match the canonical Go-side copies in
    // internal/httpapi/testdata (pinned to the real files by the
    // test below, now that #38 has merged).
    expect(previewRevisionFixture).toHaveProperty(
      "revisionId",
      "rev_11111111111111111111111111111111",
    );
    expect(previewManualFixture).not.toHaveProperty("revisionId");
    expect(previewProposalFixture).not.toHaveProperty("revisionId");
    // The three previews show the same character, layout and
    // elements; only the revision identity (and the manual title)
    // differ.
    expect(previewManualFixture.character).toEqual(
      previewRevisionFixture.character,
    );
    expect(previewProposalFixture.character).toEqual(
      previewRevisionFixture.character,
    );
    expect(previewManualFixture.page.layout).toEqual(
      previewRevisionFixture.page.layout,
    );
    expect(previewManualFixture.page.elements).toEqual(
      previewRevisionFixture.page.elements,
    );
    expect(previewManualFixture.page.title).toBe("Manual Page Title");
    // The unsaved previews parse only in explicit editor/candidate
    // context; the saved one parses in the default player context.
    expect(parsePageView(previewRevisionFixture).revisionId).toBe(
      "rev_11111111111111111111111111111111",
    );
    expect(
      parsePageView(previewManualFixture, { allowMissingRevisionId: true })
        .revisionId,
    ).toBeUndefined();
    expect(
      parsePageView(previewProposalFixture, {
        allowMissingRevisionId: true,
      }).revisionId,
    ).toBeUndefined();
    expect(() => parsePageView(previewManualFixture)).toThrow();
    expect(() => parsePageView(previewProposalFixture)).toThrow();
  });

  it("pins the preview copies to the real T09 preview envelopes", () => {
    // The web copies are verified snapshots, not the authority:
    // each must stay deep-equal to the pageView inside the real
    // internal/httpapi/testdata envelope, so the renderer is
    // verified against the canonical preview contract. The
    // envelope source kind also determines the editor/API
    // boundary: a revision source carries the revisionId the
    // pageView carries, while manual/proposal sources omit it
    // and name their base revision instead (no fake identity).
    const readPreview = (name: string) =>
      JSON.parse(
        readFileSync(
          path.resolve(
            path.dirname(fileURLToPath(import.meta.url)),
            "..",
            "..",
            "..",
            "..",
            "internal",
            "httpapi",
            "testdata",
            `preview-${name}.json`,
          ),
          "utf-8",
        ),
      );
    const revision = readPreview("revision");
    expect(revision.source.kind).toBe("revision");
    expect(revision.source.revisionId).toBe(
      previewRevisionFixture.revisionId,
    );
    expect(previewRevisionFixture).toEqual(revision.pageView);
    const manual = readPreview("manual");
    expect(manual.source.kind).toBe("manual");
    expect(manual.source.baseRevisionId).toBe(
      "rev_11111111111111111111111111111111",
    );
    expect(previewManualFixture).toEqual(manual.pageView);
    const proposal = readPreview("proposal");
    expect(proposal.source.kind).toBe("proposal");
    expect(proposal.source.baseRevisionId).toBe(
      "rev_00000000000000000000000000000000",
    );
    expect(proposal.source.proposalId).toBe(
      "prop_00000000000000000000000000000000",
    );
    expect(proposal.source.proposalStatus).toBe("pending");
    expect(previewProposalFixture).toEqual(proposal.pageView);
  });
});
