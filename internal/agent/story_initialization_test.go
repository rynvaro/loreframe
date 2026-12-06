package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rynvaro/loreframe/internal/storydraft"
)

func TestStoryInitializerStagesOnlyTheFinalSuccessfulAttempt(t *testing.T) {
	const base = `{"title":"海边","characterName":"Ava","characterPersona":"Guide","opening":"Welcome"`
	for _, tc := range []struct {
		name    string
		include bool
		later   string
		invalid bool
	}{
		{"opt-in", true, "", false}, {"opt-out", false, "", false},
		{"later schema rejection", true, `{"title":"bad"}`, true},
		{"later executor rejection", true, `{"title":"Sea","characterName":"Ava","characterPersona":"Guide","opening":"Hi","avatarCatalogId":"unknown"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var refSeen atomic.Bool
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var req struct {
					Max      int                                        `json:"max_tokens"`
					Tools    []struct{ Function struct{ Name string } } `json:"tools"`
					Messages []struct{ Role, Content string }
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				if !refSeen.Load() || req.Max != initializerOutputTokens || len(req.Tools) != 1 || req.Tools[0].Function.Name != ToolStageStoryDraft {
					t.Errorf("bad request or run fence: %+v", req)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				args := base + "}"
				if tc.include {
					args = base + `,"initialWorldbook":[{"keywords":["海边"],"content":"Low tide reveals a hidden door."}]}`
				}
				switch {
				case n == 1:
					fmt.Fprint(w, sseToolCallAnswer("init1", ToolStageStoryDraft, args))
				case n == 2 && tc.later != "":
					fmt.Fprint(w, sseToolCallAnswer("init2", ToolStageStoryDraft, tc.later))
				default:
					fmt.Fprint(w, sseTextAnswer("This text is not authoritative."))
				}
			}))
			defer fake.Close()
			init, err := NewStoryInitializer(ProviderConfig{BaseURL: fake.URL, ModelRef: "dummy"}, nil, DefaultInitializerContextTokens)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			produce, err := init.Prepare(ctx, storydraft.Intent{Brief: "海边", ExpectedVersion: 2, IncludeInitialWorldbook: tc.include})
			if err != nil || calls.Load() != 0 {
				t.Fatalf("preflight called provider: %d %v", calls.Load(), err)
			}
			got, err := produce(ctx, func(ref storydraft.RunRef) error {
				if ref.RunID == "" || ref.SessionID == "" {
					t.Errorf("missing run ref: %+v", ref)
				}
				refSeen.Store(true)
				return nil
			})
			if tc.invalid {
				if !errors.Is(err, storydraft.ErrInvalidSuggestion) {
					t.Fatalf("later failure did not fence earlier suggestion: %+v %v", got, err)
				}
				return
			}
			if err != nil || got.Title != "海边" || (len(got.InitialWorldbook) == 1) != tc.include || calls.Load() != 2 {
				t.Fatalf("staged %+v calls=%d: %v", got, calls.Load(), err)
			}
		})
	}
}

func TestStoryInitializerPreflightBudgetDoesNotCallProvider(t *testing.T) {
	var calls atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer fake.Close()
	init, err := NewStoryInitializer(ProviderConfig{BaseURL: fake.URL, ModelRef: "dummy"}, nil, 6000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = init.Prepare(context.Background(), storydraft.Intent{Brief: strings.Repeat("<", 2000), ExpectedVersion: 1}); err == nil || calls.Load() != 0 {
		t.Fatalf("expected budget rejection before provider: %d %v", calls.Load(), err)
	}
}
