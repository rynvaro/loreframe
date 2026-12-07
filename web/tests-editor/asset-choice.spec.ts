import { randomUUID } from "node:crypto";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";
import { freezeCreatorAssetChoice, type CreatorMessageResponse, type LibraryAsset } from "../src/api";

async function seedChoices(page: Page, request: APIRequestContext, extra = 0) {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Coast choice fixture", opening: "Welcome.",
    character: { name: "Mira", persona: "A guide." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { workId, revisionId } = await created.json();
  const scope = `/api/works/${workId}/asset-library`;
  await page.goto("/assets");
  const png = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 120;
    canvas.height = 60;
    return canvas.toDataURL("image/png").split(",")[1];
  });
  async function upload(name: string, style: string): Promise<LibraryAsset> {
    const result = await request.post(`${scope}/uploads`, { multipart: {
      requestId: randomUUID(), metadata: JSON.stringify({ name, style, category: "fixture coast", role: "background" }),
      image: { name: "coast.png", mimeType: "image/png", buffer: Buffer.from(png, "base64") },
    } });
    expect(result.ok(), await result.text()).toBeTruthy();
    return (await result.json()).asset;
  }
  const amber = await upload("Amber coast", "Flat");
  const blue = await upload("Blue coast", "Pixel");
  for (let index = 0; index < extra; index++) {
    await upload(`Coast ${index + 1}: ${"long shoreline view with carefully labelled details ".repeat(2).slice(0, 69)}`,
      "Painterly coast with textured dunes and soft ocean light");
  }
  return { workId, revisionId, amber, blue };
}

test("host-grounded choice uses the same image in a real candidate and saved beach play", async ({ page, request }) => {
  const { workId, revisionId, amber, blue } = await seedChoices(page, request);
  const session = await request.post(`/api/works/${workId}/creator-sessions`, { data: { requestId: randomUUID() } });
  expect(session.ok(), await session.text()).toBeTruthy();
  const { sessionId } = await session.json();
  const messages = `/api/creator-sessions/${sessionId}/messages`;
  const answer = await request.post(messages, { data: {
    requestId: randomUUID(), baseRevisionId: revisionId, input: "fixture suggest coast",
  } });
  expect(answer.ok(), await answer.text()).toBeTruthy();
  const reply: CreatorMessageResponse = await answer.json();
  expect(reply.outcome).toBe("answer");
  expect(reply.proposalId).toBeUndefined();
  expect(reply.assetChoices?.map(choice => choice.catalogId)).toEqual([amber.catalogId, blue.catalogId]);
  expect(reply.assetChoices?.[1].imageUrl).toBe(blue.imageUrl);
  const frozen = freezeCreatorAssetChoice(sessionId, revisionId, "fixture use selected coast", reply, blue.catalogId);
  const proposal = await request.post(frozen.url, { data: frozen.body, headers: { "Content-Type": "application/json" } });
  expect(proposal.ok(), await proposal.text()).toBeTruthy();
  const outcome: CreatorMessageResponse = await proposal.json();
  expect(outcome.outcome).toBe("proposal_saved");
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);
  const preview = await request.post(`/api/works/${workId}/preview`, { data: {
    source: { kind: "proposal", proposalId: outcome.proposalId }, pageId: "beach",
  } });
  expect(preview.ok(), await preview.text()).toBeTruthy();
  expect((await preview.json()).pageView.assets.coast_art.catalogId).toBe(blue.catalogId);
  const approved = await request.post(`/api/proposals/${outcome.proposalId}/apply`);
  expect(approved.ok(), await approved.text()).toBeTruthy();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/play/${workId}`);
  await page.getByRole("button", { name: "Start", exact: true }).click();
  await page.getByRole("button", { name: "Go to beach", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Beach", exact: true })).toBeVisible();
  const image = page.locator(`img[src="${blue.imageUrl}"]`);
  await expect.poll(() => image.evaluate(node => (node as HTMLImageElement).naturalWidth)).toBe(120);
  await expect(page.locator(`img[src="${amber.imageUrl}"]`)).toHaveCount(0);
});

test("Studio sends verified choices from the live conversation and keeps the work unchanged until approval", async ({ page, request }) => {
  const { workId, revisionId, blue } = await seedChoices(page, request);
  await page.goto(`/studio/works/${workId}`);
  await expect(page.getByRole("heading", { name: "AI Create" })).toBeVisible();
  await page.getByLabel("Message to the creator").fill("Create a seaside scene with a Go to beach button.");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  const blueChoice = page.getByRole("button", { name: "Use this image: Blue coast", exact: true });
  await expect(blueChoice).toBeVisible();
  // Choice controls do not depend on reaching the end of the scrolling thread.
  await expect(page.getByRole("log").getByRole("button", { name: "Use this image: Blue coast" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Use this image: Amber coast", exact: true })).toBeVisible();
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);

  await page.getByLabel("Message to the creator").fill("Keep this unsent text");
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Work title" })).toBeVisible();
  await expect(blueChoice).toBeHidden();
  await page.getByRole("button", { name: "AI Create", exact: true }).click();
  await expect(blueChoice).toBeVisible();
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/api/creator-sessions/*/messages", async route => {
    await held;
    await route.continue();
  }, { times: 1 });
  const sent = page.waitForRequest(req => req.method() === "POST" && req.url().endsWith("/messages"));
  await blueChoice.click();
  const payload = (await sent).postDataJSON();
  expect(payload).toMatchObject({ input: "Create a seaside scene with a Go to beach button.", baseRevisionId: revisionId,
    selection: { kind: "catalog_asset", id: blue.catalogId, answerRunId: expect.any(String) } });
  try {
    await page.getByRole("button", { name: "Title", exact: true }).click();
    await expect(page.getByRole("heading", { name: "Work title" })).toBeVisible();
  } finally {
    release();
  }
  await page.getByRole("button", { name: "AI Create", exact: true }).click();
  await expect(page.getByRole("button", { name: "Preview candidate" })).toBeVisible();
  await expect(page.getByLabel("Message to the creator")).toHaveValue("Keep this unsent text");
  await page.getByRole("button", { name: "Preview candidate" }).click();
  await page.getByRole("combobox", { name: "Page", exact: true }).selectOption("beach");
  await expect(page.locator(`img[src="${blue.imageUrl}"]`).last()).toBeVisible();
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);
  await page.getByRole("button", { name: "Apply proposal" }).click();
  await expect.poll(async () => (await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).not.toBe(revisionId);
  await page.goto(`/play/${workId}`);
  await page.getByRole("button", { name: "Start", exact: true }).click();
  await page.getByRole("button", { name: "Go to beach", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Beach", exact: true })).toBeVisible();
  await expect(page.locator(`img[src="${blue.imageUrl}"]`)).toBeVisible();
});

for (const viewport of [{ width: 1280, height: 576 }, { width: 1280, height: 720 }, { width: 390, height: 740 }]) {
  test(`full asset offer and frozen retry stay reachable at ${viewport.width}×${viewport.height}`, async ({ page, request }) => {
    const { workId, revisionId } = await seedChoices(page, request, 4);
    await page.setViewportSize(viewport);
    await page.goto(`/studio/works/${workId}`);
    const input = page.getByLabel("Message to the creator");
    const send = page.getByRole("button", { name: "Send", exact: true });
    const shelf = page.getByRole("region", { name: "Images found in the library" });
    const rail = shelf.getByRole("list");
    const log = page.getByRole("log");
    const brief = "Create a seaside scene with a Go to beach button.";
    const offered = page.waitForResponse(response => response.ok() && response.url().endsWith("/messages"));
    await input.fill(brief);
    await send.click();
    const answer: CreatorMessageResponse = await (await offered).json();
    const choices = answer.assetChoices!;
    expect(choices).toHaveLength(6);
    await expect(shelf.getByRole("button")).toHaveCount(6);
    await expect(shelf.getByRole("listitem").filter({ hasText: /carefully labelled/ })).toHaveCount(4);
    expect(await log.evaluate(node => node.clientHeight)).toBeGreaterThanOrEqual(60);
    const shelfSize = await rail.evaluate(node => ({
      width: node.clientWidth, fullWidth: node.scrollWidth, height: node.clientHeight, fullHeight: node.scrollHeight,
    }));
    expect(shelfSize.fullWidth).toBeGreaterThan(shelfSize.width);
    expect(shelfSize.fullHeight).toBeGreaterThan(shelfSize.height);
    if (viewport.height >= 700 && viewport.width > 1000) {
      await expect(input).toBeInViewport({ ratio: 0.95 });
      await expect(send).toBeInViewport({ ratio: 0.95 });
      expect(await page.evaluate(() => window.scrollY)).toBe(0);
    }

    const last = choices.at(-1)!;
    const pick = shelf.getByRole("button", { name: `Use this image: ${last.name}`, exact: true });
    await pick.scrollIntoViewIfNeeded();
    await expect(pick).toBeInViewport({ ratio: 0.5 });
    expect(await rail.evaluate(node => node.scrollLeft)).toBeGreaterThan(0);
    const frozen: { url: string; body: string | null }[] = [];
    await page.route("**/api/creator-sessions/*/messages", async route => {
      frozen.push({ url: route.request().url(), body: route.request().postData() });
      if (frozen.length === 1) {
        // Lose the browser response after the real service stored the proposal.
        const reply = await route.fetch();
        expect(reply.ok(), await reply.text()).toBeTruthy();
        expect((await reply.json()).outcome).toBe("proposal_saved");
        await route.abort();
      } else await route.continue();
    });
    await pick.click();
    const retry = page.getByRole("button", { name: "Retry the same message", exact: true });
    await expect(page.getByRole("alert")).toContainText("The creator response was lost.");
    await expect(retry).toBeEnabled();
    await expect(pick).toBeDisabled();
    await expect(shelf.getByRole("button")).toHaveCount(6);
    expect(await log.evaluate(node => node.clientHeight)).toBeGreaterThanOrEqual(60);
    await input.scrollIntoViewIfNeeded();
    await expect(input).toBeInViewport({ ratio: 0.9 });
    await retry.scrollIntoViewIfNeeded();
    await expect(retry).toBeInViewport({ ratio: 0.9 });
    expect(JSON.parse(frozen[0].body!)).toMatchObject({
      input: brief,
      baseRevisionId: revisionId,
      requestId: expect.any(String),
      selection: { kind: "catalog_asset", id: last.catalogId, answerRunId: answer.runRef.runId },
    });
    await retry.click();
    await expect(page.getByRole("region", { name: "Proposal review" })).toBeVisible();
    expect(frozen).toHaveLength(2);
    expect(frozen[1]).toEqual(frozen[0]);
    expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);
  });
}

test("Studio scopes the manual picker to its work and keeps selection in the draft", async ({ page, request }) => {
  const { workId, revisionId, blue } = await seedChoices(page, request);
  await page.goto(`/studio/works/${workId}`);
  await page.getByRole("button", { name: "Advanced", exact: true }).click();
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  const assets = page.getByRole("region", { name: "Choose an image", exact: true });
  await assets.getByRole("button", { name: "Story library", exact: true }).click();
  await assets.getByRole("button", { name: "Blue coast", exact: true }).click();
  await assets.getByRole("button", { name: "Use this image", exact: true }).click();
  await expect(page.getByRole("combobox", { name: "Catalog asset" })).toHaveValue(blue.catalogId);
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);
  await page.getByRole("button", { name: "Upload image", exact: true }).click();
  await expect(page.getByLabel("Image file")).toBeVisible();
  await page.getByRole("button", { name: "Generate SVG", exact: true }).click();
  await expect(page.getByLabel("Drawing brief")).toBeVisible();
  await expect(page.getByText(/Private to this story/)).toBeVisible();
});
