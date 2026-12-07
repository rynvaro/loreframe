package assets

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

type Search struct {
	// These fields are set from the resolved work and pinned revision.
	WorkID     string
	RevisionID string
	Referenced map[string]bool
	Collection string
	Query      string
	Role       string
	Category   string
	Style      string
	Limit      int
	Cursor     string
}

type Facet struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

type Facets struct {
	Roles      []Facet `json:"roles"`
	Categories []Facet `json:"categories"`
	Styles     []Facet `json:"styles"`
}

type SearchPage struct {
	Items      []Summary `json:"items"`
	Facets     Facets    `json:"facets"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

type cursorKey struct {
	Scope string
	Score int
	Name  string
	ID    string
}

func normalized(value string) string {
	return strings.TrimSpace(norm.NFKC.String(cases.Fold().String(norm.NFKC.String(value))))
}

// The normalized form is sent back to Search when a user selects a
// facet, so it must fit the same bound as the original value.
func validFacetText(value string) bool {
	return validText(value, 64) && validText(normalized(value), 64)
}

func (l *Library) Search(ctx context.Context, in Search) (SearchPage, error) {
	if in.Limit == 0 {
		in.Limit = 12
	}
	if in.Collection == "" && in.WorkID != "" {
		in.Collection = "available"
	}
	knownCollection := in.Collection == "shared" || in.Collection == "system" ||
		(in.WorkID != "" && (in.Collection == "story" || in.Collection == "available"))
	if !knownCollection ||
		(in.Role != "" && !allowedRole(in.Role)) || !validText(in.Query, 160) ||
		!validFacetText(in.Category) || !validFacetText(in.Style) || in.Limit < 1 || in.Limit > 24 || len(in.Cursor) > 512 {
		return SearchPage{}, libraryError("invalid_input")
	}
	in.Query, in.Category, in.Style = normalized(in.Query), normalized(in.Category), normalized(in.Style)
	// The first slice has one bounded writable collection. Read only
	// its metadata, without loading any images, in one SQL snapshot.
	// Ranking and facets use the same Unicode lexical matcher for all
	// records. No query input is interpolated into SQL.
	records, err := l.searchRecords(ctx, in.WorkID, in.Collection)
	if err != nil {
		return SearchPage{}, err
	}
	list, err := json.Marshal(records)
	if err != nil {
		return SearchPage{}, libraryError("storage_failed")
	}
	binding := digest(fmt.Appendf(nil, "%q|%q|%q|%q|%q|%q|%q|%s", in.WorkID, in.RevisionID, in.Collection, in.Query, in.Role, in.Category, in.Style, digest(list)))
	type hit struct {
		item Summary
		key  cursorKey
	}
	var hits []hit
	roles, categories, styles := map[string]int{}, map[string]int{}, map[string]int{}
	for _, rec := range records {
		category, style := normalized(rec.Category), normalized(rec.Style)
		if (in.Role != "" && in.Role != rec.Role) || (in.Category != "" && in.Category != category) ||
			(in.Style != "" && in.Style != style) {
			continue
		}
		score := rank(rec, in.Query)
		if in.Query != "" && score == 0 {
			continue
		}
		for _, group := range []struct {
			value string
			facet map[string]int
		}{{rec.Role, roles}, {category, categories}, {style, styles}} {
			if group.value != "" {
				group.facet[group.value]++
			}
		}
		name := normalized(rec.Name)
		if name == "" {
			name = rec.CatalogID
		}
		// Preference only breaks lexical relevance ties.
		score *= 3
		if in.Referenced[rec.CatalogID] {
			score += 2
		} else if rec.Scope.Kind == "story" {
			score++
		}
		hits = append(hits, hit{rec.Summary, cursorKey{binding, score, name, rec.CatalogID}})
	}
	slices.SortFunc(hits, func(a, b hit) int {
		if a.key.Score != b.key.Score {
			return b.key.Score - a.key.Score
		}
		if c := strings.Compare(a.key.Name, b.key.Name); c != 0 {
			return c
		}
		return strings.Compare(a.key.ID, b.key.ID)
	})
	if in.Cursor != "" {
		key, ok := l.decodeCursor(in.Cursor)
		if !ok || key.Scope != binding {
			return SearchPage{}, libraryError("asset_cursor_invalid")
		}
		pos := slices.IndexFunc(hits, func(h hit) bool { return h.key.ID == key.ID })
		if pos < 0 {
			return SearchPage{}, libraryError("asset_cursor_invalid")
		}
		hits = hits[pos+1:]
	}
	out := SearchPage{Items: []Summary{}, Facets: Facets{facets(roles), facets(categories), facets(styles)}}
	if len(hits) > in.Limit {
		out.NextCursor = l.encodeCursor(hits[in.Limit-1].key)
		hits = hits[:in.Limit]
	}
	for _, row := range hits {
		out.Items = append(out.Items, row.item)
	}
	return out, nil
}

func (l *Library) searchRecords(ctx context.Context, workID, collection string) ([]libraryRecord, error) {
	var out []libraryRecord
	if collection == "system" || collection == "available" {
		for _, id := range l.bundled.IDs() {
			detail, _ := l.systemDetail(id)
			out = append(out, libraryRecord{Detail: detail})
		}
	}
	if collection == "system" {
		return out, nil
	}
	where := "owner_work_id IS NULL"
	var args []any
	switch collection {
	case "available":
		where, args = visibleOwner, []any{workID}
	case "story":
		where, args = "owner_work_id = ?", []any{workID}
	}
	args = append(args, MaxLibraryRows+1)
	rows, err := l.db.QueryContext(ctx, `SELECT catalog_id,metadata_json,owner_work_id FROM library_assets WHERE `+where+` ORDER BY catalog_id LIMIT ?`, args...)
	if err != nil {
		return nil, libraryError("storage_failed")
	}
	defer rows.Close()
	dynamic := 0
	for rows.Next() {
		var id string
		var data []byte
		var owner sql.NullString
		dynamic++
		if rows.Scan(&id, &data, &owner) != nil || dynamic > MaxLibraryRows {
			return nil, libraryError("storage_failed")
		}
		rec, err := decodeRecord(data, id, owner.String)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if rows.Err() != nil {
		return nil, libraryError("storage_failed")
	}
	return out, nil
}

// rank scores a normalized query against a record. Reverse containment is
// supplemental: only human-readable metadata can match a longer query.
func rank(rec libraryRecord, query string) int {
	if query == "" {
		return 0
	}
	score := forwardAssetNameScore(normalized(rec.CatalogID), query)
	for _, name := range append([]string{rec.Name}, rec.Aliases...) {
		name = normalized(name)
		score = max(score, forwardAssetNameScore(name, query), reverseAssetScore(name, query))
	}
	for _, term := range append([]string{rec.Category, rec.Style}, rec.Tags...) {
		term = normalized(term)
		if strings.Contains(term, query) {
			score = max(score, 3)
		}
		score = max(score, reverseAssetScore(term, query))
	}
	if strings.Contains(normalized(rec.Description), query) {
		score = max(score, 1)
	}
	return score
}

func forwardAssetNameScore(name, query string) int {
	switch {
	case name == query:
		return 8
	case strings.HasPrefix(name, query):
		return 6
	case strings.Contains(name, query):
		return 4
	default:
		return 0
	}
}

func reverseAssetScore(field, query string) int {
	if field != "" && strings.Contains(query, field) {
		return 2
	}
	return 0
}

func facets(counts map[string]int) []Facet {
	out := make([]Facet, 0, len(counts))
	for k, n := range counts {
		out = append(out, Facet{k, n})
	}
	slices.SortFunc(out, func(a, b Facet) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(a.Value, b.Value)
	})
	return out[:min(len(out), 12)]
}

func (l *Library) signCursor(data []byte) []byte {
	mac := hmac.New(sha256.New, l.key)
	mac.Write(data)
	return mac.Sum(nil)
}

func (l *Library) encodeCursor(key cursorKey) string {
	// The immutable ID pins the matched row's score and name in this
	// signed collection snapshot, avoiding long names in cursors.
	data := []byte(key.Scope + "|" + key.ID)
	return base64.RawURLEncoding.EncodeToString(append(data, l.signCursor(data)...))
}

func (l *Library) decodeCursor(cursor string) (cursorKey, bool) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil || len(raw) <= sha256.Size {
		return cursorKey{}, false
	}
	data, sig := raw[:len(raw)-sha256.Size], raw[len(raw)-sha256.Size:]
	if !hmac.Equal(sig, l.signCursor(data)) {
		return cursorKey{}, false
	}
	scope, id, ok := strings.Cut(string(data), "|")
	return cursorKey{Scope: scope, ID: id}, ok
}
