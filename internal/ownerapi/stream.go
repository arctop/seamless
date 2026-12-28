package ownerapi

// The wake stream: GET stream. One long answer of server-sent events that
// says, as it happens, that something began to wait on the owner. It carries
// the wake rows of internal/notify and nothing else: an id, a kind, a time,
// and the item's id where this phone may be told it.
//
// What holds for it:
//
//   - A row is judged by the phone's reach as it stands when the row is read
//     (Backend.WithPhone, asked again for every batch), never by a list made
//     when the stream opened: an item in a locked project the phone has not
//     opened comes reduced.
//   - It ends with the session, with the first of the phone's unlocks to end
//     (at its time, at Lock again, at a revocation), and when the reach can
//     no longer be read. A phone opens another: what it may be told is then
//     judged afresh.
//   - It resumes: after is the id of the last row the phone handled, and the
//     rows that follow are exactly the ones recorded after it. A cursor this
//     server does not know is answered with reset: the phone loads its list
//     again and goes on from the cursor the event names.
//   - It cannot be held open at the server's cost: each phone holds a bounded
//     number (a new one ends its oldest), all phones together a bounded
//     number, every write has a deadline, and a client that stops reading is
//     dropped at the next heartbeat.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/notify"
)

// Why a stream ends, as its end event says.
const (
	endSession   = "session"   // the session ran out
	endUnlock    = "unlock"    // one of the phone's unlocks ended
	endDisplaced = "displaced" // the phone opened more streams than it holds
	endServer    = "server"    // the server stops, or could not go on
)

// The stream's events.
const (
	eventOpen  = "open"
	eventWake  = "wake"
	eventBeat  = "beat"
	eventReset = "reset"
	eventEnd   = "end"
)

// streamBatch is how many rows one read of the stream takes.
const streamBatch = 100

// StreamOpen is the data of the stream's first event.
type StreamOpen struct {
	Cursor string `json:"cursor" doc:"The cursor the stream goes on from."`
	Beat   int    `json:"beat" doc:"How many seconds pass between two heartbeats at most. A stream silent for twice as long is dead: open another."`
	Until  Time   `json:"until" doc:"When the stream ends at the latest: with the session, or with the first unlock to end."`
}

// StreamReset is the data of a reset event.
type StreamReset struct {
	Cursor string `json:"cursor" doc:"The cursor the stream goes on from. What came before it cannot be told: load the list again."`
}

// StreamEnd is the data of the stream's last event.
type StreamEnd struct {
	Reason string `json:"reason" doc:"session, unlock, displaced or server. Reasons may be added: open another stream after any of them, with a new session when the reason is session."`
}

// stream is one open stream.
type stream struct {
	device string
	// end is closed, once, with the reason the stream ends for.
	end    chan struct{}
	reason string
}

// admit registers a stream of the phone. Past the phone's bound its oldest
// ends; past the bound of all phones the new one is refused.
func (h *Handler) admit(device string) (*stream, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	own := 0
	for _, s := range h.streams {
		if s.device == device {
			own++
		}
	}
	if own < h.lim.StreamsPerPhone && len(h.streams) >= h.lim.Streams {
		return nil, false
	}
	for i := 0; own >= h.lim.StreamsPerPhone && i < len(h.streams); i++ {
		if s := h.streams[i]; s.device == device && s.reason == "" {
			s.reason = endDisplaced
			close(s.end)
			own--
		}
	}
	st := &stream{device: device, end: make(chan struct{})}
	h.streams = append(h.streams, st)
	return st, true
}

// release forgets a stream that returned.
func (h *Handler) release(st *stream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.streams = slices.DeleteFunc(h.streams, func(s *stream) bool { return s == st })
}

// endStreams ends every stream of the phone, for reason.
func (h *Handler) endStreams(device, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.streams {
		if s.device == device && s.reason == "" {
			s.reason = reason
			close(s.end)
		}
	}
}

// Streams reports how many streams are open: a test's and doctor's question.
func (h *Handler) Streams() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams)
}

// writer writes the stream's events, each within the write deadline.
type writer struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	timeout time.Duration
}

// event writes one event and flushes it. An error is the client gone, or one
// that does not read: the stream ends.
func (sw writer) event(name, id string, data any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	// Without a deadline a client that stopped reading would hold this
	// goroutine for as long as its connection stands.
	// (The wall clock's: a connection knows no other.)
	if err := sw.rc.SetWriteDeadline(time.Now().Add(sw.timeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	msg := "event: " + name + "\n"
	if id != "" {
		msg += "id: " + id + "\n"
	}
	if _, err := sw.w.Write([]byte(msg + "data: " + string(body) + "\n\n")); err != nil {
		return err
	}
	return sw.rc.Flush()
}

// serveStream is GET stream.
func (h *Handler) serveStream(q *request) {
	params, err := query(q.r, "after")
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	cursor := params["after"]
	if last := q.r.Header.Get("Last-Event-ID"); cursor == "" && last != "" {
		// A client that reconnects by the events' own ids.
		cursor = last
	}
	if cursor != "" && cursor != notify.Beginning && !ulidForm.MatchString(cursor) {
		refuseInput(q.w, bad(`"after" must be a wake row's id`))
		return
	}
	if h.cfg.Wakes == nil {
		refuse(q.w, wordServer, "this server has no wake signals to stream")
		return
	}
	ctx, rc, err := h.cfg.Backend.WithPhone(q.ctx, q.phone)
	if err != nil {
		h.failed(q, "stream reach", err)
		return
	}
	st, ok := h.admit(q.phone.DeviceID)
	if !ok {
		q.w.Header().Set("Retry-After", "30")
		refuse(q.w, wordLimit, "too many streams are open on this server")
		return
	}
	defer h.release(st)

	// The rule reads the reach of the batch it judges: reach is replaced
	// before every read, by this goroutine alone.
	reach := rc
	f := h.cfg.Wakes.Follow(func(project string) bool { return !slices.Contains(reach.Locked, project) })
	defer f.Close()

	now := h.cfg.Now()
	until := q.phone.ExpiresAt
	if until.IsZero() || until.After(now.Add(sessionMax)) {
		until = now.Add(sessionMax)
	}
	untilReason := endSession
	if !rc.Until.IsZero() && rc.Until.Before(until) {
		until, untilReason = rc.Until, endUnlock
	}
	sw := writer{w: q.w, rc: http.NewResponseController(q.w), timeout: h.lim.WriteTimeout}
	// The stream outlives the server's read timeout: nothing more is read.
	if err := sw.rc.SetReadDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		h.cfg.Logger.Debug("ownerapi: stream read deadline", "error", err)
	}
	if cursor == "" {
		// No cursor yet: the stream starts at now.
		m, err := f.Now(ctx)
		if err != nil {
			h.failed(q, "stream start", err)
			return
		}
		cursor = m.Cursor
	}
	q.w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	q.w.Header().Set("X-Accel-Buffering", "no")
	q.w.WriteHeader(http.StatusOK)
	if err := sw.event(eventOpen, "", StreamOpen{Cursor: cursor, Beat: int(h.lim.Beat / time.Second), Until: Stamp(until)}); err != nil {
		return
	}
	end := func(reason string) {
		// The stream ends either way: a last write that fails is the client gone.
		_ = sw.event(eventEnd, "", StreamEnd{Reason: reason}) //nolint:errcheck // the stream ends whether or not its last event arrives
	}
	deadline := time.NewTimer(until.Sub(now))
	defer deadline.Stop()
	beat := time.NewTicker(h.lim.Beat)
	defer beat.Stop()
	open := slices.Clone(rc.Open)
	// look reads the phone's reach again: false when it shrank or cannot be
	// read, and the stream then ends.
	look := func() bool {
		if h.cfg.Paired != nil && !h.cfg.Paired(q.ctx, q.phone) {
			// Revoked by another process: the edge refuses its next request,
			// and this one ends here.
			end(endSession)
			return false
		}
		_, fresh, err := h.cfg.Backend.WithPhone(q.ctx, q.phone)
		if err != nil {
			end(endServer)
			return false
		}
		for _, p := range open {
			if !slices.Contains(fresh.Open, p) {
				end(endUnlock)
				return false
			}
		}
		reach, open = fresh, slices.Clone(fresh.Open)
		if !fresh.Until.IsZero() && fresh.Until.Before(until) {
			until, untilReason = fresh.Until, endUnlock
			deadline.Reset(until.Sub(h.cfg.Now()))
		}
		return true
	}
	// over asks, before a batch of a backlog is read, what the wait below
	// asks between two backlogs: a long one is not told past the stream's end.
	over := func() bool {
		select {
		case <-ctx.Done():
		case <-st.end:
			end(st.reason)
		case <-deadline.C:
			end(untilReason)
		default:
			return !look()
		}
		return true
	}
	for {
		select {
		case <-ctx.Done():
			// The client left, the phone was revoked, or the server stops.
			return
		case <-st.end:
			end(st.reason)
			return
		case <-deadline.C:
			end(untilReason)
			return
		case <-beat.C:
			if !look() {
				return
			}
			if err := sw.event(eventBeat, "", struct{}{}); err != nil {
				return
			}
		case _, more := <-f.More():
			if !more {
				end(endServer)
				return
			}
			for {
				if over() {
					return
				}
				sigs, err := f.After(ctx, cursor, streamBatch)
				if errors.Is(err, notify.ErrUnknownCursor) {
					// What was missed cannot be told: the phone loads its
					// list again, and the stream goes on from now.
					m, nerr := f.Now(ctx)
					if nerr != nil {
						end(endServer)
						return
					}
					cursor = m.Cursor
					if err := sw.event(eventReset, "", StreamReset{Cursor: cursor}); err != nil {
						return
					}
					continue
				}
				if err != nil {
					if !errors.Is(err, context.Canceled) {
						h.cfg.Logger.Warn("ownerapi: stream read", "device", q.phone.DeviceID, "error", err)
					}
					end(endServer)
					return
				}
				if len(sigs) == 0 {
					break
				}
				for _, s := range sigs {
					if err := sw.event(eventWake, s.ID, signalOf(s)); err != nil {
						return
					}
					cursor = s.ID
				}
			}
		}
	}
}

// sessionMax is the longest a stream stands whatever the session says: a
// session lasts devices.SessionTTL and is never renewed.
const sessionMax = 15 * time.Minute
