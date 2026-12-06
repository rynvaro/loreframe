import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";
import { freezeCreatorAssetChoice, type CreatorMessageResponse, type LibraryAsset } from "../src/api";

test("host-grounded choice uses the same image in a real candidate and saved beach play", async ({ page, request }) => {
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
