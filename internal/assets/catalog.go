// Package assets owns the approved asset catalog: the manifest of
// maintainer-approved immutable local image files, content digests,
// intrinsic geometry and optional authoring anchors.
//
// Only the catalog resolver reads asset paths. Works reference assets
// by catalog ID, never by filesystem path. The catalog implements the
// work.Catalog port; the work package never imports this package.
// SVG assets are trusted bundled content rendered as images; there is
// no arbitrary SVG upload and no general-purpose sanitizer. Uploaded raster
// images enter through the bounded asset library in library.go.
package assets

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/rynvaro/loreframe/internal/work"
)

// CurrentCatalogVersion is the only accepted catalog manifest version.
const CurrentCatalogVersion = 1

// MaxCatalogBytes bounds the catalog manifest document.
const MaxCatalogBytes = 64 * 1024

// MaxAssetBytes bounds a single catalog asset file. Bundled SVGs are
// small, and 1 MiB is far above any legitimate bundled asset. It is
// an implementation choice, not a design limit; an asset over the
// bound is rejected rather than read unboundedly.
const MaxAssetBytes = 1 * 1024 * 1024

// Entry is one approved catalog asset: its kind, server-owned
// relative path, content digest, intrinsic dimensions, description
// and optional normalized anchor rectangles.
type Entry struct {
	Kind        string               `json:"kind"`
	Path        string               `json:"path"`
	Digest      string               `json:"digest"`
	Width       int                  `json:"width"`
	Height      int                  `json:"height"`
	AspectRatio float64              `json:"aspectRatio"`
	Description string               `json:"description,omitempty"`
	Role        string               `json:"role,omitempty"`
	Category    string               `json:"category,omitempty"`
	Anchors     map[string]work.Rect `json:"anchors,omitempty"`
}

// manifest is the on-disk catalog document.
type manifest struct {
	Version int              `json:"version"`
	Assets  map[string]Entry `json:"assets"`
}

// Catalog is a loaded, verified catalog. Verification happens at
// load: every entry's path must stay inside the catalog root, the
// file must exist and be regular, the SHA-256 digest must match, the
// SVG document must be well-formed with an svg root whose intrinsic
// dimensions match the manifest, dimensions must be positive and
// consistent with the declared aspect ratio, and anchors must be
// valid normalized rectangles.
type Catalog struct {
	root       string
	files      fs.FS // immutable bundled files, nil for a disk catalog
	entries    map[string]Entry
	library    *Library
	bundledKey [32]byte
}

// Load reads and verifies the catalog manifest at path. The catalog
// root is the manifest's directory; entry paths are relative to it.
func Load(path string) (*Catalog, error) {
	data, err := readBoundedFile(path, MaxCatalogBytes)
	if err != nil {
		return nil, fmt.Errorf("read catalog %s: %w", path, err)
	}
	// Canonicalize the root through symlink resolution, so the
	// containment checks below compare against the real directory
	// (macOS temporary roots can resolve under /private).
	root, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("resolve catalog root: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve catalog root: %w", err)
	}
	return loadCatalog(data, &Catalog{root: root})
}

// LoadEmbedded verifies a catalog from an immutable filesystem rooted at its
// manifest directory. The manifest and SVG checks are identical to Load.
func LoadEmbedded(files fs.FS) (*Catalog, error) {
	data, err := readBoundedFS(files, "catalog.json", MaxCatalogBytes)
	if err != nil {
		return nil, fmt.Errorf("read embedded catalog: %w", err)
	}
	return loadCatalog(data, &Catalog{files: files})
}

func loadCatalog(data []byte, c *Catalog) (*Catalog, error) {
	if err := work.CheckDuplicateKeys(data); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("decode catalog: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("decode catalog: trailing data after the catalog object")
		}
		return nil, fmt.Errorf("decode catalog: %w", err)
	}
	if m.Version != CurrentCatalogVersion {
		return nil, fmt.Errorf("unsupported catalog version %d; only %d is supported", m.Version, CurrentCatalogVersion)
	}
	c.entries = make(map[string]Entry, len(m.Assets))
	if _, err := rand.Read(c.bundledKey[:]); err != nil {
		return nil, fmt.Errorf("create bundled catalog cursor key: %w", err)
	}
	for _, id := range sortedKeys(m.Assets) {
		entry := m.Assets[id]
		if err := c.verifyEntry(id, entry); err != nil {
			return nil, err
		}
		c.entries[id] = entry
	}
	return c, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// verifyEntry checks one manifest entry and its file.
func (c *Catalog) verifyEntry(id string, e Entry) error {
	if !work.ValidID(id) {
		return fmt.Errorf("catalog asset id %q is invalid", id)
	}
	if e.Kind != "image" {
		return fmt.Errorf("catalog asset %q: unsupported kind %q; only image is supported", id, e.Kind)
	}
	if (e.Role != "" && !allowedRole(e.Role)) || !validFacetText(e.Category) {
		return fmt.Errorf("catalog asset %q: invalid library metadata", id)
	}
	if e.Path == "" {
		return fmt.Errorf("catalog asset %q: path is required", id)
	}
	if filepath.IsAbs(e.Path) || strings.Contains(e.Path, "\\") {
		return fmt.Errorf("catalog asset %q: path %q must be a relative slash-separated path", id, e.Path)
	}
	clean := filepath.Clean(e.Path)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("catalog asset %q: path %q escapes the catalog root", id, e.Path)
	}
	if !strings.EqualFold(filepath.Ext(clean), ".svg") {
		return fmt.Errorf("catalog asset %q: path %q must be an .svg file", id, e.Path)
	}
	if e.Width <= 0 || e.Height <= 0 {
		return fmt.Errorf("catalog asset %q: dimensions must be positive, got %dx%d", id, e.Width, e.Height)
	}
	intrinsic := float64(e.Width) / float64(e.Height)
	if e.AspectRatio <= 0 || math.IsNaN(e.AspectRatio) || math.IsInf(e.AspectRatio, 0) {
		return fmt.Errorf("catalog asset %q: aspectRatio must be a finite positive number", id)
	}
	if math.Abs(e.AspectRatio-intrinsic)/intrinsic > 0.001 {
		return fmt.Errorf("catalog asset %q: aspectRatio %v does not match dimensions %dx%d", id, e.AspectRatio, e.Width, e.Height)
	}
	if !strings.HasPrefix(e.Digest, "sha256:") || len(e.Digest) != len("sha256:")+64 {
		return fmt.Errorf("catalog asset %q: digest must be sha256:<64 hex characters>", id)
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(e.Digest, "sha256:")); err != nil {
		return fmt.Errorf("catalog asset %q: digest is not valid hex: %v", id, err)
	}
	data, err := c.readEntry(e.Path)
	if err != nil {
		return fmt.Errorf("catalog asset %q: read %s: %w", id, e.Path, err)
	}
	sum := sha256.Sum256(data)
	if "sha256:"+hex.EncodeToString(sum[:]) != e.Digest {
		return fmt.Errorf("catalog asset %q: digest mismatch for %s; file content changed", id, e.Path)
	}
	width, height, err := svgGeometry(data)
	if err != nil {
		return fmt.Errorf("catalog asset %q: %s: %w", id, e.Path, err)
	}
	if width != e.Width || height != e.Height {
		return fmt.Errorf("catalog asset %q: SVG intrinsic dimensions %dx%d do not match manifest dimensions %dx%d", id, width, height, e.Width, e.Height)
	}
	for _, name := range sortedKeys(e.Anchors) {
		if !work.ValidID(name) {
			return fmt.Errorf("catalog asset %q: invalid anchor id %q", id, name)
		}
		if !e.Anchors[name].Valid() {
			return fmt.Errorf("catalog asset %q: anchor %q is not a valid normalized rectangle", id, name)
		}
	}
	return nil
}

func (c *Catalog) readEntry(rel string) ([]byte, error) {
	if c.files != nil {
		return readBoundedFS(c.files, path.Clean(rel), MaxAssetBytes)
	}
	full, err := c.resolvePath(rel)
	if err != nil {
		return nil, err
	}
	return readBoundedFile(full, MaxAssetBytes)
}

// readBoundedFile reads a regular file after any disk containment check.
func readBoundedFile(name string, limit int) ([]byte, error) {
	return readBoundedFS(os.DirFS(filepath.Dir(name)), filepath.Base(name), limit)
}

// Check the type before opening to avoid blocking on a non-regular file
// such as a FIFO. The bounded reader also handles a file that grows.
func readBoundedFS(files fs.FS, name string, limit int) ([]byte, error) {
	info, err := fs.Stat(files, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("file %s is not a regular file", name)
	}
	if info.Size() > int64(limit) {
		return nil, fmt.Errorf("file is over the %d byte limit", limit)
	}
	f, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("file is over the %d byte limit", limit)
	}
	return data, nil
}

// svgGeometry stream-decodes one SVG document and returns its
// intrinsic dimensions in pixels. The document must be a single
// well-formed XML document whose root element is svg: extra root
// elements and non-whitespace content outside the root are rejected,
// and the whole document is scanned, so malformed XML anywhere is
// rejected. Width and height attributes must be supplied both or
// neither; when absent, the viewBox dimensions establish the
// intrinsic size, and when both are present they must agree. Lengths
// accept plain numbers with an optional px suffix; percentages and
// other units are not part of the supported bundled subset.
func svgGeometry(data []byte) (width, height int, err error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var rootSeen bool
	depth := 0
	var w, h float64
	var wSet, hSet bool
	var vbW, vbH float64
	var vbSet bool
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return 0, 0, fmt.Errorf("malformed SVG: %v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				if rootSeen {
					return 0, 0, fmt.Errorf("multiple root elements in SVG")
				}
				rootSeen = true
				if t.Name.Local != "svg" {
					return 0, 0, fmt.Errorf("root element is %q, not svg", t.Name.Local)
				}
				for _, attr := range t.Attr {
					switch attr.Name.Local {
					case "width":
						v, err := svgLength(attr.Value)
						if err != nil {
							return 0, 0, fmt.Errorf("invalid width %q: %v", attr.Value, err)
						}
						w, wSet = v, true
					case "height":
						v, err := svgLength(attr.Value)
						if err != nil {
							return 0, 0, fmt.Errorf("invalid height %q: %v", attr.Value, err)
						}
						h, hSet = v, true
					case "viewBox":
						_, _, vw, vh, err := svgViewBox(attr.Value)
						if err != nil {
							return 0, 0, fmt.Errorf("invalid viewBox %q: %v", attr.Value, err)
						}
						vbW, vbH, vbSet = vw, vh, true
					}
				}
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			// Text is allowed inside the root; outside it only
			// whitespace may appear.
			if depth == 0 && strings.TrimSpace(string(t)) != "" {
				return 0, 0, fmt.Errorf("non-whitespace content outside the SVG root element")
			}
		}
		// Only the root's attributes matter; the rest of the
		// document is still scanned so malformed XML anywhere is
		// rejected.
	}
	if !rootSeen {
		return 0, 0, fmt.Errorf("no root element")
	}
	// Exactly one of width/height is not a usable intrinsic size:
	// the explicit value must not be silently discarded in favor
	// of the viewBox.
	if wSet != hSet {
		return 0, 0, fmt.Errorf("SVG must supply both width and height or neither")
	}
	if wSet && hSet {
		if vbSet && (vbW != w || vbH != h) {
			return 0, 0, fmt.Errorf("viewBox dimensions %vx%v do not match width/height %vx%v", vbW, vbH, w, h)
		}
	} else if vbSet {
		w, h = vbW, vbH
	} else {
		return 0, 0, fmt.Errorf("SVG has neither width/height nor viewBox dimensions")
	}
	if w <= 0 || h <= 0 || math.IsNaN(w) || math.IsNaN(h) || math.IsInf(w, 0) || math.IsInf(h, 0) ||
		w != math.Trunc(w) || h != math.Trunc(h) {
		return 0, 0, fmt.Errorf("intrinsic dimensions %vx%v are not positive integers", w, h)
	}
	return int(w), int(h), nil
}

// svgLength parses one SVG length: a plain number with an optional
// px suffix.
func svgLength(s string) (float64, error) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "px"))
	return strconv.ParseFloat(s, 64)
}

// svgViewBox parses a viewBox attribute ("min-x min-y width
// height") and returns its four numbers. Every coordinate must be
// finite: NaN and infinities are rejected here, not only by the
// caller's final dimension check.
func svgViewBox(s string) (x, y, w, h float64, err error) {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ','
	})
	if len(parts) != 4 {
		return 0, 0, 0, 0, fmt.Errorf("viewBox must have four numbers")
	}
	nums := make([]float64, 4)
	for i, p := range parts {
		v, err := strconv.ParseFloat(p, 64)
		if err != nil {
			return 0, 0, 0, 0, fmt.Errorf("viewBox is not numeric: %v", err)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, 0, 0, 0, fmt.Errorf("viewBox coordinate %q is not finite", p)
		}
		nums[i] = v
	}
	return nums[0], nums[1], nums[2], nums[3], nil
}

// resolvePath joins a catalog-relative path and verifies the result
// stays inside the catalog root, including after symlink resolution.
func (c *Catalog) resolvePath(rel string) (string, error) {
	if c.files != nil {
		return "", fmt.Errorf("embedded assets have no filesystem path")
	}
	joined := filepath.Join(c.root, rel)
	abs, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	if abs != c.root && !strings.HasPrefix(abs, c.root+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the catalog root", rel)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("file %s does not exist", rel)
		}
		return "", err
	}
	if resolved != c.root && !strings.HasPrefix(resolved, c.root+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the catalog root", rel)
	}
	return resolved, nil
}

// Lookup returns the work-facing asset metadata for a catalog ID.
// It implements the work.Catalog port.
func (c *Catalog) Lookup(catalogID string) (work.AssetInfo, bool) {
	if c.library != nil {
		return c.library.lookup(context.Background(), c.library.db, "", catalogID)
	}
	return c.lookupBundled(catalogID)
}

func (c *Catalog) lookupBundled(catalogID string) (work.AssetInfo, bool) {
	e, ok := c.entries[catalogID]
	if !ok {
		return work.AssetInfo{}, false
	}
	return work.AssetInfo{
		CatalogID:   catalogID,
		Kind:        e.Kind,
		Width:       e.Width,
		Height:      e.Height,
		AspectRatio: e.AspectRatio,
	}, true
}

// Entry returns the full manifest entry for a catalog ID. The
// returned Anchors map is an independent copy: mutating it must not
// affect the catalog.
func (c *Catalog) Entry(catalogID string) (Entry, bool) {
	e, ok := c.entries[catalogID]
	if !ok {
		return Entry{}, false
	}
	if e.Anchors != nil {
		anchors := make(map[string]work.Rect, len(e.Anchors))
		for name, rect := range e.Anchors {
			anchors[name] = rect
		}
		e.Anchors = anchors
	}
	return e, true
}

// Resolve returns the absolute filesystem path of an approved asset,
// verified to stay inside the catalog root. Only the catalog
// resolver exposes paths; callers must not construct them.
func (c *Catalog) Resolve(catalogID string) (string, error) {
	e, ok := c.entries[catalogID]
	if !ok {
		return "", fmt.Errorf("catalog asset %q does not exist", catalogID)
	}
	return c.resolvePath(e.Path)
}

// Read returns the verified bytes of an approved asset. The path is
// resolved through the catalog root containment check and the
// SHA-256 digest is re-verified on every read, so a file changed
// after load fails closed instead of serving bytes the manifest
// does not pin.
func (c *Catalog) Read(catalogID string) ([]byte, error) {
	e, ok := c.entries[catalogID]
	if !ok {
		return nil, fmt.Errorf("catalog asset %q does not exist", catalogID)
	}
	data, err := c.readEntry(e.Path)
	if err != nil {
		return nil, fmt.Errorf("catalog asset %q: read %s: %w", catalogID, e.Path, err)
	}
	sum := sha256.Sum256(data)
	if "sha256:"+hex.EncodeToString(sum[:]) != e.Digest {
		return nil, fmt.Errorf("catalog asset %q: digest mismatch for %s; file content changed", catalogID, e.Path)
	}
	return data, nil
}

// IDs returns the sorted catalog IDs.
func (c *Catalog) IDs() []string {
	return sortedKeys(c.entries)
}

// Len returns the number of catalog entries.
func (c *Catalog) Len() int {
	return len(c.entries)
}

// Root returns the disk catalog root directory, or empty for embedded assets.
func (c *Catalog) Root() string {
	return c.root
}
