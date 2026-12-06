import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { useLocale } from "./locale";
import {
  APPEARANCE_PREFERENCES,
  createAppearanceController,
  type AppearanceController,
  type AppearancePreference,
} from "../renderer";

function useAppearance() {
  const [preference, setPreference] = useState<AppearancePreference>("system");
  const [theme, setTheme] = useState("light");
  const controllerRef = useRef<AppearanceController | null>(null);

  useEffect(() => {
    const controller = createAppearanceController();
    controllerRef.current = controller;
    setPreference(controller.preference);
    setTheme(controller.theme);
    const unsubscribe = controller.subscribe(() => {
      setPreference(controller.preference);
      setTheme(controller.theme);
    });
    return () => {
      unsubscribe();
      controller.dispose();
      controllerRef.current = null;
    };
  }, []);

  return { preference, theme, setPreference: (next: AppearancePreference) => controllerRef.current?.setPreference(next) };
}

const Appearance = createContext<ReturnType<typeof useAppearance> | null>(null);
export function AppearanceProvider({ children }: { children: ReactNode }) {
  const appearance = useAppearance();
  return <Appearance.Provider value={appearance}>{children}</Appearance.Provider>;
}

function ThemeSelect({ preference, theme, setPreference }: ReturnType<typeof useAppearance>) {
  const { copy } = useLocale();
  return (
    <span>
      <label htmlFor="appearance">{copy.appearance}: </label>
      <select id="appearance" value={preference}
        onChange={(event) => setPreference(event.target.value as AppearancePreference)}>
        {APPEARANCE_PREFERENCES.map((p) => (
          <option key={p} value={p}>{copy[p]}</option>
        ))}
      </select>{" "}
      <span>{copy.resolvedTheme}: <strong>{theme === "dark" ? copy.dark : copy.light}</strong></span>
    </span>
  );
}

function StandaloneThemeControl() {
  return <ThemeSelect {...useAppearance()} />;
}

/** Accessible System/Light/Dark control for a toolbar or menu. */
export function ThemeControl() {
  const appearance = useContext(Appearance);
  return appearance ? <ThemeSelect {...appearance} /> : <StandaloneThemeControl />;
}
