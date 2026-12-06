package assets

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rynvaro/loreframe/internal/work"
	"golang.org/x/text/unicode/norm"
)

const (
	MaxUploadBytes = 8 << 20
	MaxStoredBytes = 16 << 20
	MaxImagePixels = 4_000_000
	MaxImageSide   = 4096
	MaxLibrarySize = 128 << 20
	MaxLibraryRows = 512
)

type LibraryError struct {
	Code string
}

func (e *LibraryError) Error() string { return e.Code }
func libraryError(code string) error  { return &LibraryError{Code: code} }

type Metadata struct {
	Name        string               `json:"name"`
	Role        string               `json:"role"`
	Category    string               `json:"category,omitempty"`
	Style       string               `json:"style,omitempty"`
	Description string               `json:"description,omitempty"`
	Tags        []string             `json:"tags,omitempty"`
	Aliases     []string             `json:"aliases,omitempty"`
	Anchors     map[string]work.Rect `json:"anchors,omitempty"`
}

type Scope struct {
	Kind string `json:"kind"`
}

type Summary struct {
	CatalogID   string   `json:"catalogId"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name,omitempty"`
	Role        string   `json:"role,omitempty"`
	Category    string   `json:"category,omitempty"`
	Style       string   `json:"style,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags"`
	MediaType   string   `json:"mediaType"`
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	AspectRatio float64  `json:"aspectRatio"`
	Source      string   `json:"source"`
	Scope       Scope    `json:"scope"`
	HasAnchors  bool     `json:"hasAnchors"`
	ImageURL    string   `json:"imageUrl"`
}

type Detail struct {
	Summary
	Digest  string               `json:"digest"`
	Anchors map[string]work.Rect `json:"anchors"`
}

type libraryRecord struct {
	Detail
	Aliases []string `json:"aliases,omitempty"`
}

// Library is the unified view of the immutable bundled manifest and
// SQLite-backed uploads. This first slice admits only Shared uploads.
type Library struct {
	db      *sql.DB
	bundled *Catalog
	key     []byte
	decode  chan struct{}
}

// OpenLibrary is called once at startup, before the Catalog is shared.
func (c *Catalog) OpenLibrary(ctx context.Context, db *sql.DB) (*Library, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO library_settings(key,value) VALUES('cursor_key',?) ON CONFLICT DO NOTHING`, key); err != nil {
		return nil, err
	}
	if err := db.QueryRowContext(ctx, `SELECT value FROM library_settings WHERE key='cursor_key'`).Scan(&key); err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, libraryError("storage_failed")
	}
	c.library = &Library{db: db, bundled: c, key: key, decode: make(chan struct{}, 2)}
	return c.library, nil
}

type libraryQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type catalogLookup func(string) (work.AssetInfo, bool)

func (f catalogLookup) Lookup(id string) (work.AssetInfo, bool) { return f(id) }

// CatalogInTransaction uses the caller's SQLite connection, rather
// than trying to reserve the pool's only connection a second time.
func (c *Catalog) CatalogInTransaction(ctx context.Context, tx *sql.Tx) work.Catalog {
	if c.library == nil {
		return c
	}
	return catalogLookup(func(id string) (work.AssetInfo, bool) { return c.library.lookup(ctx, tx, id) })
}

func (l *Library) lookup(ctx context.Context, q libraryQuerier, id string) (work.AssetInfo, bool) {
	if v, ok := l.bundled.lookupBundled(id); ok {
		return v, true
	}
	rec, err := loadRecord(ctx, q, id)
	if err != nil || rec.Scope.Kind != "shared" {
		return work.AssetInfo{}, false
	}
	return work.AssetInfo{CatalogID: id, Kind: rec.Kind, Width: rec.Width, Height: rec.Height, AspectRatio: rec.AspectRatio}, true
}

func loadRecord(ctx context.Context, q libraryQuerier, id string) (libraryRecord, error) {
	var rec libraryRecord
	var data []byte
	err := q.QueryRowContext(ctx, `SELECT metadata_json FROM library_assets WHERE catalog_id=?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, libraryError("asset_not_found")
	}
	if err != nil || json.Unmarshal(data, &rec) != nil || rec.CatalogID != id {
		return rec, libraryError("storage_failed")
	}
	return rec, nil
}

func (l *Library) systemDetail(id string) (Detail, bool) {
	e, ok := l.bundled.Entry(id)
	if !ok {
		return Detail{}, false
	}
	if e.Anchors == nil {
		e.Anchors = map[string]work.Rect{}
	}
	return Detail{Summary: Summary{
		CatalogID: id, Kind: e.Kind, Description: e.Description, Role: e.Role, Category: e.Category, Tags: []string{},
		MediaType: "image/svg+xml", Width: e.Width, Height: e.Height, AspectRatio: e.AspectRatio,
		Source: "bundled", Scope: Scope{Kind: "system"}, HasAnchors: len(e.Anchors) != 0, ImageURL: "/api/assets/" + id,
	}, Digest: e.Digest, Anchors: e.Anchors}, true
}

func (l *Library) Detail(ctx context.Context, id string) (Detail, error) {
	if d, ok := l.systemDetail(id); ok {
		return d, nil
	}
	rec, err := loadRecord(ctx, l.db, id)
	if err == nil && rec.Scope.Kind != "shared" {
		err = libraryError("asset_not_found")
	}
	return rec.Detail, err
}

func (l *Library) ReadShared(ctx context.Context, id string) (Detail, []byte, error) {
	rec, err := loadRecord(ctx, l.db, id)
	if err != nil {
		return Detail{}, nil, err
	}
	if rec.Scope.Kind != "shared" {
		return Detail{}, nil, libraryError("asset_not_found")
	}
	var data []byte
	if err := l.db.QueryRowContext(ctx, `SELECT image FROM library_assets WHERE catalog_id=?`, id).Scan(&data); err != nil ||
		len(data) > MaxStoredBytes || digest(data) != rec.Digest {
		return Detail{}, nil, libraryError("storage_failed")
	}
	if rec.MediaType != "image/png" && rec.MediaType != "image/jpeg" {
		return Detail{}, nil, libraryError("storage_failed")
	}
	return rec.Detail, data, nil
}

func allowedRole(s string) bool { return s == "background" || s == "object" || s == "avatar" }

func validText(s string, max int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Annotation keys are creator-facing labels. Restrict them to NFC
// letters/digits and two safe separators without limiting them to English.
func validAnchorName(name string) bool {
	if name == "" || !validText(name, 64) || !norm.NFC.IsNormalString(name) {
		return false
	}
	for i, ch := range name {
		if !unicode.IsLetter(ch) && !unicode.IsNumber(ch) &&
			(i == 0 || (!unicode.IsMark(ch) && ch != '_' && ch != '-')) {
			return false
		}
	}
	return true
}

func (m *Metadata) clean() bool {
	for _, field := range []*string{&m.Name, &m.Role, &m.Category, &m.Style, &m.Description} {
		*field = strings.TrimSpace(*field)
	}
	if m.Name == "" || !allowedRole(m.Role) || !validText(m.Name, 80) ||
		!validFacetText(m.Category) || !validFacetText(m.Style) || !validText(m.Description, 400) ||
		len(m.Tags) > 12 || len(m.Aliases) > 12 || len(m.Anchors) > 16 {
		return false
	}
	for _, values := range [][]string{m.Tags, m.Aliases} {
		for i, s := range values {
			values[i] = strings.TrimSpace(s)
			if values[i] == "" || !validText(values[i], 64) {
				return false
			}
		}
	}
	for name, rect := range m.Anchors {
		if !validAnchorName(name) || !rect.Valid() {
			return false
		}
	}
	if m.Tags == nil {
		m.Tags = []string{}
	}
	if m.Anchors == nil {
		m.Anchors = map[string]work.Rect{}
	}
	return true
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func canonicalRaster(input []byte) (w, h int, media string, data []byte, err error) {
	if len(input) > MaxUploadBytes {
		return 0, 0, "", nil, libraryError("request_too_large")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(input))
	if format != "png" && format != "jpeg" {
		return 0, 0, "", nil, libraryError("unsupported_media_type")
	}
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageSide || cfg.Height > MaxImageSide ||
		cfg.Width*cfg.Height > MaxImagePixels {
		return 0, 0, "", nil, libraryError("invalid_input")
	}
	if format == "png" && animatedPNG(input) {
		return 0, 0, "", nil, libraryError("unsupported_media_type")
	}
	raster, _, err := image.Decode(bytes.NewReader(input))
	if err != nil || raster.Bounds().Dx() != cfg.Width || raster.Bounds().Dy() != cfg.Height {
		return 0, 0, "", nil, libraryError("invalid_input")
	}
	var out bytes.Buffer
	media = "image/png"
	if format == "jpeg" {
		media = "image/jpeg"
		err = jpeg.Encode(&out, raster, &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&out, raster)
	}
	if err != nil || out.Len() > MaxStoredBytes {
		return 0, 0, "", nil, libraryError("invalid_input")
	}
	return cfg.Width, cfg.Height, media, out.Bytes(), nil
}

func animatedPNG(data []byte) bool {
	for i := 8; i+12 <= len(data); {
		size := uint64(data[i])<<24 | uint64(data[i+1])<<16 | uint64(data[i+2])<<8 | uint64(data[i+3])
		if size > uint64(len(data)-i-12) {
			return false // The decoder rejects malformed chunk boundaries.
		}
		if string(data[i+4:i+8]) == "acTL" {
			return true
		}
		i += int(size) + 12
	}
	return false
}

// RegisterShared canonicalizes content outside the transaction and
// publishes metadata, bytes and the replay result together.
func (l *Library) RegisterShared(ctx context.Context, requestID string, m Metadata, upload []byte) (Detail, error) {
	if !work.ValidID(requestID) || !m.clean() {
		return Detail{}, libraryError("invalid_input")
	}
	select {
	case l.decode <- struct{}{}:
		defer func() { <-l.decode }()
	default:
		return Detail{}, libraryError("capacity_exceeded")
	}
	w, h, media, data, err := canonicalRaster(upload)
	if err != nil {
		return Detail{}, err
	}
	sum := digest(data)
	intent, err := json.Marshal(struct {
		Scope    string
		Kind     string
		Metadata Metadata
		Digest   string
	}{"shared", "upload", m, sum})
	if err != nil {
		return Detail{}, libraryError("invalid_input")
	}
	fingerprint := digest(intent)
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	defer tx.Rollback()
	var existing, oldHash, kind string
	err = tx.QueryRowContext(ctx, `SELECT kind, fingerprint, catalog_id FROM library_operations WHERE request_id=?`, requestID).Scan(&kind, &oldHash, &existing)
	if err == nil {
		if kind != "upload" || oldHash != fingerprint {
			return Detail{}, libraryError("asset_operation_conflict")
		}
		rec, err := loadRecord(ctx, tx, existing)
		return rec.Detail, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Detail{}, libraryError("storage_failed")
	}
	var count, size int
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(length(image)),0) FROM library_assets`).Scan(&count, &size); err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	if count >= MaxLibraryRows || size+len(data) > MaxLibrarySize {
		return Detail{}, libraryError("capacity_exceeded")
	}
	id, err := newCatalogID(l.bundled)
	if err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	rec := libraryRecord{Detail: Detail{Summary: Summary{
		CatalogID: id, Kind: "image", Name: m.Name, Role: m.Role, Category: m.Category, Style: m.Style,
		Description: m.Description, Tags: m.Tags, MediaType: media, Width: w, Height: h, AspectRatio: float64(w) / float64(h),
		Source: "uploaded", Scope: Scope{Kind: "shared"}, HasAnchors: len(m.Anchors) > 0, ImageURL: "/api/assets/" + id,
	}, Digest: sum, Anchors: m.Anchors}, Aliases: m.Aliases}
	meta, err := json.Marshal(rec)
	if err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO library_assets(catalog_id,metadata_json,image) VALUES(?,?,?)`, id, string(meta), data); err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO library_operations(request_id,kind,fingerprint,catalog_id) VALUES(?,'upload',?,?)`, requestID, fingerprint, id); err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	if err := tx.Commit(); err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	return rec.Detail, nil
}

func newCatalogID(c *Catalog) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id := "asset_" + hex.EncodeToString(raw[:])
	if _, ok := c.entries[id]; ok {
		return "", libraryError("storage_failed")
	}
	return id, nil
}
