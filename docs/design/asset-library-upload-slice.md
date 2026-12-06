# Shared asset upload slice of #68

This slice implements the global System and Shared collections, read/search and Shared PNG/JPEG import from D11. Story ownership and promotion, generation, Creator search/verified choice and the contextual picker remain #68 follow-ups. The existing work/preview/player contracts can use the new Shared IDs; the legacy Studio picker is not extended. Production mounting in the redesigned workspace remains #63.

## Annotation

An upload can omit marks and still be used as a background, prop or avatar. In the upload preview an author can arm drawing, drag a rectangle on the image, then name it. Keyboard users can add a box and edit all four normalized coordinates. Object names are stored as the existing D11 anchor keys (NFC letters/numbers, combining marks, underscores or hyphens; start with a letter/number, at most 64 Unicode scalars, 16 keys per image). No new work data type or coordinate system is introduced. A mark does not create a clickable layer, action, or revision. A scene can save and manually define a hotspot without marks. Future Creator integration must ask for placement rather than treating a guessed location as verified. Future vision assistance can suggest boxes for the author to confirm, but is not a dependency. Marks and bytes are immutable after publish.

## Storage and limits

- Accept static PNG/JPEG up to 8 MiB, at most 4,000,000 pixels and 4096 per side. Preflight the intrinsic dimensions, fully decode and re-encode; the stored JPEG is quality 90. EXIF and original file names are not retained. The upload preview uses encoded image orientation, consistent with the stored pixels. Upload payloads are bounded, with at most two simultaneous decodes.
- Stored image cap: 16 MiB per entry, 128 MiB total image bytes and 512 dynamic entries. No eviction, image overwrite or deletion. Back up the SQLite database using a consistent SQLite backup (or shut down before copying the database) and retain the bundled manifest/files.
- The exact byte route serves the decoded media type, digest ETag, immutable caching and sandbox/nosniff headers. Detail/search use private no-store responses. The manifest compatibility list does not acquire dynamic rows.
- Search scans bounded authorized SQLite metadata (never image data), normalizes names, aliases and filters with Unicode folding (category/style must fit 64 Unicode scalars both before and after normalization), and binds authenticated keyset cursors to the collection snapshot. A changed collection invalidates its outstanding cursors; the UI reloads the first page.

## Retry

Image encoding and metadata validation precede publication. Canonical metadata and encoded digest bind the request identity. The image, metadata and result identity are inserted in one transaction. A lost response, including a malformed receipt, retains the same metadata, file and request ID for explicit retry without duplicate publication. The in-page navigation guard keeps this identity while an upload is pending or unknown; a full browser reload is best-effort guarded, not cross-reload client-side recovery. A valid committed asset can be found in Shared after reloading. Upload does not create or edit any work.
