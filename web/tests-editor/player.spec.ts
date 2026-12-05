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
  await page.goto("/studio");
  await page.getByLabel("Work:").selectOption(workId);
  await page.getByRole("listitem").filter({ hasText: "(head)" }).getByRole("button", { name: "Inspect" }).click();
  await page.getByRole("button", { name: "Play this revision" }).click();

  const player = page.getByRole("region", { name: "Interactive player" });
  const session = page.getByText(/Play session .*dialogue session/);
  await expect(session).toBeVisible();
  const identity = await session.innerText();
  await expect(page.getByText(`Saved revision ${saved.revisionId}.`, { exact: true })).toBeVisible();
  await expect(player.getByText("Welcome to the reading room.", { exact: false })).toHaveCount(1);

  let responseHeld!: () => void;
  let releaseResponse!: () => void;
  const responseReady = new Promise<void>((resolve) => { responseHeld = resolve; });
  const release = new Promise<void>((resolve) => { releaseResponse = resolve; });
  await page.route("**/api/play-sessions/*/actions", async (route) => {
    const response = await route.fetch();
    responseHeld();
    await release;
    await route.fulfill({ response });
  }, { times: 1 });
  await player.getByRole("button", { name: "Enter the room" }).click();
  try {
    await responseReady;
    await expect(player.getByRole("button", { name: "Enter the room" })).toBeDisabled();
    await page.getByLabel("Appearance:").selectOption("dark");
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await expect(session).toHaveText(identity);
    await expect(player.getByText("Welcome to the reading room.", { exact: false })).toHaveCount(1);
  } finally {
    releaseResponse();
  }
  await expect(player.getByRole("heading", { name: "Reading room" })).toBeVisible();
  await expect(player.getByRole("status").filter({ hasText: "You arrived." })).toBeVisible();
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
  await expect(composer).toHaveValue("Please fail this reply.");
  await expect(player.getByText("Hello there.", { exact: false })).toHaveCount(1);
  await expect(session).toHaveText(identity);
});


test("dismisses removed sessions and recovers from a lost close response without recreating play", async ({ page, request }) => {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Expiry browser fixture", opening: "Welcome.",
    character: { name: "Mira", persona: "A patient librarian." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { workId } = await created.json();
  await page.goto("/studio");
  await page.getByLabel("Work:").selectOption(workId);
  await page.getByRole("listitem").filter({ hasText: "(head)" }).getByRole("button", { name: "Inspect" }).click();
  const player = page.getByRole("region", { name: "Interactive player" });
  const play = page.getByRole("button", { name: "Play this revision" });
  const close = page.getByRole("button", { name: "Close play session" });
  const session = page.getByText(/Play session .*dialogue session/);
  await play.click();
  await expect(session).toBeVisible();
  const first = (await session.innerText()).match(/Play session ([^;]+);/)?.[1];
  expect(first).toBeTruthy();
  await expect(player.getByText("Welcome.", { exact: false })).toBeVisible();
  expect((await request.delete(`/api/play-sessions/${first}`)).status()).toBe(204);
  await player.getByLabel("Message to character").fill("Is anyone there?");
  await player.getByRole("button", { name: "Send to character" }).click();
  await expect(player.getByText(/This session is no longer available/)).toBeVisible();
  await close.click();
  await expect(player).toBeHidden();
  await expect(page.getByText(/Could not close the play session/)).toHaveCount(0);
  await play.click();
  await expect(session).toBeVisible();
  expect(await session.innerText()).not.toContain(first!);

  await page.route("**/api/play-sessions/*", async (route) => {
    if (route.request().method() !== "DELETE") return route.fallback();
    const response = await route.fetch();
    expect(response.status()).toBe(204);
    await route.abort("failed");
  });
  await close.click();
  await expect(page.getByText(/Could not close the play session/)).toBeVisible();
  await page.unroute("**/api/play-sessions/*");
  await close.click();
  await expect(player).toBeHidden();
  await expect(page.getByText(/Could not close the play session/)).toHaveCount(0);
});

test("does not resend a committed capacity-limited reply after a failed feed refresh", async ({ page, request }) => {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Capacity recovery browser fixture", opening: "Welcome.",
    character: { name: "Mira", persona: "A patient librarian." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { workId } = await created.json();
  await page.goto("/studio");
  await page.getByLabel("Work:").selectOption(workId);
  await page.getByRole("listitem").filter({ hasText: "(head)" }).getByRole("button", { name: "Inspect" }).click();
  await page.getByRole("button", { name: "Play this revision" }).click();
  const player = page.getByRole("region", { name: "Interactive player" });
  await expect(player.getByText("Welcome.", { exact: false })).toBeVisible();

  // Commit through the real local app and substitute the bounded capacity
  // receipt. The next feed read is deliberately interrupted once.
  let posts = 0;
  page.on("request", (operation) => {
    if (operation.method() === "POST" && operation.url().endsWith("/messages")) posts += 1;
  });
  await page.route("**/api/play-sessions/*/messages", async (route) => {
    const response = await route.fetch();
    expect(response.ok(), await response.text()).toBeTruthy();
    const receipt = await response.json();
    expect(receipt.runId).toBeTruthy();
    await route.fulfill({ status: 409, json: { error: {
      code: "capacity_exceeded", message: "Reply retention capacity exceeded",
      context: { runRef: { runId: receipt.runId } },
    } } });
  }, { times: 1 });
  await page.route("**/api/play-sessions/*/feed", (route) => route.abort("failed"), { times: 1 });

  const composer = player.getByLabel("Message to character");
  const send = player.getByRole("button", { name: "Send to character" });
  await composer.fill("Remember this turn.");
  await send.click();
  await expect(player.getByRole("alert")).toContainText("Refresh failed");
  await expect(composer).toHaveValue("Remember this turn.");
  await expect(send).toBeDisabled();
  await expect(player.getByRole("button", { name: "Continue without replaying" })).toHaveCount(0);

  await player.getByRole("button", { name: "Refresh play session" }).click();
  await expect(player.getByText("Hello there.", { exact: false })).toHaveCount(1);
  await expect(composer).toHaveValue("");
  await expect(player.getByRole("alert")).toHaveCount(0);
  expect(posts).toBe(1);
});
