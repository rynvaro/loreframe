// Browser-level creator checks against the real Go service serving
// the real built web app, with the fake provider as the model
// backend (see tests-editor/serve-creator.sh). Covers the full
// creator loop: send a message, review the proposal (including a
// preview of the newly added page), apply it through the dirty
// guard, and reject a second proposal. The fake provider answers
// "creator propose page" with a proposal that declares the shop_art
// asset key and adds the scene page "The Shop".

import { expect, test, type Page } from "@playwright/test";

async function createWork(page: Page) {
  await page.getByRole("link", { name: "Create a story" }).click();
  await page.getByLabel("Title").fill("The Quiet Bookshop");
  await page.getByLabel("Character name").fill("Mira");
  await page.getByLabel("Character persona").fill("A patient shopkeeper.");
  await page.getByLabel("Opening text").fill("Welcome.");
  await page.getByRole("button", { name: "Create work" }).click();
  await expect(
    page.getByRole("heading", { name: "The Quiet Bookshop" }),
  ).toBeVisible();
}

async function sendCreatorMessage(page: Page, message: string) {
  await page.getByLabel("Message to the creator").fill(message);
  await page.getByRole("button", { name: "Send" }).click();
  await expect(page.getByText("Proposal review")).toBeVisible();
}

test("creator proposes a new page; dirty guard discards before apply; preview shows the new page", async ({
  page,
}) => {
  await page.goto("/studio");
  await createWork(page);

  await sendCreatorMessage(
    page,
    "creator propose page: add a shop page",
  );

  // The candidate preview shows the newly added page in the page
  // list, from the proposal definition (not the current head).
  await page.getByRole("button", { name: "Preview candidate" }).click();
  // Options inside a closed <select> are never "visible" to
  // Playwright; attachment is the right assertion here.
  await expect(
    page.getByRole("option", { name: "The Shop (shop)" }),
  ).toBeAttached();
  // The new page renders its scene background from the declared
  // asset key.
  await page.getByLabel("Page").selectOption("shop");
  await expect(
    page.locator("img.lf-scene-background[src*='bookshop_v1']"),
  ).toBeVisible();

  // A dirty edit blocks a bare apply: the guard asks first. Saving
  // first would advance the head past the proposal's base and make
  // the apply stale, so the dialog offers no "Save and continue".
  await page.getByRole("button", { name: "Title", exact: true }).click();
  await page.getByLabel("Title").fill("The Quiet Bookshop, Revised");
  await expect(page.getByText("● Unsaved edits")).toBeVisible();
  await page.getByRole("button", { name: "AI Create", exact: true }).click();
  await page.getByRole("button", { name: "Apply proposal" }).click();
  await expect(
    page.getByRole("alertdialog", { name: "Unsaved edits" }),
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Save and continue" }),
  ).toHaveCount(0);
  // Discard and continue: the dirty edit is dropped and the
  // proposal applies against its pinned base.
  await page.getByRole("button", { name: "Discard and continue" }).click();
  await expect(page.getByText(/Proposal applied as revision rev_/)).toBeVisible();

  // The applied page is now a real page of the work.
  await expect(
    page.getByRole("button", { name: "The Shop", exact: true }),
  ).toBeVisible();
});

test("creator proposal can be rejected and stays listed as rejected", async ({
  page,
}) => {
  await page.goto("/studio");
  await createWork(page);

  await sendCreatorMessage(
    page,
    "creator propose page: add a shop page",
  );
  await page.getByRole("button", { name: "Reject proposal" }).click();
  await expect(page.getByText(/Proposal rejected/)).toBeVisible();

  // The rejected proposal stays listed (all statuses, not only
  // pending) and can be reopened and previewed.
  await expect(
    page.getByRole("button", { name: /Review proposal/ }),
  ).toBeVisible();
  await page.getByRole("button", { name: /Review proposal/ }).click();
  await expect(page.getByText("Proposal review")).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Apply proposal" }),
  ).toBeDisabled();
  await page.getByRole("button", { name: "Preview candidate" }).click();
  // Options inside a closed <select> are never "visible" to
  // Playwright; attachment is the right assertion here.
  await expect(
    page.getByRole("option", { name: "The Shop (shop)" }),
  ).toBeAttached();
});
