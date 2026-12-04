// Package assets owns the approved asset catalog: the manifest of
// maintainer-approved immutable local image files, content digests,
// intrinsic geometry and optional authoring anchors.
//
// Only the catalog resolver reads asset paths. Works reference assets
// by catalog ID, never by filesystem path. The catalog implements the
// work.Catalog port; the work package never imports this package.
// SVG assets are trusted bundled content rendered as images; there is
// no arbitrary user or model upload and no general-purpose sanitizer.
package assets

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/rynvaro/loreframe/internal/work"
)

// CurrentCatalogVersion is the only accepted catalog manifest version.
const CurrentCatalogVersion = 1

// MaxCatalogBytes bounds the catalog manifest document.
const MaxCatalogBytes = 64 * 1024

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
	Anchors     map[string]work.Rect `json:"anchors,omitempty"`
}

// manifest is the on-disk catalog document.
type manifest struct {
	Version int              `json:"version"`
	Assets  map[string]Entry `json:"assets"`
}

// Catalog is a loaded, verified catalog. Verification happens at
// load: every entry's path must stay inside the catalog root, the
// file must exist, the SHA-256 digest must match, dimensions must be
// positive and consistent with the declared aspect ratio, and anchors
// must be valid normalized rectangles.
type Catalog struct {
	root    string
	entries map[string]Entry
}

// Load reads and verifies the catalog manifest at path. The catalog
// root is the manifest's directory; entry paths are relative to it.
func Load(path string) (*Catalog, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read catalog %s: %w", path, err)
	}
	if len(data) > MaxCatalogBytes {
		return nil, fmt.Errorf("catalog is %d bytes, over the %d byte limit", len(data), MaxCatalogBytes)
	}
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
	root, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("resolve catalog root: %w", err)
	}
	c := &Catalog{root: root, entries: make(map[string]Entry, len(m.Assets))}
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
	full, err := c.resolvePath(e.Path)
	if err != nil {
		return fmt.Errorf("catalog asset %q: %w", id, err)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return fmt.Errorf("catalog asset %q: read %s: %w", id, e.Path, err)
	}
	sum := sha256.Sum256(data)
	if "sha256:"+hex.EncodeToString(sum[:]) != e.Digest {
		return fmt.Errorf("catalog asset %q: digest mismatch for %s; file content changed", id, e.Path)
	}
	if !isSVG(data) {
		return fmt.Errorf("catalog asset %q: %s is not an SVG document", id, e.Path)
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

// isSVG reports whether data looks like an SVG document: well-formed
// XML whose root element is svg. It does not execute or render the
// document; rendering treats it as an image.
func isSVG(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	if !bytes.HasPrefix(trimmed, []byte("<svg")) && !bytes.HasPrefix(trimmed, []byte("<?xml")) {
		return false
	}
	// Find the first element start tag and require it to be svg.
	rest := trimmed
	if bytes.HasPrefix(rest, []byte("<?xml")) {
		end := bytes.Index(rest, []byte("?>"))
		if end < 0 {
			return false
		}
		rest = bytes.TrimSpace(rest[end+2:])
	}
	return bytes.HasPrefix(rest, []byte("<svg")) &&
		(len(rest) == 4 || rest[4] == ' ' || rest[4] == '\t' || rest[4] == '\n' || rest[4] == '\r' || rest[4] == '>')
}

// resolvePath joins a catalog-relative path and verifies the result
// stays inside the catalog root, including after symlink resolution.
func (c *Catalog) resolvePath(rel string) (string, error) {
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

// Entry returns the full manifest entry for a catalog ID.
func (c *Catalog) Entry(catalogID string) (Entry, bool) {
	e, ok := c.entries[catalogID]
	return e, ok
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

// IDs returns the sorted catalog IDs.
func (c *Catalog) IDs() []string {
	return sortedKeys(c.entries)
}

// Len returns the number of catalog entries.
func (c *Catalog) Len() int {
	return len(c.entries)
}

// Root returns the catalog root directory.
func (c *Catalog) Root() string {
	return c.root
}
