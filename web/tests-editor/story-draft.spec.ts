import { randomUUID } from "node:crypto";
import { expect, test, type Page } from "@playwright/test";
import { choosePreference } from "./shell-helpers";

async function openNewDraft(page: Page) {
  await page.goto("/studio/new");
  await page.getByRole("button", { name: "Start a draft" }).click();
  await expect(page).toHaveURL(/\/studio\/drafts\/[\w-]+$/);
  await expect(page.getByLabel("Title", { exact: true })).toBeVisible();
  return new URL(page.url()).pathname.split("/").at(-1)!;
}

test("manual drafts survive reload, protect unsaved edits, and establish initial worldbook on confirmation", async ({ page, request }) => {
  const writes: string[] = [];
  page.on("request", r => {
    if (r.method() === "POST" && new URL(r.url()).pathname === "/api/story-drafts") writes.push(r.url());
  });
  await page.goto("/studio/new");
  await page.reload();
  await expect(page.getByRole("button", { name: "Start a draft" })).toBeVisible();
  expect(writes).toHaveLength(0);
  await page.getByRole("button", { name: "Start a draft" }).click();
  await expect(page).toHaveURL(/\/studio\/drafts\/[\w-]+$/);
  const draftId = new URL(page.url()).pathname.split("/").at(-1)!;
  const title = "Manual tide " + randomUUID();
  await page.getByRole("button", { name: "Manual", exact: true }).click();
  await page.getByLabel("Title", { exact: true }).fill(title);
  await page.getByLabel("Story idea").fill("海边故事");
  await page.getByRole("button", { name: "Add entry" }).click();
  const trigger = page.getByRole("textbox", { name: "Trigger words" });
  await trigger.dispatchEvent("compositionstart");
  await trigger.fill("灯塔");
  await trigger.press("Enter");
  await expect(trigger).toHaveValue("灯塔");
  await trigger.dispatchEvent("compositionend");
  await trigger.press("Enter");
  await expect(page.getByRole("button", { name: "灯塔", exact: true })).toBeVisible();
  await page.getByLabel("Setting text").fill("A hidden door.");
  await page.once("dialog", dialog => void dialog.dismiss());
  await page.getByRole("link", { name: "Assets", exact: true }).click();
  await expect(page).toHaveURL(new RegExp(draftId + "$"));
  await page.getByRole("button", { name: "Save draft" }).click();
  await expect(page.getByRole("button", { name: "Save draft" })).toBeDisabled();
  await page.getByRole("link", { name: "Back to My stories" }).click();
  await expect(page.getByRole("region", { name: "Unfinished drafts" }).getByRole("link", { name: "Continue draft: " + title })).toBeVisible();
  await page.getByRole("link", { name: "Continue draft: " + title }).click();
  await expect(page.getByLabel("Story idea")).toHaveValue("海边故事");
  await expect(page.getByLabel("Setting text")).toHaveValue("A hidden door.");
  const before = await (await request.get("/api/works")).json();
  expect(before.items.some((item: { title: string }) => item.title === title)).toBe(false);
  await page.getByLabel("First character name").fill("Mira");
  await page.getByLabel("Character persona").fill("A guide.");
  await page.getByLabel("Opening", { exact: true }).fill("Welcome.");
  await page.getByRole("button", { name: "Create story", exact: true }).click();
  await expect(page).toHaveURL(/\/studio\/works\/[\w-]+$/);
  const saved = await (await request.get("/api/story-drafts/" + draftId)).json();
  expect(saved.state).toBe("converted");
  const work = await (await request.get(`/api/works/${saved.workId}/revisions/${saved.revisionId}`)).json();
  expect(work.definition.worldbook.initial_lore_1).toMatchObject({ keywords: ["灯塔"], content: "A hidden door." });
  expect(work.definition.opening.text).toBe("Welcome.");
  expect(writes).toHaveLength(1);
});

test("stale discard preserves local text and requires explicit confirmation against the later version", async ({ page, request }) => {
  const id = await openNewDraft(page);
  await page.getByLabel("Title", { exact: true }).fill("Local edit");
  const changed = await request.put("/api/story-drafts/" + id, { data: {
    requestId: randomUUID(), expectedVersion: 1, content: { title: "Other tab" },
  } });
  expect(changed.ok(), await changed.text()).toBeTruthy();
  page.once("dialog", dialog => void dialog.accept());
  await page.getByRole("button", { name: "Discard draft" }).click();
  await expect(page.getByRole("region", { name: "Latest saved draft" })).toContainText("Other tab");
  await expect(page.getByLabel("Title", { exact: true })).toHaveValue("Local edit");
  await expect(page.getByRole("button", { name: "Discard draft" })).toBeDisabled();
  await page.getByRole("button", { name: "Keep my edits against latest version" }).click();
  await expect(page.getByLabel("Title", { exact: true })).toHaveValue("Local edit");
  page.once("dialog", dialog => void dialog.accept());
  await page.getByRole("button", { name: "Discard draft" }).click();
  await expect(page).toHaveURL(/\/studio$/);
  expect((await (await request.get("/api/story-drafts/" + id)).json()).state).toBe("discarded");
});

test("an unavailable model leaves manual editing and creation usable", async ({ page }) => {
  await openNewDraft(page);
  await page.getByLabel("Story idea").fill("Idea");
  await page.getByRole("button", { name: "Generate draft" }).click();
  await expect(page.getByRole("alert")).toContainText("AI is unavailable");
  await page.getByRole("button", { name: "Manual", exact: true }).click();
  await page.getByLabel("Title", { exact: true }).fill("Offline manual");
  await page.getByLabel("First character name").fill("Mira");
  await page.getByLabel("Character persona").fill("A guide.");
  await page.getByLabel("Opening", { exact: true }).fill("Welcome.");
  await page.getByRole("button", { name: "Create story", exact: true }).click();
  await expect(page).toHaveURL(/\/studio\/works\//);
});

test("draft editing is usable in both locales and themes at desktop and phone widths", async ({ page }, info) => {
  await openNewDraft(page);
  await page.getByLabel("Story idea").fill("A lighthouse at low tide.");
  await page.getByLabel("Title", { exact: true }).fill("The Last Light");
  await page.getByRole("button", { name: "Add entry" }).click();
  await page.getByLabel("Setting text").fill("Low tide reveals a hidden door.");
  await page.getByRole("button", { name: "Save draft" }).click();
  await expect(page.getByRole("button", { name: "Save draft" })).toBeDisabled();
  const prefs = [
    { width: 1440, height: 900, locale: "en-US", theme: "light" },
    { width: 390, height: 844, locale: "en-US", theme: "dark" },
    { width: 1440, height: 900, locale: "zh-CN", theme: "dark" },
    { width: 390, height: 844, locale: "zh-CN", theme: "light" },
  ];
  let locale = "en-US";
  for (const setup of prefs) {
    await page.setViewportSize({ width: setup.width, height: setup.height });
    await choosePreference(page, locale === "en-US" ? "Language" : "语言", setup.locale);
    locale = setup.locale;
    await choosePreference(page, locale === "en-US" ? "Appearance:" : "外观:", setup.theme);
    await expect(page.getByRole("heading", { name: locale === "en-US" ? "Initial worldbook" : "初始世界书" })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.screenshot({ path: info.outputPath(`${setup.width}-${locale}-${setup.theme}.png`), fullPage: true });
  }
});

test("lost confirmation retries the same request and opens the original saved story", async ({ page, request }) => {
  const id = await openNewDraft(page);
  await page.getByLabel("Title", { exact: true }).fill("Recover confirmation");
  await page.getByLabel("First character name").fill("Ava");
  await page.getByLabel("Character persona").fill("Guide.");
  await page.getByLabel("Opening", { exact: true }).fill("Welcome.");
  const bodies: string[] = [];
  await page.route("**/api/story-drafts/*/confirm", async route => {
    bodies.push(route.request().postData() ?? "");
    if (bodies.length !== 1) return route.continue();
    const committed = await route.fetch();
    expect(committed.ok(), await committed.text()).toBeTruthy();
    await route.abort();
  });
  await page.getByRole("button", { name: "Create story", exact: true }).click();
  await expect(page.getByRole("button", { name: "Retry original request" })).toBeVisible();
  const before = await (await request.get("/api/story-drafts/" + id)).json();
  expect(before.state).toBe("converted");
  await page.getByRole("button", { name: "Retry original request" }).click();
  await page.getByRole("link", { name: "Open saved story" }).click();
  await expect(page).toHaveURL(new RegExp(`/studio/works/${before.workId}$`));
  expect(bodies).toEqual([bodies[0], bodies[0]]);
});

test("a newer save after flushing edits is not silently used for Create story", async ({ page, request }) => {
  const id = await openNewDraft(page);
  await page.getByLabel("Title", { exact: true }).fill("My title");
  await page.getByLabel("First character name").fill("Ava");
  await page.getByLabel("Character persona").fill("Guide.");
  await page.getByLabel("Opening", { exact: true }).fill("Welcome.");
  let confirms = 0;
  page.on("request", r => { if (r.method() === "POST" && r.url().endsWith(`/${id}/confirm`)) confirms++; });
  await page.route(`**/api/story-drafts/${id}`, async route => {
    if (route.request().method() !== "PUT") return route.continue();
    const saved = await route.fetch();
    expect(saved.ok()).toBeTruthy();
    const latest = await request.put(`/api/story-drafts/${id}`, { data: {
      requestId: randomUUID(), expectedVersion: 2, content: { title: "Other tab" },
    } });
    expect(latest.ok(), await latest.text()).toBeTruthy();
    await route.fulfill({ response: saved });
  });
  await page.getByRole("button", { name: "Create story", exact: true }).click();
  await expect(page.getByRole("region", { name: "Latest saved draft" })).toContainText("Other tab");
  await expect(page.getByLabel("Title", { exact: true })).toHaveValue("My title");
  expect(confirms).toBe(0);
});
