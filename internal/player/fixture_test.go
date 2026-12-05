package player

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rynvaro/loreframe/internal/assets"
	"github.com/rynvaro/loreframe/internal/work"
)

// fakeClock is a controllable clock for lifecycle tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// fakeRevisionReader is a map-backed revision reader. Revisions
// are immutable once put: the service never mutates them, and
// tests replace a revision only by putting a new definition under
// a different revision ID.
type fakeRevisionReader struct {
	mu        sync.Mutex
	revisions map[string]*Revision
	err       error
}

func newFakeRevisionReader() *fakeRevisionReader {
	return &fakeRevisionReader{revisions: make(map[string]*Revision)}
}

func revisionKey(workID, revisionID string) string { return workID + "\x00" + revisionID }

func (f *fakeRevisionReader) put(rev *Revision) {
	f.mu.Lock()
	f.revisions[revisionKey(rev.WorkID, rev.RevisionID)] = rev
	f.mu.Unlock()
}

func (f *fakeRevisionReader) ReadRevision(ctx context.Context, workID, revisionID string) (*Revision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	rev, ok := f.revisions[revisionKey(workID, revisionID)]
	if !ok {
		return nil, ErrRevisionNotFound
	}
	return rev, nil
}

// fakeDialogue is a deterministic dialogue service. It records
// every snapshot it receives, returns a canned reply, and can be
// made to fail sends or closes. When blockSend is non-nil,
// SendTurn blocks until the channel is closed, which holds the
// session gate and models an in-flight turn; blockClose does the
// same for CloseSession, modelling an in-flight cleanup. A
// successful SendTurn commits the user input and the reply to the
// fake history, so History returns the committed dialogue in
// publication order.
type fakeDialogue struct {
	mu         sync.Mutex
	snapshots  []*TurnSnapshot
	sendCalls  int
	closeCalls int
	closed     []string
	history    []fakeHistoryEntry
	replyText  string
	replyRunID string
	sendErr    error
	closeErr   error
	historyErr error
	blockSend  chan struct{}
	blockClose chan struct{}
}

// fakeHistoryEntry is one committed dialogue message in the fake,
// tagged with the dialogue session it belongs to.
type fakeHistoryEntry struct {
	sessionID string
	msg       DialogueHistoryMessage
}

func newFakeDialogue() *fakeDialogue {
	return &fakeDialogue{replyText: "Hello, traveller."}
}

func (f *fakeDialogue) SendTurn(ctx context.Context, snap *TurnSnapshot) (*DialogueReply, error) {
	f.mu.Lock()
	f.snapshots = append(f.snapshots, snap.clone())
	f.sendCalls++
	block := f.blockSend
	err := f.sendErr
	reply := f.replyText
	runID := f.replyRunID
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	// A successful turn commits a user message and an assistant
	// reply to the dialogue history, in publication order. Both
	// carry the Run that submitted them, like Axiom history.
	f.mu.Lock()
	n := f.sendCalls
	f.history = append(f.history,
		fakeHistoryEntry{sessionID: snap.DialogueSessionID, msg: DialogueHistoryMessage{MessageID: "msg-" + strconv.Itoa(n) + "-user", RunID: runID, Role: "user", Text: snap.Input}},
		fakeHistoryEntry{sessionID: snap.DialogueSessionID, msg: DialogueHistoryMessage{MessageID: "msg-" + strconv.Itoa(n) + "-assistant", RunID: runID, Role: "assistant", Text: reply}},
	)
	f.mu.Unlock()
	return &DialogueReply{Text: reply, RunID: runID}, nil
}

func (f *fakeDialogue) History(ctx context.Context, dialogueSessionID string) ([]DialogueHistoryMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.historyErr != nil {
		return nil, f.historyErr
	}
	out := []DialogueHistoryMessage{}
	for _, e := range f.history {
		if e.sessionID == dialogueSessionID {
			out = append(out, e.msg)
		}
	}
	return out, nil
}

func (f *fakeDialogue) CloseSession(ctx context.Context, dialogueSessionID string) error {
	f.mu.Lock()
	f.closeCalls++
	block := f.blockClose
	err := f.closeErr
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, dialogueSessionID)
	return err
}

func (f *fakeDialogue) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeCalls
}

func (f *fakeDialogue) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sendCalls
}

func (f *fakeDialogue) lastSnapshot() *TurnSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.snapshots) == 0 {
		return nil
	}
	return f.snapshots[len(f.snapshots)-1]
}

// testFixture loads the Quiet Bookshop fixture definition and the
// repository catalog.
type testFixture struct {
	def     *work.WorkDefinition
	catalog *assets.Catalog
}

func loadFixture(t *testing.T) *testFixture {
	t.Helper()
	cat, err := assets.Load(filepath.Join("..", "..", "assets", "catalog.json"))
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "works", "quiet-bookshop", "work.json"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := work.DecodeAndValidate(data, cat)
	if err != nil {
		t.Fatalf("fixture definition: %v", err)
	}
	return &testFixture{def: def, catalog: cat}
}

// testService builds a Service with a fake clock, deterministic
// session IDs and the fixture revision work_1/rev_1. cfg overrides
// apply on top of the test defaults; Clock, NewSessionID, Dialogue
// and Catalog are filled by the helper when left zero.
func testService(t *testing.T, cfg Config) (*Service, *fakeRevisionReader, *fakeDialogue, *fakeClock) {
	t.Helper()
	fix := loadFixture(t)
	reader := newFakeRevisionReader()
	reader.put(&Revision{WorkID: "work_1", RevisionID: "rev_1", Definition: fix.def})
	dlg := newFakeDialogue()
	clock := newFakeClock()
	var idCounter int
	var idMu sync.Mutex
	if cfg.Clock == nil {
		cfg.Clock = clock.Now
	}
	if cfg.NewSessionID == nil {
		cfg.NewSessionID = func() (string, error) {
			idMu.Lock()
			defer idMu.Unlock()
			idCounter++
			return "play-" + itoa(idCounter), nil
		}
	}
	if cfg.Dialogue == nil {
		cfg.Dialogue = dlg
	}
	if cfg.Catalog == nil {
		cfg.Catalog = fix.catalog
	}
	svc, err := NewService(reader, cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, reader, dlg, clock
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// startCounter issues unique creation request IDs for
// mustStart. Every Start call in tests uses a fresh ID, so
// creation replay never fires by accident.
var startCounter int64

func mustStart(t *testing.T, svc *Service, workID, revisionID string) *StartResult {
	t.Helper()
	id := atomic.AddInt64(&startCounter, 1)
	res, err := svc.Start(context.Background(), StartRequest{WorkID: workID, RevisionID: revisionID, RequestID: "start-" + itoa(int(id))})
	if err != nil {
		t.Fatalf("Start(%s/%s): %v", workID, revisionID, err)
	}
	return res
}

func mustActivate(t *testing.T, svc *Service, sessionID string, req ActivateRequest) *ActionResult {
	t.Helper()
	res, err := svc.Activate(context.Background(), sessionID, req)
	if err != nil {
		t.Fatalf("Activate(%+v): %v", req, err)
	}
	return res
}

func mustInspect(t *testing.T, svc *Service, sessionID string) *SessionSnapshot {
	t.Helper()
	snap, err := svc.Inspect(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("Inspect(%s): %v", sessionID, err)
	}
	return snap
}

func mustSend(t *testing.T, svc *Service, sessionID string, req SendMessageRequest) *DialogueResult {
	t.Helper()
	res, err := svc.SendMessage(context.Background(), sessionID, req)
	if err != nil {
		t.Fatalf("SendMessage(%+v): %v", req, err)
	}
	return res
}

func hasCode(err error, code string) bool {
	var re *RuntimeError
	if !errors.As(err, &re) {
		return false
	}
	return re.Code == code
}

func hasPhase(err error, phase string) bool {
	var re *RuntimeError
	if !errors.As(err, &re) {
		return false
	}
	return re.Phase == phase
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return data
}
