import { createDepartureConsent } from "./departure-consent";
import { useEffect, useRef, useState } from "react";
import { describeApiError, type FrozenRequest, type LoreFrameClient, type WorkSummary } from "../api";
import { PlayEntry } from "../editor/PlayEntry";
import type { CleanupFailure } from "../sessions/cleanup";
import { RouteLink } from "./chrome";
import { useLocale } from "./locale";
import type { Navigation } from "./navigation";

export function SavedWorkEntry({ workId, client, navigation, onCleanupFailed }: {
  workId: string; client: LoreFrameClient; navigation: Navigation; onCleanupFailed: (failure: CleanupFailure) => void;
}) {
  const { copy } = useLocale();
  const [work, setWork] = useState<WorkSummary | null>(null);
  const [problem, setProblem] = useState<{ start: boolean; detail: string } | null>(null);
  const [lookup, setLookup] = useState(0);
  const [launching, setLaunching] = useState(false);
  const [revisionId, setRevisionId] = useState<string | null>(null);
  const [hasStarted, setHasStarted] = useState(false);
  const risk = useRef<FrozenRequest | null>(null);
  const live = useRef<object | null>(null);
  const explicitRead = useRef<object | null>(null);

  useEffect(() => {
    let current = true;
    void client.getWork(workId).then(summary => {
      if (current) setWork(summary);
    }, error => {
      if (current) setProblem({ start: false, detail: describeApiError(error) });
    });
    return () => { current = false; explicitRead.current = null; };
  }, [client, workId, lookup]);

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
      // Re-read and pin the authoritative head only on an explicit action.
      const latest = await client.getWork(workId);
      if (explicitRead.current !== request) return;
      live.current = request;
      setWork(latest);
      setHasStarted(true);
      setRevisionId(latest.headRevisionId);
    } catch (error) {
      if (explicitRead.current === request) setProblem({ start: true, detail: describeApiError(error) });
    } finally {
      if (explicitRead.current === request) {
        explicitRead.current = null;
        setLaunching(false);
      }
    }
  };

  return <>
    <p className="lf-entry-link"><RouteLink path="/" navigation={navigation}>{copy.gallery}</RouteLink></p>
    <section className="ed-panel" aria-label={copy.playEntry}>
      {work ? <><h2>{work.title}</h2><p>{copy.savedRevision}: {work.headRevisionId}</p></> : null}
      {!work && !problem ? <p role="status">{copy.loadingWork}</p> : null}
      {problem ? <div role="alert">
        <p>{problem.start ? copy.startFailed : copy.workFailed} {problem.detail}</p>
        {!problem.start ? <button type="button" className="ed-button" onClick={() => {
          setProblem(null);
          setLookup(value => value + 1);
        }}>{copy.retry}</button> : null}
      </div> : null}
      {work && !revisionId ? <>
        <button type="button" className="ed-button ed-button-primary" disabled={launching} onClick={() => void start()}>
          {hasStarted ? copy.restart : copy.start}
        </button>
        {launching ? <p role="status">{copy.preparing}</p> : null}
      </> : null}
    </section>
    {revisionId ? <PlayEntry client={client} workId={workId} revisionId={revisionId}
      onClose={() => {
        live.current = null;
        risk.current = null;
        setRevisionId(null);
      }}
      onCreationRisk={request => { risk.current = request; }}
      onCleanupFailed={onCleanupFailed}
    /> : null}
  </>;
}
