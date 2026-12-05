package admission

import (
	"errors"
	"sync"
)

// Shared D7 section 9 totals. These are the defaults; Config may
// override them. ReservationBytes must equal
// agent.CreatorRunRetainedReservationBytes: it is the same D7
// reservation estimate (4 MiB per admitted Run), stated here so this
// package — which the agent package imports — does not create a
// dependency cycle. MaxSessionRetainedBytes is 32 attempts times
// one reservation each.
const (
	// DefaultMaxSessions bounds total retained active/closing
	// sessions across creator and player conversations.
	DefaultMaxSessions = 32
	// DefaultMaxConcurrentRuns bounds model Runs in flight at once.
	DefaultMaxConcurrentRuns = 4
	// DefaultReservationBytes is the conservative per-Run retention
	// reservation charged at Run admission. It is a reservation
	// estimate, not a verified hard bound on stored bytes (see
	// agent.CreatorRunRetainedReservationBytes).
	DefaultReservationBytes = 4 * 1024 * 1024
	// DefaultMaxSessionRetainedBytes bounds the retained bytes of
	// one conversation: 32 attempts times one reservation each.
	DefaultMaxSessionRetainedBytes = 32 * DefaultReservationBytes
	// DefaultMaxGlobalRetainedBytes bounds the retained bytes of
	// all conversations together. It is deliberately conservative
	// against the 4 GiB arithmetic maximum (32 sessions times
	// 128 MiB): it bounds total reservations well below it while
	// still allowing many concurrent conversations, because
	// measured retained representations are far below the
	// reservation in practice. It is a reservation-accounting cap,
	// not a process memory guarantee.
	DefaultMaxGlobalRetainedBytes = 512 * 1024 * 1024
)

// ErrCapacity reports an exhausted shared bound. Callers map it to
// capacity_exceeded; the message names the bound and never carries
// request content.
var ErrCapacity = errors.New("admission: capacity exceeded")

// Config tunes one Gate. Zero values select the defaults.
type Config struct {
	MaxSessions             int
	MaxConcurrentRuns       int
	ReservationBytes        int64
	MaxSessionRetainedBytes int64
	MaxGlobalRetainedBytes  int64
}

// DefaultConfig returns the D7 section 9 defaults.
func DefaultConfig() Config {
	return Config{
		MaxSessions:             DefaultMaxSessions,
		MaxConcurrentRuns:       DefaultMaxConcurrentRuns,
		ReservationBytes:        DefaultReservationBytes,
		MaxSessionRetainedBytes: DefaultMaxSessionRetainedBytes,
		MaxGlobalRetainedBytes:  DefaultMaxGlobalRetainedBytes,
	}
}

func (c Config) applyDefaults() Config {
	d := DefaultConfig()
	if c.MaxSessions <= 0 {
		c.MaxSessions = d.MaxSessions
	}
	if c.MaxConcurrentRuns <= 0 {
		c.MaxConcurrentRuns = d.MaxConcurrentRuns
	}
	if c.ReservationBytes <= 0 {
		c.ReservationBytes = d.ReservationBytes
	}
	if c.MaxSessionRetainedBytes <= 0 {
		c.MaxSessionRetainedBytes = d.MaxSessionRetainedBytes
	}
	if c.MaxGlobalRetainedBytes <= 0 {
		c.MaxGlobalRetainedBytes = d.MaxGlobalRetainedBytes
	}
	return c
}

// sessionAccount is the retained-byte accounting of one conversation:
// the sum over its admitted Runs of max(reservation, measured
// retained bytes), plus the host-retained bytes that are not part
// of any Run snapshot (trace capture and other bounded host
// components). The reservation is charged at admission; on
// terminal reconciliation the measured representation may add the
// excess over the reservation, never less. outstanding counts
// reservations not yet settled or refunded, so each ReserveRun is
// closed by exactly one SettleRun or RefundRun. hostRetained is a
// level set by the owning service (the current trace bytes of the
// session), not an accumulation: replacing it adjusts the totals
// by the delta. measurementFailed is sticky: when the owning
// service cannot measure a terminal Run, further admissions stop
// until the session is released, because the totals no longer
// reflect reality. The account is released wholesale when the
// session is removed.
type sessionAccount struct {
	retained          int64
	outstanding       int
	hostRetained      int64
	measurementFailed bool
}

// Gate enforces the shared totals. Sessions are admitted and
// released by their owning services; Run slots and reservations are
// charged per admitted Run. All accounting is in-memory and
// process-local: a restart drops every reservation with the
// sessions, which is correct because sessions do not survive a
// restart either.
type Gate struct {
	mu             sync.Mutex
	cfg            Config
	sessions       map[string]*sessionAccount
	runSlots       int
	globalRetained int64
	// flaggedSessions counts the retained sessions whose
	// measurement failed. While any is retained, the global
	// total is unknown, so no new Run is admitted anywhere
	// (see TryAcquireRun and ReserveRun): the stop clears only
	// when every flagged session is released.
	flaggedSessions int
}

// NewGate builds a Gate with the given Config (zero selects
// defaults).
func NewGate(cfg Config) *Gate {
	return &Gate{cfg: cfg.applyDefaults(), sessions: make(map[string]*sessionAccount)}
}

// AdmitSession reserves one retained-session slot for id. It fails
// with ErrCapacity when the shared total is exhausted. The caller
// must release the slot with ReleaseSession when the session is
// removed; a duplicate admission of the same id is a no-op success
// (the slot is already held).
func (g *Gate) AdmitSession(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.sessions[id]; ok {
		return nil
	}
	if len(g.sessions) >= g.cfg.MaxSessions {
		return ErrCapacity
	}
	g.sessions[id] = &sessionAccount{}
	return nil
}

// ReleaseSession releases the slot and all retained bytes of id.
// It is idempotent: releasing an unknown id is a no-op. The
// measurement-failed flag goes with the account, so a fresh
// admission of the same id starts unflagged, and releasing a
// flagged session counts it out of the aggregate stop.
func (g *Gate) ReleaseSession(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if acct, ok := g.sessions[id]; ok {
		g.globalRetained -= acct.retained + acct.hostRetained
		if acct.measurementFailed {
			g.flaggedSessions--
		}
		delete(g.sessions, id)
	}
}

// SessionCount returns the number of retained sessions.
func (g *Gate) SessionCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.sessions)
}

// TryAcquireRun takes one concurrent-Run slot. It is non-blocking:
// when all slots are in use it reports ok=false and the caller must
// reject the admission explicitly (capacity_exceeded), never queue.
// The returned release must be called exactly once when the Run
// ends, whether it completed, failed or never started after
// acquisition. Callers acquire the slot immediately before starting
// a Run and release it after terminal reconciliation. While any
// retained session is flagged for a measurement failure, no new Run
// is admitted anywhere: the global total is unknown, so the
// aggregate stop holds until every flagged session is released.
func (g *Gate) TryAcquireRun() (release func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.flaggedSessions > 0 {
		return nil, false
	}
	if g.runSlots >= g.cfg.MaxConcurrentRuns {
		return nil, false
	}
	g.runSlots++
	released := false
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if !released {
			released = true
			g.runSlots--
		}
	}, true
}

// RunsInFlight returns the number of Run slots currently held.
func (g *Gate) RunsInFlight() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.runSlots
}

// ReserveRun charges one reservation against the session quota and
// the global aggregate. It fails with ErrCapacity when either
// bound would be exceeded, charging nothing. The session must have
// been admitted with AdmitSession; an unknown session is a host
// wiring error and also fails. The host-retained level (trace
// capture and other bounded host components) counts toward both
// bounds alongside the Run reservations, and while any retained
// session is flagged for a measurement failure no Run is admitted
// anywhere — the flagged session's own totals no longer reflect
// reality, and the global total is unknown, so the aggregate stop
// holds until every flagged session is released.
//
// The player's per-session record/event/definition retention is a
// separate bounded allowance, NOT charged to this gate: one play
// session retains at most 256 KiB of request records
// (DefaultMaxSessionRecordBytes), 256 KiB of action events
// (DefaultMaxSessionEventBytes), and one pinned work definition
// (work.MaxWorkBytes, 256 KiB), 768 KiB in total, each enforced by
// the player's own caps. The gate's Run reservation covers the
// Run's retained representation (plus, for creator Runs, its host
// outcome record); it does not cover the player's records, events
// or definition, and those are not counted here. The caller must
// settle the reservation with exactly one of SettleRun (the Run
// reached a terminal outcome) or RefundRun (no Run started), unless
// the session is released wholesale first.
func (g *Gate) ReserveRun(sessionID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	acct, ok := g.sessions[sessionID]
	if !ok {
		return errors.New("admission: session is not admitted")
	}
	if g.flaggedSessions > 0 {
		return ErrCapacity
	}
	if acct.retained+acct.hostRetained+g.cfg.ReservationBytes > g.cfg.MaxSessionRetainedBytes {
		return ErrCapacity
	}
	if g.globalRetained+g.cfg.ReservationBytes > g.cfg.MaxGlobalRetainedBytes {
		return ErrCapacity
	}
	acct.retained += g.cfg.ReservationBytes
	acct.outstanding++
	g.globalRetained += g.cfg.ReservationBytes
	return nil
}

// SetHostRetained sets the host-retained byte level of one session:
// the bounded host components that are not part of any Run
// snapshot (trace capture and other bounded host components, up to
// 8 MiB per session for traces). It is a level, not an
// accumulation: the totals move by the delta from the previous
// level. Unknown sessions are ignored: the owning service refreshes
// the level only for sessions it admitted.
func (g *Gate) SetHostRetained(sessionID string, bytes int64) {
	if bytes < 0 {
		bytes = 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	acct, ok := g.sessions[sessionID]
	if !ok {
		return
	}
	g.globalRetained += bytes - acct.hostRetained
	acct.hostRetained = bytes
}

// FlagMeasurementFailed marks one session as unmeasurable: the
// owning service could not measure a terminal Run, so the totals
// no longer reflect reality and no new Run is admitted anywhere
// until every flagged session is released (see the aggregate stop
// in TryAcquireRun and ReserveRun). Unknown sessions are ignored,
// and flagging the same session twice still counts once.
func (g *Gate) FlagMeasurementFailed(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if acct, ok := g.sessions[sessionID]; ok && !acct.measurementFailed {
		acct.measurementFailed = true
		g.flaggedSessions++
	}
}

// RefundRun removes one reservation charged by ReserveRun when no
// Run started (a pre-Run admission failure). A refund without an
// outstanding reservation is a no-op, so a double refund or a
// refund after settlement cannot drop the account below zero.
func (g *Gate) RefundRun(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acct, ok := g.sessions[sessionID]
	if !ok || acct.outstanding <= 0 {
		return
	}
	acct.retained -= g.cfg.ReservationBytes
	if acct.retained < 0 {
		acct.retained = 0
	}
	acct.outstanding--
	g.globalRetained -= g.cfg.ReservationBytes
	if g.globalRetained < 0 {
		g.globalRetained = 0
	}
}

// SettleRun adjusts the session total by the measured retained
// bytes of a terminal Run: when the measured representation exceeds
// the reservation, the excess is charged as well, so the totals
// reflect reality; when it is below, the reservation stands (the
// accounting never goes below the conservative estimate). A settle
// without an outstanding reservation is a no-op, so a double settle
// cannot double-charge the excess.
func (g *Gate) SettleRun(sessionID string, measured int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	acct, ok := g.sessions[sessionID]
	if !ok || acct.outstanding <= 0 {
		return
	}
	acct.outstanding--
	if excess := measured - g.cfg.ReservationBytes; excess > 0 {
		acct.retained += excess
		g.globalRetained += excess
	}
}

// Retained returns the retained bytes charged to one session —
// Run reservations and settled excess plus the host-retained
// level — or 0 when the session is unknown.
func (g *Gate) Retained(sessionID string) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if acct, ok := g.sessions[sessionID]; ok {
		return acct.retained + acct.hostRetained
	}
	return 0
}

// GlobalRetained returns the retained bytes charged across all
// sessions.
func (g *Gate) GlobalRetained() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.globalRetained
}
