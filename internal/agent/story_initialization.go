package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rynvaro/axiom"
	"github.com/rynvaro/axiom/domain"
	"github.com/rynvaro/axiom/model"
	"github.com/rynvaro/axiom/store/memory"
	"github.com/rynvaro/axiom/tool"
	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/storydraft"
	"github.com/rynvaro/loreframe/internal/work"
)

const (
	ToolStageStoryDraft             = "stage_story_draft"
	initializerStageBytes           = 16 << 10
	initializerOpeningRunes         = 120
	initializerOutputTokens         = 4096
	DefaultInitializerContextTokens = 32768
)

var stageStoryDraftSchema = []byte(`{
 "type":"object","additionalProperties":false,
 "required":["title","characterName","characterPersona","opening"],
 "properties":{
   "title":{"type":"string"},"characterName":{"type":"string"},
   "characterPersona":{"type":"string"},"opening":{"type":"string","description":"First spoken turn only: one or two short sentences, one line, at most 120 characters including punctuation."},
   "avatarCatalogId":{"type":"string"},
   "initialWorldbook":{"type":"array","items":{"type":"object",
    "required":["keywords","content"],"additionalProperties":false,
    "properties":{"keywords":{"type":"array","description":"One to five distinct literal keywords.","items":{"type":"string","description":"One literal name or phrase, not a delimited list."}},"content":{"type":"string"}}}}
 }
}`)

const storyInitializationPrompt = "You initialize an editable story draft from its brief. Do not create a work, modify existing resources or invent an asset ID. Stage a concise title, first character name and persona, and a player-visible opening in the brief's language. The opening is one line of direct dialogue from the first character: one or two short sentences and no more than 120 Unicode characters including spaces and punctuation. Prefer one brief greeting or observation followed by an invitation or question. Do not include narration, scene directions, backstory, or worldbook lore. Avatar is optional; use only an ID from the supplied list. Use stage_story_draft as the only tool, then finish with a short acknowledgement. If rejected, correct at most once. "

type StoryInitializer struct {
	provider      model.Model
	modelRef      string
	library       *assets.Library
	contextTokens int
}

// NewStoryInitializer uses the same provider adapter with a route-specific
// request cap and no captured request traces.
func NewStoryInitializer(cfg ProviderConfig, library *assets.Library, contextTokens int) (*StoryInitializer, error) {
	if contextTokens <= initializerOutputTokens+1024 || contextTokens > MaxSerializedRequestBytes {
		return nil, errors.New("story draft model context budget is out of range")
	}
	cfg.DebugTrace = false
	client := cfg.HTTPClient
	if client == nil {
		client = defaultHTTPClient()
	}
	cloned := *client
	next := cloned.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	cloned.Transport = initializerTransport{next: next, wireInputLimit: contextTokens - initializerOutputTokens}
	cfg.HTTPClient = &cloned
	provider, err := buildProviderModel(cfg, nil)
	if err != nil {
		return nil, err
	}
	return &StoryInitializer{provider: provider, modelRef: cfg.ModelRef, library: library, contextTokens: contextTokens}, nil
}

type initializerTransport struct {
	next           http.RoundTripper
	wireInputLimit int
}

func (t initializerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	reject := func() (*http.Response, error) {
		if sink, ok := rejectionSinkFrom(req.Context()); ok {
			sink.mark()
		}
		return nil, ErrRequestTooLarge
	}
	if req.Body == nil {
		return reject()
	}
	bytesIn, err := io.ReadAll(io.LimitReader(req.Body, int64(t.wireInputLimit)+1))
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(bytesIn) > t.wireInputLimit {
		return reject()
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(bytesIn, &body) != nil {
		return nil, errors.New("invalid initializer provider request")
	}
	body["max_tokens"] = json.RawMessage(fmt.Sprint(initializerOutputTokens))
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if len(encoded) > t.wireInputLimit {
		return reject()
	}
	cloned := req.Clone(req.Context())
	cloned.Body = io.NopCloser(bytes.NewReader(encoded))
	cloned.ContentLength = int64(len(encoded))
	cloned.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(encoded)), nil }
	return t.next.RoundTrip(cloned)
}

type initializerAvatar struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a *StoryInitializer) Prepare(ctx context.Context, i storydraft.Intent) (storydraft.Producer, error) {
	if err := i.Validate(); err != nil {
		return nil, err
	}
	choices := make([]initializerAvatar, 0, 8)
	ids := make(map[string]bool)
	if a.library != nil {
		for _, scope := range []string{"system", "shared"} {
			page, err := a.library.Search(ctx, assets.Search{Collection: scope, Role: "avatar", Limit: 4})
			if err != nil {
				return nil, work.NewRepositoryError(work.CodeStorageFailed, "load initializer avatar choices")
			}
			for _, item := range page.Items {
				choices = append(choices, initializerAvatar{item.CatalogID, item.Name})
				ids[item.CatalogID] = true
			}
		}
	}
	input, err := json.Marshal(struct {
		Brief   string              `json:"brief"`
		Avatars []initializerAvatar `json:"avatars"`
	}{i.Brief, choices})
	if err != nil {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "cannot encode initialization input")
	}
	instructions := storyInitializationPrompt
	if i.IncludeInitialWorldbook {
		instructions += "Optionally stage up to three complete initialWorldbook entries grounded in the brief, each with one to five distinct literal keywords or short phrases that a player is likely to type, plus short setting text. Put one keyword per array item. Do not join keywords with punctuation inside an item. Keep multiword names intact; do not split on spaces or into individual Chinese characters. Matching is literal against the player’s current message. Use short phrases in the brief’s language that a player would actually type, and keep likely alternate names as separate items. Prefer specific names, places and objects, not broad terms like story or world. Keep that setting text out of the player-facing opening."
	} else {
		instructions += "Do not return initialWorldbook."
	}
	// A conservative byte allowance for the serialized prompt, schema and
	// framing, in addition to the configured completion-token reserve.
	promptBytes, _ := json.Marshal(struct {
		Instructions string
		Input        string
		Schema       json.RawMessage
	}{instructions, string(input), stageStoryDraftSchema})
	if len(input) > MaxInputBytes || len(promptBytes)+1024+initializerOutputTokens > a.contextTokens {
		return nil, work.NewRepositoryError(work.CodeInvalidInput, "initialization prompt exceeds the configured model budget")
	}
	return func(runCtx context.Context, onRun func(storydraft.RunRef) error) (storydraft.Content, error) {
		return a.produce(runCtx, string(input), instructions, ids, i.IncludeInitialWorldbook, onRun)
	}, nil
}

type initializerTool struct {
	include bool
	allowed map[string]bool
	mu      sync.Mutex
	serial  int
	staged  map[string]storydraft.Content
}

// normalizeInitializerKeywords repairs common list punctuation in generated
// fields only. Manual and already saved keyword values keep their semantics.
func normalizeInitializerKeywords(rows []storydraft.InitialEntry) {
	for i := range rows {
		var keywords []string
		for _, raw := range rows[i].Keywords {
			for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
				return strings.ContainsRune(",，、;；\r\n", r)
			}) {
				word := strings.TrimSpace(part)
				if word == "" {
					continue
				}
				duplicate := false
				for _, prior := range keywords {
					if strings.EqualFold(prior, word) {
						duplicate = true
						break
					}
				}
				if !duplicate {
					keywords = append(keywords, word)
				}
			}
		}
		rows[i].Keywords = keywords
	}
}

// validInitializerOpening bounds generated dialogue without rewriting it. The
// sentence check uses common Chinese and English punctuation, not a parser.
func validInitializerOpening(opening string) bool {
	if opening == "" || utf8.RuneCountInString(opening) > initializerOpeningRunes ||
		strings.ContainsAny(opening, "\r\n\v\f\u0085\u2028\u2029") {
		return false
	}
	runes := []rune(opening)
	sentences, hasText := 0, false
	for i, r := range runes {
		if strings.ContainsRune(".!?。！？．", r) {
			if r == '.' && isInitializerInlinePeriod(runes, i) {
				continue
			}
			if hasText {
				sentences++
				hasText = false
			}
			continue
		}
		if !unicode.IsSpace(r) && !unicode.IsPunct(r) {
			hasText = true
		}
	}
	if hasText {
		sentences++
	}
	return sentences >= 1 && sentences <= 2
}

func isInitializerInlinePeriod(runes []rune, i int) bool {
	if i == 0 || i+1 == len(runes) {
		return false
	}
	if unicode.IsDigit(runes[i-1]) && unicode.IsDigit(runes[i+1]) {
		return true
	}
	// A short honorific before a name isn't a separate sentence.
	if !unicode.IsSpace(runes[i+1]) {
		return false
	}
	start := i
	for start > 0 && unicode.IsLetter(runes[start-1]) {
		start--
	}
	switch string(runes[start:i]) {
	case "Mr", "Mrs", "Ms", "Mx", "Dr", "Prof", "St":
		next, _ := utf8.DecodeRuneInString(strings.TrimLeftFunc(string(runes[i+1:]), unicode.IsSpace))
		return unicode.IsUpper(next)
	}
	return false
}

func (t *initializerTool) Execute(_ context.Context, call domain.ToolCall) (string, error) {
	data := []byte(call.Arguments)
	invalid := func() (string, error) {
		return "", &tool.PublicError{Message: "stage complete bounded initial fields, with only the allowed optional entries and avatar"}
	}
	if len(data) > initializerStageBytes || work.CheckDuplicateKeys(data) != nil {
		return invalid()
	}
	var c storydraft.Content
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
		return invalid()
	}
	if !t.include {
		var keys map[string]json.RawMessage
		if json.Unmarshal(data, &keys) != nil || keys["initialWorldbook"] != nil {
			return invalid()
		}
	}
	c.Opening = strings.TrimSpace(c.Opening)
	if !validInitializerOpening(c.Opening) {
		return "", &tool.PublicError{Message: fmt.Sprintf("Rewrite the opening as one or two short spoken sentences on one line, at most %d characters including punctuation. Do not include narration.", initializerOpeningRunes)}
	}
	if t.include {
		normalizeInitializerKeywords(c.InitialWorldbook)
		for _, row := range c.InitialWorldbook {
			if len(row.Keywords) > storydraft.MaxInitialKeywords {
				return "", &tool.PublicError{Message: "Use at most five distinct trigger keywords per setting, one keyword per array item."}
			}
		}
	}
	if strings.TrimSpace(c.CharacterPersona) == "" ||
		(c.AvatarCatalogID != "" && !t.allowed[c.AvatarCatalogID]) || storydraft.ValidateSuggestion(c, t.include) != nil {
		return invalid()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.serial++
	receipt := fmt.Sprintf("staged_%d", t.serial)
	t.staged[receipt] = c.Clone()
	return receipt, nil
}

func (a *StoryInitializer) produce(ctx context.Context, input, instructions string, ids map[string]bool, include bool, onRun func(storydraft.RunRef) error) (storydraft.Content, error) {
	stage := &initializerTool{include: include, allowed: ids, staged: make(map[string]storydraft.Content)}
	registry := tool.NewStaticRegistry()
	if err := registry.Register(domain.ToolDefinition{Name: ToolStageStoryDraft, Description: "Stage one editable suggestion without creating a story.", InputSchema: stageStoryDraftSchema}, stage); err != nil {
		return storydraft.Content{}, err
	}
	var once sync.Once
	var admissionErr error
	bounded := &ContextModel{Inner: a.provider, MaxRequestBytes: MaxDerivedRequestBytes, MaxOutputBytes: 32 << 10,
		Enrich: func(_ context.Context, req model.Request) (model.Request, error) {
			once.Do(func() {
				if onRun != nil {
					admissionErr = onRun(storydraft.RunRef{SessionID: req.Ref.SessionID, RunID: req.Ref.RunID})
				}
			})
			return req, admissionErr
		}}
	mem := memory.New()
	kernel, err := axiom.NewKernel(bounded, registry, mem)
	if err != nil {
		return storydraft.Content{}, err
	}
	definition := domain.AgentDefinition{ID: "loreframe-story-initialization", Instructions: instructions, ModelRef: a.modelRef, AllowedTools: []string{ToolStageStoryDraft}, FailureHistoryPolicy: domain.FailureHistoryIsolate, DefaultLimits: domain.RunLimits{MaxSteps: 5, Timeout: 75 * time.Second, InvocationTimeout: 25 * time.Second}}
	handle, err := kernel.Start(ctx, domain.RunRequest{SessionID: "standalone-story-init", Agent: definition, Input: input})
	if err != nil {
		return storydraft.Content{}, err
	}
	if _, err = WaitTerminal(ctx, handle); err != nil {
		handle.Cancel()
		clean, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		_, _ = handle.Wait(clean)
		if diag := bounded.LastDiagnostic(); diag != nil && diag.Code == "context_too_large" {
			return storydraft.Content{}, storydraft.ErrGenerationBudget
		}
		return storydraft.Content{}, err
	}
	// Use the isolated Store's reconciled terminal history, not model prose.
	ref := handle.Ref()
	snap, err := mem.LoadRun(ctx, ref)
	if err != nil {
		return storydraft.Content{}, err
	}
	session, err := mem.LoadSession(ctx, ref.SessionID)
	if err != nil {
		return storydraft.Content{}, err
	}
	if err = checkTerminalPublication(ref, snap, session); err != nil {
		return storydraft.Content{}, err
	}
	if snap.Status != domain.RunStatusCompleted {
		if diag := bounded.LastDiagnostic(); diag != nil && diag.Code == "context_too_large" {
			return storydraft.Content{}, storydraft.ErrGenerationBudget
		}
		return storydraft.Content{}, errors.New("story draft model run did not complete")
	}
	result := lastInitialStage(snap.Transcript)
	if result == nil || result.Failure != nil {
		return storydraft.Content{}, storydraft.ErrInvalidSuggestion
	}
	stage.mu.Lock()
	defer stage.mu.Unlock()
	suggestion, ok := stage.staged[result.Text]
	if !ok {
		return storydraft.Content{}, storydraft.ErrInvalidSuggestion
	}
	return suggestion.Clone(), nil
}
func lastInitialStage(messages []domain.Message) *domain.ToolResult {
	var step, id string
	var latest *domain.ToolResult
	for _, m := range messages {
		if m.Role == domain.MessageRoleAssistant {
			for _, c := range m.ToolCalls {
				if c.Name == ToolStageStoryDraft {
					step, id, latest = m.ModelStepID, c.ID, nil
				}
			}
		}
		if m.Role == domain.MessageRoleTool && m.ToolResult != nil && id != "" && m.ToolResult.CallID == id && m.ToolResult.ModelStepID == step {
			latest = m.ToolResult
		}
	}
	return latest
}
