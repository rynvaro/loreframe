package agent

import (
	"fmt"
	"sort"
	"strings"

	"github.com/rynvaro/loreframe/internal/work"
)

// MatchedEntry is one worldbook entry that matched the current
// turn: its stable ID and the authored content to inject. Only
// matched entries are ever injected; a later miss is evidence of
// absence in the current injected block, not of model amnesia.
type MatchedEntry struct {
	ID      string
	Content string
}

// MatchReason records why one worldbook entry matched or missed
// this turn. Reasons are stable fixed strings, never author or
// player content: "matched", "disabled", "no keyword match" and
// "state predicate false".
type MatchReason struct {
	ID      string
	Matched bool
	Reason  string
}

// MatchWorldbook runs the deterministic matcher (D6 section 5): an
// entry matches when it is enabled AND at least one nonempty
// case-insensitive literal keyword occurs in the current raw input
// AND all declared typed state predicates hold. An absent state
// condition is true. Matched entries and reasons are sorted by
// stable entry ID, so the result is independent of map iteration
// order. Matching reads only the raw admitted input and the
// immutable snapshot values; it never matches injected context or
// prior history.
//
// A state predicate that cannot be evaluated (undeclared variable,
// missing value, wrong type) is an error, not a miss: the context
// cannot be authoritatively determined, so the turn must fail
// explicitly rather than proceed with silently dropped knowledge.
// Keywords match literally: they are not regular expressions and
// are never trimmed.
func MatchWorldbook(def *work.WorkDefinition, input string, values map[string]any) ([]MatchedEntry, []MatchReason, error) {
	if def == nil {
		return nil, nil, fmt.Errorf("agent: worldbook matching requires a work definition")
	}
	ids := make([]string, 0, len(def.Worldbook))
	for id := range def.Worldbook {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	lowered := strings.ToLower(input)
	matched := make([]MatchedEntry, 0, len(ids))
	reasons := make([]MatchReason, 0, len(ids))
	for _, id := range ids {
		entry := def.Worldbook[id]
		reason := MatchReason{ID: id}
		switch {
		case !entry.Enabled:
			reason.Reason = "disabled"
		case !hasKeyword(lowered, entry.Keywords):
			reason.Reason = "no keyword match"
		default:
			ok, err := work.Evaluate(entry.When, def.Variables, values)
			if err != nil {
				return nil, nil, fmt.Errorf("agent: worldbook entry %q: %w", id, err)
			}
			if !ok {
				reason.Reason = "state predicate false"
			} else {
				reason.Matched = true
				reason.Reason = "matched"
				matched = append(matched, MatchedEntry{ID: id, Content: entry.Content})
			}
		}
		reasons = append(reasons, reason)
	}
	return matched, reasons, nil
}

// hasKeyword reports whether at least one nonempty keyword occurs
// literally (case-insensitively) in the lowered input. An empty
// keyword never matches, and an entry with no keywords never
// matches.
func hasKeyword(loweredInput string, keywords []string) bool {
	for _, keyword := range keywords {
		if keyword == "" {
			continue
		}
		if strings.Contains(loweredInput, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}
