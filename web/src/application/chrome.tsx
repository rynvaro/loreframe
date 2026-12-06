import { ArrowLeft, BookOpen, Settings } from "lucide-react";
import * as Popover from "@radix-ui/react-popover";
import { createContext, useContext, type MouseEvent, type ReactNode } from "react";
import { ThemeControl } from "./appearance";
import type { Navigation, Route } from "./navigation";
import { locales, useLocale, type Locale } from "./locale";

export const ApplicationToolbar = createContext(false);

export function RouteLink({ path, navigation, children, current, label, className }: {
  path: string; navigation: Navigation; children: ReactNode; current?: boolean; label?: string; className?: string;
}) {
  const follow = (event: MouseEvent<HTMLAnchorElement>) => {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    navigation.navigate(path);
  };
  return <a href={path} onClick={follow} className={className}
    aria-current={current ? "page" : undefined} aria-label={label}>{children}</a>;
}

export function ProductChrome({ navigation, route }: { navigation: Navigation; route: Route }) {
  const { locale, select, copy } = useLocale();
  const inStudio = route.kind === "studio" || route.kind === "work" || route.kind === "create" || route.kind === "draft" || route.kind === "directCreate";
  return <header className="lf-product-header">
    <div className="lf-product-bar">
      {route.kind === "play" ? <RouteLink path="/" navigation={navigation} className="lf-product-brand">
        <ArrowLeft size={18} aria-hidden="true" /> {copy.backToStories}
      </RouteLink> : <>
        <RouteLink path="/" navigation={navigation} className="lf-product-brand" label="Loreframe">
          <BookOpen size={23} aria-hidden="true" /><span>Loreframe</span>
        </RouteLink>
        <nav className="lf-app-links" aria-label={copy.navigation}>
          <RouteLink path="/" navigation={navigation} current={route.kind === "gallery"} label={copy.gallery}>{copy.play}</RouteLink>
          <RouteLink path="/studio" navigation={navigation} current={inStudio}>{copy.studio}</RouteLink>
          <RouteLink path="/assets" navigation={navigation} current={route.kind === "assets"}>{copy.assets}</RouteLink>
        </nav>
      </>}
      <Popover.Root key={route.kind}>
        <Popover.Trigger asChild><button type="button" className="lf-preference-trigger" aria-label={copy.preferences}>
          <Settings size={19} aria-hidden="true" /><span>{copy.preferences}</span>
        </button></Popover.Trigger>
        <Popover.Portal>
          <Popover.Content className="lf-preferences" align="end" sideOffset={8} aria-label={copy.preferences}>
            <label>{copy.language}
              <select value={locale} onChange={event => select(event.target.value as Locale)}>
                {locales.map(lang => <option key={lang} value={lang} lang={lang}>
                  {lang === "en-US" ? copy.english : copy.chinese}
                </option>)}
              </select>
            </label>
            <ThemeControl />
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>
    </div>
  </header>;
}

export function useApplicationToolbar() {
  return useContext(ApplicationToolbar);
}
