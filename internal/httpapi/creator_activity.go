package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/rynvaro/loreframe/internal/work"
)

const creatorActivityLifetime = 2 * time.Minute

func (s *Server) handleCreatorActivity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, r, http.MethodGet)
		return
	}
	// A foreign browser origin need not be allowed to occupy stream slots.
	origins, present := r.Header["Origin"]
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "cross-site" || site == "same-site" || (present && (len(origins) != 1 || !sameOrigin(origins[0], r))) {
		s.writeError(w, newAPIError(http.StatusForbidden, CodeForbidden, "request origin is not allowed"))
		return
	}
	if s.creators == nil {
		s.writeError(w, newAPIError(http.StatusNotFound, CodeNotFound, "creator activity is unavailable"))
		return
	}
	requestID := r.URL.Query().Get("requestId")
	after := 0
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			s.writeError(w, newAPIError(http.StatusBadRequest, "invalid_input", "invalid activity cursor"))
			return
		}
		after = n
	}
	if requestID == "" || len(requestID) > work.MaxRequestIDLength {
		s.writeError(w, newAPIError(http.StatusBadRequest, "invalid_input", "invalid creator request ID"))
		return
	}
	select {
	case s.creatorActivity <- struct{}{}:
		defer func() { <-s.creatorActivity }()
	default:
		s.writeError(w, newAPIError(http.StatusServiceUnavailable, "capacity_exceeded", "creator activity stream capacity reached"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	rows, changed, done, err := s.creators.ReadActivity(id, requestID, after)
	if s.writeErrorOr(w, err) {
		return
	}
	// 204 stops automatic reconnection when the turn was consumed or superseded.
	if done && len(rows) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctrl := http.NewResponseController(w)
	defer ctrl.SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithTimeout(r.Context(), creatorActivityLifetime)
	defer cancel()
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	write := func(frame string) bool {
		err := ctrl.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		_, err = fmt.Fprint(w, frame)
		return err == nil && ctrl.Flush() == nil
	}
	if !write("retry: 1000\n: creator activity\n\n") {
		return
	}
	// A live reader needs an explicit stop; unlike a 204, ordinary EOF
	// would tell EventSource to reconnect even when this observer is done.
	end := func() { write("event: activity-end\ndata: {}\n\n") }
	for {
		for _, row := range rows {
			data, err := json.Marshal(row)
			if err != nil || !write(fmt.Sprintf("id: %d\nevent: activity\ndata: %s\n\n", row.Sequence, data)) {
				return
			}
			after = row.Sequence
		}
		if done {
			end()
			return
		}
		select {
		case <-ctx.Done():
			if r.Context().Err() == nil {
				end()
			}
			return
		case <-changed:
		case <-heartbeat.C:
			if !write(": heartbeat\n\n") {
				return
			}
		}
		rows, changed, done, err = s.creators.ReadActivity(id, requestID, after)
		if err != nil {
			end()
			return
		}
	}
}
