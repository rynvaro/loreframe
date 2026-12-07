package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/work"
)

func rememberDiagnosticCall[K comparable](seen map[K]int, key K, step int) int {
	if first := seen[key]; first > 0 {
		return first
	}
	seen[key] = step
	return 0
}

// Search identity exists only while building one report. In particular,
// query text, facet values and opaque cursors must not appear in logs.
type creatorSearchDiagnosticKey struct {
	query, role, category, style, cursor string
	limit                                int
}

type creatorSearchDiagnostic struct {
	query, category, style, cursor bool
	role                           string
	limit                          int
	returned                       *int
	more                           bool
}

func searchDiagnostic(call domain.ToolCall, result *domain.ToolResult) (creatorSearchDiagnosticKey, creatorSearchDiagnostic, bool) {
	var args creatorSearchArgs
	if decodeToolArgs(call, &args) != nil {
		return creatorSearchDiagnosticKey{}, creatorSearchDiagnostic{}, false
	}
	limit := defaultCatalogResults
	if args.Limit != nil {
		limit = *args.Limit
	}
	role := args.Role
	switch role {
	case "":
		role = "any"
	case "background", "object", "avatar":
	default:
		return creatorSearchDiagnosticKey{}, creatorSearchDiagnostic{}, false
	}
	if limit < 1 || limit > maxCatalogResults {
		return creatorSearchDiagnosticKey{}, creatorSearchDiagnostic{}, false
	}
	q := strings.TrimSpace(args.Query)
	key := creatorSearchDiagnosticKey{query: q, role: args.Role, category: args.Category, style: args.Style, cursor: args.Cursor, limit: limit}
	d := creatorSearchDiagnostic{query: q != "", role: role, category: args.Category != "", style: args.Style != "", cursor: args.Cursor != "", limit: limit}
	if result != nil && result.Failure == nil && len(result.Text) <= MaxCreatorToolResultBytes {
		var page struct {
			Items      []json.RawMessage `json:"items"`
			NextCursor string            `json:"nextCursor"`
		}
		if json.Unmarshal([]byte(result.Text), &page) == nil && page.Items != nil {
			n := len(page.Items)
			d.returned, d.more = &n, page.NextCursor != ""
		}
	}
	return key, d, true
}

func (d creatorSearchDiagnostic) format(b *strings.Builder) {
	fmt.Fprintf(b, ":query_set=%t:role=%s:category_set=%t:style_set=%t:cursor_set=%t:limit=%d", d.query, d.role, d.category, d.style, d.cursor, d.limit)
	if d.returned == nil {
		b.WriteString(":returned=unknown:has_more=unknown")
	} else {
		fmt.Fprintf(b, ":returned=%d:has_more=%t", *d.returned, d.more)
	}
}

// Compare compacted JSON exactly, ignoring only insignificant whitespace.
// This detects identical retries without storing a hash in the output.
func proposalArgumentIdentity(call domain.ToolCall) (string, bool) {
	if len(call.Arguments) > work.MaxOperationBatchBytes {
		return "", false
	}
	var normalized bytes.Buffer
	if json.Compact(&normalized, []byte(call.Arguments)) != nil {
		return "", false
	}
	return normalized.String(), true
}

func creatorStepDiagnosticLine(runID string, step domain.Step, name string, failure *domain.RunError, rejection, tags string,
	repeatOf, queryRef, modelOrdinal int, modelMessage domain.Message, result *domain.ToolResult, searchQuery *string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CREATOR_DIAG_STEP run=%s step=%d kind=%s status=%s code=%s",
		runID, step.Ordinal, name, step.Status, creatorDiagnosticCode(failure))
	if !step.StartedAt.IsZero() && !step.EndedAt.IsZero() && !step.EndedAt.Before(step.StartedAt) {
		fmt.Fprintf(&b, " elapsed_ms=%.3f", float64(step.EndedAt.Sub(step.StartedAt).Nanoseconds())/1e6)
	} else {
		b.WriteString(" elapsed_ms=unknown")
	}
	if modelOrdinal > 0 {
		fmt.Fprintf(&b, " model_step=%d", modelOrdinal)
	}
	if step.Kind == domain.StepKindModel {
		if modelMessage.Role == domain.MessageRoleAssistant {
			fmt.Fprintf(&b, " tool_calls=%d text_bytes=%d", len(modelMessage.ToolCalls), len(modelMessage.Text))
		} else {
			b.WriteString(" tool_calls=unknown text_bytes=unknown")
		}
	}
	if result != nil && result.Failure == nil {
		fmt.Fprintf(&b, " result_bytes=%d", len(result.Text))
	}
	if rejection != "" {
		fmt.Fprintf(&b, " rejection=%s", rejection)
	}
	b.WriteString(strings.ReplaceAll(tags, ":", " "))
	if queryRef > 0 {
		fmt.Fprintf(&b, " query_ref=%d", queryRef)
	}
	if searchQuery != nil {
		const maxQueryLogBytes = 192
		b.WriteString(" q=" + strconv.Quote(truncateUTF8(*searchQuery, maxQueryLogBytes)))
		if len(*searchQuery) > maxQueryLogBytes {
			b.WriteString(" q_truncated=true")
		}
	}
	if repeatOf > 0 {
		fmt.Fprintf(&b, " repeat_of=%d", repeatOf)
	}
	return b.String()
}
