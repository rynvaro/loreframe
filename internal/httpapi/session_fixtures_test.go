package httpapi

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/player"
)

// TestSessionFixtures covers finding 4 at the byte level: one
// canonical success response, one canonical error envelope and one
// canonical feed page, pinned in testdata for T12/T13 (D7 section
// 7 requires small canonical session success/error/feed fixtures).
// IDs are random, so the live response is normalized to the
// fixtures' fixed placeholders before comparison; nothing else is
// normalized, so any wire change fails the test.
func TestSessionFixtures(t *testing.T) {
	ts := newSessionTestServer(t, sessionServerOptions{})
	w, r2 := ts.mustCreateRichWork(t, "fx-sess", "Session Fixtures")
	play := ts.mustCreatePlaySession(t, "fx-play-1", w, r2)
	creator := ts.mustCreateCreatorSession(t, w, "fx-creator-1")

	normalize := func(body []byte, ids ...string) string {
		got := string(body)
		for _, id := range ids {
			if id == "" {
				continue
			}
			got = strings.ReplaceAll(got, id, "id_00000000000000000000000000000000")
		}
		return got
	}
	compare := func(t *testing.T, name, got string) {
		t.Helper()
		want, err := os.ReadFile(filepath.Join("testdata", name+".json"))
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		if got != string(want) {
			t.Errorf("response bytes differ from fixture %s:\n got: %s\nwant: %s", name+".json", got, want)
		}
	}

	t.Run("session-success", func(t *testing.T) {
		status, data, _ := ts.do(t, http.MethodPost, "/api/play-sessions/"+play.SessionID+"/messages",
			`{"requestId":"fx-msg-1","expectedStateSequence":0,"input":"hello"}`, nil)
		if status != http.StatusOK {
			t.Fatalf("play message: status = %d, body = %s", status, data)
		}
		var out playMessageResponse
		decodeJSON(t, data, &out)
		compare(t, "session-success", normalize(data, out.RunID))
	})

	t.Run("session-error", func(t *testing.T) {
		status, data, _ := ts.do(t, http.MethodPost, "/api/creator-sessions/"+creator.SessionID+"/messages",
			`{"requestId":"fx-creator-msg-1","baseRevisionId":"`+r2+`","input":"creator propose bad"}`, nil)
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("creator message: status = %d, body = %s", status, data)
		}
		var out errorEnvelope
		decodeJSON(t, data, &out)
		ref, _ := out.Error.Context["runRef"].(map[string]any)
		var ids []string
		if ref != nil {
			ids = append(ids, strVal(ref["sessionId"]), strVal(ref["runId"]))
		}
		compare(t, "session-error", normalize(data, ids...))
	})

	t.Run("session-feed", func(t *testing.T) {
		status, data, _ := ts.do(t, http.MethodGet, "/api/play-sessions/"+play.SessionID+"/feed?limit=50", nil, nil)
		if status != http.StatusOK {
			t.Fatalf("feed: status = %d, body = %s", status, data)
		}
		var page player.FeedPage
		decodeJSON(t, data, &page)
		var ids []string
		for _, e := range page.Entries {
			ids = append(ids, e.RunID, e.MessageID)
		}
		compare(t, "session-feed", normalize(data, ids...))
	})
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}
