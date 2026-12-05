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

test("Studio opens a real story card by keyboard and starts only the saved head through Play story", async ({ page, request }) => {
  const { workId, revisionId } = await seed(request, "The Quiet Bookshop");
  const posts: string[] = [];
  page.on("request", req => {
    if (req.method() === "POST" && new URL(req.url()).pathname === "/api/play-sessions") posts.push(req.postData() ?? "");
  });
  await page.setViewportSize({ width: 1440, height: 950 });
  await page.goto("/studio");
  const card = page.getByRole("listitem").filter({ has: page.getByRole("heading", { name: "The Quiet Bookshop", exact: true }) });
  await expect(card.getByRole("link", { name: "Play: The Quiet Bookshop" })).toHaveAttribute("href", `/play/${workId}`);
  await capture(page, "studio-library-desktop");
  await card.getByRole("button", { name: "Continue editing" }).press("Enter");
  await expect(page.getByRole("heading", { name: "AI Copilot" })).toBeVisible();
  await expect(page.getByText("The bookshop bell rings.", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Create a new character", exact: true }).press("Enter");
  await expect(page.getByLabel("Message to the creator")).toHaveValue("Create a new character");
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await page.getByRole("button", { name: "Properties", exact: true }).press("Enter");
  await expect(page.getByRole("heading", { name: "Work title" })).toBeVisible();
  await page.evaluate(() => window.scrollTo(0, 0));
  await capture(page, "studio-editor-desktop");

  expect(posts).toHaveLength(0);
  await page.getByRole("button", { name: "Play story", exact: true }).press("Enter");
  const session = page.getByText(/Play session .*dialogue session/);
  await expect(session).toBeVisible();
  expect(posts).toHaveLength(1);
  expect(JSON.parse(posts[0])).toMatchObject({ workId, revisionId });
  await page.getByRole("button", { name: "Play story", exact: true }).click();
  await expect(session).toBeVisible();
  expect(posts).toHaveLength(1);
  await page.getByRole("button", { name: "Close play session" }).click();
  await expect(session).toHaveCount(0);

  await page.getByRole("textbox", { name: "Title", exact: true }).fill("The Saved Bookshop");
  await page.getByRole("button", { name: "Play story", exact: true }).click();
  await page.getByRole("button", { name: "Save and continue" }).click();
  await expect(session).toBeVisible();
  const latest = await request.get(`/api/works/${workId}`).then(response => response.json());
  expect(latest.headRevisionId).not.toBe(revisionId);
  expect(posts).toHaveLength(2);
  expect(JSON.parse(posts[1])).toMatchObject({ workId, revisionId: latest.headRevisionId });
});

test.describe("Studio on a touch viewport", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test("touch editing preserves the draft across Chinese and theme changes", async ({ page, request }) => {
    const { workId } = await seed(request, "The Lantern Room");
    await page.goto("/studio");
    const card = page.getByRole("listitem").filter({ has: page.getByRole("heading", { name: "The Lantern Room" }) });
    await card.getByRole("button", { name: "Continue editing" }).tap();
    await page.getByRole("button", { name: "Title", exact: true }).tap();
    await page.getByRole("button", { name: "Properties", exact: true }).tap();
    const draft = page.getByRole("textbox", { name: "Title", exact: true });
    await draft.fill("Keep the authored text");
    await page.getByLabel("Language").selectOption("zh-CN");
    await page.getByLabel("外观:").selectOption("dark");
    await expect(page.locator("html")).toHaveAttribute("lang", "zh-CN");
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await expect(page.getByRole("textbox", { name: "标题", exact: true })).toHaveValue("Keep the authored text");
    await expect(page.getByRole("heading", { name: "AI 创作助手" })).toBeVisible();
    await expect(page.getByText("● 有未保存编辑")).toBeVisible();
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
    await page.getByRole("button", { name: "属性", exact: true }).tap();
    await capture(page, "studio-editor-mobile-zh");
    await page.getByRole("button", { name: "我的故事", exact: true }).tap();
    await expect(page.getByRole("alertdialog", { name: "未保存编辑" })).toContainText("返回故事库");
    await page.getByRole("button", { name: "取消", exact: true }).tap();
    await expect(page.getByRole("textbox", { name: "标题", exact: true })).toHaveValue("Keep the authored text");
    const before = await request.get(`/api/works/${workId}`).then(res => res.json());
    expect(before.title).toBe("The Lantern Room");
  });
});
