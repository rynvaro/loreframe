-- The origin retains provenance after promotion; owner controls discovery.
-- Existing Shared assets have neither a current owner nor an origin story.
ALTER TABLE library_assets ADD COLUMN owner_work_id TEXT REFERENCES works(id);
ALTER TABLE library_assets ADD COLUMN origin_work_id TEXT REFERENCES works(id);
CREATE INDEX library_assets_owner ON library_assets(owner_work_id, catalog_id);
