import { playStatus, usePlayText } from "./play-copy";
import { createDepartureConsent } from "./departure-consent";
import { useEffect, useRef, useState } from "react";
import { describeApiError, type FrozenRequest, type LoreFrameClient, type WorkSummary } from "../api";
import { PlayEntry } from "../editor/PlayEntry";
import type { CleanupFailure } from "../sessions/cleanup";
import { useLocale } from "./locale";
import type { Navigation } from "./navigation";

export function SavedWorkEntry({ workId, revisionId, client, navigation, onCleanupFailed }: {
  workId: string; revisionId?: string; client: LoreFrameClient; navigation: Navigation; onCleanupFailed: (failure: CleanupFailure) => void;
}) {
  const { copy } = useLocale();
  const t = usePlayText();
  const [work, setWork] = useState<Pick<WorkSummary, "title" | "headRevisionId"> | null>(null);
  const [problem, setProblem] = useState<{ start: boolean; detail: string } | null>(null);
  const [lookup, setLookup] = useState(0);
  const [launching, setLaunching] = useState(false);
  const [launch, setLaunch] = useState<{ serial: number; revisionId: string } | null>(null);
  const serial = useRef(0);
  const [hasStarted, setHasStarted] = useState(false);
  const risk = useRef<FrozenRequest | null>(null);
  const live = useRef<object | null>(null);
  const explicitRead = useRef<object | null>(null);

  useEffect(() => {
    let current = true;
    const load = revisionId ? client.getRevision(workId, revisionId).then(revision => {
      if (revision.workId !== workId || revision.revisionId !== revisionId) {
        throw new Error("The saved version response did not match the selected version.");
      }
      return { title: revision.title, headRevisionId: revision.revisionId };
    }) : client.getWork(workId);
    void load.then(summary => {
      if (current) setWork(summary);
    }, error => {
      if (current) setProblem({ start: false, detail: describeApiError(error) });
    });
    return () => { current = false; explicitRead.current = null; };
  }, [client, workId, revisionId, lookup]);

  // Preference changes do not replace either the guard or the play owner.
  useEffect(() => navigation.register({
    prepare() {
      const consent = createDepartureConsent(() => ({
        requests: [risk.current], sessions: [live.current],
      }), uncertain => window.confirm(uncertain ? copy.leaveRisk : copy.leavePlay));
      return (proceed, isCurrent) => {
        if (isCurrent() && consent.confirm()) proceed(consent.coversCurrent);
      };
    },
    warnOnUnload: () => Boolean(risk.current || live.current),
  }), [navigation, copy.leaveRisk, copy.leavePlay]);

  const start = async () => {
    if (!work || live.current || explicitRead.current) return;
    const request = {};
    explicitRead.current = request;
    setLaunching(true);
    setProblem(null);
    try {
      // A Studio link already pins a revision; gallery starts re-read the current head.
      const latest = revisionId ? work : await client.getWork(workId);
      if (explicitRead.current !== request) return;
      live.current = request;
      setWork(latest);
      setHasStarted(true);
      setLaunch({ serial: ++serial.current, revisionId: latest.headRevisionId });
    } catch (error) {
      if (explicitRead.current === request) setProblem({ start: true, detail: describeApiError(error) });
    } finally {
      if (explicitRead.current === request) {
        explicitRead.current = null;
        setLaunching(false);
      }
    }
  };

  const finish = () => {
    live.current = null;
    risk.current = null;
    setLaunch(null);
  };

  return <div className="lf-public-play">
    {!launch ? <section className="ed-panel lf-play-intro" aria-label={copy.playEntry}>
      {work ? <>
        <p className="lf-player-kicker">{t("Interactive story")}</p>
        <h2>{work.title}</h2>
        <p>{t(revisionId ? "Start a new session from this saved revision." : "Start a new session from the latest saved revision.")}</p>
      </> : null}
      {!work && !problem ? <p role="status">{copy.loadingWork}</p> : null}
      {problem ? <div role="alert">
        <p>{problem.start ? copy.startFailed : copy.workFailed} {playStatus(t, problem.detail)}</p>
        {!problem.start ? <button type="button" className="ed-button" onClick={() => {
          setProblem(null);
          setLookup(value => value + 1);
        }}>{copy.retry}</button> : null}
      </div> : null}
      {work ? <>
        <button type="button" className="ed-button ed-button-primary" disabled={launching} onClick={() => void start()}>
          {hasStarted ? copy.restart : copy.start}
        </button>
        {launching ? <p role="status">{copy.preparing}</p> : null}
        <details className="lf-play-identifiers">
          <summary>{t("Session details")}</summary>
          <p className="ed-status">{copy.savedRevision} {work.headRevisionId}.</p>
        </details>
      </> : null}
    </section> : null}
    {launch ? <PlayEntry
      key={launch.serial}
      client={client}
      workId={workId}
      revisionId={launch.revisionId}
      storyTitle={work?.title}
      presentation="public"
      pinned={Boolean(revisionId)}
      onClose={finish}
      onRestart={() => {
        finish();
        void start();
      }}
      onCreationRisk={request => { risk.current = request; }}
      onCleanupFailed={onCleanupFailed}
    /> : null}
  </div>;
}
