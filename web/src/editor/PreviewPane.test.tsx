// PreviewPane regressions for the round-2 review (finding 4):
// the rendered preview must be bound to the exact source/page
// request, stale views must not stay interactive, and a
// successful retry must clear the previous error.

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { LoreFrameClient, type WorkDefinition } from "../api";
import { PreviewPane, validatePreviewIdentity, type PreviewChoice } from "./PreviewPane";

function twoPageDefinition(): WorkDefinition {
  return {
    schemaVersion: 1,
    title: "The Quiet Bookshop",
    characters: { keeper: { name: "Mira", persona: "A patient shopkeeper." } },
    opening: { characterId: "keeper", text: "Welcome." },
    entryPageId: "chat",
    variables: {},
    pages: {
      chat: {
        title: "Messages",
        layout: { kind: "chat", characterId: "keeper" },
        elements: [
          { id: "btn1", kind: "button", label: "Open shop", actionId: "act1" },
        ],
      },
      shop: {
        title: "The Shop",
        layout: { kind: "chat", characterId: "keeper" },
        elements: [
          { id: "btn2", kind: "button", label: "Buy", actionId: "act1" },
        ],
      },
    },
    actions: { act1: { effects: [] } },
    worldbook: {},
    assets: {},
  };
}

function pageView(pageId: string, label: string, elementId: string) {
  return {
    schemaVersion: 1,
    stateSequence: 0,
    page: {
      id: pageId,
      title: pageId === "chat" ? "Messages" : "The Shop",
      layout: { kind: "chat", characterId: "keeper" },
      elements: [
        // PageView is display-safe: no actionId, only the visible
        // label plus enabled/visible flags.
        { id: elementId, kind: "button", label, visible: true, enabled: true },
      ],
    },
    character: { id: "keeper", name: "Mira" },
  };
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

/**
 * A fetch whose preview responses the test controls: each call
 * pushes a resolver; the test resolves them in the order it wants.
 */
function deferredPreviewClient() {
  const resolvers: Array<(response: Response) => void> = [];
  const calls: string[] = [];
  const client = new LoreFrameClient(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      calls.push(`${init?.method ?? "GET"} ${url}`);
      if (url.includes("/preview")) {
        return new Promise<Response>((resolve) => {
          resolvers.push(resolve);
        });
      }
      return jsonResponse(404, { error: { code: "not_found" } });
    },
  );
  return { client, resolvers, calls };
}

const manualChoice: PreviewChoice = { kind: "manual" };

describe("validatePreviewIdentity", () => {
  const base = {
    source: { kind: "manual" as const, baseRevisionId: "rev_1" },
    pageView: pageView("chat", "Open shop", "btn1"),
    chatInputDisabled: true,
  };

  it("rejects a valid page view for the wrong page", () => {
    const wrong = {
      ...base,
      pageView: pageView("shop", "Buy", "btn2"),
    };
    expect(validatePreviewIdentity(manualChoice, "rev_1", wrong, { effectivePageId: "chat" })).toBe(
      "preview page shop does not match the requested page chat",
    );
  });

  it("rejects a page view without a page id", () => {
    const missing = {
      ...base,
      pageView: { ...base.pageView, page: { ...base.pageView.page, id: undefined } },
    };
    expect(validatePreviewIdentity(manualChoice, "rev_1", missing, { effectivePageId: "chat" })).toBe(
      "preview is missing its page id",
    );
  });

  it("accepts the page view for the requested page", () => {
    expect(validatePreviewIdentity(manualChoice, "rev_1", base, { effectivePageId: "chat" })).toBeNull();
  });
});

describe("PreviewPane", () => {
  it("hides the old view on a page switch and binds clicks to the new page", async () => {
    const user = userEvent.setup();
    const { client, resolvers } = deferredPreviewClient();
    const onSelectElement = vi.fn();
    render(
      <PreviewPane
        client={client}
        workId="work_1"
        definition={twoPageDefinition()}
        choice={manualChoice}
        baseRevisionId="rev_1"
        operationsText="[]"
        allowSelect
        selectedElementId={null}
        manualBlocked={false}
        onSelectElement={onSelectElement}
      />,
    );

    // First page renders.
    await waitFor(() => expect(resolvers.length).toBe(1));
    resolvers[0]!(jsonResponse(200, {
      source: { kind: "manual", baseRevisionId: "rev_1" },
      pageView: pageView("chat", "Open shop", "btn1"),
      chatInputDisabled: true,
    }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Open shop" })).toBeInTheDocument(),
    );

    // Switch pages while the second preview is in flight: the old
    // view must disappear immediately, not stay clickable.
    await user.selectOptions(screen.getByLabelText("Page"), "shop");
    expect(screen.queryByRole("button", { name: "Open shop" })).not.toBeInTheDocument();
    expect(screen.getByText(/Loading preview/)).toBeInTheDocument();
    await waitFor(() => expect(resolvers.length).toBe(2));
    resolvers[1]!(jsonResponse(200, {
      source: { kind: "manual", baseRevisionId: "rev_1" },
      pageView: pageView("shop", "Buy", "btn2"),
      chatInputDisabled: true,
    }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Buy" })).toBeInTheDocument(),
    );

    // The click now targets the new page and element.
    await user.click(screen.getByRole("button", { name: "Buy" }));
    expect(onSelectElement).toHaveBeenCalledWith("shop", "btn2");
    expect(onSelectElement).not.toHaveBeenCalledWith("chat", expect.anything());
  });

  it("shows an error instead of a valid-but-wrong returned page", async () => {
    const { client, resolvers } = deferredPreviewClient();
    render(
      <PreviewPane
        client={client}
        workId="work_1"
        definition={twoPageDefinition()}
        choice={manualChoice}
        baseRevisionId="rev_1"
        operationsText="[]"
        allowSelect
        selectedElementId={null}
        manualBlocked={false}
        onSelectElement={() => undefined}
      />,
    );
    await waitFor(() => expect(resolvers.length).toBe(1));
    resolvers[0]!(jsonResponse(200, {
      source: { kind: "manual", baseRevisionId: "rev_1" },
      pageView: pageView("shop", "Buy", "btn2"),
      chatInputDisabled: true,
    }));
    await waitFor(() =>
      expect(screen.getByText(/page shop does not match the requested page chat/)).toBeInTheDocument(),
    );
    expect(screen.queryByRole("button", { name: "Buy" })).not.toBeInTheDocument();
  });

  it("clears the previous error on a successful retry for the same source", async () => {
    const { client, resolvers } = deferredPreviewClient();
    const { rerender } = render(
      <PreviewPane
        client={client}
        workId="work_1"
        definition={twoPageDefinition()}
        choice={manualChoice}
        baseRevisionId="rev_1"
        operationsText="[]"
        allowSelect
        selectedElementId={null}
        manualBlocked={false}
        onSelectElement={() => undefined}
      />,
    );
    await waitFor(() => expect(resolvers.length).toBe(1));
    resolvers[0]!(jsonResponse(500, { error: { code: "internal_error" } }));
    await waitFor(() =>
      expect(screen.getByText(/Preview failed/)).toBeInTheDocument(),
    );
    // A new operation set retries the same source.
    rerender(
      <PreviewPane
        client={client}
        workId="work_1"
        definition={twoPageDefinition()}
        choice={manualChoice}
        baseRevisionId="rev_1"
        operationsText='[{"op":"set_title","title":"The Quiet Bookshop"}]'
        allowSelect
        selectedElementId={null}
        manualBlocked={false}
        onSelectElement={() => undefined}
      />,
    );
    await waitFor(() => expect(resolvers.length).toBe(2));
    resolvers[1]!(jsonResponse(200, {
      source: { kind: "manual", baseRevisionId: "rev_1" },
      pageView: pageView("chat", "Open shop", "btn1"),
      chatInputDisabled: true,
    }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Open shop" })).toBeInTheDocument(),
    );
    expect(screen.queryByText(/Preview failed/)).not.toBeInTheDocument();
  });
});
