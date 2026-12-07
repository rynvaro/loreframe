package agent

import (
	"strings"
	"testing"

	"github.com/rynvaro/loreframe/internal/work"
)

func assertWireLanguageGuidance(t *testing.T, messages []wireMessage, phrases ...string) {
	t.Helper()
	var system strings.Builder
	for _, m := range messages {
		if m.Role == "system" {
			system.WriteString(m.Content)
			system.WriteByte('\n')
		}
	}
	for _, phrase := range phrases {
		if !strings.Contains(system.String(), phrase) {
			t.Errorf("provider system instructions missing %q", phrase)
		}
	}
}

func assertWireToolGuidance(t *testing.T, tools []wireToolDef, name string, phrases ...string) {
	t.Helper()
	for _, tool := range tools {
		if tool.Function.Name != name {
			continue
		}
		for _, phrase := range phrases {
			if !strings.Contains(string(tool.Function.Parameters), phrase) {
				t.Errorf("provider schema for %s missing %q", name, phrase)
			}
		}
		return
	}
	t.Errorf("provider did not receive tool %q", name)
}

func TestWorldbookMatchesActualPlayerTermsWithoutTranslation(t *testing.T) {
	def := &work.WorkDefinition{Worldbook: map[string]work.WorldbookEntry{
		"pier": {Enabled: true, Keywords: []string{"旧码头"}, Content: "退潮时有一扇门。"},
	}}
	for _, tc := range []struct {
		input string
		want  int
	}{
		{"我们去旧码头看看。", 1},
		{"Let's visit the old pier.", 0},
	} {
		got, _, err := MatchWorldbook(def, tc.input, nil)
		if err != nil || len(got) != tc.want {
			t.Errorf("MatchWorldbook(%q) = %v, %v; want %d matches", tc.input, got, err, tc.want)
		}
	}
}
