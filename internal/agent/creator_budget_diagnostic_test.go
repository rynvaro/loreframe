package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/work"
)

type investigationCall struct{ name, args string }

func investigationGroup(round int, items []investigationCall) string {
	calls := make([]map[string]any, 0, len(items))
	for i, c := range items {
		calls = append(calls, map[string]any{"index": i, "id": fmt.Sprintf("call-%d-%d", round, i), "type": "function", "function": map[string]string{"name": c.name, "arguments": c.args}})
	}
	msg, _ := json.Marshal(map[string]any{"tool_calls": calls})
	return sseChunk(string(msg), `"tool_calls"`) + sseDoneFrame
}

func TestCreatorDiagnosticExactStepEdge(t *testing.T) {
	for _, correctiveCall := range []bool{false, true} {
		t.Run(fmt.Sprintf("corrective_tool_%t", correctiveCall), func(t *testing.T) {
			groups := [][]investigationCall{
				{{ToolListResources, `{"kind":"character"}`}, {ToolListResources, `{"kind":"page"}`}},
				{{ToolReadResource, `{"kind":"page","id":"chat"}`}, {ToolReadResource, `{"kind":"page","id":"chat"}`}, {ToolReadResource, `{"kind":"page","id":"chat"}`}, {ToolListResources, `{"kind":"action"}`}},
				{{ToolListResources, `{"kind":"element","pageId":"chat"}`}, {ToolListResources, `{"kind":"variable"}`}, {ToolListResources, `{"kind":"asset"}`}, {ToolListResources, `{"kind":"catalog_asset"}`}},
				{{ToolProposeChanges, `{"operations":[
{"op":"upsert_page","id":"private-second-page","page":{"title":"Private title","layout":{"kind":"chat","characterId":"private-second-character"}}},
{"op":"upsert_action","id":"go-to-second","action":{"effects":[{"kind":"navigate","pageId":"private-second-page"}]}},
{"op":"upsert_action","id":"go-back","action":{"effects":[{"kind":"navigate","pageId":"chat"}]}},
{"op":"upsert_element","pageId":"chat","element":{"id":"go-button","kind":"button","label":"Go","actionId":"go-to-second"}},
{"op":"upsert_element","pageId":"private-second-page","element":{"id":"return-button","kind":"button","label":"Return","actionId":"go-back"}}]}`}},
			}
			// Extend the scripted search by two model turns and fourteen
			// reads, leaving the rejected candidate immediately before
			// the new budget edge rather than dropping either edge case.
			lookups := make([]investigationCall, 7)
			for i := range lookups {
				lookups[i] = investigationCall{ToolReadResource, `{"kind":"page","id":"chat"}`}
			}
			proposal := groups[len(groups)-1]
			groups = append(groups[:len(groups)-1], lookups, lookups, proposal)
			f := &fixtureServer{}
			f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				f.mu.Lock()
				n := f.requests
				f.requests++
				f.sent = append(f.sent, raw)
				f.mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				if n < len(groups) {
					_, _ = io.WriteString(w, investigationGroup(n, groups[n]))
				} else if correctiveCall {
					_, _ = io.WriteString(w, sseToolCallAnswer("edge-correct", "propose_changes", `{"operations":[{"op":"set_title","title":"Corrected"}]}`))
				} else {
					_, _ = io.WriteString(w, sseTextAnswer("The proposal needs correction."))
				}
			}))
			defer f.server.Close()
			env := newCreatorTestEnvWithFixture(t, f)
			ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
			defer cancel()
			base, err := env.works.SaveManual(ctx, work.SaveManualInput{
				WorkID: env.workID, BaseRevisionID: env.baseRev.ID, RequestID: "second-character",
				Operations: []work.Operation{{Op: work.OpUpsertCharacter, ID: "private-second-character", Character: &work.Character{Name: "Private character", Persona: "Private persona"}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var summary string
			env.svc, err = NewCreatorService(env.rt, env.works, env.store, testCreatorCatalog(t), WithCreatorDiagnostics(func(line string) { summary = line }))
			if err != nil {
				t.Fatal(err)
			}
			out, err := env.svc.SendMessage(ctx, CreatorMessageRequest{SessionID: "investigate", RequestID: "investigate-request", WorkID: env.workID, BaseRevisionID: base.ID, Input: "Synthetic step accounting, not a real provider response."})
			var ref domain.RunRef
			if correctiveCall {
				var ce *CreatorError
				if !errors.As(err, &ce) || ce.Code != "model_failed" {
					t.Fatalf("corrective call outcome=%v error=%v", out, err)
				}
				ref = ce.RunRef
			} else {
				if err != nil || out == nil || out.Kind != CreatorOutcomeNoValidCandidate {
					t.Fatalf("stop outcome=%v error=%v", out, err)
				}
				ref = out.Ref
			}
			snapshot, e := env.rt.GetRun(ctx, ref)
			if e != nil {
				t.Fatal(e)
			}
			if len(snapshot.Steps) != 32 || f.count() != 7 {
				t.Fatalf("steps=%d model=%d", len(snapshot.Steps), f.count())
			}
			m, tl := 0, 0
			for _, s := range snapshot.Steps {
				if s.Kind == domain.StepKindModel {
					m++
				} else {
					tl++
				}
			}
			if m != 7 || tl != 25 || snapshot.Steps[30].Failure == nil || snapshot.Steps[31].Failure != nil {
				t.Fatalf("unexpected step classification")
			}
			last := snapshot.Transcript[len(snapshot.Transcript)-1]
			if correctiveCall {
				if snapshot.Status != domain.RunStatusFailed || snapshot.Failure == nil || snapshot.Failure.Code != domain.ErrorLimitExceeded || last.Role != domain.MessageRoleAssistant || len(last.ToolCalls) != 1 {
					t.Fatalf("unexecuted correction not represented at terminal boundary")
				}
			} else if snapshot.Status != domain.RunStatusCompleted || len(last.ToolCalls) != 0 {
				t.Fatalf("final stop did not complete at exact budget")
			}
			var req wireRequest
			if e := json.Unmarshal(f.body(6), &req); e != nil {
				t.Fatal(e)
			}
			if !strings.Contains(req.lastUserText(), base.ID) || strings.Count(req.lastUserText(), "[Host data") != 1 {
				t.Fatal("pinned base not preserved")
			}
			cursor := 0
			for cursor < len(req.Messages) && req.Messages[cursor].Role != "assistant" {
				cursor++
			}
			for round, group := range groups {
				if cursor >= len(req.Messages) {
					t.Fatal("missing assistant batch")
				}
				ass := req.Messages[cursor]
				cursor++
				if ass.Role != "assistant" || len(ass.ToolCalls) != len(group) {
					t.Fatalf("batch %d got role %s, %d calls", round, ass.Role, len(ass.ToolCalls))
				}
				for i, c := range group {
					if cursor >= len(req.Messages) {
						t.Fatal("missing result")
					}
					m := req.Messages[cursor]
					cursor++
					if ass.ToolCalls[i].Function.Name != c.name || m.Role != "tool" || m.ToolCallID != ass.ToolCalls[i].ID {
						t.Fatal("tool group order/correlation not preserved")
					}
				}
			}
			if cursor != len(req.Messages) || !req.hasToolResultSinceLastUser("proposal rejected (candidate)") || !req.hasToolResultSinceLastUser("invalid_element at pages.private-second-page.layout.characterId") {
				t.Fatal("candidate feedback not delivered to final model invocation")
			}
			lastModel := "text_completed"
			if correctiveCall {
				lastModel = "tool_unexecuted_at_budget"
			}
			for _, want := range []string{
				"steps=32/32",
				"last_model=" + lastModel,
				"6:read_resource:succeeded:kind=page:scope=false:filter=false:total=1:cut=false:repeat_lookup",
				"31:propose_changes:failed:tool_error:candidate_validation:ops=5.upsert_page+upsert_action+upsert_action+upsert_element+upsert_element:validation=invalid_element.chat_character.opening_character_mismatch",
			} {
				if !strings.Contains(summary, want) {
					t.Fatalf("summary %q missing %q", summary, want)
				}
			}
			for _, value := range []string{"private-second-page", "private-second-character", "Private title", "Private persona", base.ID, "go-to-second"} {
				if strings.Contains(summary, value) {
					t.Fatalf("private value leaked: %s", value)
				}
			}
			t.Logf("seven provider requests, thirty-two steps, complete ordered groups, corrected request=%t terminal=%s", correctiveCall, snapshot.Status)
		})
	}
}
