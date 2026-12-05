package player

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/rynvaro/loreframe/internal/admission"
	"github.com/rynvaro/loreframe/internal/work"
)

// Resource limits. The D7 section 9 values are the defaults;
// Config may override them. Limits are enforced, never silently
// evaded by trimming or evicting live records.
const (
	// DefaultMaxSessions bounds total active plus cleanup-fenced
	// retained sessions (D7 section 9).
	DefaultMaxSessions = 32
	// DefaultMaxActionsPerSession bounds successful actions per
	// play session (D7 section 9). One successful action produces
	// exactly one event, so this also bounds the event count.
	DefaultMaxActionsPerSession = 128
	// DefaultMaxEventsPerSession bounds retained action events per
	// play session. It matches the successful-action bound because
	// every successful action commits exactly one event.
	DefaultMaxEventsPerSession = DefaultMaxActionsPerSession
	// DefaultMaxSessionEventBytes bounds the retained action events
	// of one play session, measured as canonical JSON. An action
	// whose event would exceed the budget is rejected with
	// capacity_exceeded and its staged state is discarded.
	DefaultMaxSessionEventBytes = 256 * 1024
	// DefaultMaxRequestRecords bounds the session-scoped request
	// records, including recorded failures. A new request ID that
	// would exceed the bound is rejected with capacity_exceeded
	// and may be retried with the same ID.
	DefaultMaxRequestRecords = 256
	// DefaultMaxSessionRecordBytes bounds the retained request
	// outcomes of one play session, measured as canonical JSON of
	// the recorded snapshots. Recorded failures count as well.
	DefaultMaxSessionRecordBytes = 256 * 1024
	// DefaultMaxTurnsPerSession bounds model turn attempts per
	// logical conversation (D7 section 9). Attempts count at
	// admission, including turns the provider later fails.
	DefaultMaxTurnsPerSession = 32
	// DefaultMaxDialogueInputBytes bounds one raw player message.
	// It matches the agent input bound.
	DefaultMaxDialogueInputBytes = 16 * 1024
	// DefaultMaxTurnSnapshotEvents bounds the committed events
	// carried in one dialogue TurnSnapshot: the most recent events
	// only, in committed order.
	DefaultMaxTurnSnapshotEvents = 32
	// DefaultMaxCreationRecords bounds the retained session
	// creation retry records (D7 section 4). A live, fenced or
	// uncertain session's record is never evicted; only records
	// whose session is gone are evicted to make room, and a new
	// creation is rejected with capacity_exceeded when every slot
	// belongs to a retained session. Creation idempotency is only
	// guaranteed while the record is retained; once the bound
	// evicts a removed session's record there is no deduplication
	// promise for that request ID.
	DefaultMaxCreationRecords = 64
	// MaxRequestIDLength bounds opaque request IDs (D7 section 4:
	// request IDs are bounded strings). An overlong ID is
	// rejected as invalid input before any session work.
	MaxRequestIDLength = 128
	// MaxTargetIDLength bounds client-supplied target IDs
	// (pageId, elementId) the same way: they are retained in
	// request records, so an unbounded ID would defeat the
	// retained record byte budget.
	MaxTargetIDLength = 128
	// MaxRecordedFailureMessageBytes bounds a retained failure
	// message. A longer message is truncated on retention (the
	// code is what clients match on); the first response and a
	// same-ID retry return the same bounded diagnostic.
	MaxRecordedFailureMessageBytes = 512
	// DefaultIdleTimeout bounds play session idleness (D7 section
	// 9). An idle session past this deadline is reclaimed; an
	// active operation is never expired as idle.
	DefaultIdleTimeout = 30 * time.Minute
)

// DefaultReconcileTimeout bounds one uncertain-outcome reconciliation
// attempt: a local store read that must still complete when the
// caller cancelled the wait. It is short because reconciliation
// reads stored snapshots only; it never waits for a Run.
const DefaultReconcileTimeout = 10 * time.Second

// Config tunes one player Service. Zero values select the defaults
// from DefaultConfig. Clock and NewSessionID are test hooks; the
// production defaults are time.Now and crypto-random IDs (which
// fail closed when the host RNG fails). Dialogue is the character
// dialogue boundary; a nil Dialogue means player messages are
// unavailable and SendMessage fails with execution_failed.
// Catalog is the approved asset catalog used to resolve
// display-safe asset references in PageViews and to validate pinned
// definitions at session start; a nil Catalog means structural
// validation only, and asset-bearing views fail clearly instead of
// silently omitting asset metadata.
// Admission is the shared D7 section 9 gate (T10): when non-nil,
// session creation reserves a shared retained-session slot and
// cleanup releases it, so the 32-session total spans creator and
// player conversations. The slot is keyed by the dialogue session
// identity (the model session the gate's Run reservations charge
// against); one conversation holds exactly one slot. A nil
// Admission keeps the per-service MaxSessions bound only.
// Reconciler resolves fenced uncertain dialogue outcomes against
// stored Axiom state (T10). A nil Reconciler keeps the pre-T10
// behavior: uncertain sessions stay fenced until the process ends.
type Config struct {
	MaxSessions           int
	MaxActionsPerSession  int
	MaxEventsPerSession   int
	MaxSessionEventBytes  int
	MaxRequestRecords     int
	MaxSessionRecordBytes int
	MaxTurnsPerSession    int
	MaxDialogueInputBytes int
	MaxTurnSnapshotEvents int
	MaxCreationRecords    int
	IdleTimeout           time.Duration
	ReconcileTimeout      time.Duration
	Clock                 func() time.Time
	NewSessionID          func() (string, error)
	Dialogue              DialogueService
	Reconciler            DialogueReconciler
	Admission             *admission.Gate
	Catalog               work.Catalog
}

// DefaultConfig returns the D7 section 9 defaults.
func DefaultConfig() Config {
	return Config{
		MaxSessions:           DefaultMaxSessions,
		MaxActionsPerSession:  DefaultMaxActionsPerSession,
		MaxEventsPerSession:   DefaultMaxEventsPerSession,
		MaxSessionEventBytes:  DefaultMaxSessionEventBytes,
		MaxRequestRecords:     DefaultMaxRequestRecords,
		MaxSessionRecordBytes: DefaultMaxSessionRecordBytes,
		MaxTurnsPerSession:    DefaultMaxTurnsPerSession,
		MaxDialogueInputBytes: DefaultMaxDialogueInputBytes,
		MaxTurnSnapshotEvents: DefaultMaxTurnSnapshotEvents,
		MaxCreationRecords:    DefaultMaxCreationRecords,
		IdleTimeout:           DefaultIdleTimeout,
		ReconcileTimeout:      DefaultReconcileTimeout,
		Clock:                 time.Now,
		NewSessionID:          newSessionID,
	}
}

// applyDefaults fills zero Config fields with the defaults.
func (c Config) applyDefaults() Config {
	d := DefaultConfig()
	if c.MaxSessions <= 0 {
		c.MaxSessions = d.MaxSessions
	}
	if c.MaxActionsPerSession <= 0 {
		c.MaxActionsPerSession = d.MaxActionsPerSession
	}
	if c.MaxEventsPerSession <= 0 {
		c.MaxEventsPerSession = d.MaxEventsPerSession
	}
	if c.MaxSessionEventBytes <= 0 {
		c.MaxSessionEventBytes = d.MaxSessionEventBytes
	}
	if c.MaxRequestRecords <= 0 {
		c.MaxRequestRecords = d.MaxRequestRecords
	}
	if c.MaxSessionRecordBytes <= 0 {
		c.MaxSessionRecordBytes = d.MaxSessionRecordBytes
	}
	if c.MaxTurnsPerSession <= 0 {
		c.MaxTurnsPerSession = d.MaxTurnsPerSession
	}
	if c.MaxDialogueInputBytes <= 0 {
		c.MaxDialogueInputBytes = d.MaxDialogueInputBytes
	}
	if c.MaxTurnSnapshotEvents <= 0 {
		c.MaxTurnSnapshotEvents = d.MaxTurnSnapshotEvents
	}
	if c.MaxCreationRecords <= 0 {
		c.MaxCreationRecords = d.MaxCreationRecords
	}
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = d.IdleTimeout
	}
	if c.ReconcileTimeout <= 0 {
		c.ReconcileTimeout = d.ReconcileTimeout
	}
	if c.Clock == nil {
		c.Clock = d.Clock
	}
	if c.NewSessionID == nil {
		c.NewSessionID = d.NewSessionID
	}
	return c
}

// newSessionID returns a fresh opaque session identity. A host
// RNG failure is an execution failure, not a reason to mint a
// predictable time-based identity: the caller fails closed.
func newSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "play-" + hex.EncodeToString(b[:]), nil
}
