package console

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// ssePingInterval keeps the stream and any intermediary connections alive during
// quiet periods.
const ssePingInterval = 25 * time.Second

// sseBuildEvent is the named event that opens every stream: its data is this
// daemon's build (consoleBuild).
const sseBuildEvent = "build"

// The page frames (plan:console-next G6): two more named events, which a
// page's onmessage never sees, for the live script in layout.html. A page
// draws itself again only for the events that change it (screen_events.go),
// so what every page shows whatever the event, and what a page missed before
// it was listening, travel on the stream itself.
//
// They go to a client that asks for an event stream by name (pageFrames),
// which a browser's EventSource always does, on the default feed only. Any
// other reader of the stream gets the build and the rows, as before.
const (
	// sseCountsEvent carries the sidebar's badges (navBadgeFrame): as the
	// stream opens, after events whenever they changed, and as the next live
	// claim lapses, which no event says.
	sseCountsEvent = "counts"
	// sseRecentEvent opens the stream, after the build, with what was
	// recorded lately and when (recentFrame): a page drawn before some of
	// it, that shows it, joined its stream late and draws itself again,
	// once.
	sseRecentEvent = "recent"
)

// sseCountsDelay is how long after an event the stream reads the badges
// again: one read answers a whole burst of events, and a stream no event
// reaches reads nothing.
const sseCountsDelay = 500 * time.Millisecond

// sseCountsFeed is the ?feed= value that answers the counts frame alone and
// ends (countsOnce): the one short request a minute that one hidden tab of a
// browser makes for all of them (static/attention.js), since a hidden page
// holds no stream (layout.html's STREAM_GRACE).
const sseCountsFeed = "counts"

// sseRecentRows is how many of the newest events the recent frame is built
// from. A log with more than that says how far back the frame reaches
// (recentFrame.From).
const sseRecentRows = 128

// pageFrames reports whether a stream gets the page frames: the default
// feed, asked for as an event stream.
func pageFrames(r *http.Request, interactions bool) bool {
	return !interactions && strings.Contains(r.Header.Get("Accept"), "text/event-stream")
}

// navBadgeFrame is the counts frame: what the server draws on the sidebar
// for this request, so the script applies it and decides nothing.
type navBadgeFrame struct {
	// Waiting is the nav's data-waiting mark: something waits on the owner
	// (navPlaces.Waiting).
	Waiting bool `json:"waiting"`
	// Links are the sidebar links that can carry a badge, one after the
	// other, each drawn by the layout's own "nav-link" template from the
	// values navPlacesOf computes for a page, without its icon. The script
	// takes each link's badge, or its absence, as it is: the number, the
	// kind and the tooltip are whatever the template draws.
	Links string `json:"links"`
	// Needs is what Home's badge counts, kind by kind (ownerneeds): the
	// toast and the notification say which kind rose (attention.go). Kinds
	// and numbers only, never a name, a title or a project. A kind with
	// nothing waiting is absent, and the numbers add up to the badge.
	Needs map[string]int `json:"needs"`
}

// navBadges is the counts frame for the request in ctx: the same counts
// (navCounts), screens (offeredScreens) and layout (navPlacesOf) a page's
// sidebar is drawn from, read through the same handle.
func (s *Service) navBadges(ctx context.Context) ([]byte, error) {
	frame, _, err := s.navBadgesUntil(ctx)
	return frame, err
}

// navBadgesUntil is navBadges with how long it stands on its own: lapse is
// when the next live claim's lease runs out, zero when none does.
func (s *Service) navBadgesUntil(ctx context.Context) (frame []byte, lapse time.Time, err error) {
	tmpl := s.navLinkTemplate()
	if tmpl == nil {
		return nil, time.Time{}, errors.New("console: no nav-link template")
	}
	feats := s.effectiveFeatures(ctx)
	counts := s.navCounts(ctx, feats)
	nav := navPlacesOf(s.offeredScreens(ctx, feats, s.consoleLevel(ctx).Level), "", counts)
	var links bytes.Buffer
	for _, entry := range nav.entries() {
		if entry.Badge == "" {
			continue
		}
		entry.Icon = "" // the page keeps the icon it has
		if err := tmpl.ExecuteTemplate(&links, "nav-link", entry); err != nil {
			return nil, time.Time{}, fmt.Errorf("console: nav badges: %w", err)
		}
	}
	frame, err = json.Marshal(navBadgeFrame{Waiting: nav.Waiting(), Links: links.String(), Needs: counts.Needs})
	return frame, counts.NextLapse, err
}

// countsOnce answers the counts frame, the bytes a stream would carry
// (navBadges), as one JSON document, and ends. It is a read like any page's
// and holds nothing open. It is on the stream's path so that it is no sign of
// use: the updater's activity count leaves that path out (cmd/seamlessd's
// activityExempt), and once a minute would otherwise keep its 90 seconds of
// quiet from ever passing.
func (s *Service) countsOnce(w http.ResponseWriter, r *http.Request) {
	frame, err := s.navBadges(r.Context())
	if err != nil {
		if r.Context().Err() == nil {
			s.logger.Warn("console: counts", "error", err)
		}
		http.Error(w, "the counts are unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(frame)
}

// navLinkTemplate is a page template set that holds the layout's "nav-link":
// every layout-wrapped page's does.
func (s *Service) navLinkTemplate() interface {
	ExecuteTemplate(io.Writer, string, any) error
} {
	if t, ok := s.pages["inbox"]; ok && t.Lookup("nav-link") != nil {
		return t
	}
	for _, t := range s.pages {
		if t.Lookup("nav-link") != nil {
			return t
		}
	}
	return nil
}

// recentFrame is the recent frame: when each kind of news was last recorded,
// among the newest sseRecentRows events the request may see, transport rows
// aside. Times are this daemon's clock in Unix milliseconds. A page works
// out how long ago it was drawn on its own clock and counts back from Now,
// so the two clocks are never compared.
type recentFrame struct {
	// Now is the daemon's clock as the frame is sent.
	Now int64 `json:"now"`
	// From is how far back the frame reaches: the oldest event it was built
	// from, when the log holds more than it read; 0 when it read them all.
	// A page drawn before From cannot tell what it missed.
	From int64 `json:"from"`
	// Groups maps a sorted group (screen_events.go) to its newest event.
	Groups map[string]int64 `json:"groups"`
	// Other is the newest event of a kind no group sorts, which every page
	// draws itself again for; 0 when there is none.
	Other int64 `json:"other"`
}

// recentKinds builds the recent frame through the request's handle, so an
// event the console's pages may not read is not in it.
func (s *Service) recentKinds(ctx context.Context) (recentFrame, error) {
	frame := recentFrame{Now: time.Now().UnixMilli(), Groups: map[string]int64{}}
	evs, err := s.eventLog(ctx).RecentExcluding(ctx, sseRecentRows, core.EventToolCall, core.EventToolRepeated, core.EventHookPrompt)
	if err != nil {
		return frame, err
	}
	for _, e := range evs { // newest first
		at := e.TS.UnixMilli()
		if group := eventGroupOf(e.Kind); group == "" {
			frame.Other = max(frame.Other, at)
		} else if _, seen := frame.Groups[group]; !seen {
			frame.Groups[group] = at
		}
	}
	if len(evs) == sseRecentRows {
		frame.From = evs[len(evs)-1].TS.UnixMilli()
	}
	return frame, nil
}

// streamRow is one event as the default feed sends it: the display row, and
// the sorted group it is in (eventGroupOf) when it has one, by which
// a page knows whether the event changes what it shows.
type streamRow struct {
	eventRow
	Group string `json:"group,omitempty"`
}

// writeNamed writes one named event. The payload is JSON, so it is one line.
func writeNamed(w io.Writer, name string, payload []byte) {
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, payload)
}

// writeCounts sends the counts frame when it differs from last, the one this
// stream sent before, and returns what the stream has now sent and when the
// next live claim lapses. A read that fails sends nothing: the badges stay as
// the page has them.
func (s *Service) writeCounts(ctx context.Context, w io.Writer, last []byte) ([]byte, time.Time) {
	frame, lapse, err := s.navBadgesUntil(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Warn("console: sse counts", "error", err)
		}
		return last, time.Time{}
	}
	if bytes.Equal(frame, last) {
		return last, lapse
	}
	writeNamed(w, sseCountsEvent, frame)
	return frame, lapse
}

// accessRequestSignal is the live row of an access request the console's
// filter hides (liveEventVisible): that one arrived, or that its agent
// withdrew it, and when. It is its own
// type, built from nothing but the event's kind, id and time, so no field of
// the request can ride along: not its project, session, item, summary or
// payload.
type accessRequestSignal struct {
	ID   string    `json:"id"`
	When time.Time `json:"ts"`
	Kind string    `json:"kind"`
}

// reducedAccessRequestRow is the row an access.requested or access.withdrawn
// event the filter refuses goes out as; ok is false for every other kind,
// which the filter drops whole.
func reducedAccessRequestRow(e core.Event) (row accessRequestSignal, ok bool) {
	switch e.Kind {
	case core.EventAccessRequested, core.EventAccessWithdrawn:
		return accessRequestSignal{ID: e.ID, When: e.TS, Kind: string(e.Kind)}, true
	}
	return accessRequestSignal{}, false
}

// sse streams the live event feed as Server-Sent Events. Each recorded event is
// sent as one JSON `data:` frame (the display projection of activity.go). A page's stream also carries the page frames, as named events (see
// sseCountsEvent). The stream stays open until the client disconnects.
// ?feed=counts is no stream: one frame, and it ends (countsOnce).
func (s *Service) sse(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("feed") == sseCountsFeed {
		s.countsOnce(w, r)
		return
	}
	if s.cfg.Events == nil {
		http.Error(w, "live feed unavailable", http.StatusServiceUnavailable)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Opt out of the server's per-request ReadTimeout for the life of this
	// stream. That timeout exists to bound slow request bodies (audit L7), but
	// it is a deadline on the *connection*: once it expires, the net/http
	// background read that watches for client disconnects fails, and Go cancels
	// the request context -- silently killing an idle feed after 30s. An SSE
	// request has no body left to read, so dropping the deadline costs nothing.
	// A server without SetReadDeadline support (a test recorder) just skips it.
	if err := http.NewResponseController(w).SetReadDeadline(time.Time{}); err != nil &&
		!errors.Is(err, http.ErrNotSupported) {
		s.logger.Warn("console: sse clear read deadline", "error", err)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsubscribe := s.cfg.Events.Subscribe()
	defer unsubscribe()

	ctx := r.Context()

	// Opt-in richer feed for the Interactions screen: transport-level rows with
	// full request/response bodies, instead of the default summary rows every
	// page's layout EventSource consumes.
	interactions := r.URL.Query().Get("feed") == "interactions"

	// The stream names this daemon's build first (static.go), as a named event
	// a page's onmessage never sees. A tab reconnecting after an upgrade learns
	// of the new build from it even when it fetches nothing on its own (a page
	// with SEAM_NO_LIVE_REFRESH), and reloads once it is safe (layout.html).
	fmt.Fprint(w, ": connected\n\n")
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", sseBuildEvent, consoleBuild)
	flusher.Flush()

	// The page frames. The subscription above is live already, so nothing
	// falls between what the recent frame names and the rows that follow.
	// The badges go out once now (a page drawn a while ago, a prefetched
	// one, shows old ones) and again after events, when they changed.
	// recount fires when the badges are to be read again: sseCountsDelay
	// after the first event since they last were, and just after the next
	// live claim's lease runs out, whichever is first. nil, it never fires.
	paged := pageFrames(r, interactions)
	var counts []byte
	var recount <-chan time.Time
	soon := false // the timer is an event's, not a lease's
	recountTimer := time.NewTimer(time.Hour)
	recountTimer.Stop()
	defer recountTimer.Stop()
	readCounts := func() {
		var lapse time.Time
		counts, lapse = s.writeCounts(ctx, w, counts)
		recount, soon = nil, false
		if !lapse.IsZero() {
			recountTimer.Reset(time.Until(lapse) + sseCountsDelay)
			recount = recountTimer.C
		}
	}
	if paged {
		if recent, err := s.recentKinds(ctx); err != nil {
			s.logger.Warn("console: sse recent", "error", err)
		} else if payload, err := json.Marshal(recent); err == nil {
			writeNamed(w, sseRecentEvent, payload)
		}
		readCounts()
		flusher.Flush()
	}

	ping := time.NewTicker(cmp.Or(s.pingEvery, ssePingInterval))
	defer ping.Stop()

	// A stream opened under a lease or a console unlock ends when the first of
	// them does: the browser reconnects, and the new stream is judged afresh.
	// One that ended before its time -- a lease revoked, a project locked
	// again -- ends the stream at the next event, recount or ping
	// (reachStands), before anything more is read through what it opened. Without one this channel
	// never fires, exactly as before.
	var ends <-chan time.Time
	if rc := reachOf(ctx); rc != nil && !rc.until.IsZero() {
		end := time.NewTimer(time.Until(rc.until))
		defer end.Stop()
		ends = end.C
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ends:
			return
		case <-ping.C:
			if !s.reachStands(ctx) {
				return
			}
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case <-recount:
			if !s.reachStands(ctx) {
				return
			}
			readCounts()
			flusher.Flush()
		case e, open := <-ch:
			if !open || !s.reachStands(ctx) {
				return
			}
			var payload []byte
			var err error
			if !s.liveEventVisible(ctx, e) {
				// The one exception (liveEventVisible): an access request that
				// arrived, or that its agent withdrew, still tells the page
				// so, by its kind alone. The Interactions feed is sent
				// nothing.
				row, signal := reducedAccessRequestRow(e)
				if interactions || !signal {
					continue
				}
				payload, err = json.Marshal(row)
			} else if interactions {
				if !isInteraction(e) || skipInteraction(e) {
					continue
				}
				// A fresh resolver per event, not one memo per connection:
				// Session.Model is mutable (ambient sessions start without one
				// and /model switches change it mid-session), so a
				// connection-lifetime cache would pin stale pills that disagree
				// with gap-filled rows built from fresh lookups.
				payload, err = json.Marshal(toInteractionRow(e, s.sessionNamer(ctx)))
			} else {
				payload, err = json.Marshal(streamRow{eventRow: toEventRow(e), Group: eventGroupOf(e.Kind)})
			}
			if err != nil {
				s.logger.Warn("console: sse marshal", "error", err)
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
			// Any row a page would have drawn itself for may have moved a
			// badge: read them once the burst has passed. A transport row
			// never drew a page, and reads none now.
			if paged && !soon && e.Kind != core.EventToolCall && e.Kind != core.EventToolRepeated && e.Kind != core.EventHookPrompt {
				recountTimer.Reset(sseCountsDelay)
				recount, soon = recountTimer.C, true
			}
		}
	}
}

// liveEventVisible applies the console's peer_auth filter to the live feed. The
// fan-out is in memory and carries every event the daemon records, while the
// console's pages read through a filtered handle (Config.WriteDB set). The
// event row is already committed when it is published, so the question "may
// this console see it" is asked of the same filtered view the pages read: the
// row is fetched back through it, and an event a sealed project hides -- by its
// project, its session or the item it is about -- is simply not there. With no
// filter (peer_auth off) every event passes, as before.
//
// Under locked projects a browser's console unlock opens a project its View
// does not (an unlock is a console cookie, never a lease): an event of that
// project passes only while the unlock is still live, asked again per event,
// so locking it again takes effect on the open stream too.
//
// A lease is asked again the same way. The stream's View holds the leases of
// the moment it opened (access.View.WithLeases judges once, per request), and
// a stream is one long request: an event of a project that View reads by a
// lease passes only while a lease of it is still live (leaseStillLive), so a
// revoked lease closes the project on the open stream too, not only at the
// lease's nominal end.
//
// Two kinds are not dropped whole: an access.requested this filter refuses (an
// agent asking for a locked project this browser has not unlocked) goes out
// as reducedAccessRequestRow, its kind, id and time, so the open page
// refreshes and says that a request arrived; an access.withdrawn goes out the
// same way, so the page's count drops again. That tells the owner nothing a
// reload would not: the Access requests page and its sidebar count are the
// owner's own queue, read unfiltered through Config.Approvals, project
// included. Every other kind of such an event is still dropped.
func (s *Service) liveEventVisible(ctx context.Context, e core.Event) bool {
	if !s.filtered() {
		return true
	}
	if !access.Visible(ctx, e.ProjectSlug) || !s.leaseStillLive(ctx, e.ProjectSlug) {
		if !unlockedHere(ctx, e.ProjectSlug) || !s.unlockStillLive(ctx, e.ProjectSlug) {
			return false
		}
	}
	_, ok, err := s.eventLog(ctx).ByID(ctx, e.ID)
	if err != nil {
		s.logger.Warn("console: sse visibility", "error", err)
		return false
	}
	return ok
}

// reachStands reports whether everything the stream was opened under still
// holds: each lease its View reads a locked project by (leaseStillLive), and
// each console unlock of its browser (unlockStillLive). The stream reads
// through a handle chosen when it opened, which shows every such project, and
// an event names a project of its own only when it was recorded with one, so
// a stream one of them no longer covers is ended rather than filtered. One
// that opened nothing asks nothing. A failed lookup is no: the client
// reconnects, and is judged afresh.
func (s *Service) reachStands(ctx context.Context) bool {
	rc := reachOf(ctx)
	if rc == nil {
		return true
	}
	for _, project := range rc.open {
		if !s.leaseStillLive(ctx, project) || (unlockedHere(ctx, project) && !s.unlockStillLive(ctx, project)) {
			return false
		}
	}
	return true
}

// leaseStillLive reports whether what the stream's View reads project by is
// still live now. A project the View holds no lease on is not a lease's to
// close: the answer is yes and nothing is asked, so only an event of a leased
// project costs a lookup, as only an event of an unlocked one costs
// unlockStillLive's. For a leased one it asks the leases of the process the
// View's lease names: one of this project that is neither expired nor
// revoked, the one the stream opened under or a later one of the same
// process. A failed lookup is no.
func (s *Service) leaseStillLive(ctx context.Context, project string) bool {
	v, ok := access.FromContext(ctx)
	if !ok {
		return true
	}
	held, ok := v.Lease(project)
	if !ok {
		return true
	}
	rows, err := store.ActiveAccessLeasesFor(ctx, s.writeDB(), []string{held.Process}, time.Now())
	if err != nil {
		s.logger.Warn("console: sse lease check", "error", err)
		return false
	}
	for _, l := range rows {
		if l.Project == project {
			return true
		}
	}
	return false
}

// unlockStillLive reports whether this browser's console unlock of project is
// still live now: not expired, not locked again. A failed lookup is no.
func (s *Service) unlockStillLive(ctx context.Context, project string) bool {
	rc := reachOf(ctx)
	if rc == nil || rc.token == "" {
		return false
	}
	rows, err := store.LiveConsoleUnlocks(ctx, s.writeDB(), rc.token, time.Now())
	if err != nil {
		s.logger.Warn("console: sse unlock check", "error", err)
		return false
	}
	for _, u := range rows {
		if u.Project == project {
			return true
		}
	}
	return false
}
