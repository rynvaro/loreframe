package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/agent"
)

// TestPlayTracesPagination covers finding 5: the trace route
// returns bounded pages with a cursor, never the whole retained
// set at once. Five near-cap request bodies cannot fit one 1 MiB
// page, so the byte budget bounds the page even without a limit.
func TestPlayTracesPagination(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{debugTrace: true})
	w, r2 := ts.mustCreateRichWork(t, "fx-tr", "Trace Pagination")
	play := ts.mustCreatePlaySession(t, "fx-tr-1", w, r2)

	body := []byte(`{"p":"` + strings.Repeat("a", 256*1024-9) + `"}`)
	if len(body) >= 256*1024 {
		t.Fatalf("seed body = %d bytes, want under the 256 KiB trace cap", len(body))
	}
	for i := 0; i < 5; i++ {
		ts.server.traces.Record(play.DialogueSessionID, agent.ContextTrace{
			SessionID: play.DialogueSessionID, RunID: fmt.Sprintf("run-%d", i),
			Invocation: 1, CapturedAt: time.Now(), StatusCode: 200, RequestBody: body,
		})
	}

	// limit=2 pages: 2, 2, 1, with the cursor advancing and the
	// full set retrievable exactly once across pages. Every page
	// must fit the HTTP cap, and each returned body must be
	// byte-identical to the seeded body.
	seen := map[string]int{}
	cursor := ""
	pages := 0
	for {
		status, data, _ := ts.do(t, http.MethodGet, "/api/play-sessions/"+play.SessionID+"/traces?limit=2&cursor="+cursor, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("traces: status = %d, body = %s", status, data)
		}
		var out traceResponse
		decodeJSON(t, data, &out)
		if len(data) > MaxHTTPResponseBytes {
			t.Fatalf("traces page = %d bytes, want at most the %d HTTP cap", len(data), MaxHTTPResponseBytes)
		}
		for _, rt := range out.Requests {
			seen[rt.RunID]++
			if string(rt.RequestBody) != string(body) {
				t.Fatalf("request %s body differs from the seeded body", rt.RunID)
			}
		}
		pages++
		if out.NextCursor == "" {
			break
		}
		cursor = out.NextCursor
		if pages > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if pages != 3 {
		t.Fatalf("pages = %d, want 3", pages)
	}
	if len(seen) != 5 {
		t.Fatalf("seen = %v, want all 5 seeded requests exactly once", seen)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("request %s seen %d times, want 1", id, n)
		}
	}

	// Without a limit the byte budget still bounds the page:
	// five 256 KiB bodies cannot fit one 1 MiB page.
	status, data, _ := ts.do(t, http.MethodGet, "/api/play-sessions/"+play.SessionID+"/traces", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("traces: status = %d, body = %s", status, data)
	}
	var out traceResponse
	decodeJSON(t, data, &out)
	if len(out.Requests) >= 5 {
		t.Fatalf("unlimited traces = %d requests, want fewer than 5 (byte budget)", len(out.Requests))
	}
	if out.NextCursor == "" {
		t.Fatalf("unlimited traces nextCursor is empty, want a cursor to the rest")
	}
	if len(data) > MaxHTTPResponseBytes {
		t.Fatalf("traces page = %d bytes, want at most the %d HTTP cap", len(data), MaxHTTPResponseBytes)
	}
}

// With debug tracing off, request bodies are never exposed: the
// attempt is still listed, but marked unavailable with no body.
func TestPlayTracesDebugOffHidesBodies(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, r2 := ts.mustCreateRichWork(t, "fx-tr-off", "Trace Off")
	play := ts.mustCreatePlaySession(t, "fx-tr-off-1", w, r2)
	ts.server.traces.Record(play.DialogueSessionID, agent.ContextTrace{
		SessionID: play.DialogueSessionID, RunID: "run-0",
		Invocation: 1, CapturedAt: time.Now(), StatusCode: 200,
		RequestBody: []byte(`{"p":"secret-body"}`),
	})
	status, data, _ := ts.do(t, http.MethodGet, "/api/play-sessions/"+play.SessionID+"/traces", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("traces: status = %d, body = %s", status, data)
	}
	var out traceResponse
	decodeJSON(t, data, &out)
	if len(out.Requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(out.Requests))
	}
	if out.Requests[0].RequestBody != nil || !out.Requests[0].Unavailable {
		t.Fatalf("request = %+v, want the body hidden and unavailable", out.Requests[0])
	}
	if strings.Contains(string(data), "secret-body") {
		t.Fatalf("traces body leaks the request body: %s", data)
	}
}
