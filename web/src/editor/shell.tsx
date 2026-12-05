// Shared application shell and appearance control (T12, D3 section
// 8.1). The shell is the common layout convention for the workbench
// and the player (T13 reuses AppShell and ThemeControl): a toolbar
// with the product title, a work/session switcher slot and the
// appearance control, plus navigation, main and side regions. Theme
// state lives only in the shared appearance controller; switching
// never touches editor or player state.

import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { useApplicationToolbar } from "../application/chrome";
import { useLocale } from "../application/locale";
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

export interface AppShellProps {
  /** Product title shown in the toolbar. */
  title: string;
  /** Work/session switcher and primary actions. */
  toolbar?: ReactNode;
  /** Resource navigation column. */
  navigation?: ReactNode;
  /** Single-column public routes fill the available shell body. */
  wide?: boolean;
  studio?: boolean;
  navigationLabel?: string;
  sideLabel?: string;
  /** Main editing or play region. */
  children: ReactNode;
  /** Assistant, review or debug side region. */
  side?: ReactNode;
}

export function AppShell({ title, toolbar, navigation, children, side, wide, studio, navigationLabel, sideLabel }: AppShellProps) {
  const applicationToolbar = useApplicationToolbar();
  return (
    <div className={studio ? "ed-shell ed-studio" : "ed-shell"}>
      <header className="ed-toolbar">
        <h1>{title}</h1>
        {applicationToolbar}
        {toolbar}
        <span className="ed-spacer" />
        <ThemeControl />
      </header>
      <div className={wide ? "ed-body ed-body-single" : "ed-body"}>
        {navigation ? <nav aria-label={navigationLabel ?? "Resources"}>{navigation}</nav> : null}
        <main>{children}</main>
        {side ? <aside aria-label={sideLabel ?? "Assistant and review"}>{side}</aside> : null}
      </div>
    </div>
  );
}
