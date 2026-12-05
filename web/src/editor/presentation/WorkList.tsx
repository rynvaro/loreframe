import type { WorkSummary } from "../../api";

export function WorkList({ works, worksHasMore, onOpen, onMore }: {
  works: readonly WorkSummary[];
  worksHasMore: boolean;
  onOpen: (workId: string) => void;
  onMore: () => void;
}) {
  return (
    <div className="ed-panel">
      <h2>Works</h2>
      {works.length === 0 ? (
        <p className="ed-status">
          No works yet. Create one to start authoring.
        </p>
      ) : (
        <>
          <ul className="ed-list">
            {works.map((work) => (
              <li key={work.workId}>
                <span>
                  {work.title}
                  <br />
                  <span className="ed-status">
                    Head {work.headRevisionId}; updated {work.updatedAt}
                  </span>
                </span>
                <span className="ed-spacer" />
                <button
                  type="button"
                  className="ed-button"
                  onClick={() => onOpen(work.workId)}
                >
                  Open
                </button>
              </li>
            ))}
          </ul>
          {worksHasMore ? (
            <button
              type="button"
              className="ed-button"
              onClick={onMore}
            >
              Load more works
            </button>
          ) : null}
        </>
      )}
    </div>
  );
}

export function WorkOpening({ headError }: { headError: string | null }) {
  return (
    <div className="ed-panel">
      <h2>Opening work…</h2>
      {headError ? (
        <p className="ed-status ed-status-error" role="alert">
          {headError}
        </p>
      ) : (
        <p className="ed-status">Loading the saved head revision…</p>
      )}
    </div>
  );
}
