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

  return <section aria-labelledby="saved-works-heading">
    <h2 id="saved-works-heading">{copy.savedWorks}</h2>
    <p>{copy.chooseWork}</p>
    {loading ? <p role="status">{copy.loadingWorks}</p> : null}
    {failed ? <div role="alert">
      <p>{copy.worksFailed} {failed.message}</p>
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
        <RouteLink path={playPath(work.workId)} navigation={navigation} label={`${copy.play}: ${work.title}`}>{copy.play}</RouteLink>
      </li>)}
    </ul> : null}
    {next && !failed ? <button type="button" className="ed-button" disabled={loading} onClick={() => load(next)}>
      {copy.moreWorks}
    </button> : null}
  </section>;
}
