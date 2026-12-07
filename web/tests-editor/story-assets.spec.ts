import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";

test("privately uploads to one Story, renders owned images, and explicitly shares the same asset", async ({ page, request }) => {
  async function create(title: string) {
    const res = await request.post("/api/works", { data: {
      requestId: randomUUID(), title, opening: "Welcome.",
      character: { name: "Mira", persona: "A guide." },
    } });
    expect(res.ok(), await res.text()).toBeTruthy();
    return await res.json() as { workId: string; revisionId: string };
  }
  const a = await create("Amber studio");
  const b = await create("Blue studio");
  const name = `Amber doorway ${randomUUID()}`;
  const aLibrary = `/api/works/${a.workId}/asset-library`;
  const bLibrary = `/api/works/${b.workId}/asset-library`;

  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/assets");
  await page.getByRole("button", { name: "Story library", exact: true }).click();
  const chooser = page.getByRole("combobox", { name: "Choose story" });
  await expect(chooser).toHaveValue("");
  await expect(page.getByRole("button", { name: "Add asset", exact: true })).toHaveCount(0);
  async function selectStory(workId: string) {
    const more = page.getByRole("button", { name: "Load more stories" });
    const option = chooser.locator(`option[value="${workId}"]`);
    for (let i = 0; i < 5; i++) {
      // The last page can replace Load more with the target option between
      // locator calls. Read button state without auto-waiting on a removed node.
      await expect.poll(async () => await option.count() > 0 ||
        await more.evaluateAll(buttons => buttons.some(button => !(button as HTMLButtonElement).disabled))).toBe(true);
      if (await option.count()) break;
      await more.click();
    }
    await chooser.selectOption(workId);
  }
  await selectStory(a.workId);
  await page.getByRole("button", { name: "Add asset", exact: true }).click();
  await page.getByRole("button", { name: "Upload image" }).click();
  const png = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 200;
    canvas.height = 100;
    return canvas.toDataURL().split(",")[1];
  });
  const form = page.locator("form");
  await form.getByLabel("Image file").setInputFiles({ name: "amber.png", mimeType: "image/png", buffer: Buffer.from(png, "base64") });
  await form.getByLabel("Image name").fill(name);
  const uploaded = page.waitForResponse(res => new URL(res.url()).pathname === `${aLibrary}/uploads` && res.ok());
  await form.getByRole("button", { name: "Upload image", exact: true }).click();
  const receipt = await (await uploaded).json();
  const id = receipt.asset.catalogId;
  const privateImage = `${aLibrary}/items/${id}/image`;
  const detail = page.getByRole("region", { name });
  await expect(detail.getByRole("img")).toHaveAttribute("src", privateImage);
  expect((await request.get(`${bLibrary}/items/${id}/image`)).status()).toBe(404);
  expect((await request.get(`/api/assets/${id}`)).status()).toBe(404);

  await selectStory(b.workId);
  await expect(page.getByText("No images match this search.")).toBeVisible();
  await selectStory(a.workId);
  await page.getByRole("button", { name, exact: true }).click();
  await detail.getByRole("button", { name: "Share to library" }).click();
  await expect(detail.getByText(/Sharing cannot be undone/)).toBeVisible();
  await detail.getByRole("button", { name: "Cancel sharing" }).click();
  expect((await request.get(`/api/assets/${id}`)).status()).toBe(404);

  const operations = [
    { op: "upsert_asset", id: "art", asset: { kind: "image", catalogId: id } },
    { op: "upsert_character", id: "character_1", character: { name: "Mira", persona: "A guide.", avatarAssetId: "art" } },
    { op: "upsert_page", id: "room", page: { title: "Amber room", layout: { kind: "scene", backgroundAssetId: "art", aspectRatio: 2 } } },
    { op: "upsert_element", pageId: "room", element: { id: "portrait", kind: "image", assetId: "art", alt: "Doorway portrait", rect: { x: .1, y: .2, width: .3, height: .4 } } },
    { op: "upsert_action", id: "enter", action: { effects: [{ kind: "navigate", pageId: "room" }] } },
    { op: "upsert_element", pageId: "chat", element: { id: "enter", kind: "button", label: "Enter Amber room", actionId: "enter" } },
  ];
  const saved = await request.post(`/api/works/${a.workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: a.revisionId, operations,
  } });
  expect(saved.ok(), await saved.text()).toBeTruthy();
  const { revisionId } = await saved.json();
  await page.goto(`/play/${a.workId}`);
  await page.getByRole("button", { name: "Start", exact: true }).click();
  const avatar = page.locator(`img[src="${privateImage}"]`);
  await expect.poll(() => avatar.evaluate(img => (img as HTMLImageElement).naturalWidth)).toBe(200);
  await page.getByRole("button", { name: "Enter Amber room" }).click();
  await expect(page.getByRole("heading", { name: "Amber room" })).toBeVisible();
  await expect.poll(() => page.locator(`img[src="${privateImage}"]`).evaluateAll(images =>
    images.filter(img => (img as HTMLImageElement).naturalWidth === 200).length)).toBe(2);

  // Keep the owned image unresolved while the share runs. The preview
  // failing after commit and loss of the reply must not unmount recovery.
  let releaseImages!: () => void;
  const imagesReleased = new Promise<void>(resolve => { releaseImages = resolve; });
  let heldImages = 0;
  await page.route(`**${privateImage}`, async route => {
    heldImages++;
    await imagesReleased;
    await route.abort();
  });
  await page.goto("/assets");
  await page.getByRole("button", { name: "Story library", exact: true }).click();
  await selectStory(a.workId);
  await page.getByRole("button", { name, exact: true }).click();
  const attempts: string[] = [];
  await page.route(`**${aLibrary}/items/${id}/share`, async route => {
    attempts.push(route.request().postData() ?? "");
    const res = await route.fetch();
    expect(res.ok(), await res.text()).toBeTruthy();
    if (attempts.length === 1) await route.abort();
    else await route.fulfill({ response: res });
  });
  await detail.getByRole("button", { name: "Share to library" }).click();
  try {
    await expect.poll(() => heldImages).toBeGreaterThan(0);
    await detail.getByRole("button", { name: "Confirm sharing" }).click();
    await expect(detail.getByRole("alert").filter({ hasText: "sharing result is unknown" })).toBeVisible();
  } finally {
    releaseImages();
  }
  await expect(detail.getByRole("alert").filter({ hasText: "Could not preview this image" })).toBeVisible();
  await expect(detail.getByRole("button", { name: "Close details" })).toBeDisabled();
  await page.getByRole("link", { name: "Studio", exact: true }).click();
  await expect(page).toHaveURL(/\/assets$/);
  await detail.getByRole("button", { name: "Retry same share" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Image moved to Shared library" })).toBeVisible();
  await expect(detail.getByRole("img")).toHaveAttribute("src", `/api/assets/${id}`);
  expect(attempts).toEqual([attempts[0], attempts[0]]);
  expect((await request.get(`${bLibrary}/items/${id}/image`)).status()).toBe(200);
  expect((await request.get(privateImage)).status()).toBe(200);
  expect((await (await request.get(`/api/works/${a.workId}`)).json()).headRevisionId).toBe(revisionId);
  expect((await (await request.get(`/api/works/${b.workId}`)).json()).headRevisionId).toBe(b.revisionId);
});
