package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/storydraft"
)

func TestStoryDraftGenerationRecoveryAndCancelWire(t *testing.T) {
	env := newTestServer(t)
	ctx := context.Background()
	d, err := env.store.CreateDraft(ctx, "create")
	if err != nil {
		t.Fatal(err)
	}
	d, err = env.store.SaveDraft(ctx, d.ID, "saved", 1, storydraft.Content{Brief: "Seaside", InitialWorldbook: []storydraft.InitialEntry{{Content: "Manual partial"}}})
	if err != nil {
		t.Fatal(err)
	}
	var paid atomic.Int32
	entered := make(chan struct{})
	prepare := func(_ context.Context, i storydraft.Intent) (storydraft.Producer, error) {
		return func(ctx context.Context, record func(storydraft.RunRef) error) (storydraft.Content, error) {
			n := paid.Add(1)
			if err := record(storydraft.RunRef{SessionID: "isolate", RunID: fmt.Sprintf("run-%d", n)}); err != nil {
				return storydraft.Content{}, err
			}
			if n == 1 {
				close(entered)
				<-ctx.Done()
				return storydraft.Content{}, ctx.Err()
			}
			fields := storydraft.Content{Title: "Generated", CharacterName: "Ava", CharacterPersona: "Guide", Opening: "Welcome"}
			if i.IncludeInitialWorldbook {
				fields.InitialWorldbook = []storydraft.InitialEntry{{Keywords: []string{"lighthouse"}, Content: "A hidden door opens at low tide."}}
			}
			return fields, nil
		}, nil
	}
	makeHandler := func(p storydraft.Prepare) http.Handler {
		return NewServerWithOptions(env.svc, env.catalog, env.store.DB(), []string{"localhost:8080"}, ServerOptions{
			Drafts: env.store, DraftGeneration: storydraft.NewGenerationService(env.store, p, nil),
		}).Handler()
	}
	call := func(h http.Handler, method, path, body, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://localhost:8080"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res
	}
	path := storyDraftPath + "/" + d.ID
	gens := path + "/generations"
	h := makeHandler(prepare)
	expectAssetCode(t, call(h, "GET", gens+"/first", "", ""), 404, storydraft.CodeGenerationMissing)
	const first = `{"requestId":"first","expectedVersion":2,"brief":"Seaside"}`
	expectAssetCode(t, call(h, "POST", gens, first, "http://unexpected.example"), 403, "forbidden")
	expectAssetCode(t, call(makeHandler(nil), "POST", gens, first, ""), 503, storydraft.CodeModelUnavailable)
	expectAssetCode(t, call(h, "POST", gens, `{"requestId":"first","expectedVersion":2,"brief":"Seaside","includeInitialWorldbook":null}`, ""), 400, "malformed_request")
	got := make(chan *httptest.ResponseRecorder, 1)
	go func() { got <- call(h, "POST", gens, first, "") }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("producer never started")
	}
	pending := call(h, "POST", gens, first, "")
	expectAssetCode(t, pending, 202, "")
	if strings.Contains(pending.Body.String(), "interrupted") || paid.Load() != 1 {
		t.Fatalf("live replay: %s", pending.Body.String())
	}
	recover := call(h, "GET", path, "", "")
	expectAssetCode(t, recover, 200, "")
	if !strings.Contains(recover.Body.String(), `"latestGenerationRequestId":"first"`) {
		t.Fatalf("missing recovery ref: %s", recover.Body.String())
	}
	cancelled := call(h, "POST", gens+"/first/cancel", "", "")
	expectAssetCode(t, cancelled, 200, "")
	var firstResult storydraft.Generation
	decodeJSON(t, cancelled.Body.Bytes(), &firstResult)
	if firstResult.Status != storydraft.Cancelled {
		t.Fatalf("cancel result: %+v", firstResult)
	}
	select {
	case finished := <-got:
		if finished.Body.String() != cancelled.Body.String() {
			t.Fatalf("cancel and POST disagreed: %s vs %s", finished.Body.String(), cancelled.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not stop live attempt")
	}

	intent := storydraft.Intent{Brief: "Seaside", ExpectedVersion: 2, IncludeInitialWorldbook: true}
	interrupted, started, err := env.store.BeginGeneration(ctx, d.ID, "resume", intent, false)
	if err != nil || !started {
		t.Fatalf("seed pending intent: %+v %v", interrupted, err)
	}
	h = makeHandler(prepare)
	status := call(h, "GET", gens+"/resume", "", "")
	expectAssetCode(t, status, 200, "")
	if !strings.Contains(status.Body.String(), `"interrupted":true`) || paid.Load() != 1 {
		t.Fatalf("status started work: %s", status.Body.String())
	}
	const replay = `{"requestId":"resume","expectedVersion":2,"brief":"Seaside","includeInitialWorldbook":true}`
	expectAssetCode(t, call(h, "POST", gens, replay, ""), 202, "")
	if paid.Load() != 1 {
		t.Fatal("ordinary replay invoked provider")
	}
	done := call(h, "POST", gens, `{"requestId":"resume","expectedVersion":2,"brief":"Seaside","includeInitialWorldbook":true,"resumeInterrupted":true}`, "")
	expectAssetCode(t, done, 200, "")
	var result storydraft.Generation
	decodeJSON(t, done.Body.Bytes(), &result)
	if result.Status != storydraft.Succeeded || result.PublishedVersion != 3 || result.Suggestion == nil || len(result.Suggestion.InitialWorldbook) != 1 || paid.Load() != 2 {
		t.Fatalf("resume: %+v calls=%d", result, paid.Load())
	}
	noModel := makeHandler(nil)
	if same := call(noModel, "POST", gens, replay, ""); same.Code != 200 || same.Body.String() != done.Body.String() {
		t.Fatalf("committed replay needs provider: %s", same.Body.String())
	}
	assertDraft, err := env.store.ReadDraft(ctx, d.ID)
	if err != nil || assertDraft.Content.InitialWorldbook[0].Keywords[0] != "lighthouse" {
		t.Fatalf("opt-in suggestion not persisted: %+v %v", assertDraft, err)
	}
}
