import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";
import { choosePreference } from "./shell-helpers";

test("a brief previews defaults and the final image name is editable before confirmation", async ({ page, request }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/assets");
  await choosePreference(page, "Language", "zh-CN");
  await page.getByRole("button", { name: "共享素材库", exact: true }).click();
  await page.getByRole("button", { name: "添加素材", exact: true }).click();
  await page.getByRole("button", { name: "AI 生成 SVG", exact: true }).click();
  const panel = page.getByRole("region", { name: "生成 SVG", exact: true });
  const brief = "画一片傍晚的森林，有野花和石板路";
  let posts = 0;
  page.on("request", req => {
    if (req.method() === "POST" && req.url().endsWith("/generations")) posts++;
  });
  await expect(panel.getByLabel("图片名称")).toBeHidden();
  await expect(panel.getByLabel("画布宽度")).toBeHidden();
  await expect(panel.getByLabel("生成 ID")).toBeHidden();
  await panel.getByLabel("绘图需求").fill(brief);
  await panel.getByRole("button", { name: "检查生成请求", exact: true }).click();
  const name = panel.getByLabel("图片名称").filter({ visible: true });
  await expect(name).toHaveValue("傍晚的森林");
  await name.fill(" ");
  await panel.getByRole("button", { name: "确认并生成", exact: true }).click();
  await expect(panel.getByRole("alert")).toHaveText("请输入图片名称。");
  await expect(name).toBeFocused();
  expect(posts).toBe(0);
  const custom = `夜色下的森林 ${randomUUID()}`;
  await name.fill(custom);
  await expect(panel.getByText("场景背景", { exact: true }).filter({ visible: true })).toBeVisible();
  await expect(panel.getByText("640 × 400 · 横版")).toBeVisible();
  await expect(panel.locator("dt").filter({ hasText: "物体标记" })).toHaveCount(0);
  expect(posts).toBe(0);

  const committed = page.waitForResponse(res => res.request().method() === "POST" && res.url().endsWith("/generations"));
  await panel.getByRole("button", { name: "确认并生成", exact: true }).click();
  const response = await committed;
  expect(response.ok(), await response.text()).toBeTruthy();
  expect(response.request().postDataJSON()).toMatchObject({
    brief, constraints: { width: 640, height: 400, anchorNames: [], metadata: { name: custom, role: "background" } },
  });
  const receipt = (await response.json()).outcome;
  expect(receipt.state).toBe("committed");
  const search = await request.get("/api/asset-library/search", { params: { collection: "shared", q: custom } });
  expect((await search.json()).items).toEqual([expect.objectContaining({ catalogId: receipt.asset.catalogId, name: custom })]);
  expect(posts).toBe(1);
});

test("reviewed suggestions can be overridden without changing the brief or starting a request", async ({ page }) => {
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Generate SVG with AI", exact: true }).click();
  const panel = page.getByRole("region", { name: "Generate SVG", exact: true });
  const prose = "Draw a lantern room in portrait orientation.\nObject marks: table.";
  const review = panel.getByRole("button", { name: "Review generation", exact: true });
  const brief = panel.getByLabel("Drawing brief");
  let posts = 0;
  page.on("request", req => {
    if (req.method() === "POST" && req.url().endsWith("/generations")) posts++;
  });
  await brief.fill(prose);
  await review.click();
  await expect(panel.getByLabel("Image name").filter({ visible: true })).toHaveValue("lantern room");
  await expect(panel.getByText("table", { exact: true }).filter({ visible: true })).toBeVisible();
  await panel.getByRole("button", { name: "Edit settings", exact: true }).click();
  await expect(brief).toHaveValue(prose);
  await expect(panel.getByLabel("Canvas width")).toHaveValue("400");
  await panel.getByLabel("Image name").fill("Author title");
  await panel.getByLabel("Canvas width").fill("512");
  await panel.getByLabel("Named object marks (optional)").fill("");
  await review.click();
  await expect(panel.getByLabel("Image name").filter({ visible: true })).toHaveValue("Author title");
  await expect(panel.getByText("512 × 640 · Portrait")).toBeVisible();
  await expect(panel.locator("dt").filter({ hasText: "Object marks" })).toHaveCount(0);

  await panel.getByRole("button", { name: "Edit brief", exact: true }).click();
  await expect(brief).toBeFocused();
  await expect(panel.getByLabel("Image name")).toHaveValue("Author title");
  await panel.getByRole("button", { name: "Use suggested name, canvas and marks" }).click();
  await expect(panel.getByLabel("Canvas width")).toHaveValue("400");
  await expect(panel.getByLabel("Named object marks (optional)")).toHaveValue("table.");
  expect(posts).toBe(0);
});

test("explicit generation keeps one SVG and recovers a lost response by operation ID", async ({ page, request }) => {
  const name = `Vector illustration ${randomUUID()}`;
  let posted = 0;
  let accepted = "";
  let generationId = "";
  let forward!: () => void;
  let admitted!: () => void;
  const held = new Promise<void>(resolve => { forward = resolve; });
  const intercepted = new Promise<void>(resolve => { admitted = resolve; });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Generate SVG with AI", exact: true }).click();
  const panel = page.getByRole("region", { name: "Generate SVG" });
  await panel.getByText("Advanced settings", { exact: true }).click();
  await panel.getByLabel("Image name").fill(name);
  await panel.getByLabel("Drawing brief").fill("A simple warm room with a tall wooden door.");
  await panel.getByLabel(/Named object marks/).fill("door");
  await page.route("**/api/asset-library/generations", async route => {
    posted++;
    const input = route.request().postDataJSON();
    generationId = input.generationOperationId;
    expect(input.brief).toBe("A simple warm room with a tall wooden door.");
    admitted();
    await held;
    const result = await route.fetch();
    expect(result.ok(), await result.text()).toBeTruthy();
    const receipt = await result.json();
    expect(receipt.outcome.state).toBe("committed");
    accepted = receipt.outcome.asset.catalogId;
    await route.abort();
  });
  await panel.getByRole("button", { name: "Review generation" }).click();
  await expect(panel.getByText(/Confirmation makes a model request/)).toBeVisible();
  expect(posted).toBe(0);
  await expect(panel.getByText("Shared library on this computer").filter({ visible: true })).toBeVisible();
  await panel.getByRole("button", { name: "Confirm and generate" }).click();
  try {
    await intercepted;
    const absentStatus = page.waitForResponse(res => res.url().endsWith(`/generations/${generationId}`) && res.status() === 404);
    await panel.getByRole("button", { name: "Check status" }).click();
    await absentStatus;
    const absentCancel = page.waitForResponse(res => res.url().endsWith(`/generations/${generationId}/cancel`) && res.status() === 404);
    await panel.getByRole("button", { name: "Cancel generation" }).click();
    await absentCancel;
  } finally {
    forward();
  }
  await expect(panel.getByRole("alert")).toContainText("result is unknown");
  await expect(panel.getByText(generationId, { exact: true })).toBeVisible();
  await expect(panel.getByRole("button", { name: "Start another" })).toHaveCount(0);
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await expect(page).toHaveURL(/\/assets$/);
  await panel.getByRole("button", { name: "Check status" }).click();

  await expect(page.getByRole("status").filter({ hasText: "Generated image saved to the library" })).toBeVisible();
  const detail = page.getByRole("region", { name });
  await expect(detail.getByRole("listitem")).toHaveText("door");
  await expect(detail.getByRole("img")).toHaveAttribute("src", `/api/assets/${accepted}`);
  await expect.poll(() => detail.getByRole("img").evaluate(img => (img as HTMLImageElement).naturalWidth)).toBe(640);
  expect(posted).toBe(1);
  const status = await request.get(`/api/asset-library/generations/${generationId}`);
  expect((await status.json()).outcome.asset.catalogId).toBe(accepted);
  const image = await request.get(`/api/assets/${accepted}`);
  expect(image.headers()["content-type"]).toBe("image/svg+xml");
  expect(image.headers()["content-security-policy"]).toContain("sandbox");
  expect(await image.text()).toContain("<rect");
  const index = await request.get("/api/asset-library/search", { params: { collection: "shared", q: name } });
  expect((await index.json()).items.map((item: { catalogId: string }) => item.catalogId)).toEqual([accepted]);
});

test("the Chinese forest request reviews and saves without including sentence punctuation in object marks", async ({ page, request }) => {
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Generate SVG with AI", exact: true }).click();
  await choosePreference(page, "Language", "zh-CN");
  const panel = page.getByRole("region", { name: "生成 SVG", exact: true });
  const marks = panel.getByLabel("物体标记名称（可选）");
  await panel.getByText("高级设置", { exact: true }).click();
  await panel.getByLabel("图片名称").fill("森林");
  await panel.getByLabel("类别").fill("森林");
  await panel.getByLabel("风格").fill("唯美");
  await panel.getByLabel(/标签/).fill("森林，绿树");
  await panel.getByLabel(/别名/).fill("森林，树林");
  await panel.getByLabel("描述").fill("小树林");
  await panel.getByLabel("绘图需求").fill("绘制一个森林");
  let posts = 0;
  page.on("request", req => { if (req.method() === "POST" && req.url().endsWith("/generations")) posts++; });
  const review = panel.getByRole("button", { name: "检查生成请求", exact: true });
  const width = panel.getByLabel("画布宽度");
  await width.fill("0");
  await marks.fill("树木，花朵，石板 路。");
  await review.click();
  await expect(width).toBeFocused();
  await expect(width).toHaveAccessibleDescription("画布宽度必须是 1–1600 之间的整数（像素）。");
  await expect(width).toHaveCSS("border-top-color", "rgb(179, 38, 30)");
  const widthError = panel.getByRole("alert").filter({ hasText: "画布宽度" });
  await expect(widthError).toHaveCSS("color", "rgb(179, 38, 30)");
  await expect(panel.getByRole("alert").filter({ hasText: "石板 路" })).toBeVisible();
  expect(posts).toBe(0);

  await width.fill("640");
  await expect(widthError).toHaveCount(0);
  await review.click();
  await expect(marks).toBeFocused();
  await expect(marks).toHaveAttribute("aria-invalid", "true");
  await expect(panel.getByRole("alert")).toContainText("「石板 路」不是有效的物体标记");
  await marks.fill("树木、树木。");
  await review.click();
  await expect(panel.getByRole("alert")).toContainText("「树木」重复了");

  await marks.fill("树木, 花朵，石板路。");
  await review.click();
  await expect(panel.getByText("树木, 花朵, 石板路", { exact: true })).toBeVisible();
  expect(posts).toBe(0);
  const generated = page.waitForResponse(res => res.request().method() === "POST" && res.url().endsWith("/generations"));
  await panel.getByRole("button", { name: "确认并生成", exact: true }).click();
  const response = await generated;
  expect(response.ok(), await response.text()).toBeTruthy();
  expect(response.request().postDataJSON()).toMatchObject({
    brief: "绘制一个森林",
    constraints: { width: 640, height: 400, anchorNames: ["树木", "花朵", "石板路"], metadata: { tags: ["森林", "绿树"], aliases: ["森林", "树林"] } },
  });
  const { outcome } = await response.json();
  expect(outcome.state).toBe("committed");
  expect(Object.keys(outcome.asset.anchors).sort()).toEqual(["树木", "花朵", "石板路"].sort());
  const svg = await request.get(outcome.asset.imageUrl);
  expect(svg.ok()).toBeTruthy();
  expect(svg.headers()["content-type"]).toBe("image/svg+xml");
  expect(posts).toBe(1);
});

test("changing the interface language leaves the same Chinese drawing request unchanged", async ({ page }) => {
  const title = `森林 ${randomUUID()}`;
  const submissions: unknown[] = [];
  for (const locale of ["en-US", "zh-CN"]) {
    const zh = locale === "zh-CN";
    await page.goto("/assets");
    if (zh) await choosePreference(page, "Language", locale);
    await page.getByRole("button", { name: zh ? "共享素材库" : "Shared library", exact: true }).click();
    const generate = zh ? "生成 SVG" : "Generate SVG";
    await page.getByRole("button", { name: zh ? "添加素材" : "Add asset", exact: true }).click();
    await page.getByRole("button", { name: zh ? "AI 生成 SVG" : "Generate SVG with AI", exact: true }).click();
    const panel = page.getByRole("region", { name: generate, exact: true });
    await panel.getByText(zh ? "高级设置" : "Advanced settings", { exact: true }).click();
    await panel.getByLabel(zh ? "图片名称" : "Image name").fill(title);
    await panel.getByLabel(zh ? "绘图需求" : "Drawing brief").fill("绘制一个森林");
    await panel.getByLabel(zh ? "物体标记名称（可选）" : "Named object marks (optional)").fill("树木，花朵，石板路。");
    await panel.getByRole("button", { name: zh ? "检查生成请求" : "Review generation", exact: true }).click();
    const completed = page.waitForResponse(res => res.request().method() === "POST" && res.url().endsWith("/generations"));
    await panel.getByRole("button", { name: zh ? "确认并生成" : "Confirm and generate", exact: true }).click();
    const response = await completed;
    expect(response.ok(), await response.text()).toBeTruthy();
    expect((await response.json()).outcome.state).toBe("committed");
    const { generationOperationId, ...request } = response.request().postDataJSON();
    expect(generationOperationId).toBeTruthy();
    submissions.push(request);
  }
  expect(submissions[1]).toEqual(submissions[0]);
  expect(submissions[0]).toMatchObject({ brief: "绘制一个森林", constraints: { anchorNames: ["树木", "花朵", "石板路"] } });
});

test("generation distinguishes a failed drawing and exhausted attempts without losing recovery", async ({ page, request }) => {
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Generate SVG with AI", exact: true }).click();
  const panel = page.getByRole("region", { name: "Generate SVG", exact: true });
  await panel.getByText("Advanced settings", { exact: true }).click();
  await panel.getByLabel("Image name").fill("Exhausted generation test");
  await panel.getByLabel("Drawing brief").fill("Fixture: do not draw.");
  const payloads: string[] = [];
  page.on("request", req => {
    if (req.method() === "POST" && req.url().endsWith("/generations")) payloads.push(req.postData()!);
  });
  await panel.getByRole("button", { name: "Review generation" }).click();
  await panel.getByRole("button", { name: "Confirm and generate" }).click();
  await expect(panel.getByText(/did not produce a usable SVG drawing/)).toBeVisible();
  const retry = panel.getByRole("button", { name: "Retry same generation" });
  for (let attempt = 2; attempt <= 3; attempt++) {
    const completed = page.waitForResponse(res => res.request().method() === "POST" && res.url().endsWith("/generations"));
    await retry.click();
    const outcome = (await (await completed).json()).outcome;
    expect(outcome.retryExhausted).toBe(attempt === 3 ? true : undefined);
  }
  await expect(panel.getByRole("status")).toContainText("used all three attempts");
  await expect(retry).toHaveCount(0);
  expect(payloads).toEqual([payloads[0], payloads[0], payloads[0]]);
  const id = JSON.parse(payloads[0]).generationOperationId;
  const status = await request.get(`/api/asset-library/generations/${id}`);
  expect((await status.json()).outcome).toEqual({ state: "pending", attempt: "inactive", retryExhausted: true });
  await panel.getByRole("button", { name: "Check status", exact: true }).click();
  await expect(panel.getByRole("status")).toContainText("used all three attempts");
  await panel.getByRole("button", { name: "Cancel generation", exact: true }).click();
  await expect(panel.getByRole("status")).toHaveText("Generation cancelled.");
  await expect(panel.getByRole("button", { name: "Start another", exact: true })).toBeEnabled();
});

test("a typed refusal of an inactive retry keeps the original operation recoverable", async ({ page, request }) => {
  let id = "";
  const requests: string[] = [];
  await page.route("**/api/asset-library/generations", async route => {
    requests.push(route.request().postData()!);
    id = route.request().postDataJSON().generationOperationId;
    if (requests.length === 1) {
      await route.continue();
    } else {
      await route.fulfill({ status: 429, json: { error: { code: "capacity_exceeded", message: "fixture" } } });
    }
  });
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Generate SVG with AI", exact: true }).click();
  const panel = page.getByRole("region", { name: "Generate SVG" });
  await panel.getByText("Advanced settings", { exact: true }).click();
  await panel.getByLabel("Image name").fill(`Pending illustration ${randomUUID()}`);
  await panel.getByLabel("Drawing brief").fill("Fixture: do not draw.");
  await panel.getByRole("button", { name: "Review generation" }).click();
  await panel.getByRole("button", { name: "Confirm and generate" }).click();
  await expect(panel.getByRole("status")).toContainText("No image has been registered");
  await panel.getByRole("button", { name: "Retry same generation" }).click();
  await expect(panel.getByRole("alert")).toContainText("limit has been reached");
  await expect(panel.getByRole("status")).toContainText("No image has been registered");
  await expect(panel.getByText(id, { exact: true })).toBeVisible();
  await expect(panel.getByRole("button", { name: "Start another" })).toHaveCount(0);
  await expect(panel.getByRole("button", { name: "Retry same generation" })).toBeEnabled();
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await expect(page).toHaveURL(/\/assets$/);
  const checked = page.waitForResponse(res => res.url().endsWith(`/generations/${id}`) && res.ok());
  await panel.getByRole("button", { name: "Check status" }).click();
  expect((await (await checked).json()).outcome).toEqual({ state: "pending", attempt: "inactive" });
  await panel.getByRole("button", { name: "Cancel generation" }).click();
  await expect(panel.getByRole("status")).toHaveText("Generation cancelled.");
  await expect(panel.getByRole("button", { name: "Start another" })).toBeEnabled();
  expect(requests).toEqual([requests[0], requests[0]]);
  const status = await request.get(`/api/asset-library/generations/${id}`);
  expect((await status.json()).outcome.state).toBe("cancelled");
});

test("Studio retains the generation recovery owner from the first held status read", async ({ page, request }) => {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Recovery fixture", opening: "Welcome.",
    character: { name: "Mira", persona: "A guide." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { workId } = await created.json();
  const id = randomUUID();
  const base = `/api/works/${workId}/asset-library/generations`;
  const pending = await request.post(base, { data: {
    generationOperationId: id, brief: "Fixture: do not draw.",
    constraints: { width: 320, height: 200, metadata: { name: "Pending image", role: "background" } },
  } });
  expect(pending.ok(), await pending.text()).toBeTruthy();
  expect((await pending.json()).outcome).toEqual({ state: "pending", attempt: "inactive", failure: "no_valid_drawing" });

  await page.goto(`/studio/works/${workId}`);
  await page.getByRole("button", { name: "Advanced", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.locator("summary").filter({ hasText: "Work tools" }).click();
  await page.getByRole("button", { name: "Discard", exact: true }).click();
  await expect(page.getByRole("alertdialog")).toBeVisible();
  await page.getByRole("button", { name: "Generate SVG", exact: true }).click();
  const owner = page.getByRole("region", { name: "Generate SVG" });
  await owner.getByText("Recover a previous generation", { exact: true }).click();
  await owner.getByLabel("Generation ID").fill(id);

  let release!: () => void;
  const hold = new Promise<void>(resolve => { release = resolve; });
  await page.route(`**${base}/${id}`, async route => {
    await hold;
    await route.continue();
  }, { times: 1 });
  const lookup = page.waitForRequest(req => req.method() === "GET" && req.url().endsWith(`/generations/${id}`));
  await owner.getByRole("button", { name: "Recover by generation ID" }).click();
  try {
    await lookup;
    await expect(page.getByRole("button", { name: "Browse images", exact: true })).toBeDisabled();
    await expect(page.getByRole("button", { name: "Title", exact: true })).toBeDisabled();
    await expect(page.getByRole("button", { name: "Save", exact: true })).toBeDisabled();
    await expect(page.getByRole("button", { name: "Discard and continue" })).toBeDisabled();
    await page.getByRole("link", { name: "Studio", exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
  } finally {
    release();
  }
  await expect(owner.getByRole("status")).toContainText("No image has been registered");
  await expect(owner.getByRole("button", { name: "Check status" })).toBeEnabled();
  await owner.getByRole("button", { name: "Cancel generation" }).click();
  await expect(owner.getByRole("status")).toHaveText("Generation cancelled.");
  await expect(page.getByRole("button", { name: "Title", exact: true })).toBeEnabled();
  await expect(page.getByRole("button", { name: "Discard and continue" })).toBeEnabled();
  await page.getByRole("button", { name: "Browse images", exact: true }).click();
  await expect(owner).toHaveCount(0);
  expect((await (await request.get(`${base}/${id}`)).json()).outcome).toEqual({ state: "cancelled" });
});

test("a generated image can be selected as a guided scene background and explicitly saved", async ({ page, request }) => {
  const made = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Guided generator", opening: "Welcome.",
    character: { name: "Mira", persona: "A guide." },
  } });
  expect(made.ok(), await made.text()).toBeTruthy();
  const { workId, revisionId } = await made.json();
  await page.goto(`/studio/works/${workId}`);
  await page.getByRole("button", { name: "Add page or scene", exact: true }).click();
  await page.getByRole("button", { name: "Add scene", exact: true }).click();
  const guide = page.getByRole("region", { name: "Add scene", exact: true });
  await guide.getByRole("button", { name: "Generate SVG", exact: true }).click();
  const generator = guide.getByRole("region", { name: "Generate SVG" });
  await generator.getByText("Advanced settings", { exact: true }).click();
  await generator.getByLabel("Image name").fill("Guided vector");
  await generator.getByLabel("Drawing brief").fill("A quiet room.");
  await generator.getByRole("button", { name: "Review generation", exact: true }).click();
  await expect(guide.getByRole("button", { name: "Cancel", exact: true })).toBeDisabled();
  const generated = page.waitForResponse(r => r.url().endsWith(`/works/${workId}/asset-library/generations`) && r.ok());
  await generator.getByRole("button", { name: "Confirm and generate" }).click();
  const receipt = await (await generated).json();
  const asset = receipt.outcome.asset.catalogId;
  await guide.getByRole("searchbox").fill("Guided vector");
  await guide.getByRole("button", { name: "Guided vector", exact: true }).click();
  await guide.getByRole("button", { name: "Use this image", exact: true }).click();
  await expect(page.locator(".studio-preview img.lf-scene-background")).toHaveAttribute("src", new RegExp(asset));
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.locator(".studio-preview")).toContainText("Saved preview");
  const saved = (await (await request.get(`/api/works/${workId}`)).json()).headRevisionId;
  const def = (await (await request.get(`/api/works/${workId}/revisions/${saved}`)).json()).definition;
  const scene = (Object.values(def.pages) as { layout: { kind: string; aspectRatio: number; backgroundAssetId: string } }[])
    .find(page => page.layout.kind === "scene")!;
  expect(scene.layout.aspectRatio).toBe(1.6);
  expect(def.assets[scene.layout.backgroundAssetId].catalogId).toBe(asset);
});

test("generation review freezes the thinking choice and only active requests show a spinner", async ({ page }) => {
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Generate SVG with AI", exact: true }).click();
  const panel = page.getByRole("region", { name: "Generate SVG", exact: true });
  const thinking = panel.getByRole("checkbox", { name: "Enable thinking", exact: true });
  await expect(thinking).toBeChecked();
  await panel.getByLabel("Drawing brief").fill("Draw a rainy bookshop.");
  await thinking.uncheck();
  await panel.getByRole("button", { name: "Review generation" }).click();
  await expect(panel.getByText("Off for this generation")).toBeVisible();
  let finish!: () => void;
  const held = new Promise<void>(resolve => { finish = resolve; });
  await page.route("**/api/asset-library/generations", async route => {
    expect(route.request().postDataJSON().disableThinking).toBe(true);
    await held;
    await route.fulfill({ status: 400, json: { error: { code: "generation_thinking_unsupported", message: "Unsupported" } } });
  });
  await panel.getByRole("button", { name: "Confirm and generate" }).click();
  try {
    await expect(panel.getByRole("status")).toHaveText("Generating…");
    await expect(panel.locator(".lf-generation-review-brief").getByText("Draw a rainy bookshop.", { exact: true })).toBeVisible();
    await expect(panel.getByText("640 × 400 · Landscape")).toBeVisible();
    await expect(panel.getByRole("button", { name: "Cancel generation" })).toBeEnabled();
    const spinner = panel.locator(".lf-generation-spinner");
    await expect(spinner).toBeVisible();
    await expect(spinner).toHaveCSS("animation-name", "lf-generation-spin");
  } finally {
    finish();
  }
  await expect(panel.getByRole("alert")).toContainText("cannot turn thinking off");
  await expect(panel.locator(".lf-generation-spinner")).toHaveCount(0);
  await panel.getByRole("button", { name: "Edit brief" }).click();
  await expect(panel.getByLabel("Drawing brief")).toHaveValue("Draw a rainy bookshop.");
  await expect(thinking).not.toBeChecked();
});

test("adding assets is separate from collections and the review stacks on phones", async ({ page }) => {
  await page.setViewportSize({ width: 1100, height: 900 });
  await page.goto("/assets");
  const add = page.getByRole("button", { name: "Add asset", exact: true });
  await expect(add).toHaveCount(0);
  const collections = page.getByRole("group", { name: "Asset collections" });
  await collections.getByRole("button", { name: "Shared library", exact: true }).click();
  await expect(collections.getByRole("button")).toHaveCount(3);
  await expect(add).toBeVisible();
  await add.press("Enter");
  const popover = page.getByRole("dialog", { name: "Add asset" });
  await expect(popover.getByRole("button", { name: "Upload image" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(popover).toHaveCount(0);
  await expect(add).toBeFocused();
  await add.click();
  await popover.getByRole("button", { name: "Generate SVG with AI" }).click();
  const panel = page.getByRole("region", { name: "Generate SVG", exact: true });
  const brief = panel.getByLabel("Drawing brief");
  await expect(brief).toBeFocused();
  await brief.fill("Draw a simple rainy street.");
  await panel.getByRole("button", { name: "Review generation" }).click();
  const grid = panel.locator(".lf-generation-review-grid");
  await expect.poll(() => grid.evaluate(element => getComputedStyle(element).gridTemplateColumns.split(" ").length)).toBe(2);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => grid.evaluate(element => getComputedStyle(element).gridTemplateColumns.split(" ").length)).toBe(1);
  await expect(panel.getByRole("button", { name: "Confirm and generate" })).toBeVisible();
});

async function openStandaloneGenerator(page: import("@playwright/test").Page) {
  await page.goto("/assets");
  await page.getByRole("button", { name: "Shared library", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Generate SVG with AI", exact: true }).click();
  return page.getByRole("region", { name: "Generate SVG", exact: true });
}

for (const refusal of ["unsupported thinking", "busy"] as const) {
  test(`returning from ${refusal} preserves every advanced field and the next payload`, async ({ page, request }) => {
    const panel = await openStandaloneGenerator(page);
    const fields = {
      brief: "Draw a small room.\nUse flat colors.",
      name: `Room ${randomUUID()}`,
      width: "400", height: "200",
      category: "Interior", style: "Flat ink", description: "Bought at a flea market.",
      tags: "Room，Ink", aliases: "Study、Office", marks: "Ⅳ桌",
    };
    const form = panel.locator("form.lf-generation-form");
    await panel.getByText("Advanced settings", { exact: true }).click();
    for (const [field, value] of Object.entries(fields)) {
      await form.locator(`[name="${field}"]`).fill(value);
    }
    const role = panel.locator("select[name=role]");
    await role.selectOption("object");
    const thinking = panel.getByRole("checkbox", { name: "Enable thinking" });
    if (refusal === "unsupported thinking") {
      await thinking.uncheck();
    } else {
      await page.route("**/api/asset-library/generations", route => route.fulfill({
        status: 429, json: { error: { code: "generation_busy", message: "Busy" } },
      }), { times: 1 });
    }
    const review = panel.getByRole("button", { name: "Review generation", exact: true });
    const confirm = panel.getByRole("button", { name: "Confirm and generate", exact: true });
    const responseForGeneration = () => page.waitForResponse(res => res.request().method() === "POST" && res.url().endsWith("/generations"));
    await review.click();
    await panel.getByText("Additional metadata", { exact: true }).click();
    for (const summary of ["Interior", "Flat ink", fields.description, "Room, Ink", "Study, Office"]) {
      await expect(panel.locator(".lf-generation-review").getByText(summary, { exact: true })).toBeVisible();
    }
    const refused = responseForGeneration();
    await confirm.click();
    const first = await refused;
    expect(first.status()).toBe(refusal === "busy" ? 429 : 400);
    expect((await first.json()).error.code).toBe(refusal === "busy" ? "generation_busy" : "generation_thinking_unsupported");
    const { generationOperationId: refusedID, disableThinking, ...frozen } = first.request().postDataJSON();
    expect(disableThinking).toBe(refusal === "busy" ? undefined : true);
    expect((await request.get(`/api/asset-library/generations/${refusedID}`)).status()).toBe(404);

    await panel.getByRole("button", { name: "Edit brief", exact: true }).click();
    for (const [field, value] of Object.entries(fields)) {
      await expect(form.locator(`[name="${field}"]`)).toHaveValue(value);
    }
    await expect(role).toHaveValue("object");
    await thinking.check();
    await review.click();
    const submitted = responseForGeneration();
    await confirm.click();
    const second = await submitted;
    expect(second.ok(), await second.text()).toBeTruthy();
    const { generationOperationId: acceptedID, ...actual } = second.request().postDataJSON();
    expect(acceptedID).not.toBe(refusedID);
    expect(actual).toEqual(frozen);
    expect((await second.json()).outcome.state).toBe("committed");
  });
}

test("generation shows field errors for invalid metadata while accepting Unicode number marks", async ({ page }) => {
  const panel = await openStandaloneGenerator(page);
  let posts = 0;
  page.on("request", req => {
    if (req.method() === "POST" && req.url().endsWith("/generations")) posts++;
  });
  const brief = panel.getByLabel("Drawing brief");
  await brief.fill("Draw\u000b a room.");
  await panel.getByText("Advanced settings", { exact: true }).click();
  const description = panel.getByLabel("Description", { exact: true });
  const style = panel.getByLabel("Style", { exact: true });
  const tags = panel.getByLabel("Tags (comma-separated)", { exact: true });
  const marks = panel.getByLabel("Named object marks (optional)", { exact: true });
  await description.fill("First line\nSecond line");
  await style.fill("ß".repeat(33));
  await tags.fill("ink\troom");
  await marks.fill("Ⅳ桌");
  const review = panel.getByRole("button", { name: "Review generation", exact: true });
  const confirm = panel.getByRole("button", { name: "Confirm and generate", exact: true });
  await review.click();
  for (const field of [brief, description, style, tags]) {
    await expect(field).toHaveAttribute("aria-invalid", "true");
  }
  await expect(brief).toBeFocused();
  await expect(panel.getByText(/Use one line without line breaks/)).toBeVisible();
  await expect(panel.getByText(/normalized search label/)).toBeVisible();
  await expect(marks).not.toHaveAttribute("aria-invalid", "true");
  await expect(confirm).toHaveCount(0);
  expect(posts).toBe(0);

  await brief.fill("Draw a room.\nUse flat colors.");
  await description.fill("One line");
  await style.fill("ß".repeat(32));
  await tags.fill("ink, room");
  await review.click();
  await expect(panel.getByText("Ⅳ桌", { exact: true })).toBeVisible();
  const receipt = page.waitForResponse(res => res.request().method() === "POST" && res.url().endsWith("/generations"));
  await confirm.click();
  const response = await receipt;
  expect(response.ok(), await response.text()).toBeTruthy();
  const data = await response.json();
  expect(data.outcome.state).toBe("committed");
  expect(data.outcome.asset.anchors["Ⅳ桌"]).toBeTruthy();
});
