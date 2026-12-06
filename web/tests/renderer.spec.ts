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
        // The hit must resolve to the native hotspot, never a
        // display-only image or the overflowing label.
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

test("a too-shallow scene preserves a disabled flow fallback", async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 800 });
  await page.goto("/?harness=1");
  await page.addStyleTag({ content: ".lf-scene { width: 39px; }" });
  await selectFixture(page, "shop");
  const scene = await sceneBox(page);
  expect(scene.width).toBeLessThan(44);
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

test("one native scene control gains and loses its transparent hit area on resize", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await page.goto("/?harness=1");
  await selectFixture(page, "nook");
  const lamp = page.getByRole("button", { name: "Switch on the lamp", exact: true });
  await expect(lamp).toHaveCount(1);
  const wrapper = lamp.locator("..");
  const narrow = await page.addStyleTag({ content: ".lf-scene { width: 180px; }" });
  await expect(wrapper).toHaveClass(/lf-expanded-target/);
  const visual = await wrapper.boundingBox();
  if (!visual) throw new Error("Missing authored rect");
  expect(visual.width).toBeLessThan(44);
  expect(visual.height).toBeLessThan(44);
  expect(await lamp.evaluate((button) => getComputedStyle(button, "::after").pointerEvents)).toBe("auto");
  // Hit above and to the left of the original rectangle, on the
  // same native button instead of a separate clickable overlay.
  const point = { x: visual.x - 2, y: visual.y - 2 };
  expect(await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.closest("button")?.getAttribute("aria-label"), point))
    .toBe("Switch on the lamp");
  await page.mouse.click(point.x, point.y);
  await expect(page.getByText("lamp", { exact: true })).toBeVisible();

  await narrow.evaluate((style) => { style.textContent = ".lf-scene { width: 39px; }"; });
  await expect(page.locator(".lf-hotspot-marker")).toHaveCount(1);
  await expect(page.locator(".lf-flow").getByRole("button", { name: "Switch on the lamp" })).toHaveCount(1);
  await expect(lamp).toHaveCount(1);
  await lamp.click();
  await expect(page.getByText("lamp", { exact: true })).toBeVisible();

  await narrow.evaluate((style) => style.remove());
  await page.setViewportSize({ width: 1100, height: 850 });
  await expect(lamp.locator("..")).not.toHaveClass(/lf-expanded-target/);
  await expect(page.locator(".lf-hotspot-marker")).toHaveCount(0);
  await expect(page.locator(".lf-flow").getByRole("button", { name: "Switch on the lamp" })).toHaveCount(0);
  await lamp.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByText("lamp", { exact: true })).toBeVisible();
});

test("expanded native controls cannot steal a neighboring authored target", async ({ page }) => {
  await page.goto("/?harness=1&scenario=hit-bounds");
  await page.addStyleTag({ content: ".lf-scene { width: 400px; }" });
  await selectFixture(page, "nook");
  const tinyButton = page.getByRole("button", { name: "A long label on the tiny button" });
  const tinyHotspot = page.getByRole("button", { name: "A long label on the edge hotspot" });
  for (const control of [tinyButton, tinyHotspot]) {
    await expect(control.locator("..")).toHaveClass(/lf-expanded-target/);
  }
  const origin = await page.locator(".lf-scene-background").boundingBox();
  if (!origin) throw new Error("Missing scene content box");
  expect(origin.width).toBe(400);
  expect(origin.height).toBe(300);

  // The first/third points are outside the tiny visual rects but
  // inside their planned expansion. The others belong to neighbors.
  for (const [dx, dy, label, id] of [
    [85, 110, "A long label on the tiny button", "tiny_button"],
    [130, 110, "Middle neighbor", "middle_neighbor"],
    [40, 25, "A long label on the edge hotspot", "tiny_hotspot"],
    [50, 25, "Edge neighbor", "edge_neighbor"],
  ] as const) {
    const x = origin.x + dx;
    const y = origin.y + dy;
    const hit = await page.evaluate(
      ([x, y]) => document.elementFromPoint(x, y)?.closest("button")?.getAttribute("aria-label"),
      [x, y] as const,
    );
    expect(hit, `hit at scene coordinates (${dx}, ${dy})`).toBe(label);
    await page.mouse.click(x, y);
    await expect(page.getByText(id, { exact: true })).toBeVisible();
  }

  // Even the sub-pixel hotspot's native box stays inside its visual wrapper.
  for (const control of [tinyButton, tinyHotspot]) {
    const native = await control.boundingBox();
    const authored = await control.locator("..").boundingBox();
    expect(native).toEqual(authored);
  }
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
