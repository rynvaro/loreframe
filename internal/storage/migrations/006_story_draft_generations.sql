CREATE TABLE story_draft_generations (
  seq INTEGER PRIMARY KEY,
  draft_id TEXT NOT NULL REFERENCES story_drafts(id),
  request_id TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  expected_version INTEGER NOT NULL CHECK (expected_version > 0),
  include_worldbook INTEGER NOT NULL CHECK (include_worldbook IN (0,1)),
  attempt TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending','succeeded','stale','failed','cancelled')),
  result_json TEXT NOT NULL CHECK (length(CAST(result_json AS BLOB)) <= 102400),
  UNIQUE (draft_id,request_id)
);
CREATE UNIQUE INDEX idx_story_draft_generation_pending
  ON story_draft_generations(draft_id) WHERE status='pending';
CREATE INDEX idx_story_draft_generation_latest ON story_draft_generations(draft_id,seq DESC);
