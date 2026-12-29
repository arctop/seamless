package console

// The Locks page (plan repo-locks): every repo lock -- a lock on a
// repository's refs that agents declare once and hold while they land changes
// -- with its holder (and the restricted account it belongs to, if any), since
// and until, its queue (how many sessions wait, and which is next), the
// repository identities that resolve to it, and the projects its declaration
// lists; every host lock -- a lock on one machine that a job saturating it
// holds, with its slots and every hold; the declarations restricted accounts
// filed, waiting for the owner; and the owner's three decisions,
// force-release, approve and discard.
//
// A lock belongs to no project, so the page reads every lock whatever this
// request's handle hides (store.viewExempt); what the handle hides it hides
// here too: a listed project it does not show is not listed, and a holder in
// such a project is "a session this console does not show".

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// lkRow is one lock as the page shows it.
type lkRow struct {
	ID string `json:"id"`
	// Kind is repo or host; Title is the lock as a line names it ("LOCK
	// seamless main", "HOST example-host gate").
	Kind   string   `json:"kind"`
	Title  string   `json:"title"`
	Label  string   `json:"label"`
	Repo   string   `json:"repo"`
	Name   string   `json:"name"`
	Refs   []string `json:"refs"`
	State  string   `json:"state"`
	Held   bool     `json:"held"`
	Lapsed bool     `json:"lapsed,omitempty"`
	Holder string   `json:"holder,omitempty"`
	// HolderName and HolderProject are the holder's session as this
	// request's handle shows it; HolderHidden is a holder it does not show.
	HolderName    string `json:"holder_session,omitempty"`
	HolderProject string `json:"holder_project,omitempty"`
	HolderHidden  bool   `json:"holder_hidden,omitempty"`
	// HolderAccount is the restricted account the holding session belongs
	// to, "" for the owner's own sessions.
	HolderAccount string `json:"holder_account,omitempty"`
	// HolderFace, NextWaiterFace and CreatedByFace are the faces of the
	// sessions the row names (agent_face.go), each nil for one it does not.
	HolderFace     *bdFace `json:"-"`
	NextWaiterFace *bdFace `json:"-"`
	CreatedByFace  *bdFace `json:"-"`
	// Waiting is how many sessions wait for the lock; NextWaiter is the head
	// of its queue, named only where this request's handle shows its session
	// (NextWaiterHidden otherwise).
	Waiting           int                  `json:"waiting"`
	NextWaiter        string               `json:"next_waiter,omitempty"`
	NextWaiterName    string               `json:"next_waiter_session,omitempty"`
	NextWaiterAccount string               `json:"next_waiter_account,omitempty"`
	NextWaiterHidden  bool                 `json:"next_waiter_hidden,omitempty"`
	Since             *time.Time           `json:"since,omitempty"`
	Until             *time.Time           `json:"until,omitempty"`
	Aliases           []core.RepoLockAlias `json:"aliases"`
	Projects          []string             `json:"projects"`
	Account           string               `json:"account,omitempty"`
	CreatedBy         string               `json:"created_by,omitempty"`
	CreatedByName     string               `json:"created_by_session,omitempty"`
	CreatedAt         time.Time            `json:"created_at"`
	// A host lock's machine, its slots, how many of them are held live, and
	// every hold, live or lapsed, oldest first; Holder and its fields stay
	// empty for one.
	Host      string      `json:"host,omitempty"`
	Slots     int         `json:"slots,omitempty"`
	HeldSlots int         `json:"held_slots,omitempty"`
	Holds     []lkHoldRow `json:"holds,omitempty"`
	// A repo lock's landing queue: its counts, and its open entries (the
	// batch, then the queued ones in order).
	Landing core.RepoLockLanding `json:"landing"`
	Entries []lkEntryRow         `json:"entries,omitempty"`
}

// lkEntryRow is one open landing-queue entry as the page shows it: its ref
// and tip always, its submitter and task only where this request's handle
// shows them.
type lkEntryRow struct {
	ID              string `json:"id"`
	State           string `json:"state"`
	Position        int    `json:"position,omitempty"`
	Ref             string `json:"ref"`
	Tip             string `json:"tip"`
	Submitter       string `json:"submitter,omitempty"`
	SubmitterName   string `json:"submitter_session,omitempty"`
	SubmitterHidden bool   `json:"submitter_hidden,omitempty"`
	// SubmitterFace is the submitter's face, nil for one the row does not name.
	SubmitterFace *bdFace `json:"-"`
	Task          string  `json:"task,omitempty"`
}

// ShortTip is the entry's tip as a line shows it.
func (e lkEntryRow) ShortTip() string {
	if len(e.Tip) > 12 {
		return e.Tip[:12]
	}
	return e.Tip
}

// IsHost reports whether the row is a host lock's.
func (r lkRow) IsHost() bool { return r.Kind == string(core.RepoLockKindHost) }

// SlotsLabel is a host lock's slots in words ("1 slot", "4 slots").
func (r lkRow) SlotsLabel() string { return plural(r.Slots, "slot", "slots") }

// lkHoldRow is one hold of a host lock as the page shows it, its session named
// only where this request's handle shows it.
type lkHoldRow struct {
	Holder        string    `json:"holder,omitempty"`
	HolderName    string    `json:"holder_session,omitempty"`
	HolderProject string    `json:"holder_project,omitempty"`
	HolderAccount string    `json:"holder_account,omitempty"`
	HolderHidden  bool      `json:"holder_hidden,omitempty"`
	HolderFace    *bdFace   `json:"-"`
	Since         time.Time `json:"since"`
	Until         time.Time `json:"until"`
	Lapsed        bool      `json:"lapsed,omitempty"`
}

// lkPageData is the Locks page's payload, and its JSON.
type lkPageData struct {
	Locks     []lkRow `json:"locks"`
	Requested []lkRow `json:"requested"`
	// Focus is the lock a detail URL named (/console/locks/{id}), marked on
	// the page.
	Focus string `json:"focus,omitempty"`
}

// lkSessionName is a session's name and project as this request's handle
// shows them; ok is false for one it does not show (or none at all).
func (s *Service) lkSessionName(ctx context.Context, id string) (name, project string, ok bool, err error) {
	sess, ok, err := s.lkSession(ctx, id)
	return sess.Name, sess.ProjectSlug, ok, err
}

// lkSession is a session as this request's handle shows it; ok is false for
// one it does not show (or none at all).
func (s *Service) lkSession(ctx context.Context, id string) (core.Session, bool, error) {
	if id == "" {
		return core.Session{}, false, nil
	}
	return store.SessionByID(ctx, s.db(ctx), id)
}

// lkRowFor renders one lock for the page.
func (s *Service) lkRowFor(ctx context.Context, l core.RepoLock, now time.Time) (lkRow, error) {
	row := lkRow{
		ID: l.ID, Kind: string(l.Kind), Title: l.Title(), Label: l.Label(), Repo: l.Repo(), Name: l.Name,
		Refs: l.Refs, State: string(l.State), Held: l.HoldLive(now), Aliases: l.Aliases, Projects: l.Projects,
		Account: l.Account, CreatedBy: l.CreatedBy, CreatedAt: l.CreatedAt, Waiting: len(l.Waiters),
	}
	if row.Kind == "" {
		row.Kind = string(core.RepoLockKindRepo)
	}
	if l.IsHost() {
		row.Host, row.Slots, row.HeldSlots = l.Host, max(l.Slots, 1), len(l.LiveHolds(now))
		for _, h := range l.Holds {
			sess, ok, err := s.lkSession(ctx, h.Session)
			if err != nil {
				return lkRow{}, err
			}
			hr := lkHoldRow{Since: h.HeldSince, Until: h.LeaseExpiresAt, Lapsed: !h.Live(now), HolderHidden: !ok}
			if ok {
				hr.Holder, hr.HolderName, hr.HolderProject, hr.HolderAccount = h.Session, sess.Name, sess.ProjectSlug, sess.Account
				hr.HolderFace = faceIn(sess)
			}
			row.Holds = append(row.Holds, hr)
		}
		row.Lapsed = !row.Held && len(row.Holds) > 0
	} else if row.Landing = l.Landing; l.Landing.Queued+l.Landing.InBatch > 0 {
		entries, err := s.lkEntries(ctx, l.ID)
		if err != nil {
			return lkRow{}, err
		}
		row.Entries = entries
	}
	if l.Holder != "" {
		row.Holder, row.Since, row.Until, row.Lapsed = l.Holder, l.HeldSince, l.LeaseExpiresAt, !row.Held
		sess, ok, err := s.lkSession(ctx, l.Holder)
		if err != nil {
			return lkRow{}, err
		}
		row.HolderName, row.HolderProject, row.HolderAccount, row.HolderHidden = sess.Name, sess.ProjectSlug, sess.Account, !ok
		if ok {
			row.HolderFace = faceIn(sess)
		}
	}
	if next := l.NextWaiter(); next != "" {
		sess, ok, err := s.lkSession(ctx, next)
		if err != nil {
			return lkRow{}, err
		}
		if ok {
			row.NextWaiter, row.NextWaiterName, row.NextWaiterAccount = next, sess.Name, sess.Account
			row.NextWaiterFace = faceIn(sess)
		}
		row.NextWaiterHidden = !ok
	}
	if sess, ok, err := s.lkSession(ctx, l.CreatedBy); err != nil {
		return lkRow{}, err
	} else if ok {
		row.CreatedByName, row.CreatedByFace = sess.Name, faceIn(sess)
	}
	return row, nil
}

// lkEntries reads a lock's open landing-queue entries for the page.
func (s *Service) lkEntries(ctx context.Context, lockID string) ([]lkEntryRow, error) {
	es, err := store.RepoLockEntries(ctx, s.db(ctx), lockID, 0)
	if err != nil {
		return nil, err
	}
	out := make([]lkEntryRow, 0, len(es))
	for _, e := range es {
		row := lkEntryRow{ID: e.ID, State: string(e.State), Position: e.Position, Ref: e.Ref, Tip: e.Tip}
		sess, ok, err := s.lkSession(ctx, e.Session)
		if err != nil {
			return nil, err
		}
		if ok {
			row.Submitter, row.SubmitterName, row.SubmitterFace = e.Session, sess.Name, faceIn(sess)
		}
		row.SubmitterHidden = !ok
		if e.Task != "" {
			// The filtered handle reads no task of a project it hides.
			if _, err := store.TaskByID(ctx, s.db(ctx), e.Task); err == nil {
				row.Task = e.Task
			} else if !errors.Is(err, store.ErrTaskNotFound) {
				return nil, err
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// lkData reads the page through this request's handle.
func (s *Service) lkData(ctx context.Context) (lkPageData, error) {
	locks, err := store.ListRepoLocks(ctx, s.db(ctx))
	if err != nil {
		return lkPageData{}, err
	}
	now := time.Now().UTC()
	d := lkPageData{Locks: []lkRow{}, Requested: []lkRow{}}
	for _, l := range locks {
		row, err := s.lkRowFor(ctx, l, now)
		if err != nil {
			return lkPageData{}, err
		}
		if l.State == core.RepoLockRequested {
			d.Requested = append(d.Requested, row)
		} else {
			d.Locks = append(d.Locks, row)
		}
	}
	return d, nil
}

// locksPage is GET /console/locks.
func (s *Service) locksPage(w http.ResponseWriter, r *http.Request) {
	d, err := s.lkData(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, d)
		return
	}
	s.render(w, r, "locks", pageData{Title: "Repo locks", Active: "locks", Data: d})
}

// lockDetail is GET /console/locks/{id}: one lock's row for a JSON caller, the
// page with that lock marked for a browser.
func (s *Service) lockDetail(w http.ResponseWriter, r *http.Request) {
	l, ok := s.lkTarget(w, r)
	if !ok {
		return
	}
	if wantsJSON(r) {
		row, err := s.lkRowFor(r.Context(), l, time.Now().UTC())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, row)
		return
	}
	d, err := s.lkData(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Focus = l.ID
	s.render(w, r, "locks", pageData{Title: l.Title(), Active: "locks", Data: d})
}

// lkTarget reads the lock a decision names through this request's handle, and
// answers the request itself when there is none.
func (s *Service) lkTarget(w http.ResponseWriter, r *http.Request) (core.RepoLock, bool) {
	id := r.PathValue("id")
	l, ok, err := store.RepoLockByID(r.Context(), s.db(r.Context()), id)
	if err != nil {
		s.serverError(w, r, err)
		return core.RepoLock{}, false
	}
	if !ok {
		s.notFound(w, r, "No lock with id "+id+".")
		return core.RepoLock{}, false
	}
	return l, true
}

// lkDecided records one of the owner's decisions and answers it: the lock as
// it now stands for a JSON caller, else back to the page with a notice.
func (s *Service) lkDecided(w http.ResponseWriter, r *http.Request, l core.RepoLock, action, session, notice string, extra map[string]any) {
	ctx := r.Context()
	s.lkRecord(ctx, l, action, session)
	if wantsJSON(r) {
		row, err := s.lkRowFor(ctx, l, time.Now().UTC())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		out := map[string]any{"lock": row}
		for k, v := range extra {
			out[k] = v
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	// A form that names a next (Home's Approve) goes back there
	// with the notice; without one, Locks, as always (ownerNext).
	http.Redirect(w, r, ownerNext(r.PostFormValue("next"), "/console/locks?notice="+url.QueryEscape(notice), "notice", notice), http.StatusSeeOther)
}

// lkRecord records one of the owner's decisions on l, naming session (the
// freed holder of a force-release, "" otherwise).
func (s *Service) lkRecord(ctx context.Context, l core.RepoLock, action, session string) {
	if s.cfg.Events == nil {
		return
	}
	if _, err := s.eventLog(ctx).Record(ctx, core.Event{
		Kind: core.EventRepoLockChanged, SessionID: session, ItemID: l.ID,
		Payload: decidedBy(ctx, map[string]any{"action": action, "name": l.Name, "by": "console"}),
	}); err != nil {
		s.logger.Warn("console: record lock decision", "action", action, "error", err)
	}
}

// lockRelease is POST /console/locks/{id}/release: the owner's force-release
// of whatever hold the lock carries -- every hold of a host lock.
func (s *Service) lockRelease(w http.ResponseWriter, r *http.Request) {
	l, ok := s.lkTarget(w, r)
	if !ok {
		return
	}
	got, err := store.ForceReleaseRepoLock(r.Context(), s.writeDB(), l.ID, time.Now().UTC())
	switch {
	case errors.Is(err, store.ErrRepoLockFree):
		s.formError(w, r, http.StatusConflict, l.Title()+" is not held: there is nothing to release")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	prior := got.PriorHolders
	if len(prior) == 0 && got.PriorHolder != "" {
		prior = []string{got.PriorHolder}
	}
	extra := map[string]any{"prior_holders": len(prior)}
	if name, _, shown, err := s.lkSessionName(r.Context(), got.PriorHolder); err == nil && shown {
		extra["prior_holder"], extra["prior_holder_session"] = got.PriorHolder, name
	}
	// Each event names one freed session, so a holder in a project this
	// console hides keeps its event hidden with it.
	for _, p := range prior[min(1, len(prior)):] {
		s.lkRecord(r.Context(), got.Lock, core.RepoLockActionForceReleased, p)
	}
	notice := "Released " + got.Lock.Title() + "."
	if len(prior) > 1 {
		notice = fmt.Sprintf("Released %s: ended its %d holds.", got.Lock.Title(), len(prior))
	}
	s.lkDecided(w, r, got.Lock, core.RepoLockActionForceReleased, got.PriorHolder, notice, extra)
}

// lockApprove is POST /console/locks/{id}/approve: a restricted account's
// declaration becomes an active lock.
func (s *Service) lockApprove(w http.ResponseWriter, r *http.Request) {
	l, ok := s.lkTarget(w, r)
	if !ok {
		return
	}
	got, err := store.ApproveRepoLock(r.Context(), s.writeDB(), l.ID, time.Now().UTC())
	switch {
	case errors.Is(err, store.ErrRepoLockNotRequested):
		s.formError(w, r, http.StatusConflict, l.Title()+" is already active")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.lkDecided(w, r, got, core.RepoLockActionApproved, "", "Approved "+got.Title()+": agents may hold it now.", nil)
}

// lockDiscard is POST /console/locks/{id}/discard: a restricted account's
// declaration is deleted, and the repository may be declared again.
func (s *Service) lockDiscard(w http.ResponseWriter, r *http.Request) {
	l, ok := s.lkTarget(w, r)
	if !ok {
		return
	}
	got, err := store.DiscardRepoLock(r.Context(), s.writeDB(), l.ID)
	switch {
	case errors.Is(err, store.ErrRepoLockNotRequested):
		s.formError(w, r, http.StatusConflict, l.Title()+" is active: only a declaration waiting for you is discarded")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	got.Aliases, got.Projects = nil, nil
	s.lkDecided(w, r, got, core.RepoLockActionDiscarded, "", "Discarded the declaration of "+l.Title()+".", nil)
}
