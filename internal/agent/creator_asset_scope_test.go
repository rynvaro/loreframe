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
	"sync/atomic"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/storage"
	"github.com/rynvaro/loreframe/internal/work"
)

func TestCreatorToolsEnforcePinnedStoryAssetScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	catalog := testCreatorCatalog(t)
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "creator-scope.db"), storage.WithCatalog(catalog))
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
	type pinned struct{ work, head string }
	create := func(label string) pinned {
		t.Helper()
		saved, rev, err := works.CreateWork(ctx, work.CreateWorkInput{
			RequestID: "create-" + label, Title: label, CharacterName: "Mira",
			CharacterPersona: "A guide.", OpeningText: "Welcome.",
		})
		if err != nil {
			t.Fatal(err)
		}
		return pinned{saved.ID, rev.ID}
	}
	a, b := create("Amber"), create("Blue")
	var raster bytes.Buffer
	if err := png.Encode(&raster, image.NewRGBA(image.Rect(0, 0, 20, 10))); err != nil {
		t.Fatal(err)
	}
	art, err := library.RegisterUpload(ctx, a.work, "amber-upload", assets.Metadata{
		Name: "Amber door", Role: "background", Description: "Amber private artwork",
		Anchors: map[string]work.Rect{"door": {X: .1, Y: .1, Width: .4, Height: .6}},
	}, raster.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	// The provider chooses only an asset ID. The service supplies the
	// real scope from the pinned work/revision, never from tool arguments.
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req wireRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		id := art.CatalogID
		if strings.HasPrefix(req.lastUserText(), "lookup absent") {
			id = "asset_missing"
		}
		results := 0
		for _, msg := range req.Messages {
			if msg.Role == "tool" {
				results++
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		var body string
		switch results {
		case 0:
			body = sseToolCallAnswer("read", ToolReadResource, fmt.Sprintf(`{"kind":"catalog_asset","id":%q}`, id))
		case 1:
			body = sseToolCallAnswer("propose", ToolProposeChanges,
				fmt.Sprintf(`{"operations":[{"op":"upsert_asset","id":"art","asset":{"kind":"image","catalogId":%q}}]}`, id))
		default:
			body = sseTextAnswer("Checked the asset.")
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(provider.Close)
	rt := testRuntime(t, &fixtureServer{server: provider}, false)
	creator, err := NewCreatorService(rt, works, store, catalog)
	if err != nil {
		t.Fatal(err)
	}
	request := func(p pinned, name, input string, selectArt bool) CreatorMessageRequest {
		req := CreatorMessageRequest{WorkID: p.work, BaseRevisionID: p.head,
			SessionID: "session-" + name, RequestID: "request-" + name, Input: input}
		if selectArt {
			req.Selection = &work.CreatorSelection{Kind: "catalog_asset", ID: art.CatalogID}
		}
		return req
	}
	call := func(req CreatorMessageRequest) (*CreatorOutcome, map[string]domain.ToolResult) {
		t.Helper()
		out, err := creator.SendMessage(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := rt.GetRun(ctx, out.Ref)
		if err != nil {
			t.Fatal(err)
		}
		results := map[string]domain.ToolResult{}
		for _, msg := range snap.Transcript {
			if msg.ToolResult != nil {
				results[msg.ToolResult.CallID] = *msg.ToolResult
			}
		}
		if len(results) != 2 || results["read"].CallID == "" || results["propose"].CallID == "" {
			t.Fatalf("missing existing-tool results: %+v", results)
		}
		return out, results
	}
	expectSaved := func(w pinned, out *CreatorOutcome, results map[string]domain.ToolResult) {
		t.Helper()
		read := results["read"]
		if read.Failure != nil || !strings.Contains(read.Text, art.CatalogID) ||
			!strings.Contains(read.Text, "Amber private artwork") || !strings.Contains(read.Text, `"door"`) {
			t.Fatalf("owner/reusable exact read = %+v", read)
		}
		if results["propose"].Failure != nil || out.Kind != CreatorOutcomeProposalSaved || out.Proposal == nil ||
			out.Proposal.WorkID != w.work || out.Proposal.BaseRevisionID != w.head ||
			out.Proposal.Candidate.Assets["art"].CatalogID != art.CatalogID {
			t.Fatalf("scoped proposal did not save: %+v", out)
		}
	}
	owner, ownerResults := call(request(a, "owner", "lookup private", true))
	expectSaved(a, owner, ownerResults)

	callsBefore := calls.Load()
	if _, err := creator.SendMessage(ctx, request(b, "blocked-admission", "lookup private", true)); !isCreatorError(err, "invalid_input") || calls.Load() != callsBefore {
		t.Fatalf("foreign selected asset must fail before provider admission: %v", err)
	}
	foreignReq := request(b, "foreign", "lookup private", false)
	foreign, foreignResults := call(foreignReq)
	_, absentResults := call(request(b, "absent", "lookup absent", false))
	found, absent := foreignResults["read"], absentResults["read"]
	if found.Text != "" || absent.Text != "" || found.Failure == nil || absent.Failure == nil ||
		found.Failure.Code != domain.ErrorTool || found.Failure.Code != absent.Failure.Code ||
		found.Failure.Message != absent.Failure.Message || found.Failure.Message != "resource not found: catalog_asset" {
		t.Fatalf("private and absent reads must have the same public error: %+v / %+v", found, absent)
	}
	if foreignResults["propose"].Failure == nil || foreign.Kind != CreatorOutcomeNoValidCandidate || foreign.Proposal != nil {
		t.Fatalf("foreign proposal unexpectedly staged: %+v", foreign)
	}
	if replay, err := creator.ReplayProposal(ctx, foreignReq); err != nil || replay != nil {
		t.Fatalf("foreign proposal unexpectedly persisted: %+v / %v", replay, err)
	}
	shared, err := library.Share(ctx, a.work, art.CatalogID, "amber-share")
	if err != nil || shared.CatalogID != art.CatalogID || shared.Scope.Kind != "shared" {
		t.Fatalf("share lost identity: %+v / %v", shared, err)
	}
	reusable, reusableResults := call(request(b, "after-share", "lookup private", true))
	expectSaved(b, reusable, reusableResults)
	for _, w := range []pinned{a, b} {
		head, err := works.Work(ctx, w.work)
		if err != nil || head.HeadRevisionID != w.head {
			t.Fatalf("proposal changed saved head: %+v / %v", head, err)
		}
	}
}
