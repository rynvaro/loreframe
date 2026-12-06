import { choosePreference, openStudioWork } from "./shell-helpers";
import { randomUUID } from "node:crypto";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

async function seed(request: APIRequestContext, title: string) {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title, opening: "Welcome to the library.",
    character: { name: "Mira", persona: "A patient librarian." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  return await created.json() as { workId: string; revisionId: string };
}

function creations(page: Page) {
  const payloads: string[] = [];
  page.on("request", request => {
    if (request.method() === "POST" && new URL(request.url()).pathname === "/api/play-sessions") {
      payloads.push(request.postData() ?? "");
    }
  });
  return payloads;
}

test("serves canonical deep links with the built app and keeps direct entry, reload, and preferences read-only", async ({ page, request }) => {
  const { workId } = await seed(request, "Direct-entry book");
  for (const path of ["/", "/studio", "/studio/new", "/studio/new/manual", "/studio/drafts/draft_1", "/assets", `/studio/works/${workId}`, `/play/${workId}`]) {
    const get = await request.get(path);
    const head = await request.head(path);
    expect(get.status()).toBe(200);
    expect(get.headers()["content-type"]).toContain("text/html");
    expect(head.status()).toBe(200);
    expect(head.headers()["content-type"]).toContain("text/html");
    expect(await head.text()).toBe("");
  }
  for (const path of ["/api/unknown", "/assets/missing.js", "/studio/other", "/studio/works/a%2Fb", "/studio/drafts/a/extra", "/studio/works/a/extra", "/assets/", "/play/bad.id", "/play/a%2Fb", "/play//ab", "/not-a-route"]) {
    const error = await request.get(path, { maxRedirects: 0 });
    expect(error.status(), path).toBe(404);
    expect(error.headers()["content-type"]).toContain("application/json");
  }

  const bodies = creations(page);
  await page.setViewportSize({ width: 390, height: 844 });
  const workRead = page.waitForResponse(response =>
    new URL(response.url()).pathname === `/api/works/${workId}` && response.request().method() === "GET" && response.ok());
  await page.goto(`/play/${workId}`);
  await workRead;
  await expect(page.getByRole("button", { name: "Start", exact: true })).toBeEnabled();
  await choosePreference(page, "Language", "zh-CN");
  await choosePreference(page, "外观:", "dark");
  await expect(page.locator("html")).toHaveAttribute("lang", "zh-CN");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.reload();
  await expect(page.getByRole("button", { name: "开始", exact: true })).toBeEnabled();
  await expect(page.getByRole("heading", { name: "Direct-entry book" })).toBeVisible();
  expect(bodies).toHaveLength(0);

  await page.goto("/play/no-such-work");
  await expect(page.getByRole("alert")).toContainText("无法加载此作品");
  await expect(page.getByRole("button", { name: "开始", exact: true })).toHaveCount(0);
  expect(bodies).toHaveLength(0);
});

test("creates only on explicit Start, retries the same creation, and preserves the session on cancelled back", async ({ page, request }) => {
  const { workId, revisionId } = await seed(request, "Session-entry book");
  const bodies = creations(page);
  await page.goto("/");
  await page.getByRole("link", { name: "Play: Session-entry book" }).click();
  await expect(page.getByRole("button", { name: "Start", exact: true })).toBeEnabled();
  expect(bodies).toHaveLength(0);

  await page.route("**/api/play-sessions", async route => {
    expect((await route.fetch()).ok()).toBeTruthy();
    await route.abort();
  }, { times: 1 });
  await page.getByRole("button", { name: "Start", exact: true }).click();
  const created = page.waitForResponse(response =>
    new URL(response.url()).pathname === "/api/play-sessions" && response.request().method() === "POST" && response.ok());
  await page.getByRole("button", { name: "Retry the same request" }).click();
  const { sessionId: id } = await (await created).json();
  const player = page.getByRole("region", { name: "Interactive player" });
  await expect(player).toBeVisible();
  expect(id).toBeTruthy();
  expect(bodies).toHaveLength(2);
  expect(bodies[0]).toBe(bodies[1]);
  expect(JSON.parse(bodies[0])).toMatchObject({ workId, revisionId });

  await choosePreference(page, "Language", "zh-CN");
  await choosePreference(page, "外观:", "dark");
  await page.getByText("会话诊断详情", { exact: true }).click();
  await expect(page.getByText(new RegExp(`游玩会话 ${id}`))).toBeVisible();
  await page.getByText("会话诊断详情", { exact: true }).click();
  expect(bodies).toHaveLength(2);
  const deletes: string[] = [];
  page.on("request", request => { if (request.method() === "DELETE") deletes.push(request.url()); });

  const declined = new Promise<void>(resolve => page.once("dialog", async dialog => {
    await dialog.dismiss();
    resolve();
  }));
  await page.evaluate(() => window.history.back());
  await declined;
  await expect(page).toHaveURL(new RegExp(`/play/${workId}$`));
  await expect(page.getByRole("region", { name: "互动玩家" })).toBeVisible();
  expect(deletes).toHaveLength(0);
  expect((await request.get(`/api/play-sessions/${id}`)).ok()).toBeTruthy();

  page.once("dialog", dialog => dialog.accept());
  await page.evaluate(() => window.history.back());
  await expect(page.getByRole("heading", { name: "已保存作品" })).toBeVisible();
  await expect.poll(() => deletes.length).toBe(1);
  await expect.poll(async () => (await request.get(`/api/play-sessions/${id}`)).status()).toBe(404);
  await page.evaluate(() => window.history.forward());
  await expect(page.getByRole("button", { name: "开始", exact: true })).toBeEnabled();
  expect(bodies).toHaveLength(2);
});

test("cancels both back and forward with an invalid Studio draft without changing history", async ({ page, request }) => {
  const { workId } = await seed(request, "Navigation-draft book");
  const workURL = new RegExp(`/studio/works/${workId}$`);
  await page.goto("/");
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await openStudioWork(page, workId);
  await page.getByRole("link", { name: "Play gallery", exact: true }).click();
  await page.evaluate(() => history.back());
  await expect(page).toHaveURL(workURL);
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await page.getByLabel("Title").fill("Locally edited title");
  await page.getByRole("button", { name: "Messages", exact: true }).click();
  await page.getByLabel("Layout kind").selectOption("scene");
  const field = page.getByRole("textbox", { name: "Aspect ratio (width / height)" });
  await field.fill("-");
  await expect(field).toHaveAttribute("aria-invalid", "true");

  for (const direction of ["back", "forward"] as const) {
    await page.evaluate(d => history[d](), direction);
    const dialog = page.getByRole("alertdialog", { name: "Unsaved edits" });
    await expect(dialog).toContainText("before leaving Studio");
    await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
    await expect(dialog.getByRole("button", { name: "Save and continue" })).toBeDisabled();
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect(field).toHaveValue("-");
    await expect(page.getByText("● Unsaved edits")).toBeVisible();
  }

  await page.evaluate(() => history.forward());
  await page.getByRole("button", { name: "Discard and continue" }).click();
  await expect(page).toHaveURL(/\/$/);
  await page.evaluate(() => history.back());
  await expect(page).toHaveURL(workURL);
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await expect(page.getByLabel("Title")).toHaveValue("Navigation-draft book");
});

test("a pending then unknown save cannot abandon Studio through history or a route link", async ({ page, request }) => {
  const { workId } = await seed(request, "Uncertain-save book");
  await page.goto("/");
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await page.getByLabel("Title").fill("Retained draft");
  let ready!: () => void;
  let release!: () => void;
  const sent = new Promise<void>(resolve => { ready = resolve; });
  const held = new Promise<void>(resolve => { release = resolve; });
  const bodies: string[] = [];
  await page.route(`**/api/works/${workId}/revisions`, async route => {
    if (route.request().method() !== "POST") return route.continue();
    bodies.push(route.request().postData() ?? "");
    if (bodies.length > 1) return route.continue();
    expect((await route.fetch()).ok()).toBeTruthy();
    ready();
    await held;
    await route.abort();
  });
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await sent;
  try {
    await page.evaluate(() => history.back());
    await expect(page.getByRole("alert").filter({ hasText: /in progress/i })).toBeVisible();
    await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
    await expect(page.getByLabel("Title")).toHaveValue("Retained draft");
  } finally { release(); }
  await expect(page.getByText(/Unresolved save for work/)).toBeVisible();
  await page.getByRole("link", { name: "Play gallery", exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
  expect(bodies).toHaveLength(1);
  await page.getByRole("button", { name: "Retry the same save" }).click();
  await expect(page.getByText(/Saved as revision/)).toBeVisible();
  expect(bodies).toEqual([bodies[0], bodies[0]]);
  await page.getByRole("link", { name: "Play gallery", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Saved works" })).toBeVisible();
});

test("gallery displays a recoverable error and a real empty presentation", async ({ page }) => {
  let fail = true;
  await page.route("**/api/works?*", route => {
    return fail ? route.fulfill({ status: 500, json: { error: { code: "execution_failed", message: "offline" } } }) :
      route.fulfill({ json: { items: [] } });
  });
  await page.goto("/");
  await expect(page.getByRole("alert")).toContainText("Could not load saved works");
  fail = false;
  await page.getByRole("button", { name: "Retry" }).click();
  await expect(page.getByText("No saved works yet.")).toBeVisible();
  await expect(page.getByRole("link", { name: "Open Studio" })).toHaveAttribute("href", "/studio");
});

type TraversalWindow = Window & { releaseTraversal?: () => void };
async function holdNextTraversal(page: Page, direction: number) {
  await page.evaluate(sign => {
    const browser = window as TraversalWindow;
    const go = history.go.bind(history);
    history.go = (delta?: number) => {
      if (Math.sign(delta ?? 0) !== sign) return go(delta);
      history.go = go;
      browser.releaseTraversal = () => {
        delete browser.releaseTraversal;
        go(delta);
      };
    };
  }, direction);
}
async function releaseTraversal(page: Page) {
  await expect.poll(() => page.evaluate(() => Boolean((window as TraversalWindow).releaseTraversal))).toBe(true);
  await page.evaluate(() => (window as TraversalWindow).releaseTraversal?.());
}

test("approved back navigation rechecks invalid edits made before the delayed target popstate", async ({ page, request }) => {
  const { workId } = await seed(request, "Late invalid edit");
  const plays = creations(page);
  const work = await request.get(`/api/works/${workId}`).then(response => response.json());
  const saved = await request.post(`/api/works/${workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: work.headRevisionId,
    operations: [
      { op: "upsert_asset", id: "backdrop", asset: { kind: "image", catalogId: "bookshop_v1" } },
      { op: "upsert_page", id: "chat", page: { title: "Room", layout: { kind: "scene", backgroundAssetId: "backdrop", aspectRatio: 1.5 } } },
    ],
  } });
  expect(saved.ok(), await saved.text()).toBeTruthy();
  await page.goto("/");
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Room", exact: true }).click();
  const field = page.getByRole("textbox", { name: "Aspect ratio (width / height)" });
  await expect(field).toHaveValue("1.5");

  await holdNextTraversal(page, -1);
  await page.evaluate(() => history.back());
  await expect.poll(() => page.evaluate(() => Boolean((window as TraversalWindow).releaseTraversal))).toBe(true);
  await field.fill("-");
  await expect(field).toHaveAttribute("aria-invalid", "true");
  await releaseTraversal(page);

  const dialog = page.getByRole("alertdialog", { name: "Unsaved edits" });
  await expect(dialog).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
  await expect(dialog.getByRole("button", { name: "Save and continue" })).toBeDisabled();
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(field).toHaveValue("-");
  expect(plays).toHaveLength(0);
});

test("a save admitted after approval survives the delayed traversal and can replay unchanged", async ({ page, request }) => {
  const { workId } = await seed(request, "Late save");
  const plays = creations(page);
  const deletes: string[] = [];
  page.on("request", request => { if (request.method() === "DELETE") deletes.push(request.url()); });
  await page.goto("/");
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await expect(page.getByLabel("Title")).toHaveValue("Late save");

  let ready!: () => void;
  let release!: () => void;
  const admitted = new Promise<void>(resolve => { ready = resolve; });
  const held = new Promise<void>(resolve => { release = resolve; });
  const bodies: string[] = [];
  await page.route(`**/api/works/${workId}/revisions`, async route => {
    if (route.request().method() !== "POST") return route.continue();
    bodies.push(route.request().postData() ?? "");
    if (bodies.length > 1) return route.continue();
    expect((await route.fetch()).ok()).toBeTruthy();
    ready();
    await held;
    await route.abort();
  });
  await holdNextTraversal(page, -1);
  await page.evaluate(() => history.back());
  await expect.poll(() => page.evaluate(() => Boolean((window as TraversalWindow).releaseTraversal))).toBe(true);
  await page.getByLabel("Title").fill("Saved across delayed navigation");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await admitted;
  try {
    await releaseTraversal(page);
    await expect(page.getByRole("alert").filter({ hasText: /in progress/ })).toBeVisible();
    await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
  } finally { release(); }
  await expect(page.getByText(/Unresolved save for work/)).toBeVisible();
  await page.evaluate(() => history.back());
  await expect(page.getByRole("alert").filter({ hasText: /before starting another action/ })).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
  await page.getByRole("button", { name: "Retry the same save" }).click();
  await expect(page.getByText(/Saved as revision/)).toBeVisible();
  expect(bodies).toEqual([bodies[0], bodies[0]]);
  expect(plays).toHaveLength(0);
  expect(deletes).toHaveLength(0);
});

test("a superseded route confirmation cannot save or discard the current draft", async ({ page, request }) => {
  const { workId } = await seed(request, "Superseded consent");
  const saves: string[] = [];
  page.on("request", request => {
    if (request.method() === "POST" && request.url().endsWith("/revisions")) saves.push(request.url());
  });
  await page.goto("/");
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await openStudioWork(page, workId);
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await page.getByLabel("Title").fill("Keep this local draft");
  await page.getByRole("link", { name: "Play gallery", exact: true }).click();
  const dialog = page.getByRole("alertdialog", { name: "Unsaved edits" });
  await expect(dialog).toBeVisible();

  await holdNextTraversal(page, 1);
  await page.evaluate(() => history.back());
  await expect.poll(() => page.evaluate(() => Boolean((window as TraversalWindow).releaseTraversal))).toBe(true);
  await dialog.getByRole("button", { name: "Save and continue" }).click();
  await expect(dialog).toBeVisible();
  await dialog.getByRole("button", { name: "Discard and continue" }).click();
  await expect(page.getByLabel("Title")).toHaveValue("Keep this local draft");
  expect(saves).toHaveLength(0);

  await releaseTraversal(page);
  await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByLabel("Title")).toHaveValue("Keep this local draft");
});
