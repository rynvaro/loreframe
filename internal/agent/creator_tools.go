package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/tool"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/work"
)

// Creator tool names. An ordinary Creator Run is read/propose only: no apply, approve or commit tool exists, so the creator can only
// propose; approval and persistence stay host-owned.
const (
	// ToolListResources enumerates stable resource IDs and summaries
	// of the pinned base.
	ToolListResources = "list_resources"
	// ToolReadResource returns one bounded typed resource definition
	// of the pinned base.
	ToolReadResource = "read_resource"
	// ToolProposeChanges validates a typed operation batch against
	// the pinned base and stages the resulting candidate.
	ToolProposeChanges = "propose_changes"
	ToolSearchAssets   = "search_assets"
)

// creatorToolNames is the ordered set of creator tools, in registration
// order. The creator agent's allowed-tools list is exactly this set.
var creatorToolNames = []string{ToolListResources, ToolReadResource, ToolProposeChanges, ToolSearchAssets}

// Creator tool bounds (implementation choices, kept small so a Run
// cannot accumulate an unbounded derived request or result):
const (
	// MaxCreatorListResults caps the entries one list_resources call
	// returns. The result reports the total and whether it truncated,
	// so truncation is explicit, never silent.
	MaxCreatorListResults = 50
	// MaxCreatorToolResultBytes caps one tool result's serialized
	// JSON. A resource larger than this is rejected, not returned
	// partially.
	MaxCreatorToolResultBytes = 64 * 1024
	// MaxDiffSummaryResources caps the per-resource rows in a
	// propose_changes result; the change counts are always complete.
	MaxDiffSummaryResources = 20
	// MaxCreatorDiagnosticDetails caps the validation details listed
	// in one PublicError rejection.
	MaxCreatorDiagnosticDetails = 5
	// MaxCreatorFilterLength caps a list_resources substring filter.
	MaxCreatorFilterLength = 256
	// MaxCreatorPublicMessageBytes caps one PublicError message, well
	// inside Axiom's 4096-byte bound.
	MaxCreatorPublicMessageBytes = 4000
)

// creatorResourceKinds is the full set of kinds list_resources and
// read_resource accept, in the order they are documented to the model.
var creatorResourceKinds = []string{
	"character", "page", "element", "action", "variable",
	"worldbook_entry", "asset", "catalog_asset",
}

// Tool schemas (Axiom subset only: type, properties, required,
// additionalProperties, items, enum, description). Nested operation
// payloads are declared as bare objects: Axiom validates the generic
// arguments, and Loreframe's strict DecodeOperations enforces the
// per-operation field requirements before anything is applied (D6 §2).
var (
	listResourcesSchema = []byte(`{
		"type": "object",
		"description": "List stable IDs and short summaries of the resources in the pinned base revision. Use it to discover what can be read or changed before proposing.",
		"properties": {
			"kind": {"type": "string", "enum": ["character", "page", "element", "action", "variable", "worldbook_entry", "asset", "catalog_asset"], "description": "Resource kind to enumerate. element requires pageId; asset lists bounded work-local references; use search_assets for catalog discovery."},
			"pageId": {"type": "string", "description": "Required when kind is element: the page whose elements to list."},
			"filter": {"type": "string", "description": "Optional case-insensitive substring filter over IDs and resource summaries. Use known names or IDs as written, not translations. An empty or truncated result does not prove absence. After an empty filtered result, consider a bounded unfiltered lookup in the same scope; for a truncated result, consider a more specific filter or read_resource if the ID is known."}
		},
		"required": ["kind"],
		"additionalProperties": false
	}`)

	readResourceSchema = []byte(`{
		"type": "object",
		"description": "Read one bounded typed resource definition from the pinned base revision. Returns the resource as JSON; asset entries include approved catalog metadata (kind, size, description, anchors) without filesystem paths.",
		"properties": {
			"kind": {"type": "string", "enum": ["character", "page", "element", "action", "variable", "worldbook_entry", "asset", "catalog_asset"], "description": "Resource kind to read."},
			"id": {"type": "string", "description": "Stable ID of the resource. For asset this is the work-local asset key; for catalog_asset it is the catalog ID."},
			"parentPageId": {"type": "string", "description": "Required when kind is element: the page that owns the element."}
		},
		"required": ["kind", "id"],
		"additionalProperties": false
	}`)

	proposeChangesSchema = []byte(`{
		"type": "object",
		"description": "Validate an operation batch against the pinned base revision and stage the resulting candidate for host review. Each call replaces the previously staged candidate; a failed attempt leaves nothing staged, so only the last attempt's candidate can be persisted when that attempt succeeded. This never applies, approves or commits anything.",
		"properties": {
			"operations": {
				"type": "array",
				"description": "Operations to apply in order to a copy of the pinned base. At most 64 operations; the batch must be self-contained and pass full validation against the approved asset catalog. Put the target ID on the operation, not inside the definition, for upsert_character, upsert_variable, upsert_page, upsert_action, upsert_worldbook_entry and upsert_asset. Example for a new character: {\"op\":\"upsert_character\",\"id\":\"brook\",\"character\":{\"name\":\"Brook\",\"persona\":\"A bookseller.\"}}.",
				"items": {
					"type": "object",
					"properties": {
						"op": {"type": "string", "enum": ["set_title", "upsert_character", "set_opening", "set_entry_page", "upsert_variable", "upsert_page", "upsert_element", "remove_element", "upsert_action", "upsert_worldbook_entry", "upsert_asset"], "description": "Operation name."},
						"id": {"type": "string", "description": "Required top-level target ID for upsert_character, upsert_variable, upsert_page, upsert_action, upsert_worldbook_entry and upsert_asset. Use a unique ASCII ID for a new resource or the exact existing ID for an update. Do not include id in remove_element, which uses pageId and elementId."},
						"pageId": {"type": "string", "description": "Required for set_entry_page (target page), upsert_element and remove_element (owning page)."},
						"elementId": {"type": "string", "description": "Element ID for remove_element."},
						"title": {"type": "string", "description": "New work title for set_title."},
						"character": {"type": "object", "description": "Character definition for upsert_character: name and persona, optionally avatarAssetId. The character ID belongs on the operation, not here."},
						"opening": {"type": "object", "description": "Opening scene for set_opening."},
						"page": {"type": "object", "description": "Page header for upsert_page."},
						"element": {"type": "object", "description": "Element definition for upsert_element. A simple chat interaction can use {\"id\":\"greet-button\",\"kind\":\"button\",\"label\":\"Say hello\",\"actionId\":\"greet\"} with pageId on the operation and an upsert_action for greet in the same batch. A notify-only interaction does not need a variable."},
						"action": {
							"type": "object",
							"description": "For upsert_action, the action definition contains only the required ordered, nonempty effects array and optional when condition. The action ID belongs on the operation, not inside action. Example: {\"effects\":[{\"kind\":\"notify\",\"text\":\"Hello!\"}]}.",
							"properties": {
								"effects": {
									"type": "array",
									"items": {
										"type": "object",
										"description": "Use exactly kind plus the fields for that effect: set uses variable and value; navigate uses pageId; notify uses text. Omit fields for other kinds.",
										"properties": {
											"kind": {"type": "string", "enum": ["set", "navigate", "notify"]},
											"variable": {"type": "string", "description": "For set: ID of the declared variable."},
											"value": {"description": "For set: non-null JSON boolean, integer, number, or string matching the variable type."},
											"pageId": {"type": "string", "description": "For navigate: target page ID."},
											"text": {"type": "string", "description": "For notify: text shown to the player."}
										}
									}
								},
								"when": {
									"type": "object",
									"description": "Optional condition, containing an all array of variable equality checks. Omit when for an unconditional action.",
									"properties": {
										"all": {
											"type": "array",
											"items": {
												"type": "object",
												"properties": {
													"variable": {"type": "string", "description": "ID of a declared variable."},
													"equals": {"description": "Non-null JSON value matching the variable type."}
												}
											}
										}
									}
								}
							}
						},
						"variable": {
							"type": "object",
							"description": "For upsert_variable, supply only type and default inside variable. The ID belongs on the operation. Example: {\"op\":\"upsert_variable\",\"id\":\"greeted\",\"variable\":{\"type\":\"boolean\",\"default\":false}}.",
							"properties": {
								"type": {"type": "string", "enum": ["boolean", "integer", "number", "string"]},
								"default": {"description": "Required non-null initial JSON value matching type; do not quote a boolean or number."}
							}
						},
						"entry": {
							"type": "object",
							"description": "For upsert_worldbook_entry. Set enabled to true for newly added lore unless the author asks to disable it. Omit when unless the author specifies a state condition.",
							"required": ["enabled", "keywords", "content"],
							"additionalProperties": false,
							"properties": {
								"enabled": {"type": "boolean", "description": "Whether the player can trigger this entry. Preserve the existing value when updating unrelated fields."},
								"keywords": {"type": "array", "description": "Literal substrings of the player's current message, ignoring case. ` + worldbookKeywordLanguage + ` Preserve the existing keyword array unless the requested change affects it.", "items": {"type": "string"}},
								"content": {"type": "string", "description": "Setting text in the intended story language, supplied to the character on a matching player turn."},
								"when": {"type": "object", "description": "Optional condition with an all array of typed variable equality checks, in the same shape as action.when."}
							}
						},
						"asset": {"type": "object", "description": "Asset reference for upsert_asset."}
					},
					"required": ["op"],
					"additionalProperties": false
				}
			}
		},
		"required": ["operations"],
		"additionalProperties": false
	}`)
)

// creatorToolDefinitions returns the ordinary Creator tool definitions.
// The returned schemas are owned copies; callers must not mutate them.
func creatorToolDefinitions() []domain.ToolDefinition {
	return []domain.ToolDefinition{
		{Name: ToolListResources, Description: "List stable IDs and short summaries of the resources in the pinned base revision.", InputSchema: bytes.Clone(listResourcesSchema)},
		{Name: ToolReadResource, Description: "Read one bounded typed resource definition from the pinned base revision.", InputSchema: bytes.Clone(readResourceSchema)},
		{Name: ToolProposeChanges, Description: "Validate an operation batch against the pinned base revision and stage the resulting candidate for host review.", InputSchema: bytes.Clone(proposeChangesSchema)},
		{Name: ToolSearchAssets, Description: "Search available catalog images and actual styles in the current saved work scope.", InputSchema: bytes.Clone(searchAssetsSchema)},
	}
}

// creatorRegistry binds the ordinary tools to this Run only. The registry is
// never shared across Runs.
func creatorRegistry(staging *creatorStaging) (*tool.StaticRegistry, error) {
	registry := tool.NewStaticRegistry()
	for _, def := range creatorToolDefinitions() {
		var executor tool.Executor
		switch def.Name {
		case ToolListResources:
			executor = listResourcesExecutor{staging: staging}
		case ToolReadResource:
			executor = readResourceExecutor{staging: staging}
		case ToolProposeChanges:
			executor = proposeChangesExecutor{staging: staging}
		case ToolSearchAssets:
			executor = searchAssetsExecutor{staging: staging}
		default:
			return nil, fmt.Errorf("agent: unknown creator tool %q", def.Name)
		}
		if err := registry.Register(def, executor); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

// creatorStaging is the invocation-local staging of one creator Run:
// the pinned base, the approved catalog and at most one staged
// candidate. It is discarded at Run end; nothing here is durable.
// All access is serialized by the mutex: the engine invokes tools
// one at a time, but the service also reads the staged candidate on
// finalization.
type creatorStaging struct {
	mu            sync.Mutex
	base          *work.WorkDefinition
	catalog       *assets.Catalog
	workID        string
	revisionID    string
	choiceID      string
	choiceRole    string
	catalogBudget creatorCatalogBudget
	candidate     *stagedCandidate
	attempts      int
	// resultBytes is the cumulative tool-result bytes this Run has
	// produced, against MaxCreatorRunToolResultBytes. It bounds
	// what the Run retains through many small results, not just
	// one large one.
	resultBytes         int
	proposalDiagnostics *creatorProposalDiagnostics
}

// accountResult records n produced result bytes and reports whether
// the Run's cumulative tool-result budget is exceeded.
func (s *creatorStaging) accountResult(n int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accountResultLocked(n)
}

// accountResultLocked is accountResult for callers that already hold
// staging.mu (propose_changes executes under the lock).
func (s *creatorStaging) accountResultLocked(n int) bool {
	s.resultBytes += n
	return s.resultBytes > MaxCreatorRunToolResultBytes
}

// stagedCandidate is one validated candidate: the host-generated ID
// the finalizer correlates with the last attempt's tool result, the
// validated operations, the candidate definition and its diff.
type stagedCandidate struct {
	id         string
	operations []work.Operation
	candidate  *work.WorkDefinition
	diff       *work.Diff
}

// newCreatorStaging binds the exact saved base of the Run. The base is
// owned by this staging and never mutated: ApplyBatch copies it.
func newCreatorStaging(base *work.WorkDefinition, catalog *assets.Catalog) *creatorStaging {
	return &creatorStaging{base: base, catalog: catalog}
}

// staged returns the currently staged candidate, or nil.
func (s *creatorStaging) staged() *stagedCandidate {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.candidate
}

// decodeToolArgs strictly decodes one tool call's arguments into v:
// duplicate JSON keys are rejected, then decoding rejects unknown
// fields and trailing data. Axiom already validates arguments against
// the tool schema; this is the last strict gate before domain logic.
func decodeToolArgs(call domain.ToolCall, v any) error {
	if err := work.CheckDuplicateKeys([]byte(call.Arguments)); err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(call.Arguments))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("tool arguments have trailing data")
	}
	return nil
}

// truncateUTF8 shortens s to at most n bytes without splitting a rune.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.ValidString(s[:n]) {
		n--
	}
	return s[:n]
}

// publicRejection converts a staging or validation failure into a
// tool.PublicError with safe actionable diagnostics: phase, code and
// stable resource or field path only, never raw internal text or
// definition content. At most MaxCreatorDiagnosticDetails details are
// listed, and the message stays inside the PublicError bound, so the
// model can correct the batch and retry.
func publicRejection(err error) error {
	var verr *work.ValidationError
	if errors.As(err, &verr) {
		details := verr.Details
		if len(details) > MaxCreatorDiagnosticDetails {
			details = details[:MaxCreatorDiagnosticDetails]
		}
		var b strings.Builder
		fmt.Fprintf(&b, "proposal rejected (%s):", verr.Phase)
		for _, d := range details {
			if d.MissingRequiredOperationField() {
				fmt.Fprintf(&b, " %s at %s (required field missing);", d.Code, d.Path)
				continue
			}
			if verr.Phase == work.PhaseOperation {
				if hint := safeOperationHint(d); hint.reason != "" {
					fmt.Fprintf(&b, " %s at %s (reason=%s,field=%s);", d.Code, d.Path, hint.reason, hint.field)
					continue
				}
			}
			fmt.Fprintf(&b, " %s at %s;", d.Code, d.Path)
		}
		if len(verr.Details) > MaxCreatorDiagnosticDetails {
			fmt.Fprintf(&b, " (+%d more)", len(verr.Details)-MaxCreatorDiagnosticDetails)
		}
		return &tool.PublicError{Message: truncateUTF8(b.String(), MaxCreatorPublicMessageBytes)}
	}
	return &tool.PublicError{Message: "proposal could not be staged"}
}

// listResourcesExecutor lists stable IDs and summaries of the pinned
// base. It never exposes filesystem paths or unapproved assets.
type listResourcesExecutor struct {
	staging *creatorStaging
}

type creatorListArgs struct {
	Kind   string `json:"kind"`
	PageID string `json:"pageId"`
	Filter string `json:"filter"`
}

func (e listResourcesExecutor) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	var args creatorListArgs
	if err := decodeToolArgs(call, &args); err != nil {
		return "", &tool.PublicError{Message: "list_resources arguments are invalid"}
	}
	if !creatorKnownKind(args.Kind) {
		return "", &tool.PublicError{Message: "unknown resource kind"}
	}
	if len(args.Filter) > MaxCreatorFilterLength {
		return "", &tool.PublicError{Message: "filter is too long"}
	}
	if args.Kind == "element" && args.PageID == "" {
		return "", &tool.PublicError{Message: "element resources require pageId"}
	}

	e.staging.mu.Lock()
	base := e.staging.base
	e.staging.mu.Unlock()

	var entries []creatorListEntry
	var total int
	var truncated bool
	switch args.Kind {
	case "catalog_asset":
		page, err := e.staging.searchCatalog(ctx, creatorSearchArgs{Query: args.Filter})
		if err != nil {
			return "", err
		}
		entries = make([]creatorListEntry, 0, len(page.Items))
		for _, item := range page.Items {
			entries = append(entries, creatorListEntry{ID: item.CatalogID,
				Summary: truncateUTF8(fmt.Sprintf("%s %s %s (%dx%d)", item.Name, item.Style, item.Description, item.Width, item.Height), 200)})
		}
		total, truncated = len(entries), page.NextCursor != ""
	case "asset":
		var err error
		entries, truncated, err = e.staging.listLinkedAssets(args.Filter)
		if err != nil {
			return "", err
		}
		total = len(entries)
	default:
		entries = listResources(base, args.Kind, args.PageID, args.Filter)
		total = len(entries)
		if total > MaxCreatorListResults {
			entries, truncated = entries[:MaxCreatorListResults], true
		}
	}
	out, err := marshalToolResult(creatorListResult{
		Kind: args.Kind, Resources: entries, Total: total, Truncated: truncated,
	})
	if err != nil {
		return "", &tool.PublicError{Message: "list_resources result could not be encoded"}
	}
	if e.staging.accountResult(len(out)) {
		return "", &tool.PublicError{Message: "tool result budget exceeded"}
	}
	return out, nil
}

// creatorListEntry is one enumerated resource: its stable ID and a
// short human-readable summary. No definition content is included.
type creatorListEntry struct {
	ID      string `json:"id"`
	Summary string `json:"summary"`
}

type creatorListResult struct {
	Kind      string             `json:"kind"`
	Resources []creatorListEntry `json:"resources"`
	Total     int                `json:"total"`
	Truncated bool               `json:"truncated"`
}

func creatorKnownKind(kind string) bool {
	for _, k := range creatorResourceKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// listResources enumerates one kind from the pinned base in sorted ID
// order, applying the optional substring filter over IDs and the
// summary text. Catalog-backed kinds go through the Run budget.
func listResources(base *work.WorkDefinition, kind, pageID, filter string) []creatorListEntry {
	var entries []creatorListEntry
	add := func(id, summary string) {
		if filter != "" && !strings.Contains(strings.ToLower(id+" "+summary), strings.ToLower(filter)) {
			return
		}
		entries = append(entries, creatorListEntry{ID: id, Summary: truncateUTF8(summary, 200)})
	}
	switch kind {
	case "character":
		for _, id := range sortedKeys(base.Characters) {
			add(id, "Character "+base.Characters[id].Name)
		}
	case "page":
		for _, id := range sortedKeys(base.Pages) {
			p := base.Pages[id]
			add(id, fmt.Sprintf("Page %q (%s)", p.Title, string(p.Layout.Kind)))
		}
	case "element":
		page, ok := base.Pages[pageID]
		if !ok {
			return nil
		}
		for _, el := range page.Elements {
			label := el.Label
			if label == "" {
				label = el.ID
			}
			add(el.ID, fmt.Sprintf("%s %q", el.Kind, label))
		}
	case "action":
		for _, id := range sortedKeys(base.Actions) {
			add(id, fmt.Sprintf("Action with %d effect(s)", len(base.Actions[id].Effects)))
		}
	case "variable":
		for _, id := range sortedKeys(base.Variables) {
			add(id, fmt.Sprintf("Variable (%s)", base.Variables[id].Type))
		}
	case "worldbook_entry":
		for _, id := range sortedKeys(base.Worldbook) {
			e := base.Worldbook[id]
			state := "disabled"
			if e.Enabled {
				state = "enabled"
			}
			add(id, fmt.Sprintf("Worldbook entry (%s): %s", state, strings.Join(firstN(e.Keywords, 5), ", ")))
		}

	}
	return entries
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func firstN(items []string, n int) []string {
	if len(items) > n {
		return items[:n]
	}
	return items
}

// readResourceExecutor returns one bounded typed resource definition
// from the pinned base. Not-found and wrong-scope lookups are
// PublicErrors the model can correct; filesystem paths are never
// exposed.
type readResourceExecutor struct {
	staging *creatorStaging
}

type creatorReadArgs struct {
	Kind         string `json:"kind"`
	ID           string `json:"id"`
	ParentPageID string `json:"parentPageId"`
}

func (e readResourceExecutor) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	var args creatorReadArgs
	if err := decodeToolArgs(call, &args); err != nil {
		return "", &tool.PublicError{Message: "read_resource arguments are invalid"}
	}
	if !creatorKnownKind(args.Kind) {
		return "", &tool.PublicError{Message: "unknown resource kind"}
	}
	if !work.ValidID(args.ID) {
		return "", &tool.PublicError{Message: "resource id is invalid"}
	}
	if args.Kind == "element" && args.ParentPageID == "" {
		return "", &tool.PublicError{Message: "element resources require parentPageId"}
	}

	e.staging.mu.Lock()
	base := e.staging.base
	catalog := e.staging.catalog
	e.staging.mu.Unlock()

	if (args.Kind == "asset" || args.Kind == "catalog_asset") && !e.staging.reserveCatalogRead() {
		return "", catalogBudgetExceeded()
	}
	result, ok := readResource(ctx, e.staging.workID, base, catalog, args.Kind, args.ID, args.ParentPageID)
	if !ok {
		// Fixed diagnostic: the kind is allowlisted and safe,
		// the model-provided ID is not echoed. The model knows
		// which lookup it made.
		return "", &tool.PublicError{Message: fmt.Sprintf("resource not found: %s", args.Kind)}
	}
	out, err := marshalToolResult(result)
	if err != nil {
		return "", &tool.PublicError{Message: "read_resource result could not be encoded"}
	}
	if e.staging.accountResult(len(out)) {
		return "", &tool.PublicError{Message: "tool result budget exceeded"}
	}
	return out, nil
}

// creatorAssetDetail is the approved catalog metadata of one asset,
// without any filesystem path.
type creatorAssetDetail struct {
	creatorAssetSummary
	Digest  string               `json:"digest"`
	Anchors map[string]work.Rect `json:"anchors"`
}

// creatorResourceResult is one typed resource definition. Exactly one
// payload field is set, by kind.
type creatorResourceResult struct {
	Kind      string               `json:"kind"`
	ID        string               `json:"id"`
	Character *work.Character      `json:"character,omitempty"`
	Page      *work.Page           `json:"page,omitempty"`
	Element   *work.Element        `json:"element,omitempty"`
	Action    *work.Action         `json:"action,omitempty"`
	Variable  *work.Variable       `json:"variable,omitempty"`
	Entry     *work.WorldbookEntry `json:"entry,omitempty"`
	Asset     *creatorAssetDetail  `json:"asset,omitempty"`
}

func assetDetail(item assets.Detail) *creatorAssetDetail {
	return &creatorAssetDetail{creatorAssetSummary: modelAssetSummary(item.Summary), Digest: item.Digest, Anchors: item.Anchors}
}

// readResource reads one resource from the pinned base. ok is false
// when the resource does not exist or is out of scope.
func readResource(ctx context.Context, workID string, base *work.WorkDefinition, catalog *assets.Catalog, kind, id, parentPageID string) (creatorResourceResult, bool) {
	switch kind {
	case "character":
		c, ok := base.Characters[id]
		if !ok {
			return creatorResourceResult{}, false
		}
		return creatorResourceResult{Kind: kind, ID: id, Character: &c}, true
	case "page":
		p, ok := base.Pages[id]
		if !ok {
			return creatorResourceResult{}, false
		}
		return creatorResourceResult{Kind: kind, ID: id, Page: &p}, true
	case "element":
		page, ok := base.Pages[parentPageID]
		if !ok {
			return creatorResourceResult{}, false
		}
		for _, el := range page.Elements {
			if el.ID == id {
				e := el
				return creatorResourceResult{Kind: kind, ID: id, Element: &e}, true
			}
		}
		return creatorResourceResult{}, false
	case "action":
		a, ok := base.Actions[id]
		if !ok {
			return creatorResourceResult{}, false
		}
		return creatorResourceResult{Kind: kind, ID: id, Action: &a}, true
	case "variable":
		v, ok := base.Variables[id]
		if !ok {
			return creatorResourceResult{}, false
		}
		return creatorResourceResult{Kind: kind, ID: id, Variable: &v}, true
	case "worldbook_entry":
		entry, ok := base.Worldbook[id]
		if !ok {
			return creatorResourceResult{}, false
		}
		return creatorResourceResult{Kind: kind, ID: id, Entry: &entry}, true
	case "asset":
		ref, ok := base.Assets[id]
		if !ok {
			return creatorResourceResult{}, false
		}
		entry, err := catalog.AuthoringDetail(ctx, workID, ref.CatalogID)
		if err != nil {
			return creatorResourceResult{}, false
		}
		return creatorResourceResult{Kind: kind, ID: id, Asset: assetDetail(entry)}, true
	case "catalog_asset":
		entry, err := catalog.AuthoringDetail(ctx, workID, id)
		if err != nil {
			return creatorResourceResult{}, false
		}
		return creatorResourceResult{Kind: kind, ID: id, Asset: assetDetail(entry)}, true
	}
	return creatorResourceResult{}, false
}

// proposeChangesExecutor validates an operation batch against the
// pinned base and stages the resulting candidate. Each execution
// clears the prior candidate first, so a failed attempt leaves
// nothing staged and only the last attempt's candidate can be
// persisted when that attempt succeeded. The candidate ID is
// host-generated per attempt.
type proposeChangesExecutor struct {
	staging *creatorStaging
}

func (e proposeChangesExecutor) Execute(ctx context.Context, call domain.ToolCall) (string, error) {
	var note *creatorProposalDiagnostic
	if recorder := e.staging.proposalDiagnostics; recorder != nil {
		note = &creatorProposalDiagnostic{callID: call.ID}
		defer func() { recorder.record(*note) }()
	}
	var args struct {
		Operations json.RawMessage `json:"operations"`
	}
	if err := decodeToolArgs(call, &args); err != nil {
		return "", &tool.PublicError{Message: "propose_changes arguments are invalid"}
	}

	st := e.staging
	st.mu.Lock()
	defer st.mu.Unlock()
	// Clear before execution: the new attempt replaces the staged
	// batch, and a failed attempt must not leave a stale candidate
	// the finalizer could mistake for this attempt's result.
	st.candidate = nil
	st.attempts++
	attempt := st.attempts

	ops, err := work.DecodeOperations(args.Operations)
	if note != nil {
		if err == nil {
			note.decoded(ops)
		} else {
			note.classifyInput(args.Operations)
		}
		note.rejected(err)
	}
	if err != nil {
		return "", publicRejection(err)
	}
	cand, err := work.ApplyBatch(st.base, ops, work.CatalogForWork(st.catalog, st.workID))
	if err != nil {
		if note != nil {
			note.rejected(err)
		}
		return "", publicRejection(err)
	}
	if err := work.Validate(cand, work.CatalogForWork(st.catalog, st.workID)); err != nil {
		if note != nil {
			note.rejected(err)
		}
		return "", publicRejection(err)
	}
	if st.choiceID != "" && !usesChosenAsset(st.base, cand, st.choiceID, st.choiceRole) {
		return "", &tool.PublicError{Message: "use the creator's exact selected catalog image in the requested visual role; do not substitute another image"}
	}
	diff, err := work.ComputeDiff(st.base, cand)
	if err != nil {
		if note != nil {
			note.rejected(err)
		}
		return "", publicRejection(err)
	}
	id := fmt.Sprintf("cand-%d", attempt)
	st.candidate = &stagedCandidate{id: id, operations: ops, candidate: cand, diff: diff}
	out, err := marshalToolResult(candidateResult(id, ops, diff))
	if err != nil {
		// The candidate was staged but its summary could not be
		// encoded; drop it rather than leave a candidate whose
		// result the model never saw.
		st.candidate = nil
		return "", &tool.PublicError{Message: "propose_changes result could not be encoded"}
	}
	if st.accountResultLocked(len(out)) {
		// The summary would exceed the Run's cumulative
		// tool-result budget: drop the candidate rather than
		// leave one the model never saw, and report the budget
		// so the model can answer or narrow its next call.
		st.candidate = nil
		return "", &tool.PublicError{Message: "tool result budget exceeded"}
	}
	return out, nil
}

// candidateResultJSON is the JSON summary returned for a staged candidate:
// the host-generated candidate ID, the operation count, complete
// change counts and a capped per-resource list.
type candidateResultJSON struct {
	CandidateID         string                 `json:"candidateId"`
	Operations          int                    `json:"operations"`
	Changes             candidateChangeCounts  `json:"changes"`
	Resources           []candidateResourceRow `json:"resources"`
	ResourcesTruncated  bool                   `json:"resourcesTruncated"`
	ElementOrderChanges int                    `json:"elementOrderChanges"`
}

type candidateChangeCounts struct {
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Removed int `json:"removed"`
	Total   int `json:"total"`
}

type candidateResourceRow struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	PageID string `json:"pageId,omitempty"`
	Status string `json:"status"`
}

func candidateResult(id string, ops []work.Operation, diff *work.Diff) candidateResultJSON {
	counts := candidateChangeCounts{Total: len(diff.Changes)}
	for _, c := range diff.Changes {
		switch c.Status {
		case work.ChangeAdded:
			counts.Added++
		case work.ChangeUpdated:
			counts.Updated++
		case work.ChangeRemoved:
			counts.Removed++
		}
	}
	rows := make([]candidateResourceRow, 0, len(diff.Changes))
	for _, c := range diff.Changes {
		rows = append(rows, candidateResourceRow{Kind: c.Kind, ID: c.ID, PageID: c.PageID, Status: string(c.Status)})
	}
	truncated := false
	if len(rows) > MaxDiffSummaryResources {
		rows = rows[:MaxDiffSummaryResources]
		truncated = true
	}
	return candidateResultJSON{
		CandidateID:         id,
		Operations:          len(ops),
		Changes:             counts,
		Resources:           rows,
		ResourcesTruncated:  truncated,
		ElementOrderChanges: len(diff.ElementOrder),
	}
}

// marshalToolResult encodes one tool result as JSON and enforces the
// result byte bound. The bound is defense in depth: the resources it
// guards are themselves bounded, but a result over the bound is
// rejected rather than returned partially.
func marshalToolResult(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if len(data) > MaxCreatorToolResultBytes {
		return "", fmt.Errorf("tool result exceeds %d bytes", MaxCreatorToolResultBytes)
	}
	return string(data), nil
}
