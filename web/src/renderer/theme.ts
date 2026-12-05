// Shared appearance controller (D3 section 8.1, R-12). One
// browser-local preference — system (default), light or dark —
// resolved against prefers-color-scheme and applied at the
// application root with a data-theme attribute and matching CSS
// color-scheme. Only the preference is persisted in localStorage;
// invalid or unavailable storage falls back to system mode without
// blocking the UI. Theme is a presentation preference only: it is
// never stored in WorkDefinition, revision/proposal data, PageView,
// gameplay state or backend configuration, and never exposed to
// model tools. One small shared controller; renderer components do
// not hold theme state.

export type AppearancePreference = "system" | "light" | "dark";

export type ResolvedTheme = "light" | "dark";

/** localStorage key for the appearance preference. */
export const APPEARANCE_STORAGE_KEY = "loreframe.appearance";

export const APPEARANCE_PREFERENCES: AppearancePreference[] = [
  "system",
  "light",
  "dark",
];

export function parseAppearancePreference(
  value: unknown,
): AppearancePreference | undefined {
  if (
    value === "system" ||
    value === "light" ||
    value === "dark"
  ) {
    return value;
  }
  return undefined;
}

export function resolveTheme(
  preference: AppearancePreference,
  prefersDark: boolean,
): ResolvedTheme {
  if (preference === "system") {
    return prefersDark ? "dark" : "light";
  }
  return preference;
}

export interface AppearanceController {
  /** The stored preference (system when nothing valid is stored). */
  preference: AppearancePreference;
  /** The currently resolved light/dark theme. */
  theme: ResolvedTheme;
  setPreference(preference: AppearancePreference): void;
  subscribe(listener: () => void): () => void;
  dispose(): void;
}

export interface AppearanceControllerDeps {
  storage?: Pick<Storage, "getItem" | "setItem">;
  matchMedia?: (query: string) => {
    matches: boolean;
    addEventListener: (type: string, listener: () => void) => void;
    removeEventListener: (type: string, listener: () => void) => void;
  };
  documentElement?: HTMLElement;
}

function readPreference(storage?: Pick<Storage, "getItem">): AppearancePreference {
  if (!storage) {
    return "system";
  }
  try {
    return parseAppearancePreference(storage.getItem(APPEARANCE_STORAGE_KEY)) ?? "system";
  } catch {
    return "system";
  }
}

function writePreference(
  storage: Pick<Storage, "setItem"> | undefined,
  preference: AppearancePreference,
): void {
  if (!storage) {
    return;
  }
  try {
    storage.setItem(APPEARANCE_STORAGE_KEY, preference);
  } catch {
    // Unavailable storage never blocks the UI; the preference still
    // applies in memory for this session.
  }
}

/**
 * Create the shared appearance controller. With no deps it wires
 * window.localStorage, window.matchMedia and
 * document.documentElement; tests inject fakes. The controller
 * follows system changes while in system mode and stops following
 * once an explicit light/dark preference is set.
 */
/**
 * Resolve the default storage. Reading window.localStorage itself
 * may throw (for example a SecurityError when storage is blocked),
 * so the access stays inside try/catch: unavailable storage falls
 * back to system mode instead of failing controller creation.
 */
function defaultStorage():
  | Pick<Storage, "getItem" | "setItem">
  | undefined {
  if (typeof window === "undefined") {
    return undefined;
  }
  try {
    return window.localStorage;
  } catch {
    return undefined;
  }
}

export function createAppearanceController(
  deps: AppearanceControllerDeps = {},
): AppearanceController {
  const storage = deps.storage ?? defaultStorage();
  const matchMediaFn =
    deps.matchMedia ??
    (typeof window !== "undefined" &&
    typeof window.matchMedia === "function"
      ? window.matchMedia.bind(window)
      : undefined);
  const root = deps.documentElement ??
    (typeof document !== "undefined" ? document.documentElement : undefined);

  let preference = readPreference(storage);
  const media = matchMediaFn?.("(prefers-color-scheme: dark)");
  let theme = resolveTheme(preference, media?.matches ?? false);
  const listeners = new Set<() => void>();

  const apply = (): void => {
    if (!root) {
      return;
    }
    root.setAttribute("data-theme", theme);
    root.style.colorScheme = theme;
  };

  const onSystemChange = (): void => {
    if (preference !== "system" || !media) {
      return;
    }
    theme = resolveTheme("system", media.matches);
    apply();
    listeners.forEach((listener) => listener());
  };
  media?.addEventListener("change", onSystemChange);

  apply();

  return {
    get preference() {
      return preference;
    },
    get theme() {
      return theme;
    },
    setPreference(next: AppearancePreference) {
      preference = next;
      writePreference(storage, next);
      theme = resolveTheme(next, media?.matches ?? false);
      apply();
      listeners.forEach((listener) => listener());
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    dispose() {
      media?.removeEventListener("change", onSystemChange);
      listeners.clear();
    },
  };
}
