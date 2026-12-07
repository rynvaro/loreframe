package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/agent"
)

func creatorActivityRows(t *testing.T, body []byte) []agent.CreatorActivityEvent {
	t.Helper()
	var rows []agent.CreatorActivityEvent
	for _, frame := range strings.Split(string(body), "\n\n") {
		if !strings.Contains("\n"+frame+"\n", "\nevent: activity\n") {
			continue
		}
		for _, line := range strings.Split(frame, "\n") {
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			var row agent.CreatorActivityEvent
			if err := json.Unmarshal([]byte(data), &row); err != nil {
				t.Fatal(err)
			}
			rows = append(rows, row)
		}
	}
	return rows
}

func TestCreatorActivityScopedCursorAndReadOnlyReplay(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, rev := ts.mustCreateRichWork(t, "activity-work", "Activity")
	sess := ts.mustCreateCreatorSession(t, w, "activity-session")
	path := "/api/creator-sessions/" + sess.SessionID
	url := path + "/activity?requestId=activity-message"
	post := map[string]any{"requestId": "activity-message", "baseRevisionId": rev, "input": "creator propose private input"}
	if status, body, _ := ts.do(t, http.MethodPost, path+"/messages", post, nil); status != 200 {
		t.Fatalf("message: %d %s", status, body)
	}
	status, body, hdr := ts.do(t, http.MethodGet, url, nil, nil)
	if status != 200 || hdr.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %v %s", status, hdr, body)
	}
	rows := creatorActivityRows(t, body)
	want := []string{"turn.started", "model.started", "model.completed", "tool.started", "tool.completed", "model.started", "model.completed", "proposal.saved"}
	var kinds []string
	for i, row := range rows {
		kinds = append(kinds, row.Kind)
		if row.Sequence != i+1 || (strings.HasPrefix(row.Kind, "tool.") && row.Tool != "propose_changes") {
			t.Fatalf("unexpected event: %+v", row)
		}
	}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("event kinds: %v; want %v", kinds, want)
	}
	for _, private := range []string{"private input", "call_1", "New Title", "Proposed.", "set_title", "candidateId"} {
		if strings.Contains(string(body), private) {
			t.Errorf("activity leaked %q: %s", private, body)
		}
	}
	n := ts.provider.count()
	status, body, _ = ts.do(t, http.MethodGet, url, nil, map[string]string{"Last-Event-ID": "4"})
	if status != 200 || !reflect.DeepEqual(creatorActivityRows(t, body), rows[4:]) {
		t.Fatalf("cursor did not replay only the remaining events: %d %s", status, body)
	}
	if status, _, _ := ts.do(t, http.MethodGet, url, nil, map[string]string{"Last-Event-ID": strconv.Itoa(len(rows))}); status != 204 {
		t.Fatalf("consumed stream did not end with 204: %d", status)
	}
	if status, _, _ := ts.do(t, http.MethodGet, url, nil, map[string]string{"Origin": "http://example.org"}); status != 403 {
		t.Fatalf("cross-origin stream: %d", status)
	}
	if status, _, _ := ts.do(t, http.MethodGet, "/api/creator-sessions/missing/activity?requestId=activity-message", nil, nil); status != 404 {
		t.Fatalf("nonexistent session stream: %d", status)
	}
	status, _, _ = ts.do(t, http.MethodPost, path+"/messages", post, nil)
	if status != 200 || ts.provider.count() != n {
		t.Fatalf("watch/replay changed model calls: %d, calls %d -> %d", status, n, ts.provider.count())
	}
	post["requestId"] = "activity-next"
	post["input"] = "ordinary follow-up"
	if status, data, _ := ts.do(t, http.MethodPost, path+"/messages", post, nil); status != 200 {
		t.Fatalf("replacement POST: %d %s", status, data)
	}
	status, body, _ = ts.do(t, http.MethodGet, url, nil, map[string]string{"Last-Event-ID": "4"})
	if status != 204 || len(body) != 0 {
		t.Fatalf("superseded cursor should stop immediately without replacement events: %d %s", status, body)
	}
}

func TestCreatorActivityCanDisconnectWhileModelIsRunning(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	paused, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	ts.provider.mu.Lock()
	ts.provider.pause, ts.provider.release = paused, release
	ts.provider.mu.Unlock()
	w, rev := ts.mustCreateRichWork(t, "activity-live", "Live Activity")
	sess := ts.mustCreateCreatorSession(t, w, "activity-live-session")
	path := "/api/creator-sessions/" + sess.SessionID
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.live.URL+path+"/activity?requestId=activity-live-message", nil)
	stream, err := ts.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	msg, err := json.Marshal(map[string]string{"requestId": "activity-live-message", "baseRevisionId": rev, "input": "pause activity fixture"})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan int, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.live.URL+path+"/messages", strings.NewReader(string(msg)))
		req.Header.Set("Content-Type", "application/json")
		out, err := ts.client.Do(req)
		if err != nil {
			result <- 0
			return
		}
		out.Body.Close()
		result <- out.StatusCode
	}()
	select {
	case <-paused:
	case <-ctx.Done():
		t.Fatal("model did not start")
	}
	scan := bufio.NewScanner(stream.Body)
	var observed bool
	for scan.Scan() {
		if strings.Contains(scan.Text(), `"kind":"model.started"`) {
			observed = true
			break
		}
	}
	if !observed {
		t.Fatalf("no live model activity before provider completed: %v", scan.Err())
	}
	stream.Body.Close()
	resume()
	select {
	case status := <-result:
		if status != 200 || ts.provider.count() != 1 {
			t.Fatalf("disconnect changed POST outcome or count: %d calls=%d", status, ts.provider.count())
		}
	case <-ctx.Done():
		t.Fatal("original POST did not finish")
	}
}
