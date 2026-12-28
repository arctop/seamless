package ownerapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/needs"
)

// rows adds n wake rows in the open project, with ids that sort in order.
func (r *apiRig) rows(n int) []string {
	out := make([]string, 0, n)
	for i := range n {
		id := fmt.Sprintf("01JPH0NE00000000000%07d", i)
		r.wakes.add(id, needs.Gates, apiGate, apiOps, apiNow.Add(-time.Minute))
		out = append(out, id)
	}
	return out
}

// idle requires that the server holds nothing of any stream.
func (r *apiRig) idle() {
	r.t.Helper()
	require.Eventually(r.t, func() bool { return r.h.Streams() == 0 && r.wakes.open() == 0 }, 10*time.Second, 5*time.Millisecond,
		"streams %d, followers %d", r.h.Streams(), r.wakes.open())
}

// expire sets when the phone's unlock of project ends.
func (f *apiFake) expire(device, project string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open[device][project] = at
}

// TestStream_APhoneHoldsTwo: a third stream of one phone ends its oldest,
// and all phones together hold a bounded number.
func TestStream_APhoneHoldsTwo(t *testing.T) {
	r := newAPIRig(t, Limits{StreamsPerPhone: 2, Streams: 3})
	p, other := r.pair("phone-one"), r.pair("phone-two")
	first, second := r.stream(p, "", nil), r.stream(p, "", nil)
	first.want(eventOpen)
	second.want(eventOpen)
	third := r.stream(p, "", nil)
	third.want(eventOpen)
	require.JSONEq(t, `{"reason":"displaced"}`, first.want(eventEnd).data)
	require.Equal(t, "closed", first.next().name)
	require.Eventually(t, func() bool { return r.h.Streams() == 2 }, 5*time.Second, time.Millisecond)

	// The server's bound: the next phone's first stream is taken, its
	// second is refused, and the refusal holds nothing.
	fourth := r.stream(other, "", nil)
	fourth.want(eventOpen)
	refused := r.stream(other, "", nil)
	require.Equal(t, 429, refused.status)
	require.Equal(t, "30", refused.header.Get("Retry-After"))
	require.Contains(t, refused.next().raw, `"reason":"limit"`)
	require.Equal(t, 3, r.h.Streams())
	// A phone at its own bound still opens one: its oldest gives way.
	fifth := r.stream(p, "", nil)
	fifth.want(eventOpen)
	require.JSONEq(t, `{"reason":"displaced"}`, second.want(eventEnd).data)
	for _, s := range []*apiStream{third, fourth, fifth} {
		s.cancel()
	}
	r.idle()
}

// TestStream_EndsWithTheSessionAndTheFirstUnlock: the stream says when it
// ends at the latest, and ends then, with the reason.
func TestStream_EndsWithTheSessionAndTheFirstUnlock(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	// The session has 200ms left on the handler's clock.
	r.ahead.Store(int64(15*time.Minute - 200*time.Millisecond))
	s := r.stream(p, "", nil)
	require.JSONEq(t, `{"cursor":"0","beat":25,"until":"2026-12-26T12:15:00Z"}`, s.want(eventOpen).data)
	began := time.Now()
	require.JSONEq(t, `{"reason":"session"}`, s.want(eventEnd).data)
	require.Less(t, time.Since(began), 5*time.Second)
	require.Equal(t, "closed", s.next().name)
	r.idle()

	// An unlock that ends before the session does ends the stream first.
	r.ahead.Store(0)
	r.unlock(p, apiFinance)
	r.fake.expire(p.id, apiFinance, apiNow.Add(200*time.Millisecond))
	s = r.stream(p, "", nil)
	require.JSONEq(t, `{"cursor":"0","beat":25,"until":"2026-12-26T12:00:00Z"}`, s.want(eventOpen).data)
	require.JSONEq(t, `{"reason":"unlock"}`, s.want(eventEnd).data)
	r.idle()
}

// TestStream_BeatsAndReadsTheReachAgain: a quiet stream beats, and at every
// beat the phone's reach is read again: one that shrank or cannot be read
// ends the stream.
func TestStream_BeatsAndReadsTheReachAgain(t *testing.T) {
	r := newAPIRig(t, Limits{Beat: 30 * time.Millisecond})
	p := r.pair("phone-one")
	r.unlock(p, apiFinance)
	s := r.stream(p, "", nil)
	s.want(eventOpen)
	for range 3 {
		beat := s.want(eventBeat)
		require.Equal(t, "{}", beat.data)
		require.Empty(t, beat.id)
	}
	// The unlock ends behind the stream's back (its time, a revocation of
	// the lock, another process): the next beat finds it gone.
	require.NoError(t, r.fake.PhoneUnlockEnd(context.Background(), devicesPhone(p), apiFinance))
	for {
		ev := s.next()
		if ev.name == eventBeat {
			continue
		}
		require.Equal(t, eventEnd, ev.name)
		require.JSONEq(t, `{"reason":"unlock"}`, ev.data)
		break
	}
	r.idle()

	s = r.stream(p, "", nil)
	s.want(eventOpen)
	r.fake.fail(errAPIBoom, nil, nil)
	for {
		ev := s.next()
		if ev.name == eventBeat {
			continue
		}
		require.Equal(t, eventEnd, ev.name)
		require.JSONEq(t, `{"reason":"server"}`, ev.data)
		require.NotContains(t, ev.raw, "secret detail")
		break
	}
	r.idle()
	// And a reach that cannot be read opens no stream at all.
	refused := r.stream(p, "", nil)
	require.Equal(t, 503, refused.status)
	require.Zero(t, r.h.Streams())
}

// TestStream_ResumesAndResets: after names the last row handled; a cursor
// this server does not know is answered with reset; no cursor starts at now.
func TestStream_ResumesAndResets(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	rows := r.rows(3)

	s := r.stream(p, "?after="+rows[0], nil)
	require.Contains(t, s.want(eventOpen).data, rows[0])
	require.Equal(t, rows[1], s.want(eventWake).id)
	require.Equal(t, rows[2], s.want(eventWake).id)
	s.cancel()

	// A client that reconnects by the events' own ids.
	s = r.stream(p, "", func(req *http.Request) { req.Header.Set("Last-Event-ID", rows[1]) })
	s.want(eventOpen)
	require.Equal(t, rows[2], s.want(eventWake).id)
	s.cancel()

	// A cursor of another database: what was missed cannot be told.
	s = r.stream(p, "?after=01JPH0NE0000000000000000ZZ", nil)
	s.want(eventOpen)
	require.JSONEq(t, `{"cursor":"`+rows[2]+`"}`, s.want(eventReset).data)
	r.wakes.add(apiRow1, needs.Gates, apiGate, apiOps, apiNow)
	require.Equal(t, apiRow1, s.want(eventWake).id)
	s.cancel()

	// No cursor: the stream starts at now, and tells only what comes after.
	s = r.stream(p, "", nil)
	require.Contains(t, s.want(eventOpen).data, apiRow1)
	r.wakes.add(apiRow2, needs.Gates, apiSecret, apiFinance, apiNow)
	reduced := s.want(eventWake)
	require.Equal(t, apiRow2, reduced.id)
	require.JSONEq(t, `{"id":"`+apiRow2+`","kind":"gates","ts":"2026-12-26T12:00:00Z"}`, reduced.data)
	s.cancel()

	for _, bad := range []string{"after=abc", "after=" + strings.ToLower(rows[0]), "after=" + strings.Repeat("A", 600), "after=", "since=0",
		"after=0&after=0", "limit=5"} {
		refused := r.stream(p, "?"+bad, nil)
		if bad == "after=" {
			// An empty cursor is none: the stream starts at now.
			require.Equal(t, 200, refused.status)
			refused.cancel()
			continue
		}
		require.Equal(t, 400, refused.status, bad)
		require.Contains(t, refused.next().raw, `"reason":"input"`)
	}
	r.idle()
}

// TestStream_ABacklogIsAskedForAtEveryBatch: what ends a stream ends a long
// backlog too, at the batch it happens in. Not one more row is told, however
// many wait, and none is read for a phone that may not have it.
func TestStream_ABacklogIsAskedForAtEveryBatch(t *testing.T) {
	const waiting = 3*streamBatch - 50
	for _, tc := range []struct {
		name string
		// then is what happens while the first batch is written.
		then   func(r *apiRig, p *apiPhone)
		reason string
		// left is what the session has left on the handler's clock, 0 for all.
		left time.Duration
	}{
		{"the project is locked again", func(r *apiRig, p *apiPhone) {
			require.NoError(r.t, r.fake.PhoneUnlockEnd(context.Background(), devicesPhone(p), apiFinance))
		}, endUnlock, 0},
		{"another process revoked the phone", func(r *apiRig, _ *apiPhone) { r.paired.Store(false) }, endSession, 0},
		{"the session ran out", func(*apiRig, *apiPhone) { time.Sleep(1100 * time.Millisecond) }, endSession, time.Second},
		{"the stream was ended", func(r *apiRig, p *apiPhone) { r.h.endStreams(p.id, endDisplaced) }, endDisplaced, 0},
		{"the reach cannot be read", func(r *apiRig, _ *apiPhone) { r.fake.fail(errAPIBoom, nil, nil) }, endServer, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAPIRig(t, Limits{})
			p := r.pair("phone-one")
			r.unlock(p, apiFinance)
			if tc.left > 0 {
				r.ahead.Store(int64(15*time.Minute - tc.left))
			}
			r.fake.expire(p.id, apiFinance, apiNow.Add(time.Hour))
			for i := range waiting {
				r.wakes.add(fmt.Sprintf("01JPH0NE00000000000%07d", i), needs.Gates, apiSecret, apiFinance, apiNow.Add(-time.Minute))
			}
			var once sync.Once
			r.wakes.during(func() { once.Do(func() { tc.then(r, p) }) })
			s := r.stream(p, "?after=0", nil)
			s.want(eventOpen)
			for range streamBatch {
				require.Contains(t, s.want(eventWake).data, `"item"`)
			}
			require.JSONEq(t, `{"reason":"`+tc.reason+`"}`, s.want(eventEnd).data)
			require.Equal(t, "closed", s.next().name)
			r.idle()
		})
	}
	// After a reset the questions are asked again, too.
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.rows(3)
	r.wakes.during(func() { r.paired.Store(false) })
	s := r.stream(p, "?after=01JPH0NE0000000000000000ZZ", nil)
	s.want(eventOpen)
	s.want(eventReset)
	require.JSONEq(t, `{"reason":"session"}`, s.want(eventEnd).data)
	r.idle()

	// The control: nothing happens, and every row comes.
	r = newAPIRig(t, Limits{})
	p = r.pair("phone-one")
	r.rows(waiting)
	s = r.stream(p, "?after=0", nil)
	s.want(eventOpen)
	for range waiting {
		s.want(eventWake)
	}
	s.cancel()
	r.idle()
}

// TestStream_EndsWithItsPhoneAndItsClient: a revocation ends the stream at
// once, and a client that went away leaves nothing behind.
func TestStream_EndsWithItsPhoneAndItsClient(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p, other := r.pair("phone-one"), r.pair("phone-two")
	s, kept := r.stream(p, "", nil), r.stream(other, "", nil)
	s.want(eventOpen)
	kept.want(eventOpen)
	_, err := r.svc.Revoke(context.Background(), p.id, "terminal")
	require.NoError(t, err)
	// No end event: the answer just stops, as for a lost connection.
	require.Equal(t, "closed", s.next().name)
	require.Eventually(t, func() bool { return r.h.Streams() == 1 }, 5*time.Second, time.Millisecond)
	refused := r.stream(p, "", nil)
	require.Equal(t, 401, refused.status)
	// The other phone's stream stands.
	r.wakes.add(apiRow1, needs.Gates, apiGate, apiOps, apiNow)
	require.Equal(t, apiRow1, kept.want(eventWake).id)
	kept.cancel()
	r.idle()
}

// TestStream_AClientThatDoesNotReadIsDropped: every write has a deadline, so
// a client that asks for the stream and reads nothing holds its goroutine
// and its follower no longer than one write.
func TestStream_AClientThatDoesNotReadIsDropped(t *testing.T) {
	r := newAPIRig(t, Limits{WriteTimeout: 200 * time.Millisecond})
	p := r.pair("phone-one")
	r.rows(150_000)
	conn := r.dial()
	_, err := fmt.Fprintf(conn, "GET %s/stream?after=0 HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n\r\n", Prefix, p.token)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return r.h.Streams() == 1 }, 5*time.Second, time.Millisecond)
	// It never reads. The server's writes fill the connection and stop.
	r.idle()
}

// TestStream_WithoutWakeSignals: a server with no watch serves no stream and
// no wake rows, and says so.
func TestStream_WithoutWakeSignals(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.h.cfg.Wakes = nil
	refused := r.stream(p, "", nil)
	require.Equal(t, 503, refused.status)
	var n Needs
	r.get(p, "needs", &n)
	require.Nil(t, n.Wake)
	require.NotEmpty(t, n.Items)
}
