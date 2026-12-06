-- Keep one global operation namespace; existing upload/share replays survive.
ALTER TABLE library_operations RENAME TO library_operations_v3;
CREATE TABLE library_operations (
    request_id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('upload','share','generation')),
    fingerprint TEXT NOT NULL,
    catalog_id TEXT REFERENCES library_assets(catalog_id),
    destination_work_id TEXT REFERENCES works(id),
    state TEXT NOT NULL DEFAULT 'committed' CHECK (state IN ('pending','committed','cancelled')),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 3),
    CHECK ((state = 'committed') = (catalog_id IS NOT NULL)),
    CHECK (kind = 'generation' OR (state = 'committed' AND attempts = 0 AND destination_work_id IS NULL))
);
INSERT INTO library_operations(request_id,kind,fingerprint,catalog_id)
    SELECT request_id,kind,fingerprint,catalog_id FROM library_operations_v3;
DROP TABLE library_operations_v3;
