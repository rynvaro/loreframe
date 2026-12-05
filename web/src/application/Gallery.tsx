import { playStatus, usePlayText } from "./play-copy";
import { useCallback, useEffect, useRef, useState } from "react";
import { describeApiError, type LoreFrameClient, type WorkSummary } from "../api";
import { RouteLink } from "./chrome";
import { useLocale } from "./locale";
import { playPath, type Navigation } from "./navigation";

function CoverPlaceholder() {
  return <svg aria-hidden="true" viewBox="0 0 160 70">
    <path d="M49 48V23c12-4 22-2 31 4 9-6 19-8 31-4v25c-12-4-22-2-31 4-9-6-19-8-31-4Zm31-21v25"
      stroke="currentColor" strokeWidth="2" strokeLinejoin="round" fill="none" />
  </svg>;
}

export function Gallery({ client, navigation }: { client: LoreFrameClient; navigation: Navigation }) {
  const { copy } = useLocale();
  const t = usePlayText();
  const [works, setWorks] = useState<WorkSummary[]>([]);
  const [next, setNext] = useState<string>();
  const [failed, setFailed] = useState<{ message: string; cursor?: string } | null>(null);
  const [loading, setLoading] = useState(true);
  const activeRequest = useRef<object | null>(null);
  const load = useCallback((cursor?: string) => {
    if (activeRequest.current) return;
    const run = {};
    activeRequest.current = run;
    setFailed(null);
    setLoading(true);
    void client.listWorks(20, cursor).then(page => {
      if (activeRequest.current !== run) return;
      setWorks(previous => cursor ? [...previous, ...page.items] : page.items);
      setNext(page.nextCursor);
    }, error => {
      if (activeRequest.current === run) setFailed({ message: describeApiError(error), cursor });
    }).finally(() => {
      if (activeRequest.current !== run) return;
      activeRequest.current = null;
      setLoading(false);
    });
  }, [client]);
  useEffect(() => {
    load();
    return () => { activeRequest.current = null; };
  }, [load]);

  return <div className="lf-gallery">
    <section className="lf-gallery-hero">
      <div>
        <p className="lf-gallery-eyebrow">{t("The story collection")}</p>
        <h2>{t("A world of stories awaits.")}</h2>
        <p>{t("Choose a story, meet its characters and discover what happens next.")}</p>
        <p className="ed-status">{t("Saved stories · Play at your own pace")}</p>
      </div>
      <CoverPlaceholder />
    </section>
    <div className="lf-gallery-body">
      <section aria-labelledby="saved-works-heading">
        <h2 id="saved-works-heading">{copy.savedWorks}</h2>
        {loading ? <p role="status">{copy.loadingWorks}</p> : null}
        {failed ? <div role="alert">
          <p>{copy.worksFailed} {playStatus(t, failed.message)}</p>
          <button type="button" className="ed-button" onClick={() => load(failed.cursor)}>{copy.retry}</button>
        </div> : null}
        {!loading && !failed && !works.length ? <div className="ed-panel">
          <p>{copy.emptyWorks}</p>
          <RouteLink path="/studio" navigation={navigation}>{copy.enterStudio}</RouteLink>
        </div> : null}
        {works.length > 0 ? <ul className="lf-work-gallery">
          {works.map(work => <li key={work.workId} className="ed-panel lf-work-card">
            <CoverPlaceholder />
            <h3>{work.title}</h3>
            <p className="ed-status">{t("Interactive story")}</p>
            <RouteLink path={playPath(work.workId)} navigation={navigation} label={`${copy.play}: ${work.title}`}>{t("Play story")}</RouteLink>
          </li>)}
        </ul> : null}
        {next && !failed ? <button type="button" className="ed-button" disabled={loading} onClick={() => load(next)}>
          {copy.moreWorks}
        </button> : null}
      </section>
      <aside className="ed-panel lf-gallery-guide">
        <h2>{t("How to play")}</h2>
        <ol>
          <li>{t("Choose a saved story.")}</li>
          <li>{t("Talk to characters and explore scenes.")}</li>
          <li>{t("Make choices and see the consequences.")}</li>
        </ol>
        <RouteLink path="/studio" navigation={navigation}>{t("Open Creator Studio")}</RouteLink>
      </aside>
    </div>
  </div>;
}
