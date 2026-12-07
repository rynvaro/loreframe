import { choosePreference } from "./shell-helpers";
// Browser-level workbench checks against the real Go service
// serving the real built web app (offline mode: no model, so the
// assistant is unavailable and manual editing is the exercised
// path). Covers create/edit/save, preview, history/restore, play
// entry and theme switching with a dirty buffer, end to end over
// actual HTTP.

import { expect, test, type Page } from "@playwright/test";

async function createWork(page: Page) {
  await page.getByRole("link", { name: "Create a story" }).click();
  await page.getByRole("link", { name: "Create directly without a draft" }).click();
  await page.getByLabel("Title").fill("The Quiet Bookshop");
  await page.getByLabel("Character name").fill("Mira");
  await page.getByLabel("Character persona").fill("A patient shopkeeper.");
  await page.getByLabel("Opening text").fill("Welcome.");
  await page.getByRole("button", { name: "Create work" }).click();
  await expect(
    page.getByRole("heading", { name: "The Quiet Bookshop" }),
  ).toBeVisible();
}

test("manual edit flow: create, edit, save, preview, history, restore, play", async ({
  page,
}) => {
  await page.goto("/studio");
  await createWork(page);

  // The explicit saved revision preview renders the real PageView.
  if (!await page.getByRole("button", { name: "Preview", exact: true }).isVisible()) {
    await page.locator("summary").filter({ hasText: "Work tools" }).click();
  }
  await page.getByRole("button", { name: "Preview", exact: true }).click();
  await expect(page.getByText("Mira", { exact: true }).first()).toBeVisible();
  await expect(page.getByText("Welcome.")).toBeVisible();

  // Edit the title and save.
  await page.getByRole("button", { name: "Title", exact: true }).click();
  const titleInput = page.getByLabel("Title");
  await titleInput.fill("The Quiet Bookshop, Revised");
  await expect(page.getByText("● Unsaved edits")).toBeVisible();
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText(/Saved as revision rev_/)).toBeVisible();
  await expect(page.getByText("● Unsaved edits")).toBeHidden();

  // A second edit switches the preview to the unsaved candidate.
  await titleInput.fill("The Quiet Bookshop, Draft Two");
  if (!await page.getByRole("button", { name: "Preview", exact: true }).isVisible()) {
    await page.locator("summary").filter({ hasText: "Work tools" }).click();
  }
  await page.getByRole("button", { name: "Preview", exact: true }).click();
  await page.getByRole("button", { name: "Unsaved edits" }).click();
  await expect(page.getByText("unsaved manual candidate")).toBeVisible();

  // Save again, then restore the first revision as a new head.
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText(/Saved as revision rev_/)).toBeVisible();
  await page.getByRole("button", { name: "Versions", exact: true }).click();
  await page.getByRole("button", { name: "Inspect" }).first().click();
  await expect(
    page.getByRole("button", { name: "Restore as new head" }),
  ).toBeVisible();
  await page.getByRole("button", { name: "Restore as new head" }).click();
  await expect(page.getByText(/Restored as new head revision/)).toBeVisible();

  // History opens the selected older snapshot, not the restored head.
  await page.getByRole("listitem").filter({ hasText: "The Quiet Bookshop, Revised" }).getByRole("button", { name: "Inspect" }).click();
  const link = page.getByRole("link", { name: /Play this revision/ });
  const href = await link.getAttribute("href");
  const [play] = await Promise.all([page.waitForEvent("popup"), link.click()]);
  await expect(play).toHaveURL(new URL(href!, page.url()).href);
  await expect(play.getByRole("heading", { name: "The Quiet Bookshop, Revised" })).toBeVisible();
  await play.getByRole("button", { name: "Start", exact: true }).click();
  const player = play.getByRole("region", { name: "Interactive player" });
  await expect(player.getByText("Welcome.", { exact: false })).toBeVisible();
  await expect(player.getByLabel("Message to character")).toBeVisible();
});

test("theme switching keeps a dirty edit buffer", async ({ page }) => {
  await page.goto("/studio");
  await createWork(page);

  await page.getByRole("button", { name: "Title", exact: true }).click();
  const titleInput = page.getByLabel("Title");
  await titleInput.fill("Dirty Title");

  await choosePreference(page, "Appearance:", "dark");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await expect(titleInput).toHaveValue("Dirty Title");
  await expect(page.getByText("● Unsaved edits")).toBeVisible();

  await choosePreference(page, "Appearance:", "light");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  await expect(titleInput).toHaveValue("Dirty Title");
});

test("assistant is unavailable offline and manual editing still works", async ({
  page,
}) => {
  await page.goto("/studio");
  await createWork(page);

  await page.getByLabel("Message to the creator").fill("make a proposal");
  await page.getByRole("button", { name: "Send" }).click();
  await expect(page.getByText(/creator is unavailable/i)).toBeVisible();

  // Manual editing is unaffected by the offline assistant.
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await page.getByLabel("Title").fill("Still Editable");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText(/Saved as revision rev_/)).toBeVisible();
});
