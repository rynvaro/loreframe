import { expect, test } from "@playwright/test";
import { randomUUID } from "node:crypto";
import type { APIRequestContext, Page } from "@playwright/test";

test("same AI run suggests optional worldbook; ordinary reload recovers saved fields without rerunning", async ({ page, request }) => {
  const generated: Record<string, unknown>[] = [];
  page.on("request", r => {
    if (r.method() === "POST" && new URL(r.url()).pathname.endsWith("/generations")) generated.push(r.postDataJSON());
  });
  await page.goto("/studio/new");
  await expect(page.getByLabel("Title", { exact: true })).toBeVisible();
  expect(generated).toHaveLength(0);
  await page.getByLabel("Story idea").fill("A coastal story.");
  await page.getByRole("button", { name: "Add entry" }).click();
  await page.getByLabel("Setting text").fill("A hand-written partial note.");
  await page.getByRole("button", { name: "Generate story details" }).click();
  await expect(page.getByLabel("Title", { exact: true })).toHaveValue("The Low Tide");
  await expect(page).toHaveURL(/\/studio\/new\/resume\//);
  const id = new URL(page.url()).pathname.split("/").at(-1)!;
  await expect(page.getByLabel("Setting text")).toHaveValue("A hand-written partial note.");
  await page.getByLabel("Suggest initial worldbook entries").check();
  page.once("dialog", d => void d.dismiss());
  await page.getByRole("button", { name: "Generate story details" }).click();
  expect(generated).toHaveLength(1);
  const confirmations: string[] = [];
  const consent = (d: import("@playwright/test").Dialog) => { confirmations.push(d.message()); void d.accept(); };
  page.on("dialog", consent);
  await page.getByRole("button", { name: "Generate story details" }).click();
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
    ["请问灯塔在哪里？", "The worldbook reached the model."],
  ]) {
    await page.goto(`/play/${confirmed.workId}`);
    await page.getByRole("button", { name: "Start", exact: true }).click();
    await expect(page.getByRole("listitem").filter({ hasText: "Welcome to the coast." })).toBeVisible();
    await page.getByLabel("Message to character").fill(input);
    await page.getByRole("button", { name: "Send to character" }).click();
    await expect(page.getByRole("listitem").filter({ hasText: reply })).toBeVisible();
  }
});

test("applied Creator lore reaches the player model on a literal trigger", async ({ page, request }) => {
  await page.goto("/studio/new");
  await page.getByLabel("Title", { exact: true }).fill("The Old Pier");
  await page.getByLabel("First character name").fill("Mira");
  await page.getByLabel("Character persona").fill("A coastal guide.");
  await page.getByLabel("Opening", { exact: true }).fill("Welcome.");
  await page.getByRole("button", { name: "Create story", exact: true }).click();
  await expect(page).toHaveURL(/\/studio\/works\//);
  const id = new URL(page.url()).pathname.split("/").at(-1)!;
  await page.getByLabel("Message to the creator").fill("fixture add pier lore");
  await page.getByRole("button", { name: "Send", exact: true }).click();
  const proposal = page.getByRole("region", { name: "Proposal review" });
  await expect(proposal).toBeVisible();
  await proposal.getByRole("button", { name: "Apply proposal" }).click();
  await expect(page.getByText("Proposal applied", { exact: true })).toBeVisible();
  const { headRevisionId } = await (await request.get(`/api/works/${id}`)).json();
  const rev = await (await request.get(`/api/works/${id}/revisions/${headRevisionId}`)).json();
  expect(rev.definition.worldbook.pier_lore).toEqual({
    enabled: true, keywords: ["旧码头", "老码头"], content: "A silver key lies under the old pier.",
  });

  for (const [input, reply] of [
    ["码头有船吗？", "This turn has no pier lore."],
    ["请问老码头在哪里？", "The pier lore reached the model."],
  ]) {
    await page.goto(`/play/${id}`);
    await page.getByRole("button", { name: "Start", exact: true }).click();
    await page.getByLabel("Message to character").fill(input);
    await page.getByRole("button", { name: "Send to character" }).click();
    await expect(page.getByRole("listitem").filter({ hasText: reply })).toBeVisible();
  }
});

test("interrupted draft resumes only on an explicit click with authoritative wire intent", async ({ page, request }) => {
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
  await expect(page.getByText("Generation failed. Your saved progress was kept.")).toBeVisible();
  expect(writes).toEqual([{
    requestId: generationId, expectedVersion: 2, brief: "Frozen exact idea",
    includeInitialWorldbook: true, resumeInterrupted: true,
  }]);
});

const holdBrief = "block please: hold the story draft generation";
async function seedDraft(request: APIRequestContext, brief = holdBrief) {
  const created = await request.post("/api/story-drafts", { data: { requestId: randomUUID() } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { draftId } = await created.json();
  const path = `/api/story-drafts/${draftId}`;
  const saved = await request.put(path, { data: { requestId: randomUUID(), expectedVersion: 1, content: {
    title: "Saved setup", characterName: "Mira", characterPersona: "A guide.", opening: "Welcome.", brief,
    initialWorldbook: [{ keywords: ["coast"], content: "Original note." }],
  } } });
  expect(saved.ok(), await saved.text()).toBeTruthy();
  return { draftId, path, route: `/studio/drafts/${draftId}` };
}

async function holdGeneration(owner: Page, request: APIRequestContext, path: string, interrupted: boolean) {
  const requestId = randomUUID();
  await owner.goto("/studio/new");
  await owner.evaluate(({ path, requestId, brief }) => {
    const abort = new AbortController();
    (window as Window & { stopDraftFixture?: () => void }).stopDraftFixture = () => abort.abort();
    void fetch(`${path}/generations`, { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ requestId, brief, expectedVersion: 2, includeInitialWorldbook: true }),
      signal: abort.signal,
    }).catch(() => {});
  }, { path, requestId, brief: holdBrief });
  const url = `${path}/generations/${requestId}`;
  await expect.poll(async () => {
    const r = await request.get(url);
    return r.ok() ? (await r.json()).runRef?.runId : undefined;
  }).toBeTruthy();
  if (interrupted) {
    await owner.evaluate(() => (window as Window & { stopDraftFixture?: () => void }).stopDraftFixture?.());
    await expect.poll(async () => (await (await request.get(url)).json()).interrupted).toBe(true);
  }
  return url;
}

for (const operation of ["save", "confirm", "discard"] as const) {
  test(`unresolved ${operation} cannot be cleared by cancelling a separate generation`, async ({ page, context, request }) => {
    const draft = await seedDraft(request);
    const owner = await context.newPage();
    const url = await holdGeneration(owner, request, draft.path, true);
    await owner.close();
    await page.goto(draft.route);
    const cancel = page.getByRole("button", { name: "Cancel generation" });
    await expect(cancel).toBeEnabled();
    const writes: string[] = [];
    const endpoint = operation === "save" ? draft.path : `${draft.path}/${operation}`;
    await page.route(`**${endpoint}`, async route => {
      if (route.request().method() !== (operation === "save" ? "PUT" : "POST")) return route.continue();
      writes.push(route.request().postData() ?? "");
      if (writes.length !== 1) return route.continue();
      const committed = await route.fetch();
      expect(committed.ok(), await committed.text()).toBeTruthy();
      await route.abort();
    });
    if (operation === "save") {
      await page.getByLabel("Title", { exact: true }).fill("Saved by the lost PUT");
      await page.getByRole("button", { name: "Save progress" }).click();
    } else {
      if (operation === "discard") page.once("dialog", d => void d.accept());
      await page.getByRole("button", { name: operation === "confirm" ? "Create story" : "Discard progress", exact: true }).click();
    }
    const retry = page.getByRole("button", { name: "Retry original request" });
    await expect(retry).toBeVisible();
    await expect(cancel).toBeDisabled();
    await retry.click();
    await expect(retry).toBeHidden();
    expect(writes).toEqual([writes[0], writes[0]]);
    if (operation === "save") {
      await expect(page.getByLabel("Title", { exact: true })).toHaveValue("Saved by the lost PUT");
      await expect(cancel).toBeEnabled();
      await cancel.click();
      await expect(page.getByText("Generation cancelled.", { exact: true })).toBeVisible();
    } else {
      await expect(page.getByText(operation === "confirm" ? "Your story was created." : "This setup was discarded.")).toBeVisible();
    }
    expect((await (await request.get(url)).json()).status).toBe("cancelled");
  });
}

test("a competing client leads to the actual pending generation without reload or new paid attempt", async ({ page, context, request }) => {
  const draft = await seedDraft(request);
  await page.goto(draft.route);
  const generate = page.getByRole("button", { name: "Generate story details" });
  await expect(generate).toBeEnabled();
  const owner = await context.newPage();
  const url = await holdGeneration(owner, request, draft.path, false);
  const generationPosts: string[] = [];
  const cancelPosts: string[] = [];
  page.on("request", r => {
    if (r.method() !== "POST") return;
    const path = new URL(r.url()).pathname;
    if (path.endsWith("/generations")) generationPosts.push(r.postDataJSON().requestId);
    if (path.endsWith("/cancel")) cancelPosts.push(path);
  });
  page.on("dialog", d => void d.accept());
  await generate.click();
  await expect(page.getByText("Generation is pending.", { exact: true })).toBeVisible();
  await expect(page.locator("dd").filter({ hasText: holdBrief })).toBeVisible();
  await expect(page.getByText("This generation requests worldbook suggestions and replaces the initial entries on success.")).toBeVisible();
  await expect(page.getByLabel("Suggest initial worldbook entries")).toBeDisabled();
  await page.getByRole("button", { name: "Cancel generation" }).click();
  await expect(page.getByText("Generation cancelled.", { exact: true })).toBeVisible();
  expect(cancelPosts).toEqual([`${url}/cancel`]);
  expect(generationPosts).toHaveLength(1); // only the rejected client request; reads are not retries
  expect((await request.get(`${draft.path}/generations/${generationPosts[0]}`)).status()).toBe(404);
  expect((await (await request.get(url)).json()).status).toBe("cancelled");
  await owner.close();
});

test("cancel finding a committed generation requires a successful saved-draft refresh before writing", async ({ page, context, request }) => {
  const draft = await seedDraft(request, "A coastal story.");
  const generationId = randomUUID();
  const owner = await context.newPage();
  const response = await owner.request.post(`${draft.path}/generations`, { data: {
    requestId: generationId, expectedVersion: 2, brief: "A coastal story.", includeInitialWorldbook: true,
  } });
  expect(response.ok(), await response.text()).toBeTruthy();
  const receipt = await response.json();
  expect(receipt.status).toBe("succeeded");
  await owner.close();
  const url = `${draft.path}/generations/${generationId}`;
  let failHead = false;
  // Simulate this tab's last observed pending status, then let Cancel hit
  // the actual service, which will return the already committed receipt.
  await page.route(`**${url}`, route => route.fulfill({ json: {
    draftId: draft.draftId, requestId: generationId, status: "pending", expectedVersion: 2, includeInitialWorldbook: true,
    resumeIntent: { expectedVersion: 2, brief: "A coastal story.", includeInitialWorldbook: true },
  } }));
  await page.route(`**${draft.path}`, route => failHead && route.request().method() === "GET" ? route.abort() : route.continue());
  await page.route(`**${url}/cancel`, async route => {
    const committed = await route.fetch();
    expect((await committed.json()).status).toBe("succeeded");
    failHead = true;
    await page.unroute(`**${url}`);
    await route.fulfill({ response: committed });
  });
  await page.goto(draft.route);
  await page.getByRole("button", { name: "Cancel generation" }).click();
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(page.getByRole("button", { name: "Create story", exact: true })).toBeDisabled();
  await expect(page.getByRole("button", { name: "Discard progress" })).toBeDisabled();
  failHead = false;
  await page.getByRole("button", { name: "Check saved status" }).click();
  await expect(page.getByRole("button", { name: "Create story", exact: true })).toBeEnabled();
});

test("Create commits a pasted trigger list only after valid input, preserving edits across row changes", async ({ page, request }) => {
  await page.goto("/studio/new");
  await page.getByLabel("Title", { exact: true }).fill("Pasted pier triggers");
  await page.getByLabel("First character name").fill("Mira");
  await page.getByLabel("Character persona").fill("A coastal guide.");
  await page.getByLabel("Opening", { exact: true }).fill("Welcome.");
  await page.getByRole("button", { name: "Add entry" }).click();
  const row = page.getByRole("group", { name: "Entry 1", exact: true });
  const input = row.getByRole("textbox", { name: "Trigger words" });
  await row.getByLabel("Setting text").fill("Low tide reveals a hidden door.");
  const create = page.getByRole("button", { name: "Create story", exact: true });
  const writes: string[] = [];
  page.on("request", r => { if (/\/api\/story-drafts(?:\/|$)/.test(r.url()) && r.method() !== "GET") writes.push(r.method()); });

  await input.fill("一、二、三、四、五、六");
  await page.getByRole("button", { name: "Add entry" }).click();
  await page.getByRole("button", { name: "Remove entry 2", exact: true }).click();
  await expect(input).toHaveValue("一、二、三、四、五、六");
  await create.click();
  await expect(row.getByRole("alert")).toHaveText("Use up to five trigger words per entry.");
  expect(writes).toHaveLength(0);

  await input.fill("");
  await input.evaluate(el => {
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/plain", "旧码头\n老码头");
    el.dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData }));
  });
  await expect(input).toHaveValue("旧码头、老码头");
  await input.dispatchEvent("compositionstart");
  await create.click();
  await expect(row.getByRole("alert")).toHaveText("Finish typing the trigger words before continuing.");
  expect(writes).toHaveLength(0);
  await input.dispatchEvent("compositionend");
  await create.click();
  await expect(page).toHaveURL(/\/studio\/works\//);
  const id = new URL(page.url()).pathname.split("/").at(-1)!;
  const { headRevisionId } = await (await request.get(`/api/works/${id}`)).json();
  const rev = await (await request.get(`/api/works/${id}/revisions/${headRevisionId}`)).json();
  expect(rev.definition.worldbook.initial_lore_1.keywords).toEqual(["旧码头", "老码头"]);
  for (const [message, reply] of [
    ["请问旧码头怎么走？", "The worldbook reached the model."],
    ["请问渡口怎么走？", "This turn has no worldbook entry."],
  ]) {
    await page.goto(`/play/${id}`);
    await page.getByRole("button", { name: "Start", exact: true }).click();
    await page.getByLabel("Message to character").fill(message);
    await page.getByRole("button", { name: "Send to character" }).click();
    await expect(page.getByRole("listitem").filter({ hasText: reply })).toBeVisible();
  }
});
