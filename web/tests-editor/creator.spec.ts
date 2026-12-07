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

async function sendCreatorMessage(page: Page, message: string) {
  await page.getByLabel("Message to the creator").fill(message);
  await page.getByRole("button", { name: "Send" }).click();
  await expect(page.getByText("Proposal review")).toBeVisible();
}

async function readSavedHead(page: Page) {
  const work = await page.request.get(`/api/works/${new URL(page.url()).pathname.split("/").at(-1)}`);
  expect(work.ok(), await work.text()).toBeTruthy();
  return (await work.json()).headRevisionId as string;
}

async function reopenTerminalCandidate(page: Page, status: "Applied" | "Rejected") {
  const head = await readSavedHead(page);
  if (await page.getByRole("button", { name: "Collapse review" }).isVisible()) {
    await page.getByRole("button", { name: "Collapse review" }).click();
  }
  await page.getByRole("button", { name: /Review proposal/ }).click();
  const review = page.getByRole("region", { name: "Proposal review" });
  await expect(review.getByText(status, { exact: true })).toBeVisible();
  await expect(review.getByText("Not applied to the saved story.")).toHaveCount(0);
  await expect(review.getByRole("button", { name: "Apply proposal" })).toBeDisabled();
  await review.getByRole("button", { name: "Preview candidate" }).click();
  const preview = page.getByRole("region", { name: "Candidate preview" });
  await expect(preview.getByText("Read only", { exact: true })).toBeVisible();
  await expect(preview.getByText(status, { exact: true })).toBeVisible();
  await expect(preview.getByText(/Not applied/i)).toHaveCount(0);
  await expect(preview.locator("img.lf-scene-background")).toBeVisible();
  expect(await readSavedHead(page)).toBe(head);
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
    page.getByRole("option", { name: "The Shop" }),
  ).toBeAttached();
  // The new page renders its scene background from the declared
  // asset key.
  await page.getByRole("region", { name: "Candidate preview" }).getByRole("combobox", { name: "Page", exact: true }).selectOption("shop");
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
  await expect(page.getByText("Proposal applied", { exact: true })).toBeVisible();
  await expect(page.getByText("Revision details", { exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "View versions" }).click();
  await page.getByText("Revision details", { exact: true }).click();
  await expect(page.getByText(/Head revision rev_/)).toBeVisible();
  await page.getByRole("button", { name: "AI Create", exact: true }).click();

  // The applied page is now a real page of the work.
  await expect(
    page.getByRole("button", { name: "The Shop", exact: true }),
  ).toBeVisible();
  await reopenTerminalCandidate(page, "Applied");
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

  await reopenTerminalCandidate(page, "Rejected");
  await expect(page.getByRole("option", { name: "The Shop" })).toBeAttached();
});

test("mobile preview focuses the visible non-page candidate placeholder", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/studio");
  await createWork(page);
  await sendCreatorMessage(page, "creator propose: rename this story");
  const head = await readSavedHead(page);
  await page.getByRole("button", { name: "Preview candidate" }).click();
  const candidate = page.getByRole("complementary", { name: "Candidate preview" });
  await expect(candidate).toBeFocused();
  await expect(candidate.getByText("Pending approval", { exact: true })).toBeVisible();
  await expect(candidate).toContainText("This proposal does not change a page.");
  expect(await readSavedHead(page)).toBe(head);
});
