import { randomUUID } from "node:crypto";
import { expect, test, type Locator, type Page } from "@playwright/test";
import { choosePreference, revealWorkLink } from "./shell-helpers";

async function fillOpening(page: Page, title: string) {
  await page.getByLabel("Title").fill(title);
  await page.getByLabel("Character name").fill("Mira");
  await page.getByLabel("Character persona").fill("A patient librarian.");
  await page.getByLabel("Opening text").fill("Welcome.");
}

test("creation deep link is read-only; pending and lost create protect history and replay exact bytes", async ({ page }) => {
  const writes: string[] = [];
  page.on("request", req => {
    if (req.method() === "POST" && new URL(req.url()).pathname === "/api/works") writes.push(req.postData() ?? "");
  });
  await page.goto("/");
  await page.getByRole("link", { name: "Create a story" }).click();
  await expect(page).toHaveURL(/\/studio\/new$/);
  await page.reload();
  await expect(page.getByRole("heading", { name: "Start a story" })).toBeVisible();
  await page.getByRole("link", { name: "Create directly without a draft" }).click();
  await expect(page.getByRole("heading", { name: "Create a work" })).toBeVisible();
  expect(writes).toHaveLength(0);

  await fillOpening(page, "A guarded opening");
  let admitted!: () => void;
  let finish!: () => void;
  const received = new Promise<void>(resolve => { admitted = resolve; });
  const held = new Promise<void>(resolve => { finish = resolve; });
  await page.route("**/api/works", async route => {
    if (route.request().method() !== "POST" || writes.length > 1) return route.continue();
    expect((await route.fetch()).ok()).toBeTruthy();
    admitted();
    await held;
    await route.abort();
  });
  await page.getByRole("button", { name: "Create work" }).click();
  try {
    await received;
    await page.getByRole("link", { name: "Assets", exact: true }).click();
    await expect(page.getByRole("alert")).toContainText("pending or unknown creation");
    await expect(page).toHaveURL(/\/studio\/new\/manual$/);
  } finally { finish(); }

  await expect(page.getByRole("button", { name: "Retry with the same request" })).toBeVisible();
  await page.evaluate(() => history.back());
  await expect(page.getByRole("alert").filter({ hasText: "pending or unknown creation" })).toBeVisible();
  await expect(page).toHaveURL(/\/studio\/new\/manual$/);
  await page.getByRole("button", { name: "Retry with the same request" }).click();
  await expect(page).toHaveURL(/\/studio\/works\//);
  await expect(page.getByRole("heading", { name: "A guarded opening" })).toBeVisible();
  expect(writes).toEqual([writes[0], writes[0]]);
});

test("opening and reloading a workspace or unknown work does not create a session", async ({ page, request }) => {
  const response = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Read-only workspace", opening: "Hello.",
    character: { name: "Mira", persona: "A patient librarian." },
  } });
  expect(response.ok(), await response.text()).toBeTruthy();
  const { workId } = await response.json() as { workId: string };
  const writes: string[] = [];
  page.on("request", req => {
    const path = new URL(req.url()).pathname;
    // The existing renderer preview is a read-only projection over
    // POST; every other POST on initial entry would be unexpected.
    if (req.method() === "POST" && path !== `/api/works/${workId}/preview`) writes.push(path);
  });

  await page.goto(`/studio/works/${workId}`);
  await expect(page.getByRole("heading", { name: "Read-only workspace" })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { name: "Read-only workspace" })).toBeVisible();
  await page.goto("/studio/works/no-such-work");
  await expect(page.getByRole("alert")).toContainText("work_not_found");
  expect(writes).toHaveLength(0);
});

test("System Assets retries read-only and cannot create works or sessions", async ({ page }) => {
  const writes: string[] = [];
  page.on("request", request => { if (request.method() === "POST") writes.push(request.url()); });
  await page.route("**/api/asset-library/search?collection=system", route =>
    route.fulfill({ status: 503, json: { error: { code: "unavailable", message: "offline" } } }), { times: 1 });
  await page.goto("/assets");
  await expect(page.getByRole("alert")).toContainText("Could not load the asset library");
  await page.getByRole("button", { name: "Retry" }).click();
  await expect(page.getByRole("heading", { name: "System library" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "bookshop_v1" })).toBeVisible();
  await expect.poll(() => page.locator('img[src="/api/assets/bookshop_v1"]').evaluate(img => (img as HTMLImageElement).naturalWidth)).toBeGreaterThan(0);
  await expect(page.getByRole("button", { name: /Upload|Generate/ })).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole("heading", { name: "bookshop_v1" })).toBeVisible();
  expect(writes).toHaveLength(0);
});

test("phone chrome keeps 44px touch targets in both locales without horizontal overflow", async ({ page }) => {
  const width = 320;
  await page.setViewportSize({ width, height: 640 });
  await page.goto("/");

  async function expectTouchTarget(target: Locator) {
    await expect(target).toBeVisible();
    const box = (await target.boundingBox())!;
    expect(box.width).toBeGreaterThanOrEqual(44);
    expect(box.height).toBeGreaterThanOrEqual(44);
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(width);
  }

  for (const [lang, navName, preferenceName] of [
    ["en-US", "Application navigation", "Preferences"],
    ["zh-CN", "应用导航", "偏好设置"],
  ] as const) {
    await expect(page.locator("html")).toHaveAttribute("lang", lang);
    const nav = page.getByRole("navigation", { name: navName });
    const trigger = page.getByRole("button", { name: preferenceName, exact: true });
    await expectTouchTarget(page.getByRole("link", { name: "Loreframe", exact: true }));
    await expect(nav.getByRole("link")).toHaveCount(3);
    for (const link of await nav.getByRole("link").all()) await expectTouchTarget(link);
    await expectTouchTarget(trigger);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);

    await trigger.click();
    const preferences = page.getByRole("dialog", { name: preferenceName });
    await expect(preferences.getByRole("combobox")).toHaveCount(2);
    for (const select of await preferences.getByRole("combobox").all()) await expectTouchTarget(select);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    if (lang === "en-US") await preferences.getByLabel("Language").selectOption("zh-CN");
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "偏好设置", exact: true })).toBeFocused();
  }
});

for (const [width, height, lang, theme] of [
  [1440, 900, "en-US", "light"], [1440, 900, "zh-CN", "dark"],
  [390, 844, "en-US", "dark"], [390, 844, "zh-CN", "light"],
] as const) {
  test(`shell renders real desktop/phone surfaces at ${width} ${lang} ${theme}`, async ({ page, request }, testInfo) => {
    const title = `The Lantern Room · ${width} ${lang}`;
    const result = await request.post("/api/works", { data: {
      requestId: randomUUID(), title, opening: "Welcome.",
      character: { name: "Mira", persona: "A patient librarian." },
    } });
    expect(result.ok(), await result.text()).toBeTruthy();
    const { workId } = await result.json() as { workId: string };
    await page.setViewportSize({ width, height });
    await page.goto("/");
    await choosePreference(page, "Appearance:", theme);
    if (lang !== "en-US") await choosePreference(page, "Language", lang);
    for (const [name, path, heading] of [
      ["play", "/", title],
      ["studio", "/studio", title],
      ["entry", `/play/${workId}`, title],
      ["assets", "/assets", "bookshop_v1"],
      ["new", "/studio/new", lang === "en-US" ? "Start a story" : "开始一个故事"],
    ] as const) {
      await page.goto(path);
      if (name === "play") await revealWorkLink(page, `/play/${workId}`);
      if (name === "studio") await revealWorkLink(page, `/studio/works/${workId}`);
      const check = page.getByRole("heading", { name: heading, exact: true });
      await expect(check).toBeVisible();
      await expect(page.locator("html")).toHaveAttribute("lang", lang);
      await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width + 1);
      const output = testInfo.outputPath(`${name}.png`);
      await page.screenshot({ path: output });
      await testInfo.attach(name, { path: output, contentType: "image/png" });
    }
  });
}
