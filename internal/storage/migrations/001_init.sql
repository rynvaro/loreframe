-- 001_init: three business tables (D7 section 2), schema version
-- metadata, partial unique indexes for request identity, and
-- immutability triggers on work_revisions.
--
-- Column types follow D7: opaque identifiers/status/source/hash as
-- TEXT, JSON as TEXT, UTC Unix millisecond timestamps as INTEGER.
-- IDs are host-generated. The circular works -> work_revisions
-- reference is DEFERRABLE INITIALLY DEFERRED so the initial work and
-- revision can be inserted in one transaction.

CREATE TABLE IF NOT EXISTS schema_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS works (
    id TEXT PRIMARY KEY,
    head_revision_id TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    FOREIGN KEY (id, head_revision_id)
        REFERENCES work_revisions (work_id, id)
        DEFERRABLE INITIALLY DEFERRED
);

CREATE TABLE IF NOT EXISTS work_revisions (
    id TEXT PRIMARY KEY,
    work_id TEXT NOT NULL,
    parent_revision_id TEXT,
    definition_json TEXT NOT NULL,
    change_source TEXT NOT NULL,
    request_id TEXT,
    request_hash TEXT,
    created_at INTEGER NOT NULL,
    UNIQUE (work_id, id),
    FOREIGN KEY (work_id) REFERENCES works (id),
    FOREIGN KEY (work_id, parent_revision_id)
        REFERENCES work_revisions (work_id, id),
    CHECK (change_source IN ('create', 'manual', 'ai', 'restore')),
    CHECK ((parent_revision_id IS NULL) = (change_source = 'create')),
    CHECK ((request_id IS NULL) = (request_hash IS NULL))
);

CREATE TABLE IF NOT EXISTS change_proposals (
    id TEXT PRIMARY KEY,
    work_id TEXT NOT NULL,
    base_revision_id TEXT NOT NULL,
    candidate_json TEXT NOT NULL,
    operations_json TEXT NOT NULL,
    diff_json TEXT NOT NULL,
    validation_json TEXT NOT NULL,
    status TEXT NOT NULL,
    applied_revision_id TEXT,
    source_session_id TEXT NOT NULL,
    source_run_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    resolved_at INTEGER,
    FOREIGN KEY (work_id) REFERENCES works (id),
    FOREIGN KEY (work_id, base_revision_id)
        REFERENCES work_revisions (work_id, id),
    FOREIGN KEY (work_id, applied_revision_id)
        REFERENCES work_revisions (work_id, id),
    UNIQUE (source_session_id, request_id),
    UNIQUE (source_session_id, source_run_id),
    UNIQUE (applied_revision_id),
    CHECK (status IN ('pending', 'applied', 'rejected', 'conflicted')),
    CHECK ((applied_revision_id IS NOT NULL) = (status = 'applied')),
    CHECK ((resolved_at IS NOT NULL) =
        (status IN ('applied', 'rejected', 'conflicted')))
);

-- Request identity: global creation request_id on create revisions,
-- and (work_id, request_id) on manual/restore revisions. The same
-- scope covers both manual and restore.
CREATE UNIQUE INDEX IF NOT EXISTS idx_revisions_create_request
    ON work_revisions (request_id)
    WHERE change_source = 'create' AND request_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_revisions_work_request
    ON work_revisions (work_id, request_id)
    WHERE change_source IN ('manual', 'restore') AND request_id IS NOT NULL;

-- Stable list ordering: revisions by work/creation order, proposals
-- by work/status/creation order.
CREATE INDEX IF NOT EXISTS idx_revisions_work_created
    ON work_revisions (work_id, created_at, id);

CREATE INDEX IF NOT EXISTS idx_proposals_work_status
    ON change_proposals (work_id, status, created_at, id);

-- Historical snapshots are immutable: no UPDATE or DELETE path.
CREATE TRIGGER IF NOT EXISTS trg_revisions_no_update
BEFORE UPDATE ON work_revisions
BEGIN
    SELECT RAISE(ABORT, 'work_revisions are immutable');
END;

CREATE TRIGGER IF NOT EXISTS trg_revisions_no_delete
BEFORE DELETE ON work_revisions
BEGIN
    SELECT RAISE(ABORT, 'work_revisions are immutable');
END;
