import { playStatus, usePlayText } from "./application/play-copy";
import { lazy, Suspense, useEffect, useState, useSyncExternalStore } from "react";
import { LoreFrameClient } from "./api";
import { ApplicationToolbar, RouteControls } from "./application/chrome";
import { Gallery } from "./application/Gallery";
import { LocaleProvider, useLocale } from "./application/locale";
import { createNavigation } from "./application/navigation";
import { SavedWorkEntry } from "./application/SavedWorkEntry";
import { AppearanceProvider, AppShell } from "./editor/shell";
import RendererHarness from "./renderer/RendererHarness";
import { createSessionCleanup } from "./sessions/cleanup";
import "./application/application.css";

const Workbench = lazy(() => import("./editor/Workbench").then(module => ({ default: module.Workbench })));

function Product() {
  const [client] = useState(() => new LoreFrameClient());
  const [navigation] = useState(() => createNavigation(window));
  const [cleanup] = useState(() => createSessionCleanup(client));
  const route = useSyncExternalStore(navigation.subscribe, navigation.getSnapshot);
  const failure = useSyncExternalStore(cleanup.subscribe, cleanup.getSnapshot);
  const { copy } = useLocale();
  const t = usePlayText();
  useEffect(navigation.attach, [navigation]);

  return <ApplicationToolbar.Provider value={<RouteControls navigation={navigation} route={route} />}>
    {route.kind === "studio" ? <Suspense fallback={<AppShell title="LoreFrame" wide>
      <p role="status">{copy.studio}…</p>
    </AppShell>}>
      <Workbench navigation={navigation} sessionCleanup={cleanup} />
    </Suspense> :
      <AppShell title="LoreFrame" wide>
        {failure ? <div role="alert" className="ed-panel">
          <p>{copy.cleanupFailed} {failure.sessionId}: {playStatus(t, failure.message)}</p>
          <button type="button" className="ed-button" onClick={() => void cleanup.retry(failure)}>{copy.retryClose}</button>
        </div> : null}
        {route.kind === "gallery" ? <Gallery client={client} navigation={navigation} /> :
          route.kind === "play" ? <SavedWorkEntry key={route.workId} workId={route.workId} client={client}
            navigation={navigation} onCleanupFailed={cleanup.report} /> :
            <h2>{copy.notFound}</h2>}
      </AppShell>}
  </ApplicationToolbar.Provider>;
}

export default function App() {
  const harness = window.location.pathname === "/" && new URLSearchParams(window.location.search).has("harness");
  if (harness) return <RendererHarness />;
  return <LocaleProvider><AppearanceProvider><Product /></AppearanceProvider></LocaleProvider>;
}
