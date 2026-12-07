package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

type discoveryFixture struct {
	catalog *assets.Catalog
	library *assets.Library
	store   *storage.Store
	works   *work.WorkService
	png     []byte
}

func newDiscoveryFixture(t *testing.T, ctx context.Context) discoveryFixture {
	t.Helper()
	catalog := testCreatorCatalog(t)
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "discovery.db"), storage.WithCatalog(catalog))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	library, err := catalog.OpenLibrary(ctx, store.DB())
	if err != nil {
		t.Fatal(err)
	}
	works, err := work.NewWorkService(store, catalog)
	if err != nil {
		t.Fatal(err)
	}
	var raster bytes.Buffer
	if err := png.Encode(&raster, image.NewRGBA(image.Rect(0, 0, 20, 10))); err != nil {
		t.Fatal(err)
	}
	return discoveryFixture{catalog, library, store, works, raster.Bytes()}
}

func (f discoveryFixture) work(t *testing.T, ctx context.Context, name string) *work.Revision {
	t.Helper()
	_, rev, err := f.works.CreateWork(ctx, work.CreateWorkInput{
		RequestID: "create-" + name, Title: name, CharacterName: "Mira",
		CharacterPersona: "A guide.", OpeningText: "Welcome.",
	})
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func (f discoveryFixture) upload(t *testing.T, ctx context.Context, owner, id, category, style string) assets.Detail {
	t.Helper()
	item, err := f.library.RegisterUpload(ctx, owner, id, assets.Metadata{
		Name: id, Category: category, Role: "background", Style: style, Aliases: []string{"暖色客厅"},
		Anchors: map[string]work.Rect{"door": {X: .1, Y: .1, Width: .3, Height: .6}},
	}, f.png)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestCreatorSearchClarifiesThenUsesExplicitAssetChoice(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	f := newDiscoveryFixture(t, ctx)
	amber := f.work(t, ctx, "Amber")
	blue := f.work(t, ctx, "Blue")
	const category = "evening sitting room"
	const findRooms = "找一张暖色客厅的背景，我还没选风格。"
	warm := f.upload(t, ctx, amber.WorkID, "Amber-lantern", category, "Warm illustration")
	pixel := f.upload(t, ctx, "", "Pixel-lantern", category, "Pixel art")
	hidden := f.upload(t, ctx, blue.WorkID, "Foreign-ink", category, "Ink wash")
	unoffered := f.upload(t, ctx, "", "Unrelated-background", "town square", "Flat")
	seaside, err := f.library.RegisterUpload(ctx, "", "reverse-seaside", assets.Metadata{
		Name: "海边", Role: "background",
	}, f.png)
	if err != nil {
		t.Fatal(err)
	}

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req wireRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var results []string
		for _, m := range req.Messages {
			if m.Role == "user" {
				results = nil
			}
			if m.Role == "tool" {
				results = append(results, m.Content)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		var reply string
		switch {
		case strings.HasPrefix(req.lastUserText(), "Use the pixel room"):
			switch len(results) {
			case 0:
				reply = sseToolCallAnswer("exact-selected", ToolReadResource,
					fmt.Sprintf(`{"kind":"catalog_asset","id":%q}`, pixel.CatalogID))
			case 1:
				proposedID := pixel.CatalogID
				if strings.HasPrefix(req.lastUserText(), "Use the pixel room but fixture substitutes") {
					proposedID = warm.CatalogID
				}
				reply = sseToolCallAnswer("propose-room", ToolProposeChanges,
					fmt.Sprintf(`{"operations":[
						{"op":"upsert_asset","id":"chosen_art","asset":{"kind":"image","catalogId":%q}},
						{"op":"upsert_page","id":"room","page":{"title":"Sitting room","layout":{"kind":"scene","backgroundAssetId":"chosen_art","aspectRatio":2}}},
						{"op":"upsert_action","id":"leave","action":{"effects":[{"kind":"navigate","pageId":"chat"}]}},
						{"op":"upsert_element","pageId":"room","element":{"id":"door","kind":"hotspot","label":"Return","actionId":"leave","rect":{"x":0.1,"y":0.1,"width":0.3,"height":0.6}}},
						{"op":"upsert_asset","id":"independent_art","asset":{"kind":"image","catalogId":%q}},
						{"op":"upsert_page","id":"second_room","page":{"title":"Warm room","layout":{"kind":"scene","backgroundAssetId":"independent_art","aspectRatio":2}}}
					]}`, proposedID, warm.CatalogID))
			default:
				reply = sseTextAnswer("Proposed the pixel room using its door mark.")
			}
		case strings.HasPrefix(req.lastUserText(), "找一张海边背景"):
			if len(results) == 0 {
				reply = sseToolCallAnswer("expanded-seaside-query", ToolSearchAssets, `{"q":"海边沙滩","role":"background"}`)
			} else {
				reply = sseTextAnswer("找到了海边背景。")
			}
		case strings.HasPrefix(req.lastUserText(), "找一个城镇广场背景"):
			switch len(results) {
			case 0:
				reply = sseToolCallAnswer("square-zh", ToolSearchAssets, `{"q":"城镇广场","role":"background"}`)
			case 1:
				reply = sseToolCallAnswer("square-en", ToolSearchAssets, `{"q":"town square","role":"background"}`)
			default:
				reply = sseTextAnswer("找到了一个城镇广场素材。")
			}
		case strings.HasPrefix(req.lastUserText(), "Find absent art"):
			if len(results) == 0 {
				reply = sseToolCallAnswer("find-missing", ToolSearchAssets, `{"q":"unmatched-ice-fortress","role":"background"}`)
			} else {
				reply = sseTextAnswer("No match. Upload an image to continue.")
			}
		default:
			if !strings.HasPrefix(req.lastUserText(), findRooms+"\n\n[Host data") {
				t.Errorf("expected original author request on wire; got %q", req.lastUserText())
			}
			if len(results) == 0 {
				assertCreatorStorySample(t, req.lastUserText(), creatorStoryLanguageSample{
					TitleExcerpt: "Amber", OpeningExcerpt: "Welcome.",
				})
				assertWireLanguageGuidance(t, req.Messages,
					"language of the author's request for replies",
					"explicitly requested story language",
					"Preserve existing names, terminology, IDs")
				assertWireToolGuidance(t, req.Tools, ToolSearchAssets, "Prefer terms in the author's language", "consider a synonym, translation or broader filters")
				assertWireToolGuidance(t, req.Tools, ToolListResources, "not translations", "bounded unfiltered lookup")
				assertWireToolGuidance(t, req.Tools, ToolProposeChanges, "phrases players are likely to type", "Preserve the existing keyword array")
				reply = sseToolCallAnswer("find-rooms", ToolSearchAssets,
					fmt.Sprintf(`{"q":"暖色客厅","role":"background","category":%q}`, category))
			} else {
				reply = sseTextAnswer("Choose Warm illustration or Pixel art.")
			}
		}
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(provider.Close)
	rt := testRuntime(t, &fixtureServer{server: provider}, false)
	creator, err := NewCreatorService(rt, f.works, f.store, f.catalog)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewCreatorSessions(creator, rt, admission.NewGate(admission.Config{}), nil, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	session, err := manager.Create(ctx, amber.WorkID, "amber-session")
	if err != nil {
		t.Fatal(err)
	}
	otherSession, err := manager.Create(ctx, amber.WorkID, "other-session")
	if err != nil {
		t.Fatal(err)
	}
	wire := func(req CreatorMessageRequest) (*CreatorOutcome, error) {
		return manager.SendMessage(ctx, req.SessionID, CreatorMessageInput{WorkID: req.WorkID,
			BaseRevisionID: req.BaseRevisionID, RequestID: req.RequestID, Input: req.Input, Selection: req.Selection})
	}
	send := func(req CreatorMessageRequest) (*CreatorOutcome, map[string]domain.ToolResult) {
		t.Helper()
		res, err := wire(req)
		if err != nil {
			t.Fatal(err)
		}
		run, err := rt.GetRun(ctx, res.Ref)
		if err != nil {
			t.Fatal(err)
		}
		tools := make(map[string]domain.ToolResult)
		for _, message := range run.Transcript {
			if message.ToolResult != nil {
				tools[message.ToolResult.CallID] = *message.ToolResult
			}
		}
		return res, tools
	}
	query := CreatorMessageRequest{SessionID: session, RequestID: "find-rooms", WorkID: amber.WorkID,
		BaseRevisionID: amber.ID, Input: findRooms}
	out, results := send(query)
	if out.Kind != CreatorOutcomeAnswer || out.Proposal != nil || out.Reply != "Choose Warm illustration or Pixel art." {
		t.Fatalf("clarification changed work or missed choices: %+v", out)
	}
	search := results["find-rooms"]
	var page creatorSearchPage
	if search.Failure != nil || json.Unmarshal([]byte(search.Text), &page) != nil || len(page.Items) != 2 || len(page.Facets.Styles) != 2 {
		t.Fatalf("search did not return the two real style choices: %+v", search)
	}
	if page.Items[0].CatalogID != warm.CatalogID || page.Items[1].CatalogID != pixel.CatalogID ||
		strings.Contains(search.Text, hidden.CatalogID) || strings.Contains(search.Text, "ink wash") ||
		strings.Contains(search.Text, "imageUrl") || strings.Contains(search.Text, "digest") {
		t.Fatalf("incorrect scoped/ranked/metadata-only search: %s", search.Text)
	}
	if replay, err := creator.ReplayProposal(ctx, query); err != nil || replay != nil {
		t.Fatalf("clarification created a proposal: %+v %v", replay, err)
	}

	if len(out.AssetChoices) != 2 || out.AssetChoices[0].CatalogID != warm.CatalogID ||
		out.AssetChoices[0].ImageURL != warm.ImageURL || out.AssetChoices[1].CatalogID != pixel.CatalogID {
		t.Fatalf("missing or ungrounded answer cards: %+v", out.AssetChoices)
	}
	answerRunID := out.Ref.RunID
	replayed, err := wire(query)
	if err != nil || replayed.Ref.RunID != answerRunID || len(replayed.AssetChoices) != 2 {
		t.Fatalf("answer replay lost its choices: %+v / %v", replayed, err)
	}

	fake := query
	fake.RequestID = "forged-card"
	fake.Selection = &work.CreatorSelection{Kind: "catalog_asset", ID: unoffered.CatalogID, AnswerRunID: answerRunID}
	if _, err := wire(fake); !isCreatorError(err, "invalid_input") {
		t.Fatalf("an authorized but unoffered card was accepted: %v", err)
	}
	fake.SessionID = otherSession
	fake.Selection.ID = pixel.CatalogID
	if _, err := wire(fake); !isCreatorError(err, "invalid_input") {
		t.Fatalf("a card crossed sessions: %v", err)
	}

	follow := query
	follow.RequestID = "choose-pixel"
	follow.Input = "Use the pixel room with its marked door, and add a separate room with warm art."
	follow.Selection = &work.CreatorSelection{Kind: "catalog_asset", ID: pixel.CatalogID, AnswerRunID: answerRunID}
	wrong := follow
	wrong.RequestID = "fixture-substitution"
	wrong.Input = "Use the pixel room but fixture substitutes a different background."
	rejected, _ := send(wrong)
	if rejected.Kind != CreatorOutcomeNoValidCandidate || rejected.Proposal != nil {
		t.Fatalf("substituted the wrong image: %+v", rejected)
	}
	out, results = send(follow)
	if out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil || results["exact-selected"].Failure != nil ||
		!strings.Contains(results["exact-selected"].Text, pixel.CatalogID) ||
		!strings.Contains(results["exact-selected"].Text, `"anchors"`) {
		t.Fatalf("exact follow-up did not stage a real proposal: %+v / %+v", out, results)
	}
	def := out.Proposal.Candidate
	room := def.Pages["room"]
	if def.Assets[room.Layout.BackgroundAssetID].CatalogID != pixel.CatalogID ||
		len(room.Elements) != 1 || room.Elements[0].Rect == nil || *room.Elements[0].Rect != pixel.Anchors["door"] {
		t.Fatalf("proposal did not use the chosen asset and verified door: %+v", room)
	}

	if def.Assets[def.Pages["second_room"].Layout.BackgroundAssetID].CatalogID != warm.CatalogID {
		t.Fatal("the explicit choice must not prevent an independent background edit")
	}

	missing := query
	missing.SessionID, missing.RequestID, missing.Input = otherSession, "missing-request", "Find absent art"
	out, results = send(missing)
	if out.Kind != CreatorOutcomeAnswer || out.Proposal != nil || len(out.AssetChoices) != 0 || !strings.Contains(out.Reply, "Upload") ||
		!strings.Contains(results["find-missing"].Text, `"items":[]`) {
		t.Fatalf("missing results did not end in a real clarification: %+v / %+v", out, results)
	}
	fallback := query
	fallback.SessionID, fallback.RequestID, fallback.Input = otherSession, "english-fallback", "找一个城镇广场背景"
	out, results = send(fallback)
	miss, hit := results["square-zh"], results["square-en"]
	var found creatorSearchPage
	if out.Kind != CreatorOutcomeAnswer || out.Proposal != nil ||
		miss.Failure != nil || !strings.Contains(miss.Text, `"items":[]`) ||
		hit.Failure != nil || json.Unmarshal([]byte(hit.Text), &found) != nil ||
		len(found.Items) != 1 || found.Items[0].CatalogID != unoffered.CatalogID {
		t.Fatalf("English-only catalog record was not found after the Chinese miss: %+v", results)
	}

	seasideRequest := query
	seasideRequest.SessionID, seasideRequest.RequestID, seasideRequest.Input = otherSession, "reverse-seaside", "找一张海边背景"
	out, results = send(seasideRequest)
	reverseHit := results["expanded-seaside-query"]
	var seasidePage creatorSearchPage
	if out.Kind != CreatorOutcomeAnswer || out.Proposal != nil || len(results) != 1 ||
		reverseHit.Failure != nil || json.Unmarshal([]byte(reverseHit.Text), &seasidePage) != nil ||
		len(seasidePage.Items) != 1 || seasidePage.Items[0].CatalogID != seaside.CatalogID {
		t.Fatalf("a single expanded query should find the shorter seaside name: %+v / %+v", out, results)
	}

	head, err := f.works.Work(ctx, amber.WorkID)
	if err != nil || head.HeadRevisionID != amber.ID {
		t.Fatalf("discovery and selection must not mutate the saved head: %+v %v", head, err)
	}
	moved, err := f.works.SaveManual(ctx, work.SaveManualInput{WorkID: amber.WorkID, BaseRevisionID: amber.ID,
		RequestID: "move-head", Operations: []work.Operation{{Op: work.OpSetTitle, Title: "New head"}}})
	if err != nil {
		t.Fatal(err)
	}
	follow.RequestID = "old-card"
	if _, err := wire(follow); !isCreatorError(err, "stale_revision") {
		t.Fatalf("old card silently rebased: %v", err)
	}
	follow.BaseRevisionID = moved.ID
	if _, err := wire(follow); !isCreatorError(err, "invalid_input") {
		t.Fatalf("old card was accepted with a substituted revision: %v", err)
	}

}

func TestCreatorCatalogBudgetCoversSearchAndAliases(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	f := newDiscoveryFixture(t, ctx)
	base := f.work(t, ctx, "Reader")
	for i := range 40 {
		f.upload(t, ctx, "", fmt.Sprintf("tile-%02d", i), "tile", "Ink")
	}
	staging := newCreatorStaging(base.Definition, f.catalog)
	staging.workID, staging.revisionID = base.WorkID, base.ID
	lookup := searchAssetsExecutor{staging}
	call := func(exec searchAssetsExecutor, q string, limit int, cursor string) (creatorSearchPage, error) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"q": q, "limit": limit, "cursor": cursor})
		if err != nil {
			t.Fatal(err)
		}
		out, err := exec.Execute(ctx, domain.ToolCall{Arguments: string(raw)})
		var page creatorSearchPage
		if err == nil {
			if err := json.Unmarshal([]byte(out), &page); err != nil {
				t.Fatal(err)
			}
		}
		return page, err
	}
	a, err := call(lookup, "tile", 12, "")
	if err != nil || len(a.Items) != 12 || a.NextCursor == "" || a.Facets.Styles[0].Count != 40 {
		t.Fatalf("first catalog page = %+v / %v", a, err)
	}
	b, err := call(lookup, "tile", 12, a.NextCursor)
	if err != nil || len(b.Items) != 12 || b.Items[0].CatalogID == a.Items[0].CatalogID {
		t.Fatalf("page two = %+v / %v", b, err)
	}
	if _, err := call(lookup, "tile", 12, b.NextCursor); err == nil || !strings.Contains(err.Error(), "budget reached") {
		t.Fatalf("more than 32 distinct IDs: %v", err)
	}
	c, err := call(lookup, "tile", 8, b.NextCursor)
	if err != nil || len(c.Items) != 8 || len(staging.catalogBudget.ids) != 32 {
		t.Fatalf("narrowed page should reach exactly 32 IDs: %+v / %v", c, err)
	}
	list := listResourcesExecutor{staging}
	if _, err := list.Execute(ctx, domain.ToolCall{Arguments: `{"kind":"catalog_asset"}`}); err == nil || !strings.Contains(err.Error(), "budget reached") {
		t.Fatalf("legacy catalog list bypassed per-Run cap: %v", err)
	}
	if _, err := list.Execute(ctx, domain.ToolCall{Arguments: `{"kind":"asset"}`}); err == nil || !strings.Contains(err.Error(), "budget reached") {
		t.Fatalf("work-local asset enumeration bypassed per-Run cap: %v", err)
	}
	read := readResourceExecutor{staging}
	for range 8 {
		if _, err := read.Execute(ctx, domain.ToolCall{Arguments: `{"kind":"catalog_asset","id":"bookshop_v1"}`}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := read.Execute(ctx, domain.ToolCall{Arguments: `{"kind":"asset","id":"missing"}`}); err == nil || !strings.Contains(err.Error(), "budget reached") {
		t.Fatalf("alternate exact read bypassed cap: %v", err)
	}

	fresh := newCreatorStaging(base.Definition, f.catalog)
	fresh.workID, fresh.revisionID = base.WorkID, base.ID
	if _, err := (searchAssetsExecutor{fresh}).Execute(ctx, domain.ToolCall{Arguments: `{"workId":"other"}`}); err == nil {
		t.Fatal("tool accepted caller-provided scope")
	}
	if _, err := call(searchAssetsExecutor{fresh}, "unrelated", 8, a.NextCursor); err == nil || !strings.Contains(err.Error(), "cursor") {
		t.Fatalf("cursor did not bind the search: %v", err)
	}
	encoded, err := (listResourcesExecutor{fresh}).Execute(ctx, domain.ToolCall{Arguments: `{"kind":"catalog_asset","filter":"tile"}`})
	var alias creatorListResult
	if err != nil || json.Unmarshal([]byte(encoded), &alias) != nil || len(alias.Resources) != 8 || !alias.Truncated ||
		len(fresh.catalogBudget.ids) != 8 {
		t.Fatalf("legacy catalog alias did not use the paged index: %s / %v", encoded, err)
	}
}
