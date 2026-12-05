package admission

import (
	"errors"
	"sync"
	"testing"
)

func TestGateSessionCapacity(t *testing.T) {
	g := NewGate(Config{MaxSessions: 2})
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatalf("AdmitSession s1: %v", err)
	}
	if err := g.AdmitSession("s2"); err != nil {
		t.Fatalf("AdmitSession s2: %v", err)
	}
	if err := g.AdmitSession("s3"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("AdmitSession s3 = %v, want capacity", err)
	}
	if n := g.SessionCount(); n != 2 {
		t.Fatalf("SessionCount = %d, want 2", n)
	}
	// Duplicate admission is a no-op success, not a second slot.
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatalf("AdmitSession s1 again: %v", err)
	}
	if n := g.SessionCount(); n != 2 {
		t.Fatalf("SessionCount = %d, want 2", n)
	}
	g.ReleaseSession("s1")
	if n := g.SessionCount(); n != 1 {
		t.Fatalf("SessionCount = %d, want 1", n)
	}
	if err := g.AdmitSession("s3"); err != nil {
		t.Fatalf("AdmitSession s3 after release: %v", err)
	}
	// Release is idempotent.
	g.ReleaseSession("s1")
	g.ReleaseSession("missing")
	if n := g.SessionCount(); n != 2 {
		t.Fatalf("SessionCount = %d, want 2", n)
	}
}

func TestGateRunSemaphore(t *testing.T) {
	g := NewGate(Config{MaxConcurrentRuns: 2})
	release1, ok := g.TryAcquireRun()
	if !ok || release1 == nil {
		t.Fatal("first acquire must succeed")
	}
	release2, ok := g.TryAcquireRun()
	if !ok {
		t.Fatal("second acquire must succeed")
	}
	if _, ok := g.TryAcquireRun(); ok {
		t.Fatal("third acquire must fail when both slots are held")
	}
	if n := g.RunsInFlight(); n != 2 {
		t.Fatalf("RunsInFlight = %d, want 2", n)
	}
	release1()
	if _, ok := g.TryAcquireRun(); !ok {
		t.Fatal("acquire must succeed after a release")
	}
	// Release is idempotent: a double release must not free a slot
	// another Run holds.
	release1()
	release2()
	if n := g.RunsInFlight(); n != 1 {
		t.Fatalf("RunsInFlight = %d, want 1", n)
	}
}

func TestGateRunSemaphoreConcurrent(t *testing.T) {
	g := NewGate(Config{MaxConcurrentRuns: 4})
	var wg sync.WaitGroup
	held := make(chan func(), 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if release, ok := g.TryAcquireRun(); ok {
				held <- release
			}
		}()
	}
	wg.Wait()
	close(held)
	n := 0
	for release := range held {
		n++
		release()
	}
	if n != 4 {
		t.Fatalf("acquired %d slots, want 4", n)
	}
	if got := g.RunsInFlight(); got != 0 {
		t.Fatalf("RunsInFlight = %d, want 0", got)
	}
}

func TestGateReservationQuota(t *testing.T) {
	// Two reservations per session, one per reservation.
	g := NewGate(Config{MaxSessionRetainedBytes: 2 * DefaultReservationBytes})
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatal(err)
	}
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatalf("first ReserveRun: %v", err)
	}
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatalf("second ReserveRun: %v", err)
	}
	if err := g.ReserveRun("s1"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("third ReserveRun = %v, want capacity", err)
	}
	// Settling below the reservation keeps the reservation.
	g.SettleRun("s1", 1024)
	if got := g.Retained("s1"); got != 2*DefaultReservationBytes {
		t.Fatalf("Retained = %d, want %d", got, 2*DefaultReservationBytes)
	}
	// Settling above the reservation charges the excess.
	g.SettleRun("s1", DefaultReservationBytes+512)
	if got := g.Retained("s1"); got != 2*DefaultReservationBytes+512 {
		t.Fatalf("Retained = %d, want %d", got, 2*DefaultReservationBytes+512)
	}
	// Double settle is a no-op.
	g.SettleRun("s1", 1<<30)
	if got := g.Retained("s1"); got != 2*DefaultReservationBytes+512 {
		t.Fatalf("Retained = %d, want %d", got, 2*DefaultReservationBytes+512)
	}
}

func TestGateReservationRefund(t *testing.T) {
	g := NewGate(Config{})
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatal(err)
	}
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatal(err)
	}
	if got := g.Retained("s1"); got != DefaultReservationBytes {
		t.Fatalf("Retained = %d, want %d", got, DefaultReservationBytes)
	}
	g.RefundRun("s1")
	if got := g.Retained("s1"); got != 0 {
		t.Fatalf("Retained = %d, want 0", got)
	}
	// Double refund is a no-op.
	g.RefundRun("s1")
	if got := g.Retained("s1"); got != 0 {
		t.Fatalf("Retained = %d, want 0", got)
	}
	// A refund after settlement is a no-op: the settled Run's
	// reservation is not refundable.
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatal(err)
	}
	g.SettleRun("s1", 100)
	g.RefundRun("s1")
	if got := g.Retained("s1"); got != DefaultReservationBytes {
		t.Fatalf("Retained = %d, want %d", got, DefaultReservationBytes)
	}
}

func TestGateGlobalAggregate(t *testing.T) {
	// Aggregate allows exactly one reservation across sessions.
	g := NewGate(Config{MaxGlobalRetainedBytes: DefaultReservationBytes})
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatal(err)
	}
	if err := g.AdmitSession("s2"); err != nil {
		t.Fatal(err)
	}
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatalf("ReserveRun s1: %v", err)
	}
	if err := g.ReserveRun("s2"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("ReserveRun s2 = %v, want capacity", err)
	}
	// Releasing the session releases its bytes for others.
	g.ReleaseSession("s1")
	if err := g.ReserveRun("s2"); err != nil {
		t.Fatalf("ReserveRun s2 after release: %v", err)
	}
	if got := g.GlobalRetained(); got != DefaultReservationBytes {
		t.Fatalf("GlobalRetained = %d, want %d", got, DefaultReservationBytes)
	}
}

func TestGateReserveUnknownSession(t *testing.T) {
	g := NewGate(Config{})
	if err := g.ReserveRun("missing"); err == nil {
		t.Fatal("ReserveRun for an unknown session must fail")
	}
	// Settle and refund of an unknown session are no-ops.
	g.SettleRun("missing", 1<<20)
	g.RefundRun("missing")
}

func TestGateDefaults(t *testing.T) {
	g := NewGate(Config{})
	if g.cfg.MaxSessions != DefaultMaxSessions {
		t.Errorf("MaxSessions = %d, want %d", g.cfg.MaxSessions, DefaultMaxSessions)
	}
	if g.cfg.MaxConcurrentRuns != DefaultMaxConcurrentRuns {
		t.Errorf("MaxConcurrentRuns = %d, want %d", g.cfg.MaxConcurrentRuns, DefaultMaxConcurrentRuns)
	}
	if g.cfg.ReservationBytes != DefaultReservationBytes {
		t.Errorf("ReservationBytes = %d, want %d", g.cfg.ReservationBytes, DefaultReservationBytes)
	}
	if g.cfg.MaxSessionRetainedBytes != DefaultMaxSessionRetainedBytes {
		t.Errorf("MaxSessionRetainedBytes = %d, want %d", g.cfg.MaxSessionRetainedBytes, DefaultMaxSessionRetainedBytes)
	}
	if g.cfg.MaxGlobalRetainedBytes != DefaultMaxGlobalRetainedBytes {
		t.Errorf("MaxGlobalRetainedBytes = %d, want %d", g.cfg.MaxGlobalRetainedBytes, DefaultMaxGlobalRetainedBytes)
	}
}

// Host-retained bytes count toward the session quota and the
// global aggregate: a session holding 7 MiB of traces cannot
// reserve another 4 MiB Run against a 10 MiB session quota.
// SetHostRetained is a level, not an accumulation: lowering it
// frees the difference.
func TestGateHostRetainedCountsTowardQuota(t *testing.T) {
	g := NewGate(Config{MaxSessionRetainedBytes: 10 << 20, MaxGlobalRetainedBytes: 20 << 20})
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatal(err)
	}
	g.SetHostRetained("s1", 7<<20)
	if err := g.ReserveRun("s1"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("ReserveRun with 7 MiB host = %v, want capacity", err)
	}
	g.SetHostRetained("s1", 5<<20)
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatalf("ReserveRun with 5 MiB host: %v", err)
	}
	// Retained reports the full accounted total: the reservation
	// plus the host level.
	if got := g.Retained("s1"); got != 9<<20 {
		t.Fatalf("Retained = %d, want %d", got, 9<<20)
	}
	if got := g.GlobalRetained(); got != 9<<20 {
		t.Fatalf("GlobalRetained = %d, want %d", got, 9<<20)
	}
	// Lowering the level frees the difference: a second Run now
	// fits the session quota (5 MiB host is 3 MiB; 3 + 4 + 4 =
	// 11 MiB still exceeds 10 MiB, so drop to 1 MiB first).
	g.SetHostRetained("s1", 1<<20)
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatalf("ReserveRun after lowering host: %v", err)
	}
	if got := g.Retained("s1"); got != 9<<20 {
		t.Fatalf("Retained = %d, want %d", got, 9<<20)
	}
	// Releasing the session releases the host bytes too.
	g.ReleaseSession("s1")
	if got := g.GlobalRetained(); got != 0 {
		t.Fatalf("GlobalRetained after release = %d, want 0", got)
	}
}

// A measurement failure stops aggregate new Run admission: the
// global total is unknown while an unmeasured retained session
// exists, so even healthy sessions admit nothing until every
// flagged session is released. A fresh admission of the same id
// starts unflagged.
func TestGateMeasurementFailureStopsAdmissions(t *testing.T) {
	g := NewGate(Config{})
	for _, id := range []string{"s1", "s2"} {
		if err := g.AdmitSession(id); err != nil {
			t.Fatal(err)
		}
	}
	g.FlagMeasurementFailed("s1")
	if err := g.ReserveRun("s1"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("ReserveRun on flagged session = %v, want capacity", err)
	}
	if err := g.ReserveRun("s2"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("ReserveRun on a healthy session with a flagged session = %v, want capacity (aggregate stop)", err)
	}
	if _, ok := g.TryAcquireRun(); ok {
		t.Fatal("TryAcquireRun with a flagged session = true, want false")
	}
	g.ReleaseSession("s1")
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatal(err)
	}
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatalf("ReserveRun after re-admission: %v", err)
	}
	if err := g.ReserveRun("s2"); err != nil {
		t.Fatalf("ReserveRun on s2 after the flagged session is gone: %v", err)
	}
}

// Settling above the reservation charges the excess, and the next
// admission is checked against the new total: overage stops
// further admissions without any new mechanism.
func TestGateOverageStopsAdmissions(t *testing.T) {
	g := NewGate(Config{MaxSessionRetainedBytes: 2*DefaultReservationBytes + 512})
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatal(err)
	}
	if err := g.ReserveRun("s1"); err != nil {
		t.Fatalf("first ReserveRun: %v", err)
	}
	// Settle with a measured representation above the
	// reservation: the excess is charged.
	g.SettleRun("s1", DefaultReservationBytes+1024)
	if got := g.Retained("s1"); got != DefaultReservationBytes+1024 {
		t.Fatalf("Retained = %d, want %d", got, DefaultReservationBytes+1024)
	}
	if err := g.ReserveRun("s1"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("ReserveRun after overage = %v, want capacity", err)
	}
}

// A measurement failure stops aggregate new Run admission: the
// global total is unknown while an unmeasured retained session
// exists, so even healthy sessions admit nothing until every
// flagged session is released.
func TestGateMeasurementFailureStopsAggregateAdmission(t *testing.T) {
	g := NewGate(Config{})
	for _, id := range []string{"s1", "s2"} {
		if err := g.AdmitSession(id); err != nil {
			t.Fatal(err)
		}
	}
	g.FlagMeasurementFailed("s1")
	if release, ok := g.TryAcquireRun(); ok {
		release()
		t.Fatal("TryAcquireRun with a flagged session = true, want false")
	}
	if err := g.ReserveRun("s2"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("ReserveRun on a healthy session with a flagged session = %v, want capacity", err)
	}
	// Flagging the same session twice still counts once:
	// releasing it clears the stop.
	g.FlagMeasurementFailed("s1")
	g.ReleaseSession("s1")
	release, ok := g.TryAcquireRun()
	if !ok {
		t.Fatal("TryAcquireRun after releasing the flagged session = false, want true")
	}
	release()
	// Two flagged sessions keep the stop until both are gone.
	if err := g.AdmitSession("s1"); err != nil {
		t.Fatal(err)
	}
	g.FlagMeasurementFailed("s1")
	g.FlagMeasurementFailed("s2")
	g.ReleaseSession("s1")
	if _, ok := g.TryAcquireRun(); ok {
		t.Fatal("TryAcquireRun with one flagged session left = true, want false")
	}
	g.ReleaseSession("s2")
	if _, ok := g.TryAcquireRun(); !ok {
		t.Fatal("TryAcquireRun after releasing all flagged sessions = false, want true")
	}
}
