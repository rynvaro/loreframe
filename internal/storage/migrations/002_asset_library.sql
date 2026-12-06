CREATE TABLE library_assets (
    catalog_id TEXT PRIMARY KEY,
    metadata_json TEXT NOT NULL,
    image BLOB NOT NULL CHECK (length(image) > 0)
);

CREATE TABLE library_operations (
    request_id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    catalog_id TEXT NOT NULL REFERENCES library_assets(catalog_id)
);

CREATE TABLE library_settings (
    key TEXT PRIMARY KEY,
    value BLOB NOT NULL
);
