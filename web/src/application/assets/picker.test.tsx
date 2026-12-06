import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { freezeCreatorAssetChoice, LoreFrameClient, type CreatorMessageResponse, type LibraryAsset } from "../../api";
import { LocaleProvider } from "../locale";
import { CreatorAssetChoiceCards, WorkAssetPicker } from "./picker";

const summary: LibraryAsset = {
  catalogId: "asset_shore", kind: "image", name: "Morning coast", role: "background", style: "Ink",
  tags: [], mediaType: "image/png", width: 400, height: 200, aspectRatio: 2, source: "uploaded",
  scope: { kind: "story", workId: "work_alpha" }, hasAnchors: true,
  imageUrl: "/api/works/work_alpha/asset-library/items/asset_shore/image",
  digest: "fixture", anchors: { door: { x: .1, y: .1, width: .2, height: .3 } },
};

describe("isolated asset components", () => {
  beforeEach(() => vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} }));
  afterEach(() => vi.unstubAllGlobals());
  it("queries and verifies an existing story image before an explicit manual selection", async () => {
    const list = { items: [summary], facets: { roles: [], categories: [], styles: [{ value: "ink", count: 1 }] } };
    const fetcher = vi.fn(async (url: string) => Response.json(url.includes("/search") ? list : summary));
    const onSelect = vi.fn();
    render(<LocaleProvider><WorkAssetPicker client={new LoreFrameClient(fetcher as typeof fetch)}
      workId="work_alpha" role="background" onSelect={onSelect} /></LocaleProvider>);
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "coast" } });
    await waitFor(() => expect(fetcher.mock.calls.some(([url]) =>
      url.startsWith("/api/works/work_alpha/asset-library/search?") && url.includes("role=background") &&
      url.includes("q=coast") && !url.includes("collection="))).toBe(true));
    fireEvent.click(await screen.findByRole("button", { name: "Morning coast" }));
    const preview = await screen.findByRole("region", { name: "Morning coast" });
    expect(onSelect).not.toHaveBeenCalled();
    expect(within(preview).getByRole("img")).toHaveAttribute("src", summary.imageUrl);
    expect(fetcher).toHaveBeenCalledWith("/api/works/work_alpha/asset-library/items/asset_shore", { method: "GET" });
    fireEvent.click(within(preview).getByRole("button", { name: "Use this image" }));
    expect(onSelect).toHaveBeenCalledWith(summary);
  });

  it("keeps a pre-work avatar picker in System and Shared without any work write", async () => {
    const fetcher = vi.fn(async () => Response.json({ items: [], facets: { roles: [], categories: [], styles: [] } }));
    render(<LocaleProvider><WorkAssetPicker client={new LoreFrameClient(fetcher as typeof fetch)}
      role="avatar" onSelect={vi.fn()} /></LocaleProvider>);
    await screen.findByText("No images match this search.");
    fireEvent.click(screen.getByRole("button", { name: "Shared library" }));
    await waitFor(() => expect(fetcher.mock.calls).toEqual([
      ["/api/asset-library/search?collection=system&role=avatar", { method: "GET" }],
      ["/api/asset-library/search?collection=shared&role=avatar", { method: "GET" }],
    ]));
  });

  it("submits a separate frozen choice only for a real card in the current completed answer", () => {
    const answer: CreatorMessageResponse = {
      runRef: { sessionId: "sess_1", runId: "answer_1" }, runStatus: "completed", outcome: "answer",
      reply: "Model text with an invented image id",
      assetChoices: [{ catalogId: summary.catalogId, name: summary.name!, style: "Ink", imageUrl: "https://invalid.example/img" }],
    };
    const onChoose = vi.fn();
    const props = { answer, workId: "work_alpha", sessionId: "sess_1", onChoose };
    const { rerender } = render(<LocaleProvider><CreatorAssetChoiceCards {...props} sessionId="other" /></LocaleProvider>);
    expect(screen.queryByRole("button", { name: /use this image/i })).toBeNull();
    rerender(<LocaleProvider><CreatorAssetChoiceCards {...props} /></LocaleProvider>);
    expect(screen.getByRole("presentation")).toHaveAttribute("src", summary.imageUrl);
    expect(onChoose).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: /use this image/i }));
    expect(onChoose).toHaveBeenCalledWith(summary.catalogId);
    const picked = freezeCreatorAssetChoice("sess_1", "rev_1", "Create a scene and a button.", answer, summary.catalogId);
    expect(JSON.parse(picked.body)).toMatchObject({
      baseRevisionId: "rev_1", input: "Create a scene and a button.",
      selection: { kind: "catalog_asset", id: summary.catalogId, answerRunId: "answer_1" },
    });
    expect(() => freezeCreatorAssetChoice("sess_1", "rev_1", "same", answer, "invented")).toThrow();
  });
});
