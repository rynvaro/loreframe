import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";
import { choosePreference } from "./shell-helpers";

for (const [width, height, locale, theme] of [
  [1440, 900, "en-US", "light"], [1440, 900, "zh-CN", "dark"],
  [390, 844, "en-US", "dark"], [390, 844, "zh-CN", "light"],
] as const) {
  test(`Studio boards 05–07 run at ${width} ${locale} ${theme}`, async ({ page, request }, info) => {
    const zh = locale === "zh-CN";
    const title = zh ? "灯笼小屋" : "The Lantern Room";
    const room = zh ? "客厅" : "Living room";
    const leave = zh ? "留下晚餐" : "Leave supper";
    const feedback = zh ? "晚餐已经放在桌上。" : "Supper is on the table.";
    const first = await request.post("/api/works", { data: {
      requestId: randomUUID(), title, opening: zh ? "欢迎回来。" : "Welcome home.",
      character: { name: "Sophie", persona: "A patient host." },
    } });
    expect(first.ok(), await first.text()).toBeTruthy();
    const { workId, revisionId } = await first.json();
    const current = await request.post(`/api/works/${workId}/revisions`, { data: {
      requestId: randomUUID(), baseRevisionId: revisionId, operations: [
        { op: "upsert_asset", id: "room_art", asset: { kind: "image", catalogId: "bookshop_v1" } },
        { op: "upsert_page", id: "room", page: { title: room, layout: { kind: "scene", backgroundAssetId: "room_art", aspectRatio: 1.5 } } },
        { op: "upsert_action", id: "serve_supper", action: { effects: [{ kind: "notify", text: feedback }] } },
        { op: "upsert_element", pageId: "room", element: { id: "supper", kind: "hotspot", label: leave, actionId: "serve_supper",
          rect: { x: 0.2, y: 0.25, width: 0.3, height: 0.25 } } },
      ],
    } });
    expect(current.ok(), await current.text()).toBeTruthy();
    const head = (await current.json()).revisionId;
    let writes = 0;
    page.on("request", req => {
      if (req.method() === "POST" && /\/(apply|restore|revisions|play-sessions)$/.test(new URL(req.url()).pathname)) writes++;
    });
    await page.setViewportSize({ width, height });
    await page.goto(`/studio/works/${workId}`);
    await expect(page.getByRole("heading", { name: title, exact: true })).toBeVisible();
    await choosePreference(page, "Appearance:", theme);
    if (zh) await choosePreference(page, "Language", locale);
    const shot = async (name: string) => {
      const workspace = page.getByRole("button", { name: zh ? "工作区" : "Workspace", exact: true });
      if (width === 390) await workspace.click();
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width + 1);
      await page.evaluate(() => window.scrollTo(0, 0));
      const path = info.outputPath(`${name}.png`);
      await page.screenshot({ path, fullPage: true, animations: "disabled" });
      await info.attach(name, { path, contentType: "image/png" });
      if (width === 390) await workspace.click();
    };

    if (width === 390) {
      const proposalPane = page.getByRole("button", { name: zh ? "预览和提案历史" : "Preview and proposal history", exact: true });
      await expect(proposalPane).toHaveAttribute("aria-expanded", "false");
      await expect(page.getByRole("region", { name: zh ? "提案历史" : "Proposal history", exact: true })).toBeHidden();
    }
    await page.getByLabel(zh ? "发给创作助手的消息" : "Message to the creator").fill("creator propose page: add a quiet shop");
    await page.getByRole("button", { name: zh ? "发送" : "Send", exact: true }).click();
    await page.getByRole("button", { name: zh ? "预览提案" : "Preview candidate", exact: true }).click();
    await expect(page.getByRole("region", { name: zh ? "提案预览" : "Candidate preview", exact: true })).toBeVisible();
    await expect(page.locator(".studio-rendered-preview img.lf-scene-background")).toBeVisible();
    await shot("05-ai-create");

    await page.getByRole("button", { name: room, exact: true }).click();
    await expect(page.getByRole("textbox", { name: zh ? "页面标题" : "Page title" })).toHaveValue(room);
    if (width === 390) await page.getByRole("button", { name: zh ? "画布" : "Canvas", exact: true }).click();
    const elements = page.getByRole("region", { name: zh ? "页面元素" : "Page elements" });
    await elements.getByRole("button", { name: new RegExp(leave) }).click();
    const action = page.getByRole("region", { name: zh ? "现有动作反馈" : "Existing action feedback" });
    await expect(action).toContainText(feedback);
    await expect(page.getByRole("combobox", { name: zh ? "互动" : "Action", exact: true })).toHaveValue("serve_supper");
    await shot("06-scene-inspector");

    await page.getByRole("button", { name: zh ? "版本" : "Versions", exact: true }).click();
    const versions = page.getByRole("region", { name: zh ? "版本" : "Versions", exact: true });
    await versions.getByRole("listitem").filter({ hasNotText: zh ? "（当前版本）" : "(head)" })
      .getByRole("button", { name: zh ? "查看" : "Inspect", exact: true }).click();
    const detail = page.getByRole("region", { name: zh ? "选中的版本" : "Selected version" });
    await expect(detail.getByText(zh ? /历史版本/ : /Historical version/)).toBeVisible();
    await detail.getByRole("button", { name: zh ? "预览此版本" : "Preview this revision" }).click();
    await expect(page.getByRole("region", { name: zh ? "保存版本预览" : "Saved version preview" })).toContainText(zh ? "欢迎回来。" : "Welcome home.");
    await shot("07-versions");
    expect(writes).toBe(0);
    expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(head);
  });
}

test("a late version read cannot replace the most recently inspected version", async ({ page, request }) => {
  const first = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "First version", opening: "First opening.",
    character: { name: "Mira", persona: "Host." },
  } });
  expect(first.ok(), await first.text()).toBeTruthy();
  const { workId, revisionId } = await first.json();
  const second = await request.post(`/api/works/${workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: revisionId, operations: [{ op: "set_title", title: "Second version" }],
  } });
  expect(second.ok(), await second.text()).toBeTruthy();
  await page.goto(`/studio/works/${workId}`);
  await page.getByRole("button", { name: "Versions", exact: true }).click();
  let release!: () => void;
  const hold = new Promise<void>(resolve => { release = resolve; });
  await page.route(`**/api/works/${workId}/revisions/${revisionId}`, async route => {
    await hold;
    await route.continue();
  }, { times: 1 });
  const readStarted = page.waitForRequest(req => req.url().endsWith(`/revisions/${revisionId}`));
  const readFinished = page.waitForResponse(res => res.url().endsWith(`/revisions/${revisionId}`));
  const versions = page.getByRole("region", { name: "Versions", exact: true });
  await versions.getByRole("listitem").filter({ hasText: "First version" }).getByRole("button", { name: "Inspect" }).click();
  try {
    await readStarted;
    await versions.getByRole("listitem").filter({ hasText: "Second version" }).getByRole("button", { name: "Inspect" }).click();
    await expect(page.getByRole("region", { name: "Selected version" }).getByRole("heading")).toHaveText("Second version");
  } finally {
    release();
  }
  await readFinished;
  await expect(page.getByRole("region", { name: "Selected version" }).getByRole("heading")).toHaveText("Second version");
});

test("two navigation-only actions have distinct labels and preserve the exact chosen action", async ({ page, request }) => {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Linked actions", opening: "Welcome.",
    character: { name: "Mira", persona: "Host." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { workId, revisionId } = await created.json();
  const actions = {
    action_to_chat: { effects: [{ kind: "navigate", pageId: "chat" }] },
    action_to_kitchen: { effects: [{ kind: "navigate", pageId: "kitchen" }] },
  };
  const init = await request.post(`/api/works/${workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: revisionId, operations: [
      { op: "upsert_asset", id: "room_art", asset: { kind: "image", catalogId: "bookshop_v1" } },
      { op: "upsert_page", id: "room", page: { title: "Living room", layout: { kind: "scene", backgroundAssetId: "room_art", aspectRatio: 1.5 } } },
      { op: "upsert_page", id: "kitchen", page: { title: "Kitchen", layout: { kind: "chat", characterId: "character_1" } } },
      ...Object.entries(actions).map(([id, action]) => ({ op: "upsert_action", id, action })),
      { op: "upsert_element", pageId: "room", element: { id: "door", kind: "button", label: "Door", actionId: "action_to_chat",
        rect: { x: 0.2, y: 0.2, width: 0.3, height: 0.2 } } },
    ],
  } });
  expect(init.ok(), await init.text()).toBeTruthy();
  await page.goto(`/studio/works/${workId}`);
  const advanced = page.getByRole("button", { name: "Advanced", exact: true });
  await advanced.click();
  const actionsPanel = page.getByRole("region", { name: "Advanced resources" });
  await expect(actionsPanel.getByRole("button", { name: "Navigate to Messages [action_to_chat]", exact: true })).toBeVisible();
  await expect(actionsPanel.getByRole("button", { name: "Navigate to Kitchen [action_to_kitchen]", exact: true })).toBeVisible();

  await page.getByRole("button", { name: "Living room", exact: true }).click();
  await page.getByRole("region", { name: "Page elements" }).getByRole("button", { name: /Door/ }).click();
  const select = page.getByRole("combobox", { name: "Action", exact: true });
  await expect(select.getByRole("option", { name: "Navigate to Messages", exact: true })).toHaveAttribute("value", "action_to_chat");
  await select.selectOption({ label: "Navigate to Kitchen" });
  await page.getByRole("combobox", { name: "Element kind", exact: true }).selectOption("hotspot");
  await expect(select).toHaveValue("action_to_kitchen");
  await expect(page.locator(".studio-preview .lf-hotspot[aria-label='Door']")).toBeVisible();

  const saved = page.waitForResponse(res => res.request().method() === "POST" &&
    new URL(res.url()).pathname === `/api/works/${workId}/revisions` && res.ok());
  await page.getByRole("button", { name: "Save", exact: true }).click();
  const id = (await (await saved).json()).revisionId;
  const revision = await request.get(`/api/works/${workId}/revisions/${id}`);
  expect(revision.ok(), await revision.text()).toBeTruthy();
  const { definition } = await revision.json();
  expect(definition.actions).toEqual(actions);
  expect(definition.pages.room.elements).toMatchObject([{ id: "door", kind: "hotspot", actionId: "action_to_kitchen" }]);
});

test("keeps each proposal with its reply and the newest history below the unchanged canvas", async ({ page, request }) => {
  const created = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Conversation history fixture", opening: "Welcome.",
    character: { name: "Mira", persona: "Host." },
  } });
  expect(created.ok(), await created.text()).toBeTruthy();
  const { workId, revisionId: initial } = await created.json();
  const expanded = await request.post(`/api/works/${workId}/revisions`, { data: {
    requestId: randomUUID(), baseRevisionId: initial,
    operations: Array.from({ length: 24 }, (_, n) => ({
      op: "upsert_character", id: `cast_${n}`, character: { name: `Character ${n}`, persona: "Cast member." },
    })),
  } });
  expect(expanded.ok(), await expanded.text()).toBeTruthy();
  const { revisionId } = await expanded.json();
  await page.setViewportSize({ width: 1440, height: 760 });
  await page.goto(`/studio/works/${workId}`);
  const tree = page.getByRole("button", { name: "Story structure", exact: true });
  const characters = page.getByRole("button", { name: "Characters", exact: true });
  const firstCharacter = page.getByRole("button", { name: "Character 0", exact: true });
  await tree.click();
  await expect(tree).toHaveAttribute("aria-expanded", "false");
  await expect(characters).toBeHidden();
  await tree.press("Enter");
  await characters.click();
  await expect(firstCharacter).toBeHidden();
  const add = page.getByRole("button", { name: "Add character", exact: true });
  await add.hover();
  await expect(add.locator("+ .studio-resource-tip")).toBeVisible();
  await characters.press("Enter");
  await expect(firstCharacter).toBeVisible();
  const rail = page.locator(".studio-rail .ed-freeze");
  await firstCharacter.hover();
  await page.mouse.wheel(0, 320);
  await expect.poll(() => rail.evaluate(el => el.scrollTop)).toBeGreaterThan(0);
  expect(await page.evaluate(() => window.scrollY)).toBe(0);
  const longTail = "Only the expanded reply shows this last sentence.";
  await page.route("**/api/creator-sessions/*/messages", async route => {
    const response = await route.fetch();
    const body = await response.json();
    if (body.outcome === "proposal_saved") {
      body.reply = [
        "### 当前内容总览", "", "", "", "这是一个场景提案。", "", "", "",
        "> 这是一条补充说明。", "", "", "", "- 第一项", "", "- 第二项", "", "",
        "```text", "alpha", "", "  beta", "```", "", "",
        "An extended explanation of the reading room. ".repeat(40), "", longTail,
      ].join("\n");
    }
    await route.fulfill({ response, json: body });
  }, { times: 1 });
  const composer = page.getByLabel("Message to the creator");
  const log = page.getByRole("log");
  const send = async (input: string) => {
    const done = page.waitForResponse(res => new URL(res.url()).pathname.endsWith("/messages") && res.ok());
    await composer.fill(input);
    await page.getByRole("button", { name: "Send", exact: true }).click();
    return (await done).json();
  };
  const first = await send("fixture proposal first");
  const oldCard = log.getByTestId(`chat-proposal-${first.proposalId}`);
  const firstReply = oldCard.locator("..");
  await expect(oldCard).toBeVisible();
  await expect(firstReply.getByText(longTail)).toBeHidden();
  await firstReply.getByText("Expand full reply", { exact: true }).click();
  await expect(firstReply.getByText(longTail)).toBeVisible();
  const markdown = firstReply.locator(".studio-markdown");
  await expect(markdown.getByRole("heading", { name: "当前内容总览" })).toBeVisible();
  const spacing = await markdown.evaluate(node => {
    const blocks = [...node.children].slice(0, 5);
    const gaps = blocks.slice(1).map((block, i) =>
      block.getBoundingClientRect().top - blocks[i].getBoundingClientRect().bottom);
    const code = node.querySelector("pre")!;
    return { gaps, code: code.textContent, whitespace: getComputedStyle(code).whiteSpace };
  });
  expect(spacing.gaps).toHaveLength(4);
  for (const gap of spacing.gaps) {
    expect(gap).toBeGreaterThan(0);
    expect(gap).toBeLessThan(18);
  }
  expect(spacing.whitespace).toBe("pre");
  expect(spacing.code).toBe("alpha\n\n  beta\n");
  await expect(log.locator(".ed-chat-message-user .studio-message-plain")).toHaveCSS("white-space", "pre-wrap");
  await log.evaluate(el => { el.scrollTop = 0; });
  await log.hover({ position: { x: 12, y: 100 } });
  await page.mouse.wheel(0, 360);
  await expect.poll(() => log.evaluate(el => el.scrollTop)).toBeGreaterThan(0);
  expect(await page.evaluate(() => window.scrollY)).toBe(0);
  await firstReply.getByText("Collapse reply", { exact: true }).click();
  await expect(firstReply.getByText(longTail)).toBeHidden();
  const review = log.getByRole("region", { name: "Proposal review" });
  await expect(oldCard.getByRole("region", { name: "Proposal review" })).toBeVisible();
  await expect(review.getByRole("button", { name: "Preview candidate" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Back to proposals" })).toHaveCount(0);
  const colours = async () => log.evaluate(thread => {
    const user = thread.querySelector(".ed-chat-message-user")!;
    const assistant = thread.querySelector(".ed-chat-message-assistant")!;
    return {
      user: getComputedStyle(user).backgroundColor,
      assistant: getComputedStyle(assistant).backgroundColor,
      userRight: user.getBoundingClientRect().right,
      assistantRight: assistant.getBoundingClientRect().right,
      userLeft: user.getBoundingClientRect().left,
      assistantLeft: assistant.getBoundingClientRect().left,
    };
  });
  const light = await colours();
  expect(light.user).not.toBe(light.assistant);
  expect(light.userLeft).toBeGreaterThan(light.assistantLeft);
  expect(light.userRight).toBeGreaterThan(light.assistantRight);
  await choosePreference(page, "Appearance:", "dark");
  const dark = await colours();
  expect(dark.user).not.toBe(dark.assistant);
  expect(dark.user).not.toBe(light.user);
  await choosePreference(page, "Appearance:", "light");
  await page.evaluate(() => window.scrollTo(0, 0));
  const dock = await page.locator(".studio-compose-dock").boundingBox();
  expect(dock!.y + dock!.height).toBeLessThanOrEqual(760);

  const second = await send("fixture proposal second");
  expect(second.proposalId).toBeTruthy();
  expect(second.proposalId).not.toBe(first.proposalId);
  const newCard = log.getByTestId(`chat-proposal-${second.proposalId}`);
  const history = page.getByRole("region", { name: "Proposal history", exact: true });
  await expect(history.getByRole("listitem").first()).toHaveAttribute("data-testid", `proposal-${second.proposalId}`);
  await expect(history.getByTestId(`proposal-${first.proposalId}`)).toHaveAttribute("data-selected", "true");
  await expect(newCard).toContainText("Second Reading Room");
  await expect(oldCard).toContainText("First Reading Room");
  await expect(newCard.locator("time")).toBeVisible();
  await expect(newCard.getByRole("button", { name: /Apply|Reject/ })).toHaveCount(0);

  await newCard.getByRole("button", { name: "Open proposal preview" }).click();
  const canvas = page.getByRole("region", { name: "Candidate preview", exact: true });
  await expect(history.getByTestId(`proposal-${second.proposalId}`)).toHaveAttribute("data-selected", "true");
  await expect(newCard.getByRole("region", { name: "Proposal review" })).toBeVisible();
  await expect(oldCard.getByRole("region", { name: "Proposal review" })).toHaveCount(0);
  await expect(history.getByRole("region", { name: "Proposal review" })).toHaveCount(0);
  await expect(canvas.getByRole("heading", { name: "Second Reading Room" })).toBeVisible();
  const canvasBounds = await canvas.boundingBox();
  const historyBounds = await history.boundingBox();
  expect(historyBounds!.y).toBeGreaterThan(canvasBounds!.y + canvasBounds!.height);
  const right = page.getByRole("region", { name: "Preview and proposal history", exact: true });
  const dockY = (await page.locator(".studio-compose-dock").boundingBox())!.y;
  await right.hover({ position: { x: 16, y: 120 } });
  await page.mouse.wheel(0, 450);
  await expect.poll(() => right.evaluate(el => el.scrollTop)).toBeGreaterThan(0);
  expect(await page.evaluate(() => window.scrollY)).toBe(0);
  expect((await page.locator(".studio-compose-dock").boundingBox())!.y).toBeCloseTo(dockY, 0);

  await oldCard.getByRole("button", { name: "Review changes" }).click();
  await expect(history.getByTestId(`proposal-${first.proposalId}`)).toHaveAttribute("data-selected", "true");
  await review.getByRole("button", { name: "Reject proposal" }).click();
  await expect(oldCard.getByText("Rejected", { exact: true })).toBeVisible();
  await expect(newCard.getByText("Pending approval", { exact: true })).toBeVisible();
  expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);

  await page.reload();
  await expect(log.getByTestId(`chat-proposal-${second.proposalId}`)).toHaveCount(0);
  await history.getByTestId(`proposal-${second.proposalId}`).getByRole("button", { name: /Review proposal/ }).click();
  await expect(log.getByText("Reviewing a proposal from history", { exact: true })).toBeVisible();
  await expect(review.getByRole("button", { name: "Apply proposal" })).toBeVisible();
  await page.getByRole("button", { name: "Collapse review" }).click();
  await expect(review).toHaveCount(0);
  await expect(history).toBeVisible();
});
