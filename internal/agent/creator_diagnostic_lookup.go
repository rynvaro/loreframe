package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/loreframe/internal/work"
)

// This key is used only in memory for the current summary. Scope is
// effective only for elements; list filters use the executor's exact
// case folding (without stripping whitespace), while read IDs are exact.
type creatorLookupKey struct {
	tool, kind, scope, filter, target string
}

type creatorLookupDiagnostic struct {
	kind          string
	scope, filter bool
	total         *int
	truncated     *bool
}

func lookupDiagnostic(call domain.ToolCall, result *domain.ToolResult) (creatorLookupKey, creatorLookupDiagnostic, bool) {
	d := creatorLookupDiagnostic{kind: "unknown"}
	k := creatorLookupKey{tool: call.Name}
	switch call.Name {
	case ToolListResources:
		var args creatorListArgs
		if decodeToolArgs(call, &args) != nil || !creatorKnownKind(args.Kind) ||
			len(args.Filter) > MaxCreatorFilterLength || (args.Kind == "element" && args.PageID == "") {
			return k, d, false
		}
		d.kind, d.scope, d.filter = args.Kind, args.PageID != "", args.Filter != ""
		k.kind, k.filter = args.Kind, strings.ToLower(args.Filter)
		if args.Kind == "element" {
			k.scope = args.PageID
		}
		if result != nil && result.Failure == nil && len(result.Text) <= MaxCreatorToolResultBytes {
			var metadata struct {
				Total     *int  `json:"total"`
				Truncated *bool `json:"truncated"`
			}
			if json.Unmarshal([]byte(result.Text), &metadata) == nil && metadata.Total != nil && *metadata.Total >= 0 {
				d.total, d.truncated = metadata.Total, metadata.Truncated
			}
		}
	case ToolReadResource:
		var args creatorReadArgs
		if decodeToolArgs(call, &args) != nil || !creatorKnownKind(args.Kind) ||
			!work.ValidID(args.ID) || (args.Kind == "element" && args.ParentPageID == "") {
			return k, d, false
		}
		d.kind, d.scope = args.Kind, args.ParentPageID != ""
		k.kind, k.target = args.Kind, args.ID
		if args.Kind == "element" {
			k.scope = args.ParentPageID
		}
		if result != nil && result.Failure == nil {
			one, notTruncated := 1, false
			d.total, d.truncated = &one, &notTruncated
		}
	default:
		return k, d, false
	}
	return k, d, true
}

func (d creatorLookupDiagnostic) format(b *strings.Builder) {
	fmt.Fprintf(b, ":kind=%s:scope=%t:filter=%t", d.kind, d.scope, d.filter)
	if d.total == nil {
		b.WriteString(":total=unknown")
	} else {
		fmt.Fprintf(b, ":total=%d", *d.total)
	}
	if d.truncated == nil {
		b.WriteString(":cut=unknown")
	} else {
		fmt.Fprintf(b, ":cut=%t", *d.truncated)
	}
}
