import { randomUUID } from "node:crypto";
import { expect, test, type Locator, type Page } from "@playwright/test";
import type { WorkDefinition } from "../src/api";
import { choosePreference } from "./shell-helpers";

const button = (scope: Page | Locator, name: string) => scope.getByRole("button", { name, exact: true });
const guide = (page: Page, name: string) => page.getByRole("region", { name, exact: true });

async function chooseImage(page: Page, mode: string, id: string) {
  const panel = guide(page, mode);
  await panel.getByRole("searchbox").fill(id);
  await button(panel, id).click();
  await button(panel, "Use this image").click();
  await expect(panel).toBeHidden();
}
async function interaction(page: Page, label: string, kind: string) {
  await button(page, "Add interaction").click();
  const panel = guide(page, "Add interaction");
  await panel.getByLabel("Label", { exact: true }).fill(label);
  await panel.getByLabel("What happens?").selectOption(kind);
  return panel;
}

test("composes chat, scene image, text and four interaction choices in the draft and saves once", async ({ page, request }) => {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Guided authoring", opening: "Hello.", character: { name: "Mira", persona: "A guide." },
  } });
  const { workId, revisionId } = await created.json();
  const url = "/api/works/" + workId;
  const seeded = await request.post(url + "/revisions", { data: {
    requestId: randomUUID(), baseRevisionId: revisionId,
    operations: [
      { op: "upsert_variable", id: "credits", variable: { type: "number", default: 0 } },
      { op: "upsert_character", id: "other", character: { name: "Other", persona: "Not the opening character." } },
    ],
  } });
  expect(seeded.ok(), await seeded.text()).toBeTruthy();
  const baseline = (await seeded.json()).revisionId;
  const before = async () => (await (await request.get(url)).json()).headRevisionId;
  await page.goto("/studio/works/" + workId);
  await button(page, "Add page or scene").click();
  await button(page, "Add chat page").click();
  const chat = guide(page, "Add chat page");
  await chat.getByLabel("Page title").fill("A later conversation");
  await button(chat, "Add to draft").click();
  await expect(chat.getByText("Choose the opening character.")).toBeVisible();
  await expect(chat.getByLabel("Page title")).toHaveValue("A later conversation");
  await expect(chat.getByRole("option", { name: "Other" })).toHaveCount(0);
  await chat.getByLabel("Character").selectOption({ label: "Mira" });
  await button(chat, "Add to draft").click();
  await expect(button(page, "A later conversation")).toHaveAttribute("aria-current", "true");

  await button(page, "Add image").click();
  await button(guide(page, "Add image"), "Cancel").click();
  await expect(page.getByText("No elements on this page yet.")).toBeVisible();
  expect(await before()).toBe(baseline);
  await button(page, "Add image").click();
  await chooseImage(page, "Add image", "bookshop_v1");
  await button(page, "Add page or scene").click();
  await button(page, "Add scene").click();
  await chooseImage(page, "Add scene", "bookshop_v1");
  await button(page, "Add image").click();
  await chooseImage(page, "Add image", "bookshop_v1");
  const canvas = page.locator(".studio-preview");
  await expect(canvas.locator('img[src*="bookshop_v1"]')).toHaveCount(2);

  await page.getByRole("button", { name: "Add text to New scene" }).click();
  const text = guide(page, "Add text");
  await text.getByLabel("Text", { exact: true }).fill("Look closely at the books.");
  await text.getByLabel("Initial placement").selectOption("top");
  await button(text, "Add to draft").click();
  await expect(canvas.getByText("Look closely at the books.").last()).toBeVisible();

  const nav = await interaction(page, "Talk to Mira", "navigate");
  await nav.getByLabel("Target page").selectOption({ label: "A later conversation" });
  await button(nav, "Add to draft").click();
  const inspector = page.locator(".studio-properties");
  const actionId = await inspector.getByRole("combobox", { name: "Action", exact: true }).inputValue();
  await inspector.getByLabel("Element kind").selectOption("hotspot");
  await expect(inspector.getByRole("combobox", { name: "Action", exact: true })).toHaveValue(actionId);

  const notify = await interaction(page, "Read the sign", "notify");
  await notify.getByLabel("Notification text").fill("The store is open.");
  await button(notify, "Add to draft").click();
  const reused = await interaction(page, "Take the side door", "reuse");
  await reused.getByRole("combobox", { name: "Action", exact: true }).selectOption(actionId);
  await button(reused, "Add to draft").click();

  const set = await interaction(page, "Collect credit", "set");
  await set.getByRole("combobox", { name: "Variable", exact: true }).selectOption("credits");
  const literal = set.getByLabel("Value (JSON literal)");
  await literal.fill("false");
  await button(set, "Add to draft").click();
  await expect(literal).toHaveValue("false");
  await expect(literal).toHaveAttribute("aria-invalid", "true");
  await literal.fill("1e-2");
  await button(set, "Add to draft").click();
  await expect(canvas).toContainText("Draft preview");
  expect(await before()).toBe(baseline);
  const save = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith(url + "/revisions"));
  await button(page, "Save").click();
  expect((await save).postData()).toContain('"value":1e-2');
  await expect(canvas).toContainText("Saved preview");
  const head = await before();
  expect(head).not.toBe(baseline);
  const definition = (await (await request.get(url + "/revisions/" + head)).json()).definition as WorkDefinition;
  const scene = Object.values(definition.pages).find(p => p.layout.kind === "scene")!;
  const later = Object.values(definition.pages).find(p => p.title === "A later conversation")!;
  const image = scene.elements.find(e => e.kind === "image")!;
  expect(later.elements.find(e => e.kind === "image")).toMatchObject({ assetId: image.assetId! });
  expect(later.elements[0].rect).toBeUndefined();
  expect(image.rect!.width / image.rect!.height).toBeCloseTo(1);
  expect(scene.layout.backgroundAssetId).toBe(image.assetId);
  expect(scene.elements).toContainEqual(expect.objectContaining({ kind: "hotspot", label: "Talk to Mira", actionId }));
  expect(scene.elements).toContainEqual(expect.objectContaining({ label: "Take the side door", actionId }));
  expect(Object.values(definition.actions)).toHaveLength(3);
});

test("server geometry error links to the exact element and preserves the author’s literal", async ({ page, request }) => {
  const response = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Invalid scene draft", opening: "Hello.", character: { name: "Mira", persona: "A guide." },
  } });
  const { workId, revisionId } = await response.json();
  await page.goto("/studio/works/" + workId);
  await button(page, "Add page or scene").click();
  await button(page, "Add scene").click();
  await chooseImage(page, "Add scene", "bookshop_v1");
  await page.getByRole("button", { name: "Add text to New scene" }).click();
  const text = guide(page, "Add text");
  await text.getByLabel("Text", { exact: true }).fill("A movable sign");
  await button(text, "Add to draft").click();
  const width = page.locator(".studio-properties").getByLabel("width", { exact: true });
  await width.fill("1.05e0");
  await button(page, "New scene").click();
  await button(page, "Save").click();
  const problems = guide(page, "Fix draft fields");
  await expect(problems).toContainText("unit square");
  expect((await (await request.get("/api/works/" + workId)).json()).headRevisionId).toBe(revisionId);
  await problems.getByRole("button", { name: /A movable sign/ }).click();
  await expect(width).toHaveValue("1.05e0");
  await expect(width).toHaveAttribute("aria-invalid", "true");
  await expect(width).toHaveAccessibleDescription(/unit square/);
  await width.fill("0.6");
  await button(page, "Save").click();
  await expect(page.locator(".studio-preview")).toContainText("Saved preview");
  await expect(problems).toBeHidden();
});

test("phone guide keyboard entry keeps its Chinese title through a theme change", async ({ page, request }) => {
  const response = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Phone guide", opening: "你好", character: { name: "米拉", persona: "向导" },
  } });
  const { workId } = await response.json();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/studio/works/" + workId);
  await choosePreference(page, "Appearance:", "dark");
  await choosePreference(page, "Language", "zh-CN");
  const workspace = button(page, "工作区");
  if (await workspace.isVisible() && await workspace.getAttribute("aria-expanded") === "false") await workspace.click();
  await button(page, "添加页面或场景").press("Enter");
  await button(page, "添加聊天页").press("Enter");
  const panel = guide(page, "添加聊天页");
  await expect(panel).toBeFocused();
  await panel.getByLabel("页面标题").fill("新对话");
  await choosePreference(page, "外观:", "light");
  await expect(panel.getByLabel("页面标题")).toHaveValue("新对话");
  await panel.getByRole("combobox", { name: "角色", exact: true }).selectOption({ label: "米拉" });
  await button(panel, "加入草稿").click();
  await expect(button(page, "新对话")).toHaveAttribute("aria-current", "true");
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBeTruthy();
});

test("an unfinished guide on a clean story survives opening saved play and declining route departure", async ({ page, request }) => {
  const response = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Guide departure", opening: "Hello.", character: { name: "Mira", persona: "A guide." },
  } });
  const { workId, revisionId } = await response.json();
  const path = "/studio/works/" + workId;
  await page.goto(path);
  await button(page, "Add page or scene").click();
  await button(page, "Add chat page").click();
  const chat = guide(page, "Add chat page");
  await chat.getByLabel("Page title").fill("Unsubmitted chat");
  await expect(button(page, "Messages")).toBeDisabled();
  await expect(button(page, "Versions")).toBeDisabled();
  await expect(button(page, "Add page or scene")).toBeDisabled();
  expect(await page.evaluate(() => !window.dispatchEvent(new Event("beforeunload", { cancelable: true })))).toBeTruthy();

  const prompt = page.getByRole("alertdialog");
  const [play] = await Promise.all([
    page.waitForEvent("popup"),
    page.getByRole("link", { name: /Play saved/ }).click(),
  ]);
  await expect(play.getByRole("button", { name: "Start", exact: true })).toBeVisible();
  await expect(prompt).toHaveCount(0);
  await expect(chat.getByLabel("Page title")).toHaveValue("Unsubmitted chat");

  const assets = page.getByRole("link", { name: "Assets", exact: true });
  await assets.click();
  await expect(prompt).toContainText("Discard the unfinished form before continuing?");
  await button(prompt, "Cancel").click();
  await expect(page).toHaveURL(new RegExp(path + "$"));
  await expect(chat.getByLabel("Page title")).toHaveValue("Unsubmitted chat");
  expect((await (await request.get("/api/works/" + workId)).json()).headRevisionId).toBe(revisionId);

  await assets.click();
  await button(prompt, "Discard and continue").click();
  await expect(page).toHaveURL(/\/assets$/);
  await page.goto(path);
  await expect(button(page, "Unsubmitted chat")).toHaveCount(0);
});

test("invalid interaction input protects an independent buffered edit until cancel or finish", async ({ page, request }) => {
  const response = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Buffered title", opening: "Hello.", character: { name: "Mira", persona: "A guide." },
  } });
  const { workId, revisionId } = await response.json();
  const url = "/api/works/" + workId;
  const seeded = await request.post(url + "/revisions", { data: {
    requestId: randomUUID(), baseRevisionId: revisionId,
    operations: [{ op: "upsert_variable", id: "credits", variable: { type: "number", default: 0 } }],
  } });
  expect(seeded.ok(), await seeded.text()).toBeTruthy();
  const start = (await seeded.json()).revisionId;
  await page.goto("/studio/works/" + workId);
  await button(page, "Title").click();
  await page.getByRole("textbox", { name: "Title", exact: true }).fill("Keep this buffered title");
  await button(page, "Messages").click();

  const invalid = await interaction(page, "Cancelled interaction", "navigate");
  await button(invalid, "Add to draft").click();
  await expect(invalid.getByText("Choose an existing resource.", { exact: true }).last()).toBeVisible();
  await button(invalid, "Cancel").click();
  await expect(page.getByText("No elements on this page yet.")).toBeVisible();
  const set = await interaction(page, "Keep this label", "set");
  await set.getByRole("combobox", { name: "Variable", exact: true }).selectOption("credits");
  await set.getByLabel("Value (JSON literal)").fill("not-a-number");
  await button(set, "Add to draft").click();
  await expect(set.getByLabel("Value (JSON literal)")).toHaveAttribute("aria-invalid", "true");
  await expect(button(page, "Save")).toBeDisabled();
  await expect(button(page, "Title")).toBeDisabled();

  await page.getByRole("link", { name: "Assets", exact: true }).click();
  const prompt = page.getByRole("alertdialog");
  await expect(prompt).toContainText("Discard the unfinished form and all unsaved edits");
  await expect(button(prompt, "Save and continue")).toHaveCount(0);
  await button(prompt, "Cancel").click();
  await choosePreference(page, "Appearance:", "dark");
  await choosePreference(page, "Language", "zh-CN");
  const localized = guide(page, "添加互动");
  await expect(localized.getByRole("textbox").last()).toHaveValue("not-a-number");
  await choosePreference(page, "语言", "en-US");
  await expect(set.getByLabel("Value (JSON literal)")).toHaveValue("not-a-number");
  expect((await (await request.get(url)).json()).headRevisionId).toBe(start);

  await set.getByLabel("Value (JSON literal)").fill("1e-2");
  await button(set, "Add to draft").click();
  const save = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith(url + "/revisions"));
  await button(page, "Save").click();
  const sent = (await save).postData()!;
  expect(sent).toContain("Keep this buffered title");
  expect(sent).toContain('"value":1e-2');
  expect(sent).not.toContain("Cancelled interaction");
  await expect(page.locator(".studio-preview")).toContainText("Saved preview");
});

test("real validation attaches to page and action controls but not from an obsolete preview", async ({ page, request }) => {
  const response = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Field feedback", opening: "Hello.", character: { name: "Mira", persona: "A guide." },
  } });
  const { workId, revisionId } = await response.json();
  const url = "/api/works/" + workId;
  await page.goto("/studio/works/" + workId);
  await button(page, "Messages").click();
  const title = page.getByLabel("Page title", { exact: true });
  const problems = guide(page, "Fix draft fields");
  const rejected = "x".repeat(129);
  await title.fill(rejected);
  await expect(title).toHaveAccessibleDescription(/title is over/i);
  await expect(title).toHaveValue(rejected);
  await expect(problems).toContainText(/title is over/i);

  const obsolete = "y".repeat(130);
  let hold!: () => void;
  let release!: () => void;
  let sent!: () => void;
  const pending = new Promise<void>(resolve => { hold = resolve; });
  const held = new Promise<void>(resolve => { release = resolve; });
  const delivered = new Promise<void>(resolve => { sent = resolve; });
  await page.route("**" + url + "/preview", async route => {
    if (!route.request().postData()?.includes(obsolete)) return route.continue();
    const old = await route.fetch();
    expect(old.status()).toBe(422);
    hold();
    await held;
    await route.fulfill({ response: old });
    sent();
  });
  await title.fill(obsolete);
  await pending;
  try {
    await title.fill("Revised chat");
    await expect(page.locator(".studio-preview")).toContainText("Revised chat");
  } finally { release(); }
  await delivered;
  await expect(problems).toBeHidden();
  await expect(title).toHaveValue("Revised chat");
  await expect(title).not.toHaveAttribute("aria-invalid", "true");

  const notify = await interaction(page, "Message button", "notify");
  await notify.getByLabel("Notification text").fill("Original text");
  await button(notify, "Add to draft").click();
  await button(page, "Edit action").click();
  const message = page.getByRole("textbox", { name: "Message", exact: true });
  const long = "z".repeat(4097);
  await message.fill(long);
  const saveFailed = page.waitForResponse(r => r.request().method() === "POST" &&
    r.url().endsWith(url + "/revisions") && r.status() === 422);
  await button(page, "Save").click();
  await saveFailed;
  await expect(message).toHaveAccessibleDescription(/text is over/i);
  await expect(message).toHaveValue(long);
  expect((await (await request.get(url)).json()).headRevisionId).toBe(revisionId);
  await message.fill("Edited message");
  await button(page, "Save").click();
  await expect(page.getByText(/Saved as revision/)).toBeVisible();
  await expect(problems).toBeHidden();
});
