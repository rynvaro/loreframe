import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";
import { choosePreference } from "./shell-helpers";

test("marks an uploaded object, retries a lost result, and plays the same Shared art in two stories", async ({ page, request }) => {
  const name = `Lantern room ${randomUUID()}`;
  const mutations: string[] = [];
  page.on("request", req => {
    if (req.method() === "POST") mutations.push(new URL(req.url()).pathname);
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library" }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Upload image" }).click();
  const png = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 200;
    canvas.height = 100;
    const ctx = canvas.getContext("2d")!;
    ctx.fillStyle = "#fff2d1";
    ctx.fillRect(0, 0, 200, 100);
    ctx.fillStyle = "#783d23";
    ctx.fillRect(40, 20, 80, 70);
    return canvas.toDataURL().split(",")[1];
  });
  const form = page.locator("form");
  await form.getByLabel("Image file").setInputFiles({ name: "room.png", mimeType: "image/png", buffer: Buffer.from(png, "base64") });
  await form.getByLabel("Image name").fill(name);
  await form.getByLabel("Category").fill("Living room");
  await form.getByLabel("Style").fill("Illustration");
  await form.getByLabel("Other names").fill("暖色客厅");
  await form.getByText("Mark objects (optional)").click();
  await form.getByRole("button", { name: "Draw a box" }).click();
  const img = form.getByRole("img", { name: "Image to annotate" });
  await img.scrollIntoViewIfNeeded();
  await expect.poll(() => img.evaluate(node => (node as HTMLImageElement).naturalWidth)).toBe(200);
  const bounds = (await img.boundingBox())!;
  await page.mouse.move(bounds.x + 40, bounds.y + 20);
  await page.mouse.down();
  await page.mouse.move(bounds.x + 120, bounds.y + 90, { steps: 4 });
  await page.mouse.up();
  await form.getByLabel("Object name").fill("门");
  await expect(form.getByLabel("Left")).toHaveValue("0.2");
  await expect(form.getByLabel("Width")).toHaveValue("0.4");

  let admitted = "";
  await page.route("**/api/asset-library/uploads", async route => {
    const response = await route.fetch();
    expect(response.ok(), await response.text()).toBeTruthy();
    admitted = (await response.json()).asset.catalogId;
    await route.abort();
  }, { times: 1 });
  await form.getByRole("button", { name: "Upload image", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("upload result is unknown");
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await expect(page).toHaveURL(/\/assets$/);
  await page.getByRole("button", { name: "Retry same upload" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Image added to Shared library" })).toBeVisible();
  const detail = page.getByRole("region", { name });
  await expect(detail.getByRole("listitem")).toHaveText("门");
  await expect(detail.getByRole("img")).toHaveAttribute("src", `/api/assets/${admitted}`);
  expect(mutations).toEqual(["/api/asset-library/uploads", "/api/asset-library/uploads"]);
  await detail.getByRole("button", { name: "Close details" }).click();
  await choosePreference(page, "Appearance:", "dark");
  await choosePreference(page, "Language", "zh-CN");
  await page.getByRole("searchbox", { name: "搜索素材" }).fill("暖色客厅");
  await page.getByRole("combobox", { name: "风格" }).selectOption("illustration");
  await expect(page.getByRole("button", { name, exact: true })).toHaveCount(1);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  const asset = await (await request.get(`/api/asset-library/items/${admitted}`)).json();
  expect(asset.anchors).toEqual({ 门: { x: .2, y: .2, width: .4, height: .7 } });

  for (const suffix of ["A", "B"]) {
    const created = await request.post("/api/works", { data: {
      requestId: randomUUID(), title: `Marked scene ${suffix}`, opening: "Welcome.",
      character: { name: "Mira", persona: "A patient librarian." },
    } });
    expect(created.ok(), await created.text()).toBeTruthy();
    const { workId, revisionId } = await created.json();
    const operations = [
      { op: "upsert_asset", id: "room_art", asset: { kind: "image", catalogId: admitted } },
      { op: "upsert_page", id: "room", page: { title: "Marked room", layout: { kind: "scene", backgroundAssetId: "room_art", aspectRatio: 2 } } },
      { op: "upsert_action", id: "enter", action: { effects: [{ kind: "navigate", pageId: "room" }] } },
      { op: "upsert_action", id: "leave", action: { effects: [{ kind: "navigate", pageId: "chat" }] } },
      { op: "upsert_element", pageId: "chat", element: { id: "enter", kind: "button", label: "Enter room", actionId: "enter" } },
      { op: "upsert_element", pageId: "room", element: { id: "door", kind: "hotspot", label: "Use door", actionId: "leave", rect: asset.anchors.门 } },
    ];
    const preview = await request.post(`/api/works/${workId}/preview`, { data: {
      source: { kind: "manual", baseRevisionId: revisionId, operations }, pageId: "room",
    } });
    expect(preview.ok(), await preview.text()).toBeTruthy();
    expect((await preview.json()).pageView.assets.room_art.catalogId).toBe(admitted);
    expect((await request.get(`/api/assets/${admitted}`)).headers()["content-type"]).toBe("image/png");
    const saved = await request.post(`/api/works/${workId}/revisions`, { data: { requestId: randomUUID(), baseRevisionId: revisionId, operations } });
    expect(saved.ok(), await saved.text()).toBeTruthy();
    await page.goto(`/play/${workId}`);
    if (suffix === "A") await choosePreference(page, "语言", "en-US");
    await page.getByRole("button", { name: "Start", exact: true }).click();
    await page.getByRole("button", { name: "Enter room" }).click();
    await expect(page.getByRole("heading", { name: "Marked room" })).toBeVisible();
    await expect.poll(() => page.locator(`img[src="/api/works/${workId}/asset-library/items/${admitted}/image"]`).evaluate(img => (img as HTMLImageElement).naturalWidth)).toBe(200);
    await page.getByRole("button", { name: "Use door" }).click();
    await expect(page.getByRole("button", { name: "Enter room" })).toBeVisible();
  }
  await page.goto("/");
});

test("uploads without marks and leaves manual hotspot geometry independent", async ({ page, request }) => {
  const name = `Plain backdrop ${randomUUID()}`;
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library" }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Upload image" }).click();
  const jpg = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 120;
    canvas.height = 80;
    return canvas.toDataURL("image/jpeg").split(",")[1];
  });
  const form = page.locator("form");
  await form.getByLabel("Image file").setInputFiles({ name: "plain.jpg", mimeType: "image/jpeg", buffer: Buffer.from(jpg, "base64") });
  await form.getByLabel("Image name").fill(name);
  await form.getByRole("button", { name: "Upload image", exact: true }).click();
  const detail = page.getByRole("region", { name });
  await expect(detail.getByText("No objects marked.")).toBeVisible();
  const image = await detail.getByRole("img").getAttribute("src");
  const catalogId = image?.split("/").at(-1);
  expect(catalogId).toBeTruthy();
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Manual unmarked scene", opening: "Welcome.",
    character: { name: "Mira", persona: "A patient librarian." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { workId, revisionId } = await created.json();
  const saved = await request.post(`/api/works/${workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: revisionId,
    operations: [
      { op: "upsert_asset", id: "plain", asset: { kind: "image", catalogId } },
      { op: "upsert_page", id: "room", page: { title: "Plain room", layout: { kind: "scene", backgroundAssetId: "plain", aspectRatio: 1.5 } } },
      { op: "upsert_action", id: "enter", action: { effects: [{ kind: "navigate", pageId: "room" }] } },
      { op: "upsert_action", id: "leave", action: { effects: [{ kind: "navigate", pageId: "chat" }] } },
      { op: "upsert_element", pageId: "chat", element: { id: "enter", kind: "button", label: "Enter plain room", actionId: "enter" } },
      { op: "upsert_element", pageId: "room", element: { id: "leave", kind: "hotspot", label: "Leave plain room", actionId: "leave", rect: { x: .3, y: .4, width: .4, height: .4 } } },
    ],
  } });
  expect(saved.ok(), await saved.text()).toBeTruthy();
  await page.goto(`/play/${workId}`);
  await page.getByRole("button", { name: "Start", exact: true }).click();
  await page.getByRole("button", { name: "Enter plain room" }).click();
  await expect(page.locator(`img[src="/api/works/${workId}/asset-library/items/${catalogId}/image"]`)).toBeVisible();
  await page.getByRole("button", { name: "Leave plain room" }).click();
  await expect(page.getByRole("button", { name: "Enter plain room" })).toBeVisible();
});

test("keyboard annotation and preview coordinates use the stored pixel orientation", async ({ page, request }) => {
  await page.setViewportSize({ width: 480, height: 780 });
  const name = `Portrait coordinate fixture ${randomUUID()}`;
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library" }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Upload image" }).click();
  const base = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 70;
    canvas.height = 700;
    const ctx = canvas.getContext("2d")!;
    ctx.fillStyle = "#f5b640";
    ctx.fillRect(0, 0, 35, 350);
    return canvas.toDataURL("image/jpeg").split(",")[1];
  });
  // EXIF orientation 6 would rotate the displayed dimensions unless
  // the preview deliberately uses the same encoded pixels as the store.
  const jpg = Buffer.from(base, "base64");
  const exif = Buffer.from("ffe100224578696600004d4d002a00000008000101120003000000010006000000000000", "hex");
  const form = page.locator("form");
  await form.getByLabel("Image file").setInputFiles({
    name: "rotated.jpg", mimeType: "image/jpeg", buffer: Buffer.concat([jpg.subarray(0, 2), exif, jpg.subarray(2)]),
  });
  await form.getByLabel("Image name").fill(name);
  await form.getByText("Mark objects (optional)").press("Enter");
  const preview = form.getByRole("img", { name: "Image to annotate" });
  await expect.poll(async () => (await preview.boundingBox())?.height ?? 0).toBeGreaterThan(300);
  await form.getByRole("button", { name: "Add a box with coordinates" }).press("Enter");
  await form.getByLabel("Object name").fill("window");
  await form.getByLabel("Left").fill("0.1");
  await form.getByLabel("Width").fill("0.4");
  const rect = (await preview.boundingBox())!;
  const box = (await form.locator(".lf-object-box").boundingBox())!;
  expect(box.width / rect.width).toBeCloseTo(.4, 2);
  expect((box.x - rect.x) / rect.width).toBeCloseTo(.1, 2);
  await form.getByRole("button", { name: "Upload image", exact: true }).press("Enter");
  const detail = page.getByRole("region", { name });
  await expect(detail.getByRole("listitem")).toHaveText("window");
  const img = detail.getByRole("img");
  await expect.poll(() => img.evaluate(node => (node as HTMLImageElement).naturalHeight)).toBe(700);
  const id = (await img.getAttribute("src"))!.split("/").at(-1);
  const saved = await (await request.get(`/api/asset-library/items/${id}`)).json();
  expect(saved.anchors.window).toEqual({ x: .1, y: .25, width: .4, height: .5 });
});

test("committed upload survives empty and malformed receipts with the same frozen request", async ({ page, request }) => {
  const name = `Receipt recovery ${randomUUID()}`;
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library" }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Upload image" }).click();
  const png = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 20;
    canvas.height = 10;
    return canvas.toDataURL().split(",")[1];
  });
  const input = Buffer.from(png, "base64");
  const uploads: { id: string; metadata: string; filename: string; image: string }[] = [];
  const published: string[] = [];
  await page.route("**/api/asset-library/uploads", async route => {
    const req = route.request();
    const form = await new Response(new Uint8Array(req.postDataBuffer()!), {
      headers: { "Content-Type": req.headers()["content-type"] },
    }).formData();
    const file = form.get("image") as File;
    uploads.push({
      id: String(form.get("requestId")), metadata: String(form.get("metadata")),
      filename: file.name, image: Buffer.from(await file.arrayBuffer()).toString("base64"),
    });
    const response = await route.fetch();
    expect(response.ok(), await response.text()).toBeTruthy();
    const receipt = await response.json();
    published.push(receipt.asset.catalogId);
    if (published.length === 1) {
      await route.fulfill({ status: 204 });
    } else if (published.length === 2) {
      await route.fulfill({ status: 200, json: { ...receipt, asset: { ...receipt.asset, catalogId: "" } } });
    } else {
      await route.fulfill({ response });
    }
  });
  const form = page.locator("form");
  await form.getByLabel("Image file").setInputFiles({ name: "room.png", mimeType: "image/png", buffer: input });
  await form.getByLabel("Image name").fill(name);
  await form.getByRole("button", { name: "Upload image", exact: true }).click();
  for (let attempt = 0; attempt < 2; attempt++) {
    await expect(page.getByRole("alert")).toContainText("upload result is unknown");
    await expect(form.getByLabel("Image name")).toBeDisabled();
    await page.getByRole("link", { name: "Studio", exact: true }).click();
    await expect(page).toHaveURL(/\/assets$/);
    await page.getByRole("button", { name: "Retry same upload" }).click();
  }
  await expect(page.getByRole("status").filter({ hasText: "Image added to Shared library" })).toBeVisible();
  expect(uploads).toEqual([uploads[0], uploads[0], uploads[0]]);
  expect(uploads[0].id).not.toBe("");
  expect(uploads[0].image).toBe(png);
  expect(published).toEqual([published[0], published[0], published[0]]);
  const list = await request.get("/api/asset-library/search", { params: { collection: "shared", q: name } });
  expect(list.ok(), await list.text()).toBeTruthy();
  expect((await list.json()).items.map((item: { catalogId: string }) => item.catalogId)).toEqual([published[0]]);
});
