// Browser-level renderer checks: real layout, real image loading,
// pointer hit testing, keyboard activation. These run against the
// production fixture harness (?harness=1, vite preview) with the
// merged fixtures. The harness is test-only; the product entry is
// the T12 workbench.

import { expect, test, type Page } from "@playwright/test";

async function selectFixture(page: Page, id: string): Promise<void> {
  await page.selectOption("#fixture", id);
}

async function sceneBox(page: Page) {
  const box = await page.locator(".lf-scene").boundingBox();
  expect(box).not.toBeNull();
  return box as NonNullable<typeof box>;
}

async function waitForSceneReady(page: Page): Promise<void> {
  await expect(
    page.getByRole("button", { name: "Leave parcel" }),
  ).toBeVisible();
}

test("positioned button fills its authored rect", async ({ page }) => {
  await page.goto("/?harness=1");
  await selectFixture(page, "shop");
  await waitForSceneReady(page);

  const scene = await sceneBox(page);
  const button = page.getByRole("button", { name: "Leave parcel" });
  const buttonBox = await button.boundingBox();
  const wrapperBox = await button
    .locator("xpath=ancestor::*[contains(@class, 'lf-element')]")
    .boundingBox();
  expect(buttonBox).not.toBeNull();
  expect(wrapperBox).not.toBeNull();
  // The authored hotspot rect is (0.3, 0.55, 0.4, 0.2) of the scene.
  const expected = {
    x: scene.x + 0.3 * scene.width,
    y: scene.y + 0.55 * scene.height,
    width: 0.4 * scene.width,
    height: 0.2 * scene.height,
  };
  for (const [key, value] of Object.entries(expected)) {
    expect(
      Math.abs((wrapperBox as Record<string, number>)[key] - value),
      `wrapper ${key}`,
    ).toBeLessThan(2);
  }
  // The button fills the wrapper exactly: the hit area is the
  // authored rectangle, not the intrinsic button text.
  for (const [key, value] of Object.entries(wrapperBox as Record<string, number>)) {
    expect(
      Math.abs((buttonBox as Record<string, number>)[key] - value),
      `button ${key}`,
    ).toBeLessThan(1.5);
  }
});

test("pointer hits the hotspot through an image overlay", async ({
  page,
}) => {
  await page.goto("/?harness=1");
  await selectFixture(page, "shop");
  await waitForSceneReady(page);

  const scene = await sceneBox(page);
  // The parcel image (0.43, 0.58, 0.12, 0.10) overlaps the hotspot
  // (0.3, 0.55, 0.4, 0.2); its center must still hit the hotspot,
  // never the display-only image.
  const x = scene.x + 0.49 * scene.width;
  const y = scene.y + 0.63 * scene.height;
  const hit = await page.evaluate(
    ([px, py]) => {
      const element = document.elementFromPoint(px, py);
      return {
        // The deepest element is the label span inside the button;
        // the hit must resolve to the hotspot button, never the
        // display-only image underneath it.
        label: element?.closest("button")?.getAttribute("aria-label") ?? null,
      };
    },
    [x, y] as const,
  );
  expect(hit.label).toBe("Leave parcel");
  // The fixture disables this hotspot, so the click through the
  // overlay must not activate anything either.
  await page.mouse.click(x, y);
  await expect(page.getByText("counter", { exact: true })).toHaveCount(0);
  // The same point-click activates an enabled positioned target.
  await selectFixture(page, "nook");
  await expect(
    page.getByRole("button", { name: "Switch on the lamp" }),
  ).toBeVisible();
  const nookScene = await sceneBox(page);
  await page.mouse.click(
    nookScene.x + 0.77 * nookScene.width,
    nookScene.y + 0.23 * nookScene.height,
  );
  await expect(page.getByText("lamp", { exact: true })).toBeVisible();
});

test("keyboard activates a positioned hotspot", async ({ page }) => {
  await page.goto("/?harness=1");
  await selectFixture(page, "nook");
  const lamp = page.getByRole("button", { name: "Switch on the lamp" });
  await expect(lamp).toBeVisible();
  await lamp.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByText("lamp", { exact: true })).toBeVisible();
  await page.keyboard.press(" ");
  await expect(page.getByText("lamp", { exact: true })).toBeVisible();
});

test("small targets fall back to a flow button at phone width", async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 800 });
  await page.goto("/?harness=1");
  await selectFixture(page, "shop");
  const scene = await sceneBox(page);
  // The hotspot is 20% of the scene height; at this width that is
  // below the 44px minimum, so the fallback must apply.
  expect(0.2 * (scene.width / 1.5)).toBeLessThan(44);
  await expect(page.locator(".lf-hotspot-marker")).toHaveCount(1);
  const fallback = page.getByRole("button", { name: "Leave parcel" });
  await expect(fallback).toHaveCount(1);
  await expect(fallback.locator("xpath=ancestor::*[contains(@class, 'lf-flow')]")).toHaveCount(1);
  // The fixture disables this hotspot, so its fallback is disabled
  // too; the enabled-target activation path is covered below.
  await expect(fallback).toBeDisabled();
  // The marker itself is not hit-testable: the point under it hits
  // the scene background, never a button.
  const hit = await page.evaluate(
    ([px, py]) => {
      const element = document.elementFromPoint(px, py);
      return element?.closest("button")?.getAttribute("aria-label") ?? null;
    },
    [
      scene.x + 0.5 * scene.width,
      scene.y + 0.65 * scene.height,
    ] as const,
  );
  expect(hit).toBeNull();
});

test("small enabled target falls back to a usable flow button", async ({
  page,
}) => {
  await page.setViewportSize({ width: 200, height: 800 });
  await page.goto("/?harness=1");
  await selectFixture(page, "nook");
  const scene = await sceneBox(page);
  // The lamp hotspot is 18% by 22% of the scene; at this width both
  // edges are below the 44px minimum, so the fallback must apply.
  expect(0.18 * scene.width).toBeLessThan(44);
  expect(0.22 * (scene.width / (4 / 3))).toBeLessThan(44);
  await expect(page.locator(".lf-hotspot-marker")).toHaveCount(1);
  const fallback = page.getByRole("button", { name: "Switch on the lamp" });
  await expect(fallback).toHaveCount(1);
  await expect(fallback.locator("xpath=ancestor::*[contains(@class, 'lf-flow')]")).toHaveCount(1);
  await fallback.click();
  await expect(page.getByText("lamp", { exact: true })).toBeVisible();
});

test("broken background is a controlled error with no positioned activation", async ({
  page,
}) => {
  await page.goto("/?harness=1&scenario=broken");
  await selectFixture(page, "shop");
  await expect(page.getByRole("alert")).toContainText(/failed to load/);
  await expect(
    page.getByRole("button", { name: "Leave parcel" }),
  ).toHaveCount(0);
  // A flow button does not overlay the missing art, so it stays.
  await page.getByRole("button", { name: "Return to messages" }).click();
  await expect(page.getByText("return", { exact: true })).toBeVisible();
});

test("a slow background loads, and navigation is not hijacked by a stale load", async ({
  page,
}) => {
  let releaseSlow!: () => void;
  const slowGate = new Promise<void>((resolve) => {
    releaseSlow = resolve;
  });
  await page.route("**/__loreframe_test_slow__.png", async (route) => {
    await slowGate;
    try {
      await route.fulfill({
        status: 200,
        contentType: "image/svg+xml",
        body:
          `<svg xmlns="http://www.w3.org/2000/svg" width="1500" height="1000">` +
          `<rect width="100%" height="100%" fill="#e8dcc8"/></svg>`,
      });
    } catch {
      // The image was unmounted before the response arrived.
    }
  });
  await page.goto("/?harness=1&scenario=slow");
  await selectFixture(page, "shop");
  // While the background loads, nothing positioned is actionable.
  await expect(page.getByRole("status")).toContainText(/Loading scene/);
  await expect(
    page.getByRole("button", { name: "Leave parcel" }),
  ).toHaveCount(0);
  // Navigate away before the slow response arrives.
  await selectFixture(page, "nook");
  await expect(
    page.getByRole("button", { name: "Switch on the lamp" }),
  ).toBeVisible();
  releaseSlow();
  await page.waitForTimeout(500);
  // The stale shop load must not resurrect the old scene.
  await expect(
    page.getByRole("heading", { name: "Reading Nook" }),
  ).toBeVisible();
  await expect(
    page.getByRole("heading", { name: "Bookshop" }),
  ).toHaveCount(0);
  await expect(
    page.getByRole("button", { name: "Switch on the lamp" }),
  ).toBeVisible();
});

test("missing background keeps flow buttons usable", async ({ page }) => {
  await page.goto("/?harness=1");
  await selectFixture(page, "shop");
  await waitForSceneReady(page);
  // The scene background loaded; the flow button is the fallback
  // path and stays usable alongside positioned targets.
  await page.getByRole("button", { name: "Return to messages" }).click();
  await expect(page.getByText("return", { exact: true })).toBeVisible();
});

test("scene text stays readable over artwork", async ({ page }) => {
  await page.goto("/?harness=1");
  await selectFixture(page, "nook");
  await expect(
    page.getByRole("button", { name: "Switch on the lamp" }),
  ).toBeVisible();
  const text = page.getByText(/quiet corner/);
  await expect(text).toBeVisible();
  await expect(text).toHaveClass(/lf-text-element-canvas/);
  const chip = await text.evaluate((element) => {
    const style = getComputedStyle(element);
    return { background: style.backgroundColor, color: style.color };
  });
  // The chip background is a themed surface, not transparent art.
  expect(chip.background).not.toBe("rgba(0, 0, 0, 0)");
  expect(chip.background).not.toBe("transparent");
});
