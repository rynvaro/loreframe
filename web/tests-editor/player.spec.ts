import { choosePreference, openStudioWork } from "./shell-helpers";
import { randomUUID } from "node:crypto";
import { expect, test, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { join } from "node:path";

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
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Versions", exact: true }).click();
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
    await choosePreference(page, "Appearance:", "dark");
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
  await choosePreference(page, "Appearance:", "light");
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
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Versions", exact: true }).click();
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
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Versions", exact: true }).click();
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

async function capturePlayer(page: Page, name: string) {
  const dir = process.env.LORE_PLAYER_EVIDENCE;
  if (!dir) return;
  mkdirSync(dir, { recursive: true });
  await page.screenshot({ path: join(dir, name + ".png"), animations: "disabled" });
}

test.describe("public player experience", () => {
  test.use({ viewport: { width: 1440, height: 960 }, hasTouch: true });

  test("uses the same saved tabletop action on desktop and at phone width", async ({ page, request }) => {
    const made = await request.post("/api/works", { data: {
      requestId: randomUUID(), title: "Sophie’s tabletop test", opening: "Dinner is almost ready.",
      character: { name: "Sophie", persona: "The host." },
    } });
    expect(made.ok(), await made.text()).toBeTruthy();
    const { workId, revisionId } = await made.json();
    const revisionURL = `/api/works/${workId}/revisions`;
    const edited = await request.post(revisionURL, { data: {
      requestId: randomUUID(), baseRevisionId: revisionId, operations: [
        { op: "upsert_asset", id: "art", asset: { kind: "image", catalogId: "living_room_v1" } },
        { op: "upsert_page", id: "room", page: { title: "Living room", layout: { kind: "scene", backgroundAssetId: "art", aspectRatio: 1.5 } } },
        { op: "upsert_variable", id: "dinner_served", variable: { type: "boolean", default: false } },
        { op: "upsert_action", id: "enter", action: { effects: [{ kind: "navigate", pageId: "room" }] } },
        { op: "upsert_action", id: "serve", action: { effects: [
          { kind: "set", variable: "dinner_served", value: true },
          { kind: "notify", text: "Dinner is on the table." },
        ] } },
        { op: "upsert_action", id: "return", action: { effects: [{ kind: "navigate", pageId: "chat" }] } },
        { op: "upsert_element", pageId: "chat", element: { id: "enter", kind: "button", actionId: "enter", label: "Enter the living room" } },
        { op: "upsert_element", pageId: "room", element: { id: "table", kind: "button", actionId: "serve", label: "Serve dinner" } },
        { op: "upsert_element", pageId: "room", element: { id: "return", kind: "button", actionId: "return", label: "Return to Sophie" } },
      ],
    } });
    expect(edited.ok(), await edited.text()).toBeTruthy();
    const before = await edited.json();
    const rect = { x: 0.39, y: 0.66, width: 0.22, height: 0.10 };
    const changed = await request.post(revisionURL, { data: {
      requestId: randomUUID(), baseRevisionId: before.revisionId, operations: [
        { op: "upsert_element", pageId: "room", element: { id: "table", kind: "hotspot", actionId: "serve", label: "Serve dinner", rect } },
      ],
    } });
    expect(changed.ok(), await changed.text()).toBeTruthy();
    const after = await changed.json();
    const oldDefinition = (await (await request.get(`${revisionURL}/${before.revisionId}`)).json()).definition;
    const definition = (await (await request.get(`${revisionURL}/${after.revisionId}`)).json()).definition;
    expect(definition.actions.serve).toEqual(oldDefinition.actions.serve);
    expect(definition.pages.room.elements.filter((element: { actionId: string }) => element.actionId === "serve"))
      .toEqual([{ id: "table", kind: "hotspot", actionId: "serve", label: "Serve dinner", rect }]);

    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(`/play/${workId}`);
      const start = page.waitForResponse(response =>
        new URL(response.url()).pathname === "/api/play-sessions" && response.request().method() === "POST" && response.ok());
      await page.getByRole("button", { name: "Start", exact: true }).click();
      expect((await start).request().postDataJSON()).toMatchObject({ revisionId: after.revisionId });
      await page.getByRole("button", { name: "Enter the living room", exact: true }).click();

      const table = page.getByRole("button", { name: "Serve dinner", exact: true });
      await expect(table).toHaveCount(1);
      await expect(page.locator(".lf-flow").getByRole("button", { name: "Serve dinner" })).toHaveCount(0);
      const visual = table.locator("..");
      if (width === 390) {
        await expect(visual).toHaveClass(/lf-expanded-target/);
      } else {
        await expect(visual).toHaveClass("lf-element");
      }
      await visual.scrollIntoViewIfNeeded();
      const box = await visual.boundingBox();
      if (!box) throw new Error("Missing tabletop rect");
      const activate = page.waitForResponse(response =>
        new URL(response.url()).pathname.endsWith("/actions") && response.request().postDataJSON()?.elementId === "table");
      if (width === 390) {
        // Tap outside the unchanged authored visual rect, but inside the
        // transparent extension of the same semantic button.
        expect(box.height).toBeLessThan(44);
        await page.touchscreen.tap(box.x + box.width / 2, box.y - 4);
      } else {
        await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
      }
      const activated = await activate;
      expect(activated.ok(), await activated.text()).toBeTruthy();
      expect(activated.request().postDataJSON()).toMatchObject({ pageId: "room", elementId: "table" });
      await expect(page.getByRole("status").filter({ hasText: "Dinner is on the table." })).toBeVisible();
      await page.getByText("Game state", { exact: true }).click();
      await expect(page.getByText("dinner_served", { exact: true }).locator("..").locator("dd")).toHaveText("true");
      await page.getByRole("button", { name: "Return to Sophie", exact: true }).click();
      await expect(page.getByText("Dinner is almost ready.", { exact: false })).toBeVisible();
    }
  });

  test("plays directly from the gallery, preserves a held action across preferences, and restarts explicitly", async ({ page, request }) => {
    const made = await request.post("/api/works", { data: {
      requestId: randomUUID(), title: "The Bookshop Letter", opening: "Mira welcomes you to the bookshop.",
      character: { name: "Mira", persona: "A patient bookseller." },
    } });
    expect(made.ok(), await made.text()).toBeTruthy();
    const { workId, revisionId } = await made.json();
    const edited = await request.post(`/api/works/${workId}/revisions`, { data: {
      requestId: randomUUID(), baseRevisionId: revisionId,
      operations: [
        { op: "upsert_asset", id: "art", asset: { kind: "image", catalogId: "bookshop_v1" } },
        { op: "upsert_page", id: "room", page: { title: "Bookshop · Afternoon", layout: { kind: "scene", backgroundAssetId: "art", aspectRatio: 1.5 } } },
        { op: "upsert_action", id: "open", action: { effects: [{ kind: "navigate", pageId: "room" }, { kind: "notify", text: "The parcel is on the table." }] } },
        { op: "upsert_action", id: "return", action: { effects: [{ kind: "navigate", pageId: "chat" }] } },
        { op: "upsert_element", pageId: "chat", element: { id: "open", kind: "button", actionId: "open", label: "Inspect the parcel" } },
        { op: "upsert_element", pageId: "room", element: { id: "return", kind: "hotspot", actionId: "return", label: "Return to conversation", rect: { x: .12, y: .12, width: .3, height: .3 } } },
      ],
    } });
    expect(edited.ok(), await edited.text()).toBeTruthy();
    const saved = await edited.json();
    const posts: string[] = [];
    page.on("request", req => {
      if (req.method() === "POST" && new URL(req.url()).pathname === "/api/play-sessions") posts.push(req.postData() ?? "");
    });

    await page.goto("/");
    const card = page.getByRole("link", { name: "Play: The Bookshop Letter", exact: true });
    await expect(card).toBeVisible();
    await capturePlayer(page, "player-gallery-desktop");
    await card.press("Enter");
    await expect(page).toHaveURL(new RegExp(`/play/${workId}$`));
    expect(posts).toHaveLength(0);
    const introRevision = page.getByText(`Saved revision ${saved.revisionId}.`, { exact: true });
    await expect(introRevision).toBeHidden();
    await page.getByText("Session details", { exact: true }).press("Enter");
    await expect(introRevision).toBeVisible();
    const created = page.waitForResponse(response =>
      new URL(response.url()).pathname === "/api/play-sessions" && response.request().method() === "POST" && response.ok());
    await page.getByRole("button", { name: "Start", exact: true }).press("Enter");
    const session = await (await created).json();
    const player = page.getByRole("region", { name: "Interactive player" });
    await expect(player.getByText("Mira welcomes you to the bookshop.", { exact: false })).toHaveCount(1);
    expect(posts).toHaveLength(1);
    expect(JSON.parse(posts[0])).toMatchObject({ workId, revisionId: saved.revisionId });
    const details = page.locator("details.lf-play-identifiers");
    await expect(details).not.toHaveAttribute("open");
    for (const id of [saved.revisionId, session.sessionId, session.dialogueSessionId]) {
      expect(id).toBeTruthy();
      await expect(page.getByText(id, { exact: false })).toBeHidden();
    }
    await details.locator("summary").press("Enter");
    for (const id of [saved.revisionId, session.sessionId, session.dialogueSessionId]) {
      await expect(details.getByText(id, { exact: false })).toBeVisible();
    }
    await details.locator("summary").press("Enter");
    await expect(page.getByText("Local dialogue inspection", { exact: true })).toHaveJSProperty("tagName", "SUMMARY");
    await expect(page.locator(".lf-player-inspection")).not.toHaveAttribute("open");
    await capturePlayer(page, "player-chat-desktop");

    let ready!: () => void;
    let release!: () => void;
    const received = new Promise<void>(resolve => { ready = resolve; });
    const hold = new Promise<void>(resolve => { release = resolve; });
    await page.route("**/api/play-sessions/*/actions", async route => {
      const response = await route.fetch();
      expect(response.ok(), await response.text()).toBeTruthy();
      ready();
      await hold;
      await route.fulfill({ response });
    }, { times: 1 });
    await player.getByRole("button", { name: "Inspect the parcel" }).press("Enter");
    await received;
    try {
      await choosePreference(page, "Language", "zh-CN");
      await choosePreference(page, "外观:", "dark");
      await expect(page.locator("html")).toHaveAttribute("lang", "zh-CN");
      await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
      const localized = page.getByRole("region", { name: "互动玩家" });
      await expect(localized.getByRole("button", { name: "Inspect the parcel" })).toBeDisabled();
      await expect(details.locator("summary")).toHaveText("会话诊断详情");
      await details.locator("summary").press("Enter");
      await expect(details.getByText(session.sessionId, { exact: false })).toBeVisible();
      await details.locator("summary").press("Enter");
      expect(posts).toHaveLength(1);
    } finally { release(); }
    const localized = page.getByRole("region", { name: "互动玩家" });
    await expect(localized.getByRole("heading", { name: "Bookshop · Afternoon" })).toBeVisible();
    await expect(localized.getByRole("status").filter({ hasText: "The parcel is on the table." })).toBeVisible();

    await page.setViewportSize({ width: 390, height: 844 });
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
    const art = localized.locator(".lf-scene-background");
    await expect(art).toBeVisible();
    await expect.poll(() => art.evaluate((image: HTMLImageElement) => image.naturalWidth)).toBeGreaterThan(0);
    const dimensions = await art.evaluate((element: HTMLImageElement) => ({
      drawn: element.clientWidth / element.clientHeight, approved: element.naturalWidth / element.naturalHeight,
    }));
    expect(dimensions.drawn).toBeCloseTo(dimensions.approved, 1);
    await capturePlayer(page, "player-scene-mobile-zh");
    await localized.getByRole("button", { name: "Return to conversation" }).tap();
    await expect(localized.getByText("Mira welcomes you to the bookshop.", { exact: false })).toHaveCount(1);
    await expect(localized.getByLabel("发给角色的消息")).toBeVisible();
    expect(posts).toHaveLength(1);

    const advance = await request.post(`/api/works/${workId}/revisions`, { data: {
      requestId: randomUUID(), baseRevisionId: saved.revisionId, operations: [{ op: "set_title", title: "The Second Letter" }],
    } });
    expect(advance.ok(), await advance.text()).toBeTruthy();
    const next = await advance.json();
    page.once("dialog", dialog => dialog.dismiss());
    await page.getByRole("button", { name: "重新开始", exact: true }).tap();
    await details.locator("summary").tap();
    await expect(details.getByText(session.sessionId, { exact: false })).toBeVisible();
    expect(posts).toHaveLength(1);

    page.once("dialog", dialog => dialog.accept());
    await page.getByRole("button", { name: "重新开始", exact: true }).tap();
    await expect(page.getByRole("heading", { name: "The Second Letter" })).toBeVisible();
    await expect(localized.getByLabel("发给角色的消息")).toBeVisible();
    await expect(details).not.toHaveAttribute("open");
    await expect.poll(() => posts.length).toBe(2);
    expect(JSON.parse(posts[1])).toMatchObject({ workId, revisionId: next.revisionId });
    expect((await request.get(`/api/play-sessions/${session.sessionId}`)).status()).toBe(404);
  });

  test("scrolls committed history with keyboard and touch without interrupting reading", async ({ page, request }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const made = await request.post("/api/works", { data: {
      requestId: randomUUID(), title: "A long conversation", opening: "Welcome to the library.",
      character: { name: "Mira", persona: "A patient librarian." },
    } });
    expect(made.ok(), await made.text()).toBeTruthy();
    const { workId } = await made.json();
    await page.goto(`/play/${workId}`);
    await page.getByRole("button", { name: "Start", exact: true }).click();

    const feed = page.getByRole("region", { name: "Conversation", exact: true });
    const composer = page.getByLabel("Message to character");
    const send = page.getByRole("button", { name: "Send to character" });
    const scrollTop = () => feed.evaluate(element => element.scrollTop);
    const distanceFromEnd = () => feed.evaluate(element => element.scrollHeight - element.clientHeight - element.scrollTop);
    const submit = async (turn: number) => {
      await composer.fill(`Library note ${turn}: ${"Tell me a little more about this place. ".repeat(6)}`);
      await send.click();
      await expect(feed.getByText("Hello there.", { exact: false })).toHaveCount(turn);
      await expect(composer).toHaveValue("");
    };

    await submit(1);
    await submit(2);
    await submit(3);
    await expect.poll(scrollTop).toBeGreaterThan(100);
    await expect.poll(distanceFromEnd).toBeLessThanOrEqual(4);
    await composer.press("Shift+Tab");
    await expect(feed).toBeFocused();
    await feed.press("Home");
    await expect.poll(scrollTop).toBe(0);
    await submit(4);
    await expect.poll(scrollTop).toBe(0);
    await feed.press("End");
    await expect.poll(distanceFromEnd).toBeLessThanOrEqual(4);
    await expect(feed.getByText("Hello there.", { exact: false }).last()).toBeInViewport();

    await feed.scrollIntoViewIfNeeded();
    const box = (await feed.boundingBox())!;
    const x = Math.round(box.x + box.width / 2);
    const touch = await page.context().newCDPSession(page);
    const swipe = async (start: number, distance: number) => {
      const y = Math.round(box.y + box.height * start);
      await touch.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
      for (let step = 1; step <= 8; step++) {
        await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => resolve())));
        await touch.send("Input.dispatchTouchEvent", {
          type: "touchMove", touchPoints: [{ x, y: Math.round(y + distance * step / 8) }],
        });
      }
      await touch.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    };
    try {
      await swipe(.25, 135);
      await expect.poll(distanceFromEnd).toBeGreaterThan(50);
      await swipe(.8, -240);
      await expect.poll(distanceFromEnd).toBeLessThanOrEqual(4);
    } finally {
      await touch.detach();
    }
  });
});
