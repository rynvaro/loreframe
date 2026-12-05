import type { WorkSummary } from "../../api";
import { RouteLink } from "../../application/chrome";
import { useLocale } from "../../application/locale";
import { playPath, type Navigation } from "../../application/navigation";
import { studioStatus, useStudioText } from "../studio-copy";

function StoryMark() {
  return <svg aria-hidden="true" viewBox="0 0 160 86" fill="none">
    <circle cx="80" cy="43" r="39" stroke="currentColor" opacity=".26" />
    <circle cx="80" cy="43" r="29" stroke="currentColor" opacity=".24" />
    <path d="M40 23c16-3 28 0 40 8 12-8 24-11 40-8v40c-16-3-28 0-40 8-12-8-24-11-40-8V23Z" fill="var(--lf-surface)" stroke="currentColor" strokeWidth="2" />
    <path d="M80 31v40m-29-38 18 6m-18 5 18 6m22-11 18-6m-18 17 18-6" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
  </svg>;
}

export function WorkList({ works, worksHasMore, loading, failed, navigation, onOpen, onMore, onCreate, onRetry }: {
  works: readonly WorkSummary[];
  worksHasMore: boolean;
  loading: boolean;
  failed: boolean;
  navigation?: Navigation;
  onOpen: (workId: string) => void;
  onMore: () => void;
  onCreate: () => void;
  onRetry: () => void;
}) {
  const t = useStudioText();
  const { locale } = useLocale();
  return <div className="studio-library">
    <section className="studio-hero">
      <div>
        <p className="studio-eyebrow">{t("Your story starts here")}</p>
        <h2>{t("Turn your story into a world.")}</h2>
        <p>{t("Create characters, scenes and interactive stories with AI.")}</p>
        <button type="button" className="ed-button ed-button-primary" onClick={onCreate}>
          <span aria-hidden="true">+</span> {t("New story")}
        </button>
      </div>
      <StoryMark />
    </section>
    <section aria-labelledby="studio-story-list">
      <h2 id="studio-story-list">{t("My stories")}</h2>
      {loading ? <p role="status">{t("Loading stories…")}</p> : null}
      {failed ? <button type="button" className="ed-button" onClick={onRetry}>{t("Retry loading stories")}</button> : null}
      {!loading && !failed && !works.length ? <p>{t("No works yet. Create one to start authoring.")}</p> : null}
      <ul className="studio-card-grid">
        {works.map(work => <li key={work.workId} className="ed-panel studio-card">
          <div className="studio-cover"><StoryMark /></div>
          <h3>{work.title}</h3>
          <time dateTime={work.updatedAt}>{new Date(work.updatedAt).toLocaleDateString(locale)}</time>
          <div className="ed-actions">
            <button type="button" className="ed-button ed-button-primary" onClick={() => onOpen(work.workId)}>
              {t("Continue editing")}
            </button>
            {navigation ? <RouteLink path={playPath(work.workId)} navigation={navigation} label={`${t("Play")}: ${work.title}`}>
              {t("Play")}
            </RouteLink> : null}
          </div>
        </li>)}
        <li className="studio-new-card">
          <button type="button" onClick={onCreate}>
            <span aria-hidden="true">+</span>
            <strong>{t("Create a new story")}</strong>
            <small>{t("Start with an opening and a character.")}</small>
          </button>
        </li>
      </ul>
      {worksHasMore ? <button type="button" className="ed-button" disabled={loading} onClick={onMore}>
        {t("Load more works")}
      </button> : null}
    </section>
  </div>;
}

export function WorkOpening({ headError }: { headError: string | null }) {
  const t = useStudioText();
  return <section className="ed-panel">
    <h2>{t("Opening work…")}</h2>
    {headError ? <p className="ed-status ed-status-error" role="alert">{studioStatus(t, headError)}</p> :
      <p className="ed-status" role="status">{t("Loading the saved head revision…")}</p>}
  </section>;
}
