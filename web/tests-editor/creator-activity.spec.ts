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
    const review = page.getByRole("button", { name: mobile ? "查看改动" : "Review changes", exact: true });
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
