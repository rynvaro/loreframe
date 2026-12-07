package assets

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rynvaro/loreframe/internal/work"
)

const (
	MaxGenerationOperations = 1024
	MaxGenerationAttempts   = 3
	MaxActiveGenerations    = 2
	// Allow the isolated Run to reach its deadline and finish cleanup.
	generationTimeout = 75 * time.Second
)

type GenerationConstraints struct {
	Metadata    Metadata `json:"metadata"`
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	AnchorNames []string `json:"anchorNames,omitempty"`
}

type GenerationIntent struct {
	Brief           string                `json:"brief"`
	Constraints     GenerationConstraints `json:"constraints"`
	DisableThinking bool                  `json:"disableThinking,omitempty"`
}

// MaxGenerationModelInputBytes is the encoded model input ceiling.
const MaxGenerationModelInputBytes = 16 << 10

// ModelInput is shared by pre-admission validation and the producer,
// so the exact transmitted representation stays within the host limit.
// This is JSON for a model message, not HTML.
func (in GenerationIntent) ModelInput() (string, error) {
	spec := in.Constraints
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	err := enc.Encode(struct {
		Brief       string   `json:"brief"`
		Name        string   `json:"name"`
		Role        string   `json:"role"`
		Style       string   `json:"style,omitempty"`
		Width       int      `json:"width"`
		Height      int      `json:"height"`
		AnchorNames []string `json:"anchorNames,omitempty"`
	}{in.Brief, spec.Metadata.Name, spec.Metadata.Role, spec.Metadata.Style, spec.Width, spec.Height, spec.AnchorNames})
	if err != nil {
		return "", libraryError("invalid_input")
	}
	if out.Len() > MaxGenerationModelInputBytes {
		return "", libraryError("generation_input_too_large")
	}
	return out.String(), nil
}

type GenerationOutcome struct {
	State          string  `json:"state"`
	Attempt        string  `json:"attempt,omitempty"`
	RetryExhausted bool    `json:"retryExhausted,omitempty"`
	Failure        string  `json:"failure,omitempty"`
	Asset          *Detail `json:"asset,omitempty"`
}

type GenerationStatus struct {
	OperationID string            `json:"generationOperationId"`
	Destination Scope             `json:"destination"`
	Outcome     GenerationOutcome `json:"outcome"`
}

// A producer gets a capability for this attempt only. It cannot pick a
// destination, operation ID, or catalog identity.
type VectorPublisher func(context.Context, VectorDrawing) (Detail, error)
type VectorProducer func(context.Context, GenerationIntent, VectorPublisher) error
type AuthorizeGenerationSession func(workID, sessionID string, action func() error) error

type Generator struct {
	lib              *Library
	produce          VectorProducer
	authorize        AuthorizeGenerationSession
	acquireRun       func() (release func(), ok bool)
	mu               sync.Mutex
	active           map[string]*generationAttempt
	diagnosticLogger *log.Logger
	thinkingControl  bool
}

type generationAttempt struct {
	ctx               context.Context
	cancel            context.CancelFunc
	release           func()
	id, work, session string
	intent            GenerationIntent
	fingerprint       string
	number            int
}

type generationRow struct {
	kind, fingerprint, state, assetID, workID string
	attempts                                  int
}

func NewGenerator(lib *Library, produce VectorProducer, authorize AuthorizeGenerationSession, acquireRun func() (func(), bool)) *Generator {
	return &Generator{lib: lib, produce: produce, authorize: authorize, acquireRun: acquireRun, active: make(map[string]*generationAttempt)}
}

// WithThinkingControl enables provider-specific opt-out before serving requests.
func (g *Generator) WithThinkingControl(enabled bool) *Generator {
	g.thinkingControl = enabled
	return g
}

func generationScope(workID string) Scope {
	if workID != "" {
		return Scope{Kind: "story", WorkID: workID}
	}
	return Scope{Kind: "shared"}
}

func validateGenerationIntent(intent *GenerationIntent) bool {
	brief, spec := intent.Brief, &intent.Constraints
	if strings.TrimSpace(brief) == "" || !utf8.ValidString(brief) || utf8.RuneCountInString(brief) > 2000 ||
		strings.IndexFunc(brief, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' }) >= 0 ||
		spec.Width < 1 || spec.Width > MaxVectorSide || spec.Height < 1 || spec.Height > MaxVectorSide ||
		spec.Metadata.Anchors != nil || len(spec.AnchorNames) > 16 || !spec.Metadata.clean() {
		return false
	}
	seen := make(map[string]bool, len(spec.AnchorNames))
	spec.AnchorNames = slices.Clone(spec.AnchorNames)
	for _, name := range spec.AnchorNames {
		if !validAnchorName(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	// Anchors are a set, unlike authored tags or the exact brief.
	slices.Sort(spec.AnchorNames)
	spec.Metadata.Anchors = nil
	return true
}

func loadGenerationRow(ctx context.Context, q libraryQuerier, id string) (generationRow, error) {
	var row generationRow
	err := q.QueryRowContext(ctx, `SELECT kind,fingerprint,state,coalesce(catalog_id,''),coalesce(destination_work_id,''),attempts
		FROM library_operations WHERE request_id=?`, id).
		Scan(&row.kind, &row.fingerprint, &row.state, &row.assetID, &row.workID, &row.attempts)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return row, libraryError("storage_failed")
	}
	return row, err
}

func (g *Generator) statusLocked(ctx context.Context, q libraryQuerier, id string, row generationRow) (GenerationStatus, error) {
	out := GenerationStatus{OperationID: id, Destination: generationScope(row.workID), Outcome: GenerationOutcome{State: row.state}}
	switch row.state {
	case "pending":
		out.Outcome.Attempt = "inactive"
		if g.active[id] != nil {
			out.Outcome.Attempt = "active"
		} else {
			out.Outcome.RetryExhausted = row.attempts >= MaxGenerationAttempts
		}
	case "committed":
		asset, err := loadRecord(ctx, q, row.workID, row.assetID)
		if err != nil {
			return GenerationStatus{}, libraryError("storage_failed")
		}
		out.Outcome.Asset = &asset.Detail
	}
	return out, nil
}

func (g *Generator) Status(ctx context.Context, workID, id string) (GenerationStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.scopedStatusLocked(ctx, workID, id)
}

func (g *Generator) scopedStatusLocked(ctx context.Context, workID, id string) (GenerationStatus, error) {
	row, err := loadGenerationRow(ctx, g.lib.db, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (row.kind != "generation" || row.workID != workID)) {
		return GenerationStatus{}, libraryError("asset_operation_not_found")
	}
	if err != nil {
		return GenerationStatus{}, err
	}
	return g.statusLocked(ctx, g.lib.db, id, row)
}

func (g *Generator) withSession(workID, sessionID string, fn func() error) error {
	if sessionID == "" {
		return fn()
	}
	if workID == "" || g.authorize == nil {
		return libraryError("invalid_input")
	}
	return g.authorize(workID, sessionID, fn)
}

func (g *Generator) begin(ctx context.Context, workID, sessionID, id string, intent GenerationIntent, fingerprint string) (GenerationStatus, *generationAttempt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	tx, err := g.lib.db.BeginTx(ctx, nil)
	if err != nil {
		return GenerationStatus{}, nil, libraryError("storage_failed")
	}
	defer tx.Rollback()
	row, err := loadGenerationRow(ctx, tx, id)
	fresh := errors.Is(err, sql.ErrNoRows)
	if !fresh && err != nil {
		return GenerationStatus{}, nil, err
	}
	if !fresh {
		if row.kind != "generation" || row.workID != workID || row.fingerprint != fingerprint {
			return GenerationStatus{}, nil, libraryError("asset_operation_conflict")
		}
		if row.state != "pending" || g.active[id] != nil {
			status, err := g.statusLocked(ctx, tx, id, row)
			return status, nil, err
		}
		if row.attempts >= MaxGenerationAttempts {
			return GenerationStatus{}, nil, libraryError("generation_attempts_exhausted")
		}
	}
	if g.produce == nil {
		return GenerationStatus{}, nil, libraryError("generation_unavailable")
	}
	if intent.DisableThinking && !g.thinkingControl {
		return GenerationStatus{}, nil, libraryError("generation_thinking_unsupported")
	}
	if len(g.active) >= MaxActiveGenerations {
		return GenerationStatus{}, nil, libraryError("generation_busy")
	}
	release := func() {}
	if g.acquireRun != nil {
		permit, ok := g.acquireRun()
		if !ok {
			return GenerationStatus{}, nil, libraryError("generation_busy")
		}
		release = permit
	}
	auth := g.withSession(workID, sessionID, func() error {
		var assetsCount, bytes, operations int
		if err := tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(length(image)),0) FROM library_assets`).Scan(&assetsCount, &bytes); err != nil {
			return libraryError("storage_failed")
		}
		if assetsCount >= MaxLibraryRows || bytes >= MaxLibrarySize {
			return libraryError("generation_library_full")
		}
		if fresh {
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM library_operations WHERE kind='generation'`).Scan(&operations); err != nil {
				return libraryError("storage_failed")
			}
			if operations >= MaxGenerationOperations {
				return libraryError("generation_history_full")
			}
			owner := sql.NullString{String: workID, Valid: workID != ""}
			if _, err := tx.ExecContext(ctx, `INSERT INTO library_operations(request_id,kind,fingerprint,destination_work_id,state,attempts)
				VALUES(?,'generation',?,?,'pending',1)`, id, fingerprint, owner); err != nil {
				return libraryError("storage_failed")
			}
		} else {
			res, err := tx.ExecContext(ctx, `UPDATE library_operations SET attempts=attempts+1
				WHERE request_id=? AND state='pending' AND attempts=?`, id, row.attempts)
			if !updatedOne(res, err) {
				return libraryError("storage_failed")
			}
		}
		if err := tx.Commit(); err != nil {
			return libraryError("storage_failed")
		}
		return nil
	})
	if auth != nil {
		release()
		return GenerationStatus{}, nil, auth
	}
	runCtx, cancel := context.WithTimeout(ctx, generationTimeout)
	attempt := &generationAttempt{ctx: runCtx, cancel: cancel, release: release, id: id,
		work: workID, session: sessionID, intent: intent, fingerprint: fingerprint, number: row.attempts + 1}
	g.active[id] = attempt
	return GenerationStatus{}, attempt, nil
}

func updatedOne(result sql.Result, err error) bool {
	if err != nil {
		return false
	}
	n, err := result.RowsAffected()
	return err == nil && n == 1
}

func (g *Generator) Generate(ctx context.Context, workID, sessionID, id string, intent GenerationIntent) (GenerationStatus, error) {
	var timing svgAttemptTiming
	if g.diagnosticLogger != nil {
		timing.started = time.Now()
	}
	if !work.ValidID(id) || (workID != "" && !work.ValidID(workID)) ||
		(sessionID != "" && (workID == "" || !work.ValidID(sessionID))) || !validateGenerationIntent(&intent) {
		return GenerationStatus{}, libraryError("invalid_input")
	}
	if _, err := intent.ModelInput(); err != nil {
		return GenerationStatus{}, err
	}
	payload, err := json.Marshal(struct {
		Kind   string
		Scope  Scope
		Intent GenerationIntent
	}{"generation", generationScope(workID), intent})
	if err != nil {
		return GenerationStatus{}, libraryError("invalid_input")
	}
	fingerprint := digest(payload)
	if !timing.started.IsZero() {
		timing.preflightDone = time.Now()
	}
	status, attempt, err := g.begin(ctx, workID, sessionID, id, intent, fingerprint)
	if err != nil || attempt == nil {
		return status, err
	}
	defer attempt.cancel()
	defer attempt.release()
	producerCtx := attempt.ctx
	var diagnostic *svgDiagnostic
	if g.diagnosticLogger != nil {
		timing.admitted = time.Now()
		diagnostic = &svgDiagnostic{}
		producerCtx = context.WithValue(producerCtx, svgDiagnosticKey{}, diagnostic)
		defer func() { diagnostic.log(g.diagnosticLogger, id, attempt.number, timing, status, err) }()
	}
	var registrationCapacity atomic.Bool
	produceErr := g.produce(producerCtx, intent, func(toolCtx context.Context, drawing VectorDrawing) (Detail, error) {
		detail, publishErr := g.publish(toolCtx, attempt, drawing, diagnostic)
		diagnostic.recordPublish(publishErr)
		var problem *LibraryError
		if errors.As(publishErr, &problem) && problem.Code == "capacity_exceeded" {
			registrationCapacity.Store(true)
		}
		return detail, publishErr
	})
	if diagnostic != nil {
		timing.runDone = time.Now()
	}
	// Do not infer publication from a provider outcome or disconnect.
	// Associate transient diagnostics with this attempt before another
	// retry can be admitted. Never persist or echo a provider error.
	verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active[id] == attempt {
		delete(g.active, id)
	}
	status, err = g.scopedStatusLocked(verifyCtx, workID, id)
	if err == nil && status.Outcome.State == "pending" && status.Outcome.Attempt == "inactive" {
		switch {
		case registrationCapacity.Load():
			status.Outcome.Failure = "registration_capacity"
		case errors.Is(attempt.ctx.Err(), context.DeadlineExceeded), errors.Is(produceErr, context.DeadlineExceeded):
			status.Outcome.Failure = "timed_out"
		case produceErr != nil:
			status.Outcome.Failure = "attempt_failed"
		default:
			status.Outcome.Failure = "no_valid_drawing"
		}
	}
	if diagnostic != nil {
		timing.reconciled = time.Now()
	}
	return status, err
}

func (g *Generator) publish(ctx context.Context, attempt *generationAttempt, drawing VectorDrawing, diagnostic *svgDiagnostic) (Detail, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active[attempt.id] != attempt || attempt.ctx.Err() != nil || ctx.Err() != nil {
		return Detail{}, libraryError("asset_scope_conflict")
	}
	tx, err := g.lib.db.BeginTx(ctx, nil)
	if err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	defer tx.Rollback()
	row, err := loadGenerationRow(ctx, tx, attempt.id)
	if err != nil {
		return Detail{}, libraryError("storage_failed")
	}
	if row.kind != "generation" || row.workID != attempt.work || row.fingerprint != attempt.fingerprint || row.state == "cancelled" {
		return Detail{}, libraryError("asset_scope_conflict")
	}
	if row.state == "committed" {
		rec, err := loadRecord(ctx, tx, row.workID, row.assetID)
		return rec.Detail, err
	}
	spec := attempt.intent.Constraints
	start := time.Now()
	data, anchors, err := CompileVector(spec, drawing)
	diagnostic.recordPhase(false, start, err)
	if err != nil {
		return Detail{}, err
	}
	meta := spec.Metadata
	meta.Anchors = anchors
	var item Detail
	start = time.Now()
	err = g.withSession(attempt.work, attempt.session, func() error {
		var err error
		if attempt.ctx.Err() != nil {
			return libraryError("asset_scope_conflict")
		}
		item, err = g.lib.insertDynamicAsset(ctx, tx, attempt.work, meta, spec.Width, spec.Height, "image/svg+xml", "generated", data)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE library_operations SET state='committed',catalog_id=?
			WHERE request_id=? AND kind='generation' AND state='pending' AND fingerprint=?`, item.CatalogID, attempt.id, attempt.fingerprint)
		if !updatedOne(res, err) || tx.Commit() != nil {
			return libraryError("storage_failed")
		}
		return nil
	})
	diagnostic.recordPhase(true, start, err)
	return item, err
}

func (g *Generator) Cancel(ctx context.Context, workID, id string) (GenerationStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	tx, err := g.lib.db.BeginTx(ctx, nil)
	if err != nil {
		return GenerationStatus{}, libraryError("storage_failed")
	}
	defer tx.Rollback()
	row, err := loadGenerationRow(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (row.kind != "generation" || row.workID != workID)) {
		return GenerationStatus{}, libraryError("asset_operation_not_found")
	}
	if err != nil {
		return GenerationStatus{}, err
	}
	if row.state == "pending" {
		res, err := tx.ExecContext(ctx, `UPDATE library_operations SET state='cancelled' WHERE request_id=? AND state='pending'`, id)
		if !updatedOne(res, err) || tx.Commit() != nil {
			return GenerationStatus{}, libraryError("storage_failed")
		}
		row.state = "cancelled"
		if attempt := g.active[id]; attempt != nil {
			attempt.cancel()
			// Keep the admission slot until the producer actually exits.
		}
	}
	return g.statusLocked(ctx, tx, id, row)
}
