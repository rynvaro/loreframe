package player

import (
	"crypto/rand"
	"encoding/hex"
	"time"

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
	// DefaultIdleTimeout bounds play session idleness (D7 section
	// 9). An idle session past this deadline is reclaimed; an
	// active operation is never expired as idle.
	DefaultIdleTimeout = 30 * time.Minute
)

// Config tunes one player Service. Zero values select the defaults
// from DefaultConfig. Clock and NewSessionID are test hooks; the
// production defaults are time.Now and crypto-random IDs. Dialogue
// is the character dialogue boundary; a nil Dialogue means player
// messages are unavailable and SendMessage fails with
// execution_failed. Catalog is the approved asset catalog used to
// resolve display-safe asset references in PageViews and to
// validate pinned definitions at session start; a nil Catalog
// means structural validation only and no asset resolution.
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
	IdleTimeout           time.Duration
	Clock                 func() time.Time
	NewSessionID          func() string
	Dialogue              DialogueService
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
		IdleTimeout:           DefaultIdleTimeout,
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
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = d.IdleTimeout
	}
	if c.Clock == nil {
		c.Clock = d.Clock
	}
	if c.NewSessionID == nil {
		c.NewSessionID = d.NewSessionID
	}
	return c
}

// newSessionID returns a fresh opaque session identity.
func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing is a host failure, not a gameplay
		// outcome; fall back to a time-based value rather than
		// reusing an identity.
		return "play-" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return "play-" + hex.EncodeToString(b[:])
}
