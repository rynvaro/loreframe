import { expect, test } from "@playwright/test";

test("same AI run suggests optional worldbook; ordinary reload recovers saved fields without rerunning", async ({ page, request }) => {
  const generated: Record<string, unknown>[] = [];
  page.on("request", r => {
    if (r.method() === "POST" && new URL(r.url()).pathname.endsWith("/generations")) generated.push(r.postDataJSON());
  });
  await page.goto("/studio/new");
  await page.getByRole("button", { name: "Start a draft" }).click();
  await expect(page).toHaveURL(/\/studio\/drafts\//);
  const id = new URL(page.url()).pathname.split("/").at(-1)!;
  await page.getByLabel("Story idea").fill("A coastal story.");
  await page.getByRole("button", { name: "Add entry" }).click();
  await page.getByLabel("Setting text").fill("A hand-written partial note.");
  await page.getByRole("button", { name: "Generate draft" }).click();
  await expect(page.getByLabel("Title", { exact: true })).toHaveValue("The Low Tide");
  await expect(page.getByLabel("Setting text")).toHaveValue("A hand-written partial note.");
  await page.getByLabel("Suggest initial worldbook entries").check();
  page.once("dialog", d => void d.dismiss());
  await page.getByRole("button", { name: "Generate draft" }).click();
  expect(generated).toHaveLength(1);
  const confirmations: string[] = [];
  const consent = (d: import("@playwright/test").Dialog) => { confirmations.push(d.message()); void d.accept(); };
  page.on("dialog", consent);
  await page.getByRole("button", { name: "Generate draft" }).click();
  await expect(page.getByLabel("Setting text")).toHaveValue("Low tide reveals a hidden door.");
  page.off("dialog", consent);
  expect(confirmations).toEqual([expect.stringContaining("title"), expect.stringContaining("worldbook")]);
  expect(generated.map(g => g.includeInitialWorldbook)).toEqual([false, true]);
  await page.reload();
  await expect(page.getByLabel("Setting text")).toHaveValue("Low tide reveals a hidden door.");
  await expect(page.getByRole("button", { name: "lighthouse", exact: true })).toBeVisible();
  expect(generated).toHaveLength(2);
  const pending = await (await request.get("/api/story-drafts/" + id)).json();
  expect(pending.state).toBe("active");
  await page.getByRole("button", { name: "Create story", exact: true }).click();
  await expect(page).toHaveURL(/\/studio\/works\//);
  const confirmed = await (await request.get("/api/story-drafts/" + id)).json();
  const rev = await (await request.get(`/api/works/${confirmed.workId}/revisions/${confirmed.revisionId}`)).json();
  expect(rev.definition.worldbook.initial_lore_1.keywords).toEqual(["lighthouse", "灯塔"]);
  expect(rev.definition.opening.text).toBe("Welcome to the coast.");
  for (const [input, reply] of [
    ["What is the weather?", "This turn has no worldbook entry."],
    ["Where is the lighthouse?", "The worldbook reached the model."],
  ]) {
    await page.goto(`/play/${confirmed.workId}`);
    await page.getByRole("button", { name: "Start", exact: true }).click();
    await expect(page.getByRole("listitem").filter({ hasText: "Welcome to the coast." })).toBeVisible();
    await page.getByLabel("Message to character").fill(input);
    await page.getByRole("button", { name: "Send to character" }).click();
    await expect(page.getByRole("listitem").filter({ hasText: reply })).toBeVisible();
  }
});

test("interrupted draft resumes only on an explicit click with authoritative wire intent", async ({ page, request }) => {
  const { randomUUID } = await import("node:crypto");
  const created = await (await request.post("/api/story-drafts", { data: { requestId: randomUUID() } })).json();
  await request.put(`/api/story-drafts/${created.draftId}`, { data: {
    requestId: randomUUID(), expectedVersion: 1, content: { brief: "Frozen exact idea" },
  } });
  const generationId = "recover-previous";
  const writes: Record<string, unknown>[] = [];
  await page.route(`**/api/story-drafts/${created.draftId}`, async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), latestGenerationRequestId: generationId } });
  });
  await page.route(`**/api/story-drafts/${created.draftId}/generations/${generationId}`, route => route.fulfill({ json: {
    draftId: created.draftId, requestId: generationId, status: "pending", interrupted: true,
    expectedVersion: 2, includeInitialWorldbook: true,
    resumeIntent: { expectedVersion: 2, brief: "Frozen exact idea", includeInitialWorldbook: true },
  } }));
  await page.route(`**/api/story-drafts/${created.draftId}/generations`, async route => {
    writes.push(route.request().postDataJSON());
    await route.fulfill({ json: { draftId: created.draftId, requestId: generationId, status: "failed",
      expectedVersion: 2, includeInitialWorldbook: true, errorCode: "model_failed" } });
  });
  await page.goto(`/studio/drafts/${created.draftId}`);
  await expect(page.getByText("Generation was interrupted.", { exact: false })).toBeVisible();
  await expect(page.getByLabel("Suggest initial worldbook entries")).not.toBeChecked();
  expect(writes).toHaveLength(0);
  await page.getByRole("button", { name: "Continue generation" }).click();
  await expect(page.getByText("Generation failed. Your saved draft was kept.")).toBeVisible();
  expect(writes).toEqual([{
    requestId: generationId, expectedVersion: 2, brief: "Frozen exact idea",
    includeInitialWorldbook: true, resumeInterrupted: true,
  }]);
});
