// Shared application shell and appearance control (T12, D3 section
// 8.1). The shell is the common layout convention for the workbench
// and the player (T13 reuses AppShell and ThemeControl): a toolbar
// with the product title, a work/session switcher slot and the
// appearance control, plus navigation, main and side regions. Theme
// state lives only in the shared appearance controller; switching
// never touches editor or player state.

import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  APPEARANCE_PREFERENCES,
  createAppearanceController,
  type AppearanceController,
  type AppearancePreference,
} from "../renderer";

/** Accessible System/Light/Dark control for a toolbar or menu. */
export function ThemeControl() {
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

  return (
    <span>
      <label htmlFor="appearance">Appearance: </label>
      <select
        id="appearance"
        value={preference}
        onChange={(event) =>
          controllerRef.current?.setPreference(
            event.target.value as AppearancePreference,
          )
        }
      >
        {APPEARANCE_PREFERENCES.map((p) => (
          <option key={p} value={p}>
            {p}
          </option>
        ))}
      </select>{" "}
      <span>
        Resolved theme: <strong>{theme}</strong>
      </span>
    </span>
  );
}

export interface AppShellProps {
  /** Product title shown in the toolbar. */
  title: string;
  /** Work/session switcher and primary actions. */
  toolbar?: ReactNode;
  /** Resource navigation column. */
  navigation?: ReactNode;
  /** Main editing or play region. */
  children: ReactNode;
  /** Assistant, review or debug side region. */
  side?: ReactNode;
}

export function AppShell({ title, toolbar, navigation, children, side }: AppShellProps) {
  return (
    <div className="ed-shell">
      <header className="ed-toolbar">
        <h1>{title}</h1>
        {toolbar}
        <span className="ed-spacer" />
        <ThemeControl />
      </header>
      <div className="ed-body">
        {navigation ? <nav aria-label="Resources">{navigation}</nav> : null}
        <main>{children}</main>
        {side ? <aside aria-label="Assistant and review">{side}</aside> : null}
      </div>
    </div>
  );
}
