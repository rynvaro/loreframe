package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

func TestCreatorWorldbookCandidateDiagnostics(t *testing.T) {
	const entryID = "private-worldbook-entry"
	const keyword = "private-keyword"
	const content = "Private story content"
	entry := func(keywords []string, text string) work.Operation {
		return work.Operation{Op: work.OpUpsertWorldbookEntry, ID: entryID,
			Entry: &work.WorldbookEntry{Enabled: true, Keywords: keywords, Content: text}}
	}
	manyKeywords := make([]string, work.MaxKeywordsPerEntry+1)
	for i := range manyKeywords {
		manyKeywords[i] = keyword
	}
	for _, tc := range []struct {
		name       string
		operation  work.Operation
		validation string
	}{
		{"empty keywords", entry([]string{}, content), "worldbook_keywords.empty_list"},
		{"empty content", entry([]string{keyword}, ""), "worldbook_content.empty"},
		{"both empty", entry([]string{}, ""), "worldbook_keywords.empty_list:validation=invalid_input.worldbook_content.empty"},
		{"too many keywords", entry(manyKeywords, content), "worldbook_keywords"},
		{"content too long", entry([]string{keyword}, strings.Repeat(content, work.MaxTextLength/len(content)+1)), "worldbook_content"},
		{"unrelated validation", work.Operation{Op: work.OpSetTitle, Title: strings.Repeat("x", work.MaxNameLength+1)}, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := json.Marshal(struct {
				Operations []work.Operation `json:"operations"`
			}{[]work.Operation{tc.operation}})
			if err != nil {
				t.Fatal(err)
			}
			f := &fixtureServer{}
			f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				f.mu.Lock()
				n := f.requests
				f.requests++
				f.sent = append(f.sent, raw)
				f.mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 0 {
					_, _ = io.WriteString(w, sseToolCallAnswer("candidate", ToolProposeChanges, string(args)))
					return
				}
				_, _ = io.WriteString(w, sseTextAnswer("The proposal needs correction."))
			}))
			defer f.server.Close()

			env := newCreatorTestEnvWithFixture(t, f)
			var summary string
			env.svc, err = NewCreatorService(env.rt, env.works, env.store, testCreatorCatalog(t), WithCreatorDiagnostics(func(line string) { summary = line }))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
			defer cancel()
			out, err := env.svc.SendMessage(ctx, CreatorMessageRequest{
				SessionID: "worldbook-diagnostic", RequestID: "worldbook-request",
				WorkID: env.workID, BaseRevisionID: env.baseRev.ID, Input: "Synthetic invalid operation.",
			})
			if err != nil || out == nil || out.Kind != CreatorOutcomeNoValidCandidate {
				t.Fatalf("outcome=%v error=%v", out, err)
			}
			want := "2:propose_changes:failed:tool_error:candidate_validation:ops=1." +
				string(tc.operation.Op) + ":validation=invalid_input." + tc.validation
			if !strings.Contains(summary, want+",") {
				t.Fatalf("diagnostic missing exact category %q: %s", want, summary)
			}
			for _, private := range []string{entryID, keyword, content, "must be a nonempty list", "must not be empty", "character limit", "keywords exceed the limit"} {
				if strings.Contains(summary, private) {
					t.Fatalf("diagnostic leaked %q", private)
				}
			}
		})
	}
}
