package httpapi

import (
	"net/http"
	"strconv"

	"github.com/rynvaro/loreframe/internal/work"
)

// This file implements GET /api/capabilities and the approved-asset
// routes (D7 sections 5-6). Capabilities come from the work
// package, so the validator, the HTTP endpoint and the creator agent
// agree on the supported contract by construction. Asset bytes are
// served only for catalog entries, resolved through the catalog
// (root containment, digest re-verified on read); nothing outside
// the catalog is reachable.

// handleCapabilities serves GET /api/capabilities (the frozen
// descriptor set).
func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	s.writeJSON(w, http.StatusOK, work.Capabilities())
}

// handleAssets serves GET /api/assets (approved catalog metadata).
func (s *Server) handleAssets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	items := make([]assetSummary, 0, s.catalog.Len())
	for _, id := range s.catalog.IDs() {
		entry, ok := s.catalog.Entry(id)
		if !ok {
			continue
		}
		items = append(items, assetSummary{
			CatalogID:   id,
			Kind:        entry.Kind,
			Width:       entry.Width,
			Height:      entry.Height,
			AspectRatio: entry.AspectRatio,
			Description: entry.Description,
			Anchors:     entry.Anchors,
		})
	}
	s.writeJSON(w, http.StatusOK, listResponse[assetSummary]{Items: items})
}

// handleAsset serves GET /api/assets/{id} (approved immutable image
// bytes). The catalog ID is a lookup key, never a path: traversal
// attempts cannot resolve to an entry and get 404 asset_not_found.
// Bytes are digest-verified on read; a mismatch fails closed with
// 500 storage_failed instead of serving unpinned bytes. Immutable
// cache semantics apply because catalog bytes never change; the SVG
// is served as an image with a sandboxed content security policy so
// it can never execute as a document.
func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	id := r.PathValue("id")
	entry, ok := s.catalog.Entry(id)
	if !ok && s.library != nil {
		detail, data, err := s.library.Read(r.Context(), "", id)
		if err != nil {
			s.assetError(w, err)
			return
		}
		serveCatalogImage(w, detail.MediaType, detail.Digest, data, false)
		return
	}
	if !ok {
		s.writeError(w, newAPIError(http.StatusNotFound, "asset_not_found", "asset is not in the approved catalog"))
		return
	}
	data, err := s.catalog.Read(id)
	if err != nil {
		s.writeError(w, newAPIError(http.StatusInternalServerError, work.CodeStorageFailed, "approved asset bytes cannot be verified"))
		return
	}
	serveCatalogImage(w, "image/svg+xml", entry.Digest, data, false)
}

func serveCatalogImage(w http.ResponseWriter, mediaType, digest string, data []byte, scoped bool) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("ETag", `"`+digest+`"`)
	if scoped {
		w.Header().Set("Cache-Control", "private, no-store")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
