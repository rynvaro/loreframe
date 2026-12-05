import { createContext, useContext, type MouseEvent, type ReactNode } from "react";
import type { Navigation, Route } from "./navigation";
import { locales, useLocale, type Locale } from "./locale";

export const ApplicationToolbar = createContext<ReactNode>(null);

export function RouteLink({ path, navigation, children, current, label }: {
  path: string; navigation: Navigation; children: ReactNode; current?: boolean; label?: string;
}) {
  const follow = (event: MouseEvent<HTMLAnchorElement>) => {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    navigation.navigate(path);
  };
  return <a href={path} onClick={follow} aria-current={current ? "page" : undefined} aria-label={label}>{children}</a>;
}

export function RouteControls({ navigation, route }: { navigation: Navigation; route: Route }) {
  const { locale, select, copy } = useLocale();
  return <>
    <nav className="lf-app-links" aria-label={copy.navigation}>
      <RouteLink path="/" navigation={navigation} current={route.kind === "gallery"}>{copy.gallery}</RouteLink>
      <RouteLink path="/studio" navigation={navigation} current={route.kind === "studio"}>{copy.studio}</RouteLink>
    </nav>
    <label>{copy.language}{" "}
      <select value={locale} onChange={event => select(event.target.value as Locale)}>
        {locales.map(lang => <option key={lang} value={lang} lang={lang}>
          {lang === "en-US" ? copy.english : copy.chinese}
        </option>)}
      </select>
    </label>
  </>;
}

export function useApplicationToolbar() {
  return useContext(ApplicationToolbar);
}
