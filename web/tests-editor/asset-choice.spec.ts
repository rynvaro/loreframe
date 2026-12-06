import { randomUUID } from "node:crypto";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";
import { freezeCreatorAssetChoice, type CreatorMessageResponse, type LibraryAsset } from "../src/api";

async function seedChoices(page: Page, request: APIRequestContext) {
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
