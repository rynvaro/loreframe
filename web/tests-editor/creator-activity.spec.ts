import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";
import { choosePreference } from "./shell-helpers";

for (const mobile of [false, true]) {
  test(`Creator activity observes the same turn separately from the chat (${mobile ? "mobile" : "desktop"})`, async ({ page, request }) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 });
    const created = await request.post("/api/works", { data: {
      requestId: randomUUID(), title: "Activity test story", opening: "Welcome.",
      character: { name: "Mira", persona: "A careful host." },
    } });
    expect(created.ok()).toBeTruthy();
    const { workId, revisionId } = await created.json();
    await page.goto(`/studio/works/${workId}`);
    if (mobile) await choosePreference(page, "Language", "zh-CN");
    const title = mobile ? "运行动态" : "Run activity";
    const toggle = page.getByRole("button", { name: title, exact: true });
    const panel = page.getByRole("region", { name: title, exact: true });
    await expect(toggle).toHaveAttribute("aria-expanded", "false");
    await expect(panel).toBeHidden();
    await toggle.click();
    await expect(panel).toBeVisible();

    let posts = 0;
    let release!: () => void;
    const hold = new Promise<void>(resolve => { release = resolve; });
    await page.route("**/api/creator-sessions/*/messages", async route => {
      posts++;
      const response = await route.fetch();
      await hold;
      await route.fulfill({ response });
    });
    const review = page.locator('[data-testid^="chat-proposal-"]');
    try {
      await page.getByLabel(mobile ? "发给创作助手的消息" : "Message to the creator").fill("fixture proposal first");
      await page.getByRole("button", { name: mobile ? "发送" : "Send", exact: true }).click();
      await expect(panel.locator('[data-activity-kind="model.started"]').first()).toBeVisible();
      await expect(panel.locator('[data-activity-kind="tool.started"]')).toContainText("propose_changes");
      await expect(panel.locator('[data-activity-kind="proposal.saved"]')).toBeVisible();
      await expect(review).toHaveCount(0);
      await expect(panel).not.toContainText("fixture proposal first");
      await expect(panel).not.toContainText("First Reading Room");
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(mobile ? 391 : 1281);
    } finally {
      release();
    }
    await expect(review).toBeVisible();
    await panel.getByRole("button", { name: mobile ? "收起运行动态" : "Close run activity" }).click();
    await expect(toggle).toBeFocused();
    await expect(panel).toBeHidden();
    expect(posts).toBe(1);
    expect((await (await request.get(`/api/works/${workId}`)).json()).headRevisionId).toBe(revisionId);
  });
}

const activityURL = "**/api/creator-sessions/*/activity?*";
const activityHeaders = { "Content-Type": "text/event-stream", "Cache-Control": "no-store" };
function activityFrame(sequence: number, kind: string) {
  return `id: ${sequence}\nevent: activity\ndata: ${JSON.stringify({ sequence, kind })}\n\n`;
}
const activityEnd = "event: activity-end\ndata: {}\n\n";

async function openActivityTestStory(page: import("@playwright/test").Page, request: import("@playwright/test").APIRequestContext) {
  const r = await request.post("/api/works", { data: {
    requestId: randomUUID(), title: "Activity recovery story", opening: "Welcome.",
    character: { name: "Mira", persona: "A careful host." },
  } });
  expect(r.ok(), await r.text()).toBeTruthy();
  await page.goto(`/studio/works/${(await r.json()).workId}`);
  await page.getByRole("button", { name: "Run activity", exact: true }).click();
  const panel = page.getByRole("region", { name: "Run activity", exact: true });
  return {
    panel, chat: page.locator('[data-testid^="chat-proposal-"]'),
    async send() {
      await page.getByLabel("Message to the creator").fill("fixture proposal first");
      await page.getByRole("button", { name: "Send", exact: true }).click();
    },
  };
}

for (const close of ["end", "204", "timeout"] as const) {
  test(`a successful chat still reports incomplete activity on ${close}`, async ({ page, request }) => {
    let gets = 0;
    let posts = 0;
    page.on("request", req => { if (req.method() === "POST" && req.url().endsWith("/messages")) posts++; });
    await page.route(activityURL, route => {
      ++gets;
      if (gets > 1 && close === "204") return route.fulfill({ status: 204 });
      const retry = close === "timeout" ? 10000 : 100;
      return route.fulfill({ status: 200, headers: activityHeaders,
        body: `retry: ${retry}\n` + activityFrame(1, "model.started") + (close === "end" ? activityEnd : "") });
    });
    const { panel, chat, send } = await openActivityTestStory(page, request);
    await send();
    await expect(chat).toBeVisible();
    await expect(panel.getByRole("status")).toContainText("Activity ended without a confirmed result");
    await expect(panel.locator('[data-activity-kind="model.started"]')).toHaveCount(1);
    await expect(panel.locator('[data-activity-kind="turn.failed"]')).toHaveCount(0);
    expect(posts).toBe(1);
    if (close === "end" || close === "timeout") expect(gets).toBe(1);
    else if (close === "204") expect(gets).toBe(2);
  });
}

test("EventSource reconnect tolerates a full replay without duplicating activity or sending another message", async ({ page, request }) => {
  let gets = 0;
  let posts = 0;
  page.on("request", req => { if (req.method() === "POST" && req.url().endsWith("/messages")) posts++; });
  await page.route(activityURL, async route => {
    if (++gets > 1) {
      // Deliberately replay from zero; an observer must tolerate repeated
      // sequence numbers even if the cursor was lost in transit.
      const response = await route.fetch({ headers: {} });
      await route.fulfill({ response });
      return;
    }
    const live = await route.fetch();
    const original = await live.text();
    // Drop the connection after two real events to exercise native reconnect.
    // The backend cursor contract is tested independently over HTTP.
    const cut = original.indexOf("\nid: 3\n");
    expect(cut).toBeGreaterThan(0);
    await route.fulfill({ status: 200, headers: activityHeaders, body: original.slice(0, cut + 1) });
  });
  const { panel, chat, send } = await openActivityTestStory(page, request);
  await send();
  await expect(chat).toBeVisible();
  await expect(panel.locator('[data-activity-kind="proposal.saved"]')).toHaveCount(1);
  await expect(panel.locator('[data-activity-kind="turn.started"]')).toHaveCount(1);
  await expect(panel.locator('[data-activity-kind="model.started"]')).toHaveCount(2);
  await expect(panel.getByRole("status")).toHaveCount(0);
  expect(gets).toBe(2);
  expect(posts).toBe(1);
});

test("an exact retry can show both the earlier uncertainty and the saved proposal", async ({ page, request }) => {
  const bodies: string[] = [];
  let originalId: string | undefined;
  let feeds = 0;
  await page.route("**/api/creator-sessions/*/messages", async route => {
    bodies.push(route.request().postData() ?? "");
    const real = await route.fetch();
    const receipt = await real.json();
    expect(receipt.outcome).toBe("proposal_saved");
    if (bodies.length === 1) {
      originalId = receipt.proposalId;
      await route.fulfill({ status: 500, json: { error: { code: "outcome_unavailable", message: "Fixture unavailable" } } });
    } else {
      expect(receipt.proposalId).toBe(originalId);
      await route.fulfill({ response: real });
    }
  });
  await page.route(activityURL, route => {
    feeds++;
    const prior = activityFrame(1, "model.started") + activityFrame(2, "turn.unavailable");
    return route.fulfill({ status: 200, headers: activityHeaders,
      body: prior + (feeds > 1 ? activityFrame(3, "proposal.saved") : activityEnd) });
  });
  const { panel, chat, send } = await openActivityTestStory(page, request);
  await send();
  await expect(panel.locator('[data-activity-kind="turn.unavailable"]')).toHaveCount(1);
  await page.getByRole("button", { name: "Retry the same message", exact: true }).click();
  await expect(chat).toBeVisible();
  await expect(panel.locator('[data-activity-kind="proposal.saved"]')).toHaveCount(1);
  await expect(panel.locator('[data-activity-kind="turn.unavailable"]')).toHaveCount(1);
  await expect(panel.locator('[data-activity-kind="model.started"]')).toHaveCount(1);
  await expect(panel.getByRole("status")).toHaveCount(0);
  expect(bodies).toHaveLength(2);
  expect(bodies[0]).toBe(bodies[1]);
});
