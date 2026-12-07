package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/storydraft"
)

func TestStoryInitializerStagesOnlyTheFinalSuccessfulAttempt(t *testing.T) {
	const brief = "请用英语创建一个海边故事。"
	const base = `{"title":"Seaside","characterName":"Ava","characterPersona":"Guide","opening":"Welcome"`
	for _, tc := range []struct {
		name    string
		include bool
		later   string
		invalid bool
		repair  bool
	}{
		{"opt-in", true, "", false, false}, {"opt-out", false, "", false, false},
		{"rewrite rejected opening", false, "", false, true},
		{"later schema rejection", true, `{"title":"bad"}`, true, false},
		{"later executor rejection", true, `{"title":"Sea","characterName":"Ava","characterPersona":"Guide","opening":"Hi","avatarCatalogId":"unknown"}`, true, false},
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
				if n == 1 {
					var messages []wireMessage
					for _, msg := range req.Messages {
						messages = append(messages, wireMessage{Role: msg.Role, Content: msg.Content})
					}
					assertWireLanguageGuidance(t, messages,
						"explicitly requested story language", "language of the author's brief or request",
						"language of the author's request for replies")
					if tc.include {
						assertWireLanguageGuidance(t, messages, "literal names and phrases players are likely to type", "setting text in the intended story language")
					} else {
						assertWireLanguageGuidance(t, messages, "Do not return initialWorldbook")
					}
					var input struct{ Brief string }
					if err := json.Unmarshal([]byte(wireRequest{Messages: messages}.lastUserText()), &input); err != nil || input.Brief != brief {
						t.Errorf("initializer did not preserve the brief: %+v, %v", input, err)
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				args := base + "}"
				if tc.include {
					args = base + `,"initialWorldbook":[{"keywords":["old pier"],"content":"Low tide reveals a hidden door."}]}`
				}
				switch {
				case n == 1 && tc.repair:
					fmt.Fprint(w, sseToolCallAnswer("init1", ToolStageStoryDraft, strings.Replace(args, "Welcome", "你来啦。雨停了。要去码头吗？", 1)))
				case n == 2 && tc.repair:
					fmt.Fprint(w, sseToolCallAnswer("init2", ToolStageStoryDraft, args))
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
			produce, err := init.Prepare(ctx, storydraft.Intent{Brief: brief, ExpectedVersion: 2, IncludeInitialWorldbook: tc.include})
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
			if err == nil && tc.include && len(got.InitialWorldbook) == 1 {
				entry := got.InitialWorldbook[0]
				if !slices.Equal(entry.Keywords, []string{"old pier"}) || entry.Content != "Low tide reveals a hidden door." {
					t.Fatalf("unexpected staged trigger or setting: %+v", entry)
				}
			}
			wantCalls := int32(2)
			if tc.repair {
				wantCalls = 3
			}
			if err != nil || got.Title != "Seaside" || got.Opening != "Welcome" || (len(got.InitialWorldbook) == 1) != tc.include || calls.Load() != wantCalls {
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

func TestStoryInitializerActualWireBudgetWithEscapedUnicode(t *testing.T) {
	var calls, largest atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if int32(len(body)) > largest.Load() {
			largest.Store(int32(len(body)))
		}
		var req struct {
			Max      int `json:"max_tokens"`
			Messages []struct{ Role, Content string }
		}
		if err := json.Unmarshal(body, &req); err != nil || req.Max != initializerOutputTokens {
			t.Errorf("actual wire envelope: max_tokens=%d %v", req.Max, err)
		}
		if len(req.Messages) < 2 || !strings.Contains(req.Messages[1].Content, "海辺") ||
			!strings.Contains(req.Messages[1].Content, "\\u003c") {
			t.Error("escaped multibyte brief missing from outgoing request")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, sseToolCallAnswer("one", ToolStageStoryDraft,
				`{"title":"Tide","characterName":"Ava","characterPersona":"Guide","opening":"Hi"}`))
		} else {
			fmt.Fprint(w, sseTextAnswer("Ready"))
		}
	}))
	defer fake.Close()
	cfg := ProviderConfig{BaseURL: fake.URL, ModelRef: "dummy"}
	intent := storydraft.Intent{Brief: strings.Repeat("海辺<\t", 320), ExpectedVersion: 1}
	ctx := context.Background()
	// Find the boundary of production preflight for this escaped brief,
	// then send the full SDK request including the injected max_tokens.
	lo, hi := initializerOutputTokens+1025, DefaultInitializerContextTokens
	for lo < hi {
		mid := (lo + hi) / 2
		init, err := NewStoryInitializer(cfg, nil, mid)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = init.Prepare(ctx, intent); err != nil {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	rejected, err := NewStoryInitializer(cfg, nil, lo-1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rejected.Prepare(ctx, intent); err == nil || calls.Load() != 0 {
		t.Fatalf("preflight: %d %v", calls.Load(), err)
	}
	init, err := NewStoryInitializer(cfg, nil, lo)
	if err != nil {
		t.Fatal(err)
	}
	makeDraft, err := init.Prepare(ctx, intent)
	if err != nil {
		t.Fatal(err)
	}
	got, err := makeDraft(ctx, nil)
	if err != nil || got.Title != "Tide" || calls.Load() != 2 {
		t.Fatalf("near-boundary SSE: %+v calls=%d %v", got, calls.Load(), err)
	}
	if remaining := lo - initializerOutputTokens - int(largest.Load()); remaining < 0 || remaining > 2048 {
		t.Fatalf("fixture did not exercise actual near-limit provider request: slack=%d", remaining)
	}

	// Force a discrepancy between the first estimate and the fully serialized
	// wire guard, retaining the real Axiom adapter and SDK request.
	tighter, err := NewStoryInitializer(cfg, nil, initializerOutputTokens+1200)
	if err != nil {
		t.Fatal(err)
	}
	tighter.contextTokens = lo
	makeDraft, err = tighter.Prepare(ctx, intent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = makeDraft(ctx, nil); !errors.Is(err, storydraft.ErrGenerationBudget) || calls.Load() != 2 {
		t.Fatalf("wire rejection was not reconciled as a certain pre-send budget failure: calls=%d %v", calls.Load(), err)
	}
}

func TestInitializerEnforcesShortOpeningAndSeparatesGeneratedKeywords(t *testing.T) {
	stage := &initializerTool{include: true, staged: make(map[string]storydraft.Content)}
	content := storydraft.Content{
		Title: "海港", CharacterName: "小雨", CharacterPersona: "海港向导",
		Opening: "你来得正好。要一起去旧码头吗？",
		InitialWorldbook: []storydraft.InitialEntry{{
			Content:  "潮水落下后，旧码头露出一扇门。",
			Keywords: []string{"旧码头，潮水、Old Pier；灯塔", "old pier", " 旧码头 "},
		}},
	}
	execute := func(c storydraft.Content) (string, error) {
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return stage.Execute(context.Background(), domain.ToolCall{Arguments: string(data)})
	}
	id, err := execute(content)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"旧码头", "潮水", "Old Pier", "灯塔"}
	got := stage.staged[id]
	if got.Opening != content.Opening || !slices.Equal(got.InitialWorldbook[0].Keywords, want) {
		t.Fatalf("unexpected staging: %+v", got)
	}
	for _, opening := range []string{strings.Repeat("海", initializerOpeningRunes+1), "第一段。\n第二段。", "你好。雨停了。一起去码头吗", "Hello! The rain stopped. Want to go?"} {
		invalid := content.Clone()
		invalid.Opening = opening
		if _, err := execute(invalid); err == nil || !strings.Contains(err.Error(), "one or two short spoken sentences") {
			t.Fatalf("expected an actionable opening rejection: %v", err)
		}
	}
	invalid := content.Clone()
	invalid.InitialWorldbook[0].Keywords = []string{"一，二，三，四，五，六"}
	if _, err := execute(invalid); err == nil || !strings.Contains(err.Error(), "five distinct") {
		t.Fatalf("excess keywords should be corrected, not silently truncated: %v", err)
	}
}

func TestInitializerOpeningSentenceBound(t *testing.T) {
	for _, tc := range []struct {
		opening string
		valid   bool
	}{
		{"要去旧码头吗？", true},
		{"“你来啦！”要一起去码头吗？！", true},
		{"Hey, Dr. Lee. Want to see Pier 2.5?", true},
		{"The tide is out. Want to come", true},
		{strings.Repeat("海", initializerOpeningRunes), true},
		{"你好！你迟到了。要去码头吗？", false},
		{"Hey! The tide is out. Want to come", false},
		{"Come here.\u2028Look at the tide.", false},
	} {
		if got := validInitializerOpening(tc.opening); got != tc.valid {
			t.Errorf("validInitializerOpening(%q) = %t, want %t", tc.opening, got, tc.valid)
		}
	}
}
