-- 005_story_drafts: pre-work content, version, lifecycle, and durable manual receipts.
CREATE TABLE story_drafts (
  id TEXT PRIMARY KEY,
  lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'discarded', 'converted')),
  version INTEGER NOT NULL CHECK (version >= 1),
  content_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  work_id TEXT UNIQUE,
  revision_id TEXT,
  CHECK (
    (lifecycle = 'converted' AND work_id IS NOT NULL AND revision_id IS NOT NULL) OR
    (lifecycle <> 'converted' AND work_id IS NULL AND revision_id IS NULL)
  ),
  FOREIGN KEY (work_id, revision_id) REFERENCES work_revisions (work_id, id)
);
CREATE INDEX idx_story_drafts_active ON story_drafts (lifecycle, updated_at DESC, id);

CREATE TABLE story_draft_operations (
  kind TEXT NOT NULL CHECK (kind IN ('create', 'save', 'discard', 'confirm')),
  scope TEXT NOT NULL,
  request_id TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  draft_id TEXT NOT NULL REFERENCES story_drafts (id),
  result_json TEXT NOT NULL,
  PRIMARY KEY (kind, scope, request_id),
  CHECK ((kind = 'create' AND scope = '') OR (kind <> 'create' AND scope = draft_id))
);
