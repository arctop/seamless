package console

// The re-check a warrant's page, or a batch's, asks for when it opens
// (internal/warrants/recheck.go): the page's script posts the ask, holds the
// sign buttons, and reads here whether the executor answered. The buttons are
// the page's alone to hold. No route refuses a signature for want of an
// answer, so an executor that never answers, or a script that never runs,
// leaves the page as it was without this.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
)

// wrRecheck is a sign page's re-check, nil in wrSigning when its executor
// cannot be asked for one.
type wrRecheck struct {
	// WaitS is how many seconds the page holds its sign buttons for.
	WaitS int `json:"wait_s"`
	// Slow is about how long the executor takes to check this, in words,
	// where the config says that it outlasts the hold (warrants.slow_prechecks).
	// The page then says so, goes on listening after the hold, and never calls
	// a missing answer a fault. Empty for every other warrant.
	Slow string `json:"slow,omitempty"`
	// Seen names the flags the page was drawn with (wrFlagsNow), so its
	// script can tell whether the executor's answer changed them.
	Seen string `json:"-"`
	// Flags are those flags in words, empty when none were posted yet, and
	// PostedS is how many seconds ago the oldest were: what a slow check's
	// page shows while it waits.
	Flags   string `json:"-"`
	PostedS int    `json:"-"`
}

// wrAbout is a slow check's length in words.
func wrAbout(d time.Duration) string {
	switch m := int(d.Round(time.Minute) / time.Minute); {
	case d < 45*time.Second:
		return fmt.Sprintf("about %d seconds", int(d/time.Second))
	case m <= 1:
		return "about a minute"
	default:
		return fmt.Sprintf("about %d minutes", m)
	}
}

// wrRecheckFor is the re-check a page that signs members offers.
func (s *Service) wrRecheckFor(ctx context.Context, members []store.Warrant) (*wrRecheck, error) {
	for _, m := range members {
		ok, err := s.cfg.Warrants.Recheckable(ctx, m)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		now, err := s.wrFlagsNow(ctx, members)
		if err != nil {
			return nil, err
		}
		rc := &wrRecheck{WaitS: int(warrants.RecheckWait / time.Second), Seen: now.seen}
		if slow, _ := s.cfg.Warrants.RecheckPace(members...); slow > 0 {
			rc.Slow = wrAbout(slow)
		}
		if !now.posted.IsZero() {
			rc.Flags = "none"
			if len(now.flags) > 0 {
				rc.Flags = strings.Join(now.flags, ", ")
			}
			rc.PostedS = max(0, int(time.Since(now.posted)/time.Second))
		}
		return rc, nil
	}
	return nil, nil
}

// wrFlagsPosted is the newest flags the executors posted on a page's warrants:
// every flag once, sorted; seen, which names each warrant's own; and when the
// oldest of them were posted, zero when none were.
type wrFlagsPosted struct {
	flags  []string
	seen   string
	posted time.Time
}

// wrFlagsNow reads members' newest flags.
func (s *Service) wrFlagsNow(ctx context.Context, members []store.Warrant) (wrFlagsPosted, error) {
	out := wrFlagsPosted{flags: []string{}}
	var each []string
	for _, m := range members {
		checks, err := store.WarrantPrechecksOf(ctx, s.db(ctx), m.ID)
		if err != nil {
			return wrFlagsPosted{}, err
		}
		var own []string
		if len(checks) > 0 {
			last := checks[len(checks)-1]
			if own, err = wrFlags(last.Flags); err != nil {
				return wrFlagsPosted{}, err
			}
			if out.posted.IsZero() || last.At.Before(out.posted) {
				out.posted = last.At
			}
		}
		out.flags = append(out.flags, own...)
		each = append(each, m.ID+"="+strings.Join(own, ","))
	}
	slices.Sort(out.flags)
	out.flags, out.seen = slices.Compact(out.flags), strings.Join(each, " ")
	return out, nil
}

// signs are the warrants a page's {id} signs: a batch's members, or the one.
func (ref wrRef) signs() []store.Warrant {
	if ref.isBatch() {
		return ref.members
	}
	return []store.Warrant{ref.w}
}

// warrantRecheckAsk is POST /console/warrants/{id}/recheck: ask the executor
// to look at the warrant, or at each of a batch's, again. It answers the ask's
// instant, which the read below takes back, and how many were asked.
func (s *Service) warrantRecheckAsk(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.warrantRefOr404(w, r)
	if !ok {
		return
	}
	at, asked, err := s.cfg.Warrants.AskRecheck(r.Context(), ref.signs())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_, lapse := s.cfg.Warrants.RecheckPace(ref.signs()...)
	payload := map[string]any{"asked": asked, "lapse_s": int(lapse / time.Second)}
	notice := "Its executor posts no prechecks before your signature, so there is nothing to check again."
	if asked > 0 {
		payload["at"] = at.Format(time.RFC3339Nano)
		notice = "Asked its executor to check it again."
	}
	s.warrantDone(w, r, warrantsPath+"/"+r.PathValue("id"), notice, payload)
}

// wrRecheckState is what became of an ask.
type wrRecheckState struct {
	// Waiting counts the warrants whose executor has not answered yet, of
	// Asked in all.
	Waiting int `json:"waiting"`
	Asked   int `json:"asked"`
	// AgeS is how old the oldest answer is, in seconds.
	AgeS int `json:"age_s"`
	// Closed says a warrant here no longer waits for a signature, so the page
	// is to be drawn again.
	Closed bool `json:"closed"`
	// Flags are the newest flags, and Seen names each warrant's own.
	Flags []string `json:"flags"`
	Seen  string   `json:"seen"`
}

// warrantRecheckState is GET /console/warrants/{id}/recheck?at=<instant>: what
// became of the ask made at that instant.
func (s *Service) warrantRecheckState(w http.ResponseWriter, r *http.Request) {
	at, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("at"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("at=%q is not the instant an ask answered", r.URL.Query().Get("at"))})
		return
	}
	ref, ok := s.warrantRefOr404(w, r)
	if !ok {
		return
	}
	ctx, now := r.Context(), time.Now().UTC()
	var st wrRecheckState
	for _, m := range ref.signs() {
		if !m.AwaitsSignature(now) {
			st.Closed = true
			continue
		}
		can, err := s.cfg.Warrants.Recheckable(ctx, m)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if !can {
			continue
		}
		st.Asked++
		answered, ok := s.cfg.Warrants.Rechecked(m.ID, at)
		if !ok {
			st.Waiting++
			continue
		}
		st.AgeS = max(st.AgeS, int(now.Sub(answered)/time.Second))
	}
	flags, err := s.wrFlagsNow(ctx, ref.signs())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	st.Flags, st.Seen = flags.flags, flags.seen
	writeJSON(w, http.StatusOK, st)
}
