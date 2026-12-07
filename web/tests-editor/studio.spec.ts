import { choosePreference, openStudioWork, revealWorkLink } from "./shell-helpers";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { randomUUID } from "node:crypto";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

async function capture(page: Page, name: string) {
  const directory = process.env.LORE_STUDIO_EVIDENCE;
  if (!directory) return;
  mkdirSync(directory, { recursive: true });
  await page.screenshot({ path: join(directory, name + ".png"), animations: "disabled" });
}
async function seed(request: APIRequestContext, title: string) {
  const response = await request.post("/api/works", { data: {
    requestId: randomUUID(), title, opening: "The bookshop bell rings.",
    character: { name: "Mira", persona: "A patient bookseller." },
  } });
  expect(response.ok(), await response.text()).toBeTruthy();
  return await response.json() as { workId: string; revisionId: string };
}

test("Studio opens a real story card by keyboard and opens pinned play in a new tab without touching the draft or creator", async ({ page, request }) => {
  const { workId, revisionId } = await seed(request, "The Quiet Bookshop");
  const posts: string[] = [];
  page.on("request", req => {
    if (req.method() === "POST" && new URL(req.url()).pathname === "/api/play-sessions") posts.push(req.postData() ?? "");
  });
  await page.setViewportSize({ width: 1440, height: 950 });
  await page.goto("/studio");
  const editingLink = await revealWorkLink(page, `/studio/works/${workId}`);
  const card = page.getByRole("listitem").filter({ has: editingLink });
  await expect(card.getByRole("heading", { name: "The Quiet Bookshop", exact: true })).toBeVisible();
  await expect(card.getByRole("link", { name: "Play: The Quiet Bookshop" })).toHaveAttribute("href", `/play/${workId}`);
  await capture(page, "studio-library-desktop");
  await card.getByRole("link", { name: "Continue editing" }).press("Enter");
  await expect(page.getByRole("heading", { name: "AI Create" })).toBeVisible();
  await expect(page.getByRole("log")).toBeVisible();
  await page.getByRole("button", { name: "Create a new character", exact: true }).press("Enter");
  await expect(page.getByLabel("Message to the creator")).toHaveValue("Create a new character");
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Work title" })).toBeVisible();
  await page.evaluate(() => window.scrollTo(0, 0));
  await capture(page, "studio-editor-desktop");

  await page.getByRole("textbox", { name: "Title", exact: true }).fill("The Unsaved Bookshop");
  const [play] = await Promise.all([
    page.waitForEvent("popup"),
    page.getByRole("link", { name: /Play saved/ }).press("Enter"),
  ]);
  const played: string[] = [];
  play.on("request", req => {
    if (req.method() === "POST" && new URL(req.url()).pathname === "/api/play-sessions") played.push(req.postData() ?? "");
  });
  await expect(play).toHaveURL(new RegExp(`/play/${workId}\\?revision=${revisionId}$`));
  await expect(play.getByRole("heading", { name: "The Quiet Bookshop" })).toBeVisible();
  await expect(play.getByRole("region", { name: "Interactive player" })).toHaveCount(0);
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Interactive player" })).toHaveCount(0);
  await expect(page.getByRole("textbox", { name: "Title", exact: true })).toHaveValue("The Unsaved Bookshop");
  await expect(page.getByLabel("Message to the creator")).toHaveValue("Create a new character");
  expect((await request.get(`/api/works/${workId}`).then(response => response.json())).headRevisionId).toBe(revisionId);
  expect(posts).toHaveLength(0);
  expect(played).toHaveLength(0);

  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText(/Saved as revision/)).toBeVisible();
  await expect(play.getByRole("button", { name: "Start", exact: true })).toBeVisible();
  await play.getByRole("button", { name: "Start", exact: true }).click();
  await expect(play.getByRole("region", { name: "Interactive player" })).toBeVisible();
  expect(played.map(body => JSON.parse(body).revisionId)).toEqual([revisionId]);
  play.once("dialog", dialog => dialog.accept());
  await play.getByRole("button", { name: "Restart", exact: true }).click();
  await expect.poll(() => played.map(body => JSON.parse(body).revisionId)).toEqual([revisionId, revisionId]);
  await expect(play.getByRole("region", { name: "Interactive player" })).toBeVisible();
  await play.getByRole("button", { name: "Close play session" }).click();
  await play.reload();
  await expect(play.getByRole("heading", { name: "The Quiet Bookshop" })).toBeVisible();
  expect(played).toHaveLength(2);
});

test("a manual save receipt never takes space from the AI workspace", async ({ page, request }) => {
  const { workId, revisionId } = await seed(request, "Save receipt fixture");
  await page.setViewportSize({ width: 1440, height: 760 });
  await page.goto(`/studio/works/${workId}`);
  const log = page.getByRole("log");
  const ai = page.getByRole("button", { name: "AI Create", exact: true });
  const dock = page.locator(".studio-compose-dock");
  // Keep the same selected resource on both sides of the save so the
  // legitimate editing-context row in the composer is present in both.
  const title = page.getByRole("button", { name: "Title", exact: true });
  await title.click();
  await ai.click();
  await expect(page.getByText("Editing context: Work title", { exact: true })).toBeVisible();
  const before = { log: (await log.boundingBox())!, dock: (await dock.boundingBox())! };

  await title.click();
  await page.getByRole("textbox", { name: "Title", exact: true }).fill("Manually saved title");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  const receipt = page.locator(".studio-revision-receipt");
  await expect(receipt.getByText("Changes saved", { exact: true })).toBeVisible();
  const { headRevisionId } = await (await request.get(`/api/works/${workId}`)).json();
  expect(headRevisionId).not.toBe(revisionId);
  await ai.click();

  await expect(receipt.getByText("Changes saved", { exact: true })).toBeVisible();
  await expect(page.locator("main").getByText(/Saved as revision/)).toHaveCount(0);
  const after = { log: (await log.boundingBox())!, dock: (await dock.boundingBox())! };
  expect(after.log.y).toBeCloseTo(before.log.y);
  expect(after.log.height).toBeCloseTo(before.log.height);
  expect(after.dock.y).toBeCloseTo(before.dock.y);

  await receipt.getByRole("button", { name: "View versions" }).click();
  await expect(page.getByRole("region", { name: "Versions", exact: true })).toBeVisible();
  await expect(page.getByText(`Saved as revision ${headRevisionId}.`, { exact: true })).toBeVisible();
  await ai.click();
  await expect(receipt).toHaveCount(0);
});

test.describe("Studio on a touch viewport", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test("touch editing preserves the draft across Chinese and theme changes", async ({ page, request }) => {
    const { workId } = await seed(request, "The Lantern Room");
    await page.goto("/studio");
    const link = await revealWorkLink(page, `/studio/works/${workId}`);
    await expect(link).toHaveAccessibleName("Continue editing");
    await link.tap();
    await page.getByRole("button", { name: "Title", exact: true }).tap();
    const draft = page.getByRole("textbox", { name: "Title", exact: true });
    await draft.fill("Keep the authored text");
    await choosePreference(page, "Language", "zh-CN");
    await choosePreference(page, "外观:", "dark");
    await expect(page.locator("html")).toHaveAttribute("lang", "zh-CN");
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await expect(page.getByRole("textbox", { name: "标题", exact: true })).toHaveValue("Keep the authored text");
    await page.getByRole("button", { name: "AI 创作", exact: true }).tap();
    await expect(page.getByRole("heading", { name: "AI 创作" })).toBeVisible();
    await page.getByRole("button", { name: "标题", exact: true }).tap();
    await expect(page.getByRole("textbox", { name: "标题", exact: true })).toHaveValue("Keep the authored text");
    await expect(page.getByText("● 有未保存编辑")).toBeVisible();
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
    await capture(page, "studio-editor-mobile-zh");
    await page.getByRole("button", { name: "我的故事", exact: true }).tap();
    await expect(page.getByRole("alertdialog", { name: "未保存编辑" })).toContainText("离开创作者工作台前");
    await page.getByRole("button", { name: "取消", exact: true }).tap();
    await expect(page.getByRole("textbox", { name: "标题", exact: true })).toHaveValue("Keep the authored text");
    const before = await request.get(`/api/works/${workId}`).then(res => res.json());
    expect(before.title).toBe("The Lantern Room");
  });
});

test("returning to My stories refreshes saved titles but never shows an abandoned draft", async ({ page, request }) => {
  const oldTitle = "Library metadata fixture";
  const { workId } = await seed(request, oldTitle);
  await page.goto("/studio");
  const ownCard = async () => page.getByRole("listitem").filter({
    has: await revealWorkLink(page, `/studio/works/${workId}`),
  });
  const expectTitle = async (title: string) => {
    await expect((await ownCard()).getByRole("heading", { name: title, exact: true })).toBeVisible();
  };
  const openCard = async (title: string) => {
    await expectTitle(title);
    await (await ownCard()).getByRole("link", { name: "Continue editing" }).click();
  };
  const field = page.getByRole("textbox", { name: "Title", exact: true });
  const openTitle = async () => page.getByRole("button", { name: "Title", exact: true }).click();
  const library = page.getByRole("button", { name: "My stories", exact: true });
  const savedTitle = "Saved card title";
  await openCard(oldTitle);
  await openTitle();
  await field.fill(savedTitle);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText(/Saved as revision/)).toBeVisible();
  await library.click();
  await expectTitle(savedTitle);
  await expect((await ownCard()).getByRole("heading", { name: oldTitle, exact: true })).toHaveCount(0);

  await openCard(savedTitle);
  await openTitle();
  await field.fill("Discarded card draft");
  await library.click();
  await page.getByRole("button", { name: "Discard and continue" }).click();
  await expectTitle(savedTitle);
  await expect(page.getByRole("heading", { name: "Discarded card draft", exact: true })).toHaveCount(0);

  await openCard(savedTitle);
  await openTitle();
  await field.fill("Saved on departure");
  await library.click();
  await page.getByRole("button", { name: "Save and continue" }).click();
  await expectTitle("Saved on departure");
  await expect((await ownCard()).getByRole("heading", { name: savedTitle, exact: true })).toHaveCount(0);
});

test("Studio localizes invalid numeric and JSON input without changing the draft", async ({ page, request }) => {
  const { workId, revisionId } = await seed(request, "Local validation fixture");
  const edited = await request.post(`/api/works/${workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: revisionId,
    operations: [{ op: "upsert_variable", id: "counter", variable: { type: "integer", default: 0 } }],
  } });
  expect(edited.ok(), await edited.text()).toBeTruthy();
  await page.goto("/studio");
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Advanced", exact: true }).click();
  await page.getByRole("button", { name: "counter (integer)", exact: true }).click();
  await page.getByRole("textbox", { name: "Default (JSON literal)", exact: true }).fill("1.25");
  await expect(page.getByText("expected a safe integer, got 1.25", { exact: true })).toBeVisible();
  await choosePreference(page, "Language", "zh-CN");
  const value = page.getByRole("textbox", { name: "默认值（JSON 字面量）", exact: true });
  await expect(value).toHaveValue("1.25");
  await expect(page.getByText("需要安全整数，当前输入为 1.25")).toBeVisible();
  await value.fill("bad-json");
  await expect(page.getByText("不是有效的 JSON：bad-json")).toBeVisible();
  await value.fill("");
  await expect(page.getByText("必须填写值", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "保存", exact: true })).toBeDisabled();
});

test("a missing pinned revision never falls back to the latest version", async ({ page, request }) => {
  const { workId } = await seed(request, "Pinned version fixture");
  const response = page.waitForResponse(response => response.url().endsWith("/revisions/rev_missing"));
  await page.goto(`/play/${workId}?revision=rev_missing`);
  expect((await response).status()).toBe(404);
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(page.getByRole("button", { name: "Start", exact: true })).toHaveCount(0);
});

test("saved play waits for a committed but unread head and opens the reconciled revision", async ({ page, request }) => {
  const { workId, revisionId } = await seed(request, "Unread head fixture");
  const playMutations: string[] = [];
  page.on("request", req => {
    if (req.method() !== "GET" && new URL(req.url()).pathname.startsWith("/api/play-sessions")) playMutations.push(req.method());
  });
  await page.goto("/studio");
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await page.getByRole("textbox", { name: "Title", exact: true }).fill("Committed by the server");
  const savedPlay = page.getByRole("link", { name: /Play saved/ });
  await expect(savedPlay).toHaveAttribute("href", `/play/${workId}?revision=${revisionId}`);
  let committed = "";
  let releaseRead!: () => void;
  let enteredRead!: () => void;
  const readHeld = new Promise<void>(resolve => { releaseRead = resolve; });
  const readStarted = new Promise<void>(resolve => { enteredRead = resolve; });
  let failedHeadRead = false;
  await page.route(`**/api/works/${workId}/revisions`, async route => {
    if (route.request().method() !== "POST") return route.continue();
    const response = await route.fetch();
    committed = (await response.json()).revisionId;
    await route.fulfill({ response });
  });
  await page.route(`**/api/works/${workId}`, async route => {
    if (!committed || failedHeadRead) return route.continue();
    failedHeadRead = true;
    enteredRead();
    await readHeld;
    return route.fulfill({ status: 503, json: { error: { code: "execution_failed", message: "fixture read failure" } } });
  });
  await page.getByRole("button", { name: "Save", exact: true }).click();
  const pendingPlay = page.getByRole("button", { name: "Play saved unavailable while confirming the current version" });
  try {
    await readStarted;
    await expect(pendingPlay).toBeDisabled();
    await expect(savedPlay).toHaveCount(0);
  } finally {
    releaseRead();
  }
  await expect(page.getByText(/The save committed, but the current head could not be read/)).toBeVisible();
  expect(committed).toMatch(/^rev_/);
  await expect(pendingPlay).toBeDisabled();
  await expect(savedPlay).toHaveCount(0);
  await page.getByRole("button", { name: "Versions", exact: true }).click();
  const original = page.getByRole("listitem").filter({ hasText: "Unread head fixture" });
  await original.getByRole("button", { name: "Inspect", exact: true }).click();
  await expect(page.getByRole("link", { name: /Play this revision/ })).toHaveAttribute("href", `/play/${workId}?revision=${revisionId}`);
  await choosePreference(page, "Language", "zh-CN");
  await expect(page.getByText(/保存已提交，但无法读取当前版本/)).toBeVisible();
  await expect(page.getByRole("alert").filter({ hasText: committed })).toContainText("fixture read failure");
  await page.getByRole("button", { name: "重载当前版本", exact: true }).click();
  await expect(page.getByText(`已重载当前版本 ${committed}。`, { exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Committed by the server", exact: true }).first()).toBeVisible();
  const currentPlay = page.getByRole("link", { name: "游玩已保存版本（在新标签页打开）", exact: true });
  await expect(currentPlay).toHaveAttribute("href", `/play/${workId}?revision=${committed}`);
  const [play] = await Promise.all([page.waitForEvent("popup"), currentPlay.click()]);
  expect(new URL(play.url()).searchParams.get("revision")).toBe(committed);
  await expect(play.getByRole("heading", { name: "Committed by the server", exact: true })).toBeVisible();
  await expect(play.getByRole("region", { name: "Interactive player" })).toHaveCount(0);
  expect(playMutations).toEqual([]);
});

test("AI Create identifies the current named resource and preserves draft text across views", async ({ page, request }) => {
  const { workId, revisionId } = await seed(request, "Context fixture");
  const saved = await request.post(`/api/works/${workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: revisionId,
    operations: [
      { op: "upsert_page", id: "internal_reading", page: { title: "Reading corner", layout: { kind: "chat", characterId: "character_1" } } },
      { op: "upsert_page", id: "internal_kitchen", page: { title: "Kitchen", layout: { kind: "chat", characterId: "character_1" } } },
    ],
  } });
  expect(saved.ok(), await saved.text()).toBeTruthy();
  await page.goto(`/studio/works/${workId}`);
  await page.getByRole("button", { name: "Reading corner", exact: true }).click();
  await expect(page.getByRole("textbox", { name: "Page title" })).toHaveValue("Reading corner");
  await page.getByRole("textbox", { name: "Page title" }).fill("Reading corner draft");
  await page.getByRole("button", { name: "AI Create", exact: true }).click();
  await expect(page.getByText("Editing context: Reading corner draft", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Kitchen", exact: true }).click();
  await page.getByRole("button", { name: "AI Create", exact: true }).click();
  await expect(page.getByText("Editing context: Kitchen", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Reading corner draft", exact: true }).click();
  await expect(page.getByRole("textbox", { name: "Page title" })).toHaveValue("Reading corner draft");
});
