import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";

test("plays a saved revision, navigates in the same session, and shows committed dialogue and diagnostics", async ({ page, request }) => {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Player browser fixture", opening: "Welcome to the reading room.",
    character: { name: "Mira", persona: "A patient librarian." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { workId, revisionId } = await created.json();
  const edited = await request.post(`/api/works/${workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: revisionId,
    operations: [
      { op: "upsert_asset", id: "library_art", asset: { kind: "image", catalogId: "bookshop_v1" } },
      { op: "upsert_page", id: "room", page: { title: "Reading room", layout: { kind: "scene", backgroundAssetId: "library_art", aspectRatio: 1.5 } } },
      { op: "upsert_action", id: "enter", action: { effects: [{ kind: "navigate", pageId: "room" }, { kind: "notify", text: "You arrived." }] } },
      { op: "upsert_action", id: "leave", action: { effects: [{ kind: "navigate", pageId: "chat" }] } },
      { op: "upsert_element", pageId: "chat", element: { id: "enter", kind: "button", label: "Enter the room", actionId: "enter" } },
      { op: "upsert_element", pageId: "room", element: { id: "leave", kind: "hotspot", label: "Return to chat", actionId: "leave", rect: { x: .1, y: .1, width: .4, height: .4 } } },
    ],
  } });
  expect(edited.ok(), await edited.text()).toBeTruthy();
  const saved = await edited.json();

  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  await page.getByLabel("Work:").selectOption(workId);
  await page.getByRole("listitem").filter({ hasText: "(head)" }).getByRole("button", { name: "Inspect" }).click();
  await page.getByRole("button", { name: "Play this revision" }).click();

  const player = page.getByRole("region", { name: "Interactive player" });
  const session = page.getByText(/Play session .*dialogue session/);
  await expect(session).toBeVisible();
  const identity = await session.innerText();
  await expect(page.getByText(`Saved revision ${saved.revisionId}.`, { exact: true })).toBeVisible();
  await expect(player.getByText("Welcome to the reading room.", { exact: false })).toHaveCount(1);

  await player.getByRole("button", { name: "Enter the room" }).click();
  await expect(player.getByRole("heading", { name: "Reading room" })).toBeVisible();
  await expect(player.getByRole("status").filter({ hasText: "You arrived." })).toBeVisible();
  await page.getByLabel("Appearance:").selectOption("dark");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await player.getByRole("button", { name: "Return to chat" }).click();
  await expect(session).toHaveText(identity);
  await expect(player.getByText("Welcome to the reading room.", { exact: false })).toHaveCount(1);

  await page.setViewportSize({ width: 1200, height: 850 });
  await page.getByLabel("Appearance:").selectOption("light");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  const composer = player.getByLabel("Message to character");
  await composer.fill("Tell me about the room.");
  await player.getByRole("button", { name: "Send to character" }).click();
  await expect(player.getByText("Hello there.", { exact: false })).toHaveCount(1);

  await player.getByText("Local dialogue inspection", { exact: true }).click();
  await player.getByRole("button", { name: "Load dialogue traces" }).click();
  await player.getByText(/Outgoing request .* for/).click();
  await expect(player.locator("pre")).toContainText("Tell me about the room.");

  await composer.fill("Please fail this reply.");
  await player.getByRole("button", { name: "Send to character" }).click();
  await expect(player.getByRole("alert")).toContainText("model_failed");
  await expect(player.getByText("Hello there.", { exact: false })).toHaveCount(1);
  await expect(session).toHaveText(identity);
});
