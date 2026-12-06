package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/storage"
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

func TestStoryDraftGenerationFreshClientRecoversFrozenIntentAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name  string
		optIn bool
		stale bool
	}{{"off", false, false}, {"on", true, false}, {"newer draft", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "generation.db")
			open := func() *storage.Store {
				t.Helper()
				s, err := storage.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.Close() })
				return s
			}
			s := open()
			d, err := s.CreateDraft(ctx, "create")
			if err != nil {
				t.Fatal(err)
			}
			d, err = s.SaveDraft(ctx, d.ID, "save", 1, storydraft.Content{Brief: "  海边 <quiet>\n", InitialWorldbook: []storydraft.InitialEntry{{Content: "manual partial"}}})
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			entered := make(chan struct{})
			prepare := func(_ context.Context, intent storydraft.Intent) (storydraft.Producer, error) {
				return func(ctx context.Context, record func(storydraft.RunRef) error) (storydraft.Content, error) {
					n := calls.Add(1)
					if err := record(storydraft.RunRef{SessionID: "isolate", RunID: fmt.Sprintf("run-%d", n)}); err != nil {
						return storydraft.Content{}, err
					}
					if n == 1 {
						close(entered)
						<-ctx.Done()
						return storydraft.Content{}, ctx.Err()
					}
					fields := storydraft.Content{Title: "AI", CharacterName: "Ava", CharacterPersona: "Guide", Opening: "Welcome"}
					if intent.IncludeInitialWorldbook {
						fields.InitialWorldbook = []storydraft.InitialEntry{{Keywords: []string{"海边"}, Content: "A tide pool glows."}}
					}
					return fields, nil
				}, nil
			}
			newServer := func(s *storage.Store) http.Handler {
				return NewServerWithOptions(nil, nil, s.DB(), []string{"localhost:8080"}, ServerOptions{Drafts: s, DraftGeneration: storydraft.NewGenerationService(s, prepare, nil)}).Handler()
			}
			draftPath := storyDraftPath + "/" + d.ID
			gens := draftPath + "/generations"
			call := func(ctx context.Context, h http.Handler, method, url string, body any) *httptest.ResponseRecorder {
				t.Helper()
				var b []byte
				if body != nil {
					var err error
					b, err = json.Marshal(body)
					if err != nil {
						t.Fatal(err)
					}
				}
				r := httptest.NewRequest(method, "http://localhost:8080"+url, bytes.NewReader(b)).WithContext(ctx)
				if body != nil {
					r.Header.Set("Content-Type", "application/json")
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			origin := newServer(s)
			firstCtx, stop := context.WithCancel(ctx)
			defer stop()
			first := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				first <- call(firstCtx, origin, "POST", gens, draftGenerateBody{RequestID: "original", Intent: storydraft.Intent{ExpectedVersion: d.Version, Brief: d.Content.Brief, IncludeInitialWorldbook: tc.optIn}})
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("provider never started")
			}
			stop()
			var firstStatus *httptest.ResponseRecorder
			select {
			case firstStatus = <-first:
			case <-time.After(3 * time.Second):
				t.Fatal("request did not stop")
			}
			expectAssetCode(t, firstStatus, 202, "")
			if !strings.Contains(firstStatus.Body.String(), `"interrupted":true`) {
				t.Fatalf("interrupted POST claimed a live attempt: %s", firstStatus.Body.String())
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = open()
			fresh := newServer(s)
			snapshot := call(ctx, fresh, "GET", draftPath, nil)
			expectAssetCode(t, snapshot, 200, "")
			var pointer struct {
				Latest string `json:"latestGenerationRequestId"`
			}
			decodeJSON(t, snapshot.Body.Bytes(), &pointer)
			if pointer.Latest == "" {
				t.Fatal("fresh client cannot discover generation")
			}
			status := call(ctx, fresh, "GET", gens+"/"+pointer.Latest, nil)
			expectAssetCode(t, status, 200, "")
			if status.Body.String() != firstStatus.Body.String() || calls.Load() != 1 {
				t.Fatalf("restart status differs or caused a call: %s", status.Body.String())
			}
			var pending storydraft.Generation
			decodeJSON(t, status.Body.Bytes(), &pending)
			if pending.ResumeIntent == nil || pending.ResumeIntent.Brief != d.Content.Brief || pending.IncludeInitialWorldbook != tc.optIn {
				t.Fatalf("missing exact frozen intent: %+v", pending)
			}
			// The new client builds the request from wire status, not the
			// initial test POST or the latest editable draft contents.
			resume := draftGenerateBody{RequestID: pending.RequestID, Intent: *pending.ResumeIntent}
			expectAssetCode(t, call(ctx, fresh, "POST", gens, resume), 202, "")
			if calls.Load() != 1 {
				t.Fatal("ordinary replay invoked the model")
			}
			if tc.stale {
				updated := d.Content.Clone()
				updated.Brief = "Newer brief"
				if _, err = s.SaveDraft(ctx, d.ID, "newer", d.Version, updated); err != nil {
					t.Fatal(err)
				}
			}
			resume.ResumeInterrupted = true
			terminal := call(ctx, fresh, "POST", gens, resume)
			if tc.stale {
				expectAssetCode(t, terminal, 409, storydraft.CodeVersionConflict)
				if calls.Load() != 1 {
					t.Fatal("stale resume invoked the model")
				}
				return
			}
			expectAssetCode(t, terminal, 200, "")
			var result storydraft.Generation
			decodeJSON(t, terminal.Body.Bytes(), &result)
			if result.Status != storydraft.Succeeded || result.ResumeIntent != nil || result.IncludeInitialWorldbook != tc.optIn || calls.Load() != 2 {
				t.Fatalf("bad resumed result: %+v, calls=%d", result, calls.Load())
			}
			latest, err := s.ReadDraft(ctx, d.ID)
			if err != nil || len(latest.Content.InitialWorldbook) != 1 ||
				(tc.optIn && latest.Content.InitialWorldbook[0].Content != "A tide pool glows.") ||
				(!tc.optIn && latest.Content.InitialWorldbook[0].Content != "manual partial") {
				t.Fatalf("wrong worldbook publication: %+v %v", latest, err)
			}
		})
	}
}

func TestStoryDraftConfirmFencesHeldGenerationButStaleTransitionsDoNot(t *testing.T) {
	env := newTestServer(t)
	ctx := context.Background()
	d, err := env.store.CreateDraft(ctx, "create")
	if err != nil {
		t.Fatal(err)
	}
	d, err = env.store.SaveDraft(ctx, d.ID, "save", 1, storydraft.Content{Brief: "Sea", Title: "Manual", CharacterName: "Ava", CharacterPersona: "Guide", Opening: "Hello"})
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	prep := func(context.Context, storydraft.Intent) (storydraft.Producer, error) {
		return func(ctx context.Context, record func(storydraft.RunRef) error) (storydraft.Content, error) {
			if err := record(storydraft.RunRef{SessionID: "isolate", RunID: "held"}); err != nil {
				return storydraft.Content{}, err
			}
			entered <- ctx
			select {
			case <-release:
			case <-ctx.Done():
			}
			// A late provider result is still fenced, even if it reports success
			// instead of honoring cancellation.
			return storydraft.Content{Title: "Late", CharacterName: "Late", CharacterPersona: "Late", Opening: "Late"}, nil
		}, nil
	}
	h := NewServerWithOptions(env.svc, env.catalog, env.store.DB(), []string{"localhost:8080"}, ServerOptions{Drafts: env.store, DraftGeneration: storydraft.NewGenerationService(env.store, prep, nil)}).Handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		return assetCall(h, method, path, "application/json", "", []byte(body))
	}
	path := storyDraftPath + "/" + d.ID
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result <- call("POST", path+"/generations", `{"requestId":"held","expectedVersion":2,"brief":"Sea"}`)
	}()
	var live context.Context
	select {
	case live = <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("generation never started")
	}
	for _, transition := range []string{"confirm", "discard"} {
		expectAssetCode(t, call("POST", path+"/"+transition, `{"requestId":"stale","expectedVersion":1}`), 409, storydraft.CodeVersionConflict)
		if live.Err() != nil {
			t.Fatalf("stale %s cancelled active producer", transition)
		}
	}
	confirm := call("POST", path+"/confirm", `{"requestId":"confirm","expectedVersion":2}`)
	expectAssetCode(t, confirm, 200, "")
	var converted storydraft.Draft
	decodeJSON(t, confirm.Body.Bytes(), &converted)
	select {
	case late := <-result:
		expectAssetCode(t, late, 200, "")
		if !strings.Contains(late.Body.String(), `"status":"cancelled"`) {
			t.Fatalf("late result was not fenced: %s", late.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("confirm did not stop the active producer")
	}
	rev, err := env.store.Revision(ctx, converted.WorkID, converted.RevisionID)
	if err != nil || rev.Definition.Title != "Manual" {
		t.Fatalf("wrong saved revision: %+v %v", rev, err)
	}
}

func TestStoryDraftGenerationBudgetFailureIsActionableOnWire(t *testing.T) {
	env := newTestServer(t)
	ctx := context.Background()
	d, err := env.store.CreateDraft(ctx, "create")
	if err != nil {
		t.Fatal(err)
	}
	d, err = env.store.SaveDraft(ctx, d.ID, "save", 1, storydraft.Content{Brief: "Sea", Title: "Manual"})
	if err != nil {
		t.Fatal(err)
	}
	prep := func(context.Context, storydraft.Intent) (storydraft.Producer, error) {
		return func(context.Context, func(storydraft.RunRef) error) (storydraft.Content, error) {
			return storydraft.Content{}, storydraft.ErrGenerationBudget
		}, nil
	}
	h := NewServerWithOptions(env.svc, env.catalog, env.store.DB(), []string{"localhost:8080"}, ServerOptions{Drafts: env.store, DraftGeneration: storydraft.NewGenerationService(env.store, prep, nil)}).Handler()
	res := assetCall(h, "POST", storyDraftPath+"/"+d.ID+"/generations", "application/json", "", []byte(`{"requestId":"large","expectedVersion":2,"brief":"Sea"}`))
	expectAssetCode(t, res, 200, "")
	var outcome storydraft.Generation
	decodeJSON(t, res.Body.Bytes(), &outcome)
	if outcome.Status != storydraft.Failed || outcome.ErrorCode != "context_too_large" || outcome.ResumeIntent != nil {
		t.Fatalf("unhelpful failure: %+v", outcome)
	}
	got, err := env.store.ReadDraft(ctx, d.ID)
	if err != nil || got.Version != d.Version || got.Content.Title != "Manual" {
		t.Fatalf("budget failure changed draft: %+v %v", got, err)
	}
}
