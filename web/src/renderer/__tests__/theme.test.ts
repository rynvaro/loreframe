import { afterEach, describe, expect, it, vi } from "vitest";
import {
  APPEARANCE_STORAGE_KEY,
  createAppearanceController,
  parseAppearancePreference,
  resolveTheme,
} from "../theme";

type Listener = () => void;

class FakeMediaQuery {
  matches: boolean;
  private listeners = new Set<Listener>();

  constructor(matches: boolean) {
    this.matches = matches;
  }

  addEventListener(_type: string, listener: Listener): void {
    this.listeners.add(listener);
  }

  removeEventListener(_type: string, listener: Listener): void {
    this.listeners.delete(listener);
  }

  setMatches(matches: boolean): void {
    this.matches = matches;
    this.listeners.forEach((listener) => listener());
  }
}

function fakeStorage(initial: Record<string, string> = {}) {
  const store = new Map(Object.entries(initial));
  return {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => {
      store.set(key, value);
    },
    snapshot: () => new Map(store),
  };
}

describe("appearance preference", () => {
  it("parses only the three known preferences", () => {
    expect(parseAppearancePreference("system")).toBe("system");
    expect(parseAppearancePreference("light")).toBe("light");
    expect(parseAppearancePreference("dark")).toBe("dark");
    expect(parseAppearancePreference("blue")).toBeUndefined();
    expect(parseAppearancePreference(null)).toBeUndefined();
    expect(parseAppearancePreference("")).toBeUndefined();
  });

  it("resolves system against the media query", () => {
    expect(resolveTheme("system", true)).toBe("dark");
    expect(resolveTheme("system", false)).toBe("light");
    expect(resolveTheme("light", true)).toBe("light");
    expect(resolveTheme("dark", false)).toBe("dark");
  });
});

describe("appearance controller", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function setup(options: {
    stored?: Record<string, string>;
    prefersDark?: boolean;
  } = {}) {
    const storage = fakeStorage(options.stored);
    const media = new FakeMediaQuery(options.prefersDark ?? false);
    const root = document.createElement("div");
    const controller = createAppearanceController({
      storage,
      matchMedia: () => media,
      documentElement: root as unknown as HTMLElement,
    });
    return { storage, media, root, controller };
  }

  it("defaults to system and follows the media query", () => {
    const { root, controller } = setup({ prefersDark: true });
    expect(controller.preference).toBe("system");
    expect(controller.theme).toBe("dark");
    expect(root.getAttribute("data-theme")).toBe("dark");
    expect(root.style.colorScheme).toBe("dark");
  });

  it("applies an explicit preference and persists it", () => {
    const { storage, root, controller } = setup({ prefersDark: true });
    controller.setPreference("light");
    expect(controller.preference).toBe("light");
    expect(controller.theme).toBe("light");
    expect(root.getAttribute("data-theme")).toBe("light");
    expect(storage.snapshot().get(APPEARANCE_STORAGE_KEY)).toBe("light");
    controller.dispose();
  });

  it("restores a stored preference", () => {
    const { controller } = setup({
      stored: { [APPEARANCE_STORAGE_KEY]: "dark" },
      prefersDark: false,
    });
    expect(controller.preference).toBe("dark");
    expect(controller.theme).toBe("dark");
    controller.dispose();
  });

  it("treats an invalid stored preference as system", () => {
    const { controller } = setup({
      stored: { [APPEARANCE_STORAGE_KEY]: "sepia" },
      prefersDark: true,
    });
    expect(controller.preference).toBe("system");
    expect(controller.theme).toBe("dark");
    controller.dispose();
  });

  it("follows system changes while in system mode only", () => {
    const { media, root, controller } = setup({ prefersDark: false });
    expect(controller.theme).toBe("light");
    media.setMatches(true);
    expect(controller.theme).toBe("dark");
    expect(root.getAttribute("data-theme")).toBe("dark");
    controller.setPreference("light");
    media.setMatches(false);
    expect(controller.theme).toBe("light");
    media.setMatches(true);
    expect(controller.theme).toBe("light");
    controller.dispose();
  });

  it("notifies subscribers and unsubscribes", () => {
    const { controller } = setup();
    const listener = vi.fn();
    const unsubscribe = controller.subscribe(listener);
    controller.setPreference("dark");
    expect(listener).toHaveBeenCalledTimes(1);
    unsubscribe();
    controller.setPreference("light");
    expect(listener).toHaveBeenCalledTimes(1);
    controller.dispose();
  });

  it("survives unavailable storage without blocking the UI", () => {
    const throwing = {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
    };
    const root = document.createElement("div");
    const controller = createAppearanceController({
      storage: throwing,
      matchMedia: () => new FakeMediaQuery(false),
      documentElement: root as unknown as HTMLElement,
    });
    expect(controller.preference).toBe("system");
    expect(() => controller.setPreference("dark")).not.toThrow();
    expect(controller.theme).toBe("dark");
    expect(root.getAttribute("data-theme")).toBe("dark");
    controller.dispose();
  });

  it("works without injected deps in jsdom", () => {
    const controller = createAppearanceController();
    expect(controller.preference).toBe("system");
    expect(controller.theme).toBe("light");
    controller.dispose();
  });

  it("survives a throwing window.localStorage getter on the default path", () => {
    // The controller resolves its default storage from
    // window.localStorage; the getter itself may throw (for example
    // a SecurityError when storage is blocked), so resolving it
    // must fall back to system mode instead of failing creation.
    const original = Object.getOwnPropertyDescriptor(window, "localStorage");
    Object.defineProperty(window, "localStorage", {
      configurable: true,
      get() {
        throw new DOMException(
          "Access is denied for this document.",
          "SecurityError",
        );
      },
    });
    try {
      let controller: ReturnType<typeof createAppearanceController> | undefined;
      expect(() => {
        controller = createAppearanceController();
      }).not.toThrow();
      expect(controller?.preference).toBe("system");
      expect(controller?.theme).toBe("light");
      expect(() => controller?.setPreference("dark")).not.toThrow();
      expect(controller?.theme).toBe("dark");
      controller?.dispose();
    } finally {
      if (original) {
        Object.defineProperty(window, "localStorage", original);
      } else {
        // jsdom exposes localStorage on the prototype; remove the
        // own throwing property to restore it.
        delete (window as unknown as Record<string, unknown>).localStorage;
      }
    }
  });
});
