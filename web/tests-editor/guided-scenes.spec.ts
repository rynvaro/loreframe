import { randomUUID } from "node:crypto";
import { expect, test, type Page, type APIRequestContext } from "@playwright/test";
import { choosePreference } from "./shell-helpers";

async function seed(request: APIRequestContext) {
  const response = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Guided scenes", opening: "Hello.",
    character: { name: "Mira", persona: "A guide." },
  } });
  expect(response.ok(), await response.text()).toBeTruthy();
  return await response.json() as { workId: string; revisionId: string };
}

async function selectImage(page: Page, panel: string, id: string) {
  const chooser = page.getByRole("region", { name: panel, exact: true });
  await expect(chooser).toBeVisible();
  await chooser.getByRole("searchbox").fill(id);
  await chooser.getByRole("button", { name: id, exact: true }).click();
  await chooser.getByRole("button", { name: "Use this image", exact: true }).click();
  await expect(chooser).toBeHidden();
}

test("guided scene uses real aspect ratios, opens a draft preview, and preserves saved history", async ({ page, request }) => {
  const { workId, revisionId } = await seed(request);
  await page.goto(`/studio/works/${workId}`);
  await page.getByRole("button", { name: "Add scene", exact: true }).click();
  await page.getByRole("region", { name: "Add scene", exact: true })
    .getByRole("button", { name: "Cancel", exact: true }).click();
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);
  await page.getByRole("button", { name: "Add scene", exact: true }).click();
  await selectImage(page, "Add scene", "bookshop_v1");
  const canvas = page.locator(".studio-preview");
  await expect(canvas).toContainText("Draft preview");
  await expect(canvas.locator("img.lf-scene-background")).toHaveAttribute("src", /bookshop_v1/);
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);
  const preview = page.getByRole("button", { name: "Preview", exact: true });
  if (!await preview.isVisible()) await page.locator("summary").filter({ hasText: "Work tools" }).click();
  await preview.click();
  await expect(page.getByRole("button", { name: "Unsaved edits", exact: true })).toHaveAttribute("aria-pressed", "true");
  await expect(canvas.locator("img.lf-scene-background")).toHaveAttribute("src", /bookshop_v1/);
  await page.getByRole("button", { name: "Saved revision", exact: true }).click();
  await expect(canvas.locator("img.lf-scene-background")).toHaveCount(0);
  await page.getByRole("button", { name: "New scene", exact: true }).click();
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(canvas).toContainText("Saved preview");
  const first = (await (await request.get(`/api/works/${workId}`)).json()).headRevisionId;
  const read = async (id: string) => (await (await request.get(`/api/works/${workId}/revisions/${id}`)).json()).definition;
  const built = await read(first);
  const scene = Object.keys(built.pages).find(id => built.pages[id].layout.kind === "scene")!;
  const initialLayout = built.pages[scene].layout;
  expect(initialLayout.aspectRatio).toBe(1.5);
  expect(built.assets[initialLayout.backgroundAssetId].catalogId).toBe("bookshop_v1");

  await page.getByRole("button", { name: "Replace background", exact: true }).click();
  await selectImage(page, "Replace background", "parcel_v1");
  await expect(canvas).toContainText("Draft preview");
  await expect(canvas.locator("img.lf-scene-background")).toHaveAttribute("src", /parcel_v1/);
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(first);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(canvas).toContainText("Saved preview");
  const second = (await (await request.get(`/api/works/${workId}`)).json()).headRevisionId;
  const updated = await read(second);
  expect(updated.pages[scene].layout.aspectRatio).toBe(1.2);
  expect(updated.assets[updated.pages[scene].layout.backgroundAssetId].catalogId).toBe("parcel_v1");
  expect((await read(first)).pages[scene].layout).toEqual(initialLayout);
});

test("a late scene preview cannot replace a newer background; discarding a new scene falls back", async ({ page, request }) => {
  const { workId } = await seed(request);
  await page.goto(`/studio/works/${workId}`);
  let received!: () => void;
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  const arrived = new Promise<void>(resolve => { received = resolve; });
  await page.route(`**/api/works/${workId}/preview`, async route => {
    const payload = route.request().postDataJSON();
    if (payload.source.kind !== "manual" || JSON.stringify(payload).includes("parcel_v1") || !JSON.stringify(payload).includes("bookshop_v1")) return route.continue();
    const first = await route.fetch();
    received();
    await held;
    await route.fulfill({ response: first });
  });
  await page.getByRole("button", { name: "Add scene", exact: true }).click();
  await selectImage(page, "Add scene", "bookshop_v1");
  try {
    await arrived;
    await page.getByRole("button", { name: "Replace background", exact: true }).click();
    await selectImage(page, "Replace background", "parcel_v1");
    await expect(page.locator(".studio-preview img.lf-scene-background")).toHaveAttribute("src", /parcel_v1/);
  } finally { release(); }
  await expect(page.locator(".studio-preview img.lf-scene-background")).toHaveAttribute("src", /parcel_v1/);
  const tools = page.locator("summary").filter({ hasText: "Work tools" });
  const discard = page.getByRole("button", { name: "Discard", exact: true });
  if (!await discard.isVisible() && await tools.isVisible()) await tools.click();
  await discard.click();
  await page.getByRole("button", { name: "Discard and continue", exact: true }).click();
  await expect(page.getByText("The selected page is no longer in this draft. Preview shows the entry page.")).toBeVisible();
  await expect(page.locator(".studio-preview")).toContainText("Hello.");
});

test("guided scene picker and canvas work on phone in Chinese and dark mode", async ({ page, request }, info) => {
  const { workId } = await seed(request);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/studio/works/${workId}`);
  await choosePreference(page, "Appearance:", "dark");
  await choosePreference(page, "Language", "zh-CN");
  const workspace = page.getByRole("button", { name: "工作区", exact: true });
  if (await workspace.isVisible() && await workspace.getAttribute("aria-expanded") === "false") await workspace.click();
  await page.getByRole("button", { name: "添加场景", exact: true }).click();
  const picker = page.getByRole("region", { name: "添加场景", exact: true });
  await picker.getByRole("searchbox").fill("parcel_v1");
  await picker.getByRole("button", { name: "parcel_v1", exact: true }).click();
  await expect(picker.getByRole("button", { name: "使用这张图" })).toBeVisible();
  await page.screenshot({ path: info.outputPath("guided-picker-390-zh-dark.png"), fullPage: true });
  await picker.getByRole("button", { name: "使用这张图" }).click();
  await expect(page.locator(".studio-preview img.lf-scene-background")).toHaveAttribute("src", /parcel_v1/);
  await expect(page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).resolves.toBe(true);
  await page.screenshot({ path: info.outputPath("guided-canvas-390-zh-dark.png"), fullPage: true });
});
