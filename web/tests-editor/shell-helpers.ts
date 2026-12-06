import { expect, type Page } from "@playwright/test";

export async function choosePreference(page: Page, label: string, value: string) {
  const trigger = page.getByRole("button", { name: /^(Preferences|偏好设置)$/ });
  await trigger.click();
  await page.getByLabel(label).selectOption(value);
  await page.keyboard.press("Escape");
  await expect(trigger).toBeFocused();
}

export async function revealWorkLink(page: Page, path: string) {
  const link = page.locator(`a[href="${path}"]`);
  const more = page.getByRole("button", { name: /^(Load more works|加载更多作品)$/ });
  for (let i = 0; i < 8; i++) {
    await expect.poll(async () => await link.isVisible() || (await more.isVisible() && await more.isEnabled())).toBe(true);
    if (await link.isVisible()) return link;
    const loaded = page.waitForResponse(r => new URL(r.url()).pathname === "/api/works" && r.ok());
    await more.click();
    await loaded;
  }
  return link;
}

export async function openStudioWork(page: Page, workId: string) {
  await (await revealWorkLink(page, `/studio/works/${workId}`)).click();
  await expect(page).toHaveURL(new RegExp(`/studio/works/${workId}$`));
}
