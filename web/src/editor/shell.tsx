// Shared application shell and appearance control (T12, D3 section
// 8.1). The shell is the common layout convention for the workbench
// and the player (T13 reuses AppShell and ThemeControl): a toolbar
// with the product title, a work/session switcher slot and the
// appearance control, plus navigation, main and side regions. Theme
// state lives only in the shared appearance controller; switching
// never touches editor or player state.

import type { ReactNode } from "react";
import { ThemeControl } from "../application/appearance";
import { useApplicationToolbar } from "../application/chrome";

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
  viewportWorkspace?: boolean;
  navigationLabel?: string;
  sideLabel?: string;
  /** Main editing or play region. */
  children: ReactNode;
  /** Assistant, review or debug side region. */
  side?: ReactNode;
}

export function AppShell({ title, toolbar, navigation, children, side, wide, studio, viewportWorkspace, navigationLabel, sideLabel }: AppShellProps) {
  const applicationToolbar = useApplicationToolbar();
  return (
    <div className={studio ? "ed-shell ed-studio" : "ed-shell"} data-viewport-workspace={viewportWorkspace || undefined}>
      {applicationToolbar
        ? toolbar && <div className="ed-toolbar lf-work-toolbar">{toolbar}</div>
        : <header className="ed-toolbar">
          <h1>{title}</h1>
          {toolbar}
          <span className="ed-spacer" />
          <ThemeControl />
        </header>}
      <div className={wide ? "ed-body ed-body-single" : "ed-body"}>
        {navigation ? <nav aria-label={navigationLabel ?? "Resources"}>{navigation}</nav> : null}
        <main>{children}</main>
        {side ? <aside aria-label={sideLabel ?? "Assistant and review"}>{side}</aside> : null}
      </div>
    </div>
  );
}
