import { ArrowRight, BookOpen, Plus } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { describeApiError, type LoreFrameClient, type WorkSummary } from "../api";
import { RouteLink } from "./chrome";
import { DraftShelf } from "./story-drafts/DraftShelf";
import { useLocale } from "./locale";
import { playPath, studioWorkPath, type Navigation } from "./navigation";
import { playStatus, usePlayText } from "./play-copy";

function ShelfIllustration({ studio }: { studio: boolean }) {
  return <svg className="lf-shelf-art" aria-hidden="true" viewBox="0 0 380 180">
    <rect width="380" height="180" rx="16" fill="var(--lf-shelf-tint)" />
    {studio ? <>
      <path d="M106 119c-6-60 52-101 117-94 57 6 99 48 94 89-3 26-41 47-96 50-61 4-110-17-115-45z" fill="var(--lf-shelf-shade)" />
      <g transform="rotate(-9 199 91)" stroke="var(--lf-accent)" strokeWidth="3">
        <rect x="113" y="34" width="170" height="112" rx="11" fill="var(--lf-surface)" />
        <path d="M132 60h81m-81 14h48m-48 15h65m-65 14h29" fill="none" strokeLinecap="round" opacity=".6" />
        <path d="m188 127 20-24 14 8 22-25 23 41z" fill="var(--lf-shelf-shade)" stroke="none" />
      </g>
      <path d="m258 145 11-24 48-64 12 9-48 63z" fill="var(--lf-surface)" stroke="var(--lf-accent)" strokeWidth="3" strokeLinejoin="round" />
      <path d="M78 56v25m-12-13h24m244 53v20m-10-10h20" stroke="var(--lf-accent)" strokeWidth="2" opacity=".55" />
    </> : <>
      <circle cx="286" cy="46" r="25" fill="var(--lf-surface)" />
      <path d="M0 147 89 49l51 61 40-34 58 60 49-27 44 25 49-43v89H0z" fill="var(--lf-shelf-shade)" />
      <path d="M0 163q87-34 155-16 55 13 99 1 42-12 126 11v21H0z" fill="var(--lf-accent)" opacity=".19" />
      <path d="M138 139q29-12 52 2 23-14 52-2v21q-27-10-52 3-25-13-52-3zm52 2v22" fill="var(--lf-surface)" stroke="var(--lf-accent)" strokeWidth="2" strokeLinejoin="round" />
      <path d="m49 147 10-37 10 37zm288-12 10-37 10 37z" fill="var(--lf-accent)" opacity=".64" />
    </>}
  </svg>;
}

export function StoryShelf({ client, navigation, studio = false }: {
  client: LoreFrameClient; navigation: Navigation; studio?: boolean;
}) {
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

  return <div className={studio ? "lf-shelf lf-studio-shelf" : "lf-shelf"}>
    <section className="lf-shelf-hero">
      <div>
        <p className="lf-shelf-kicker">{studio ? copy.studio : copy.storyShelf}</p>
        <h1>{studio ? copy.studioHeadline : copy.shelfHeadline}</h1>
        <p>{studio ? copy.studioIntro : copy.shelfIntro}</p>
        <RouteLink path="/studio/new" navigation={navigation} className="lf-product-button lf-product-primary">
          <Plus size={16} aria-hidden="true" /> {copy.createStory}
        </RouteLink>
      </div>
      <ShelfIllustration studio={studio} />
    </section>
    {studio && <DraftShelf client={client} navigation={navigation} />}
    <section aria-labelledby="lf-shelf-heading">
      <h2 id="lf-shelf-heading">{studio ? copy.myStories : copy.savedWorks}</h2>
      {loading ? <p role="status">{copy.loadingWorks}</p> : null}
      {failed ? <div className="ed-panel" role="alert">
        <p>{copy.worksFailed} {playStatus(t, failed.message)}</p>
        <button type="button" className="lf-product-button" onClick={() => load(failed.cursor)}>{copy.retry}</button>
      </div> : null}
      {!loading && !failed && !works.length ? <div className="ed-panel">
        <p>{copy.emptyWorks}</p>
        {!studio ? <RouteLink path="/studio" navigation={navigation}>{copy.enterStudio}</RouteLink> : null}
      </div> : null}
      {works.length > 0 ? <ul className="lf-story-grid">
        {works.map(work => <li key={work.workId} className="lf-shelf-card">
          <div className="lf-shelf-cover" aria-hidden="true"><BookOpen size={36} strokeWidth={1.25} /></div>
          <div className="lf-shelf-card-body">
            <h3>{work.title}</h3>
            <p>{copy.savedStory}</p>
            <div className="lf-shelf-actions">
              {studio ? <RouteLink path={studioWorkPath(work.workId)} navigation={navigation}
                className="lf-product-button">{copy.editStory}</RouteLink> : null}
              <RouteLink path={playPath(work.workId)} navigation={navigation} label={`${copy.play}: ${work.title}`}
                className={studio ? "lf-product-button" : "lf-card-play"}>
                {studio ? copy.playSaved : t("Play story")} {!studio ? <ArrowRight size={15} aria-hidden="true" /> : null}
              </RouteLink>
            </div>
          </div>
        </li>)}
      </ul> : null}
      {next && !failed ? <button type="button" className="lf-product-button" disabled={loading} onClick={() => load(next)}>
        {copy.moreWorks}
      </button> : null}
    </section>
  </div>;
}
