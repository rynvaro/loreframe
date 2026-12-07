package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/tool"
	"github.com/rynvaro/loreframe/internal/assets"
)

const (
	defaultCatalogResults = 8
	maxCatalogResults     = 12
	maxCatalogListCalls   = 4
	maxCatalogReadCalls   = 8
	maxCatalogDistinctIDs = 32
)

var searchAssetsSchema = []byte(`{
  "type":"object",
  "properties":{
    "q":{"type":"string","description":"Optional lexical query for a name, alias or descriptive term. Prefer terms in the author's language and preserve explicit asset names, IDs and known catalog terms as written. If a search returns no matches, consider a synonym, translation or broader filters within the search budget. Use one term or meaningful phrase per query, not a list of synonyms."},
    "role":{"type":"string","enum":["background","object","avatar"]},
    "category":{"type":"string","description":"Optional exact category from real catalogue facets."},
    "style":{"type":"string","description":"Optional exact style from real catalogue facets."},
    "limit":{"type":"integer","description":"Number of matches, 1 to 12 (default 8)."},
    "cursor":{"type":"string","description":"Optional cursor from the preceding page for the same search."}
  },
  "additionalProperties":false
}`)

type creatorSearchArgs struct {
	Query    string `json:"q"`
	Role     string `json:"role"`
	Category string `json:"category"`
	Style    string `json:"style"`
	Limit    *int   `json:"limit"`
	Cursor   string `json:"cursor"`
}

// Only this explicit metadata shape goes to the model; controlled
// URLs, raw image bytes, and filesystem paths are never in this DTO.
type creatorAssetSummary struct {
	CatalogID   string       `json:"catalogId"`
	Kind        string       `json:"kind"`
	Name        string       `json:"name,omitempty"`
	Role        string       `json:"role,omitempty"`
	Category    string       `json:"category,omitempty"`
	Style       string       `json:"style,omitempty"`
	Description string       `json:"description,omitempty"`
	Tags        []string     `json:"tags"`
	MediaType   string       `json:"mediaType"`
	Width       int          `json:"width"`
	Height      int          `json:"height"`
	AspectRatio float64      `json:"aspectRatio"`
	Source      string       `json:"source"`
	Scope       assets.Scope `json:"scope"`
	HasAnchors  bool         `json:"hasAnchors"`
}

func modelAssetSummary(item assets.Summary) creatorAssetSummary {
	return creatorAssetSummary{
		CatalogID: item.CatalogID, Kind: item.Kind, Name: item.Name, Role: item.Role,
		Category: item.Category, Style: item.Style, Description: item.Description, Tags: item.Tags,
		MediaType: item.MediaType, Width: item.Width, Height: item.Height, AspectRatio: item.AspectRatio,
		Source: item.Source, Scope: item.Scope, HasAnchors: item.HasAnchors,
	}
}

type creatorSearchPage struct {
	Items      []creatorAssetSummary `json:"items"`
	Facets     assets.Facets         `json:"facets"`
	NextCursor string                `json:"nextCursor,omitempty"`
}

type creatorCatalogBudget struct {
	lists int
	reads int
	ids   map[string]struct{}
}

func catalogBudgetExceeded() error {
	return &tool.PublicError{Message: "asset catalog lookup budget reached; narrow the request or ask the creator to choose from the verified matches"}
}

func (s *creatorStaging) reserveCatalogList() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.catalogBudget.lists >= maxCatalogListCalls {
		return false
	}
	s.catalogBudget.lists++
	return true
}

func (s *creatorStaging) reserveCatalogRead() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.catalogBudget.reads >= maxCatalogReadCalls {
		return false
	}
	s.catalogBudget.reads++
	return true
}

func (s *creatorStaging) recordCatalogResults(ids []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	budget := &s.catalogBudget
	fresh := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, seen := budget.ids[id]; !seen {
			fresh[id] = struct{}{}
		}
	}
	if len(budget.ids)+len(fresh) > maxCatalogDistinctIDs {
		return false
	}
	if budget.ids == nil {
		budget.ids = make(map[string]struct{}, maxCatalogDistinctIDs)
	}
	for id := range fresh {
		budget.ids[id] = struct{}{}
	}
	return true
}

func (s *creatorStaging) searchCatalog(ctx context.Context, args creatorSearchArgs) (creatorSearchPage, error) {
	if !s.reserveCatalogList() {
		return creatorSearchPage{}, catalogBudgetExceeded()
	}
	limit := defaultCatalogResults
	if args.Limit != nil {
		limit = *args.Limit
	}
	if limit < 1 || limit > maxCatalogResults {
		return creatorSearchPage{}, &tool.PublicError{Message: "asset search limit must be between 1 and 12"}
	}
	refs := make(map[string]bool, len(s.base.Assets))
	for _, ref := range s.base.Assets {
		refs[ref.CatalogID] = true
	}
	page, err := s.catalog.SearchForAuthoring(ctx, assets.Search{
		WorkID: s.workID, RevisionID: s.revisionID, Referenced: refs, Query: strings.TrimSpace(args.Query),
		Role: args.Role, Category: args.Category, Style: args.Style, Limit: limit, Cursor: args.Cursor,
	})
	if err != nil {
		var invalid *assets.LibraryError
		if errors.As(err, &invalid) {
			switch invalid.Code {
			case "invalid_input":
				return creatorSearchPage{}, &tool.PublicError{Message: "asset search arguments are invalid"}
			case "asset_cursor_invalid":
				return creatorSearchPage{}, &tool.PublicError{Message: "asset cursor is stale or does not match this search; start again without it"}
			}
		}
		return creatorSearchPage{}, &tool.PublicError{Message: "asset catalog could not be read"}
	}
	out := creatorSearchPage{Items: make([]creatorAssetSummary, 0, len(page.Items)), Facets: page.Facets, NextCursor: page.NextCursor}
	ids := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.CatalogID)
		out.Items = append(out.Items, modelAssetSummary(item))
	}
	if !s.recordCatalogResults(ids) {
		return creatorSearchPage{}, catalogBudgetExceeded()
	}
	return out, nil
}

func (s *creatorStaging) listLinkedAssets(filter string) ([]creatorListEntry, bool, error) {
	if !s.reserveCatalogList() {
		return nil, false, catalogBudgetExceeded()
	}
	entries := make([]creatorListEntry, 0, defaultCatalogResults)
	ids := make([]string, 0, defaultCatalogResults)
	truncated := false
	for _, key := range sortedKeys(s.base.Assets) {
		ref := s.base.Assets[key]
		summary := fmt.Sprintf("Asset %s (%s)", ref.CatalogID, ref.Kind)
		if !strings.Contains(strings.ToLower(key+" "+summary), strings.ToLower(filter)) {
			continue
		}
		if len(entries) >= defaultCatalogResults {
			truncated = true
			break
		}
		entries = append(entries, creatorListEntry{ID: key, Summary: summary})
		ids = append(ids, ref.CatalogID)
	}
	if !s.recordCatalogResults(ids) {
		return nil, false, catalogBudgetExceeded()
	}
	return entries, truncated, nil
}

type searchAssetsExecutor struct{ staging *creatorStaging }

func (e searchAssetsExecutor) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	var args creatorSearchArgs
	if err := decodeToolArgs(call, &args); err != nil {
		return "", &tool.PublicError{Message: "search_assets arguments are invalid"}
	}
	page, err := e.staging.searchCatalog(ctx, args)
	if err != nil {
		return "", err
	}
	out, err := marshalToolResult(page)
	if err != nil {
		return "", &tool.PublicError{Message: "asset search result could not be encoded"}
	}
	if e.staging.accountResult(len(out)) {
		return "", &tool.PublicError{Message: "tool result budget exceeded"}
	}
	return out, nil
}
