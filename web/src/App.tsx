import { playStatus, usePlayText } from "./application/play-copy";
import { lazy, Suspense, useEffect, useState, useSyncExternalStore } from "react";
import { LoreFrameClient } from "./api";
import { ApplicationToolbar, ProductChrome } from "./application/chrome";
import { StoryShelf } from "./application/StoryShelf";
import { AssetLibrary } from "./application/assets/library";
import { NewStory } from "./application/NewStory";
import { StoryDraftEditor } from "./application/story-drafts/StoryDraftEditor";
import { LocaleProvider, useLocale } from "./application/locale";
import { createNavigation } from "./application/navigation";
import { SavedWorkEntry } from "./application/SavedWorkEntry";
import { AppearanceProvider } from "./application/appearance";
import { AppShell } from "./editor/shell";
import "./editor/editor.css";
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

  return <ApplicationToolbar.Provider value>
    <ProductChrome navigation={navigation} route={route} />
    {route.kind === "work" ? <Suspense fallback={<AppShell title="Loreframe" wide>
      <p role="status">{copy.loadingWork}</p>
    </AppShell>}>
      <Workbench key={route.workId} initialWorkId={route.workId} sharedClient={client} navigation={navigation} sessionCleanup={cleanup} />
    </Suspense> :
      <AppShell title="Loreframe" wide>
        {failure ? <div role="alert" className="ed-panel">
          <p>{copy.cleanupFailed} {failure.sessionId}: {playStatus(t, failure.message)}</p>
          <button type="button" className="ed-button" onClick={() => void cleanup.retry(failure)}>{copy.retryClose}</button>
        </div> : null}
        {route.kind === "gallery" || route.kind === "studio"
          ? <StoryShelf key={route.kind} studio={route.kind === "studio"} client={client} navigation={navigation} />
          : route.kind === "create" ? <StoryDraftEditor key="new-story" client={client} navigation={navigation} />
          : route.kind === "draft" ? <StoryDraftEditor key={route.draftId} draftId={route.draftId} client={client} navigation={navigation} />
          : route.kind === "directCreate" ? <NewStory client={client} navigation={navigation} />
          : route.kind === "assets" ? <AssetLibrary client={client} navigation={navigation} />
          : route.kind === "play" ? <SavedWorkEntry key={`${route.workId}:${route.revisionId ?? ""}`} workId={route.workId} revisionId={route.revisionId} client={client}
            navigation={navigation} onCleanupFailed={cleanup.report} />
          : <h1>{copy.notFound}</h1>}
      </AppShell>}
  </ApplicationToolbar.Provider>;
}

export default function App() {
  const harness = window.location.pathname === "/" && new URLSearchParams(window.location.search).has("harness");
  if (harness) return <RendererHarness />;
  return <LocaleProvider><AppearanceProvider><Product /></AppearanceProvider></LocaleProvider>;
}
