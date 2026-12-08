package warrants

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// Who may do what (WR1 section 4). Identity comes from the transport -- the
// kernel-named uid and the session the call is bound to -- never from a
// request field: only the mission is self-reported, and it is labeled so.

// Refusal reasons this package records in access.refused, and the surfaces.
const (
	RefusedRequester = "warrant.requester" // a principal warrants.requesters does not list, or not for that catalog or action
	RefusedExecutor  = "warrant.executor"  // a principal warrants.executors does not list
	// SurfaceRequest is the surface a requester's refusal is recorded under.
	SurfaceRequest = "warrant_request"
	// SurfaceExecutor is the surface an executor tool's refusal is recorded
	// under.
	SurfaceExecutor = "warrant_executor"
)

// requester is the principal ctx speaks for, as warrants.requesters lists it.
func (s *Service) requester(ctx context.Context) (config.WarrantRequester, string, bool) {
	name := access.RequesterName(ctx)
	if name == "" {
		return config.WarrantRequester{}, "", false
	}
	uid, local := access.RequesterUID(ctx)
	for _, r := range s.cfg.Warrants.Requesters {
		if r.Account == name {
			return r, name, true
		}
		// An entry may name a local restricted account by its numeric uid,
		// as peer_auth.restricted may.
		if local && name != config.WarrantOwnerRequester && r.Account == strconv.FormatUint(uint64(uid), 10) {
			return r, name, true
		}
	}
	return config.WarrantRequester{}, name, false
}

// executor is the executor ctx speaks for: its configured entry.
func (s *Service) executor(ctx context.Context) (config.WarrantExecutor, bool) {
	name := access.ExecutorOf(ctx)
	if name == "" {
		return config.WarrantExecutor{}, false
	}
	return s.cfg.Warrants.ExecutorNamed(name)
}

// ClearedFunc reports whether exec may see a requested warrant filed from
// the conversation in ctx, whose home is project, before a signature, and
// run it unsigned when its action is automatic (WR1 Q3). It is decided when
// the warrant is filed and recorded with it (store.Warrant.Cleared).
//
// This is plan R5's hook. The default (DefaultCleared) judges the
// conversation's label against the executor's cleared_for entries; once
// family fences land, a cleared_for entry is a standing flow from a family
// label (or a project) to executor:<name>, kind warrant, and the hook becomes
// Grants.Cleared over that flow.
type ClearedFunc func(ctx context.Context, exec config.WarrantExecutor, project string) (bool, error)

// DefaultCleared is the R5 hook before family fences: the conversation's
// label -- every fenced project it holds, as isolation.requests judged it
// (access.Grants.Label), else its home when the home is confidential or
// sealed -- must be covered by cleared_for, entry by entry. An empty label
// (an open home) is covered by anything, an empty cleared_for covers only
// that.
func DefaultCleared(db *sql.DB) ClearedFunc {
	return func(ctx context.Context, exec config.WarrantExecutor, project string) (bool, error) {
		label, err := conversationLabel(ctx, db, project)
		if err != nil {
			return false, err
		}
		for _, l := range label {
			if !slices.Contains(exec.ClearedFor, l) {
				return false, nil
			}
		}
		return true, nil
	}
}

// conversationLabel is the fenced content the conversation in ctx holds.
func conversationLabel(ctx context.Context, db *sql.DB, project string) ([]string, error) {
	if g, ok := access.GrantsFrom(ctx); ok && g.Judged() {
		label := g.Label()
		if project != "" && !slices.Contains(label, project) {
			fenced, err := projectFenced(ctx, db, project)
			if err != nil {
				return nil, err
			}
			if fenced {
				label = append(label, project)
			}
		}
		return label, nil
	}
	if project == "" {
		return nil, nil
	}
	fenced, err := projectFenced(ctx, db, project)
	if err != nil || !fenced {
		return nil, err
	}
	return []string{project}, nil
}

func projectFenced(ctx context.Context, db *sql.DB, project string) (bool, error) {
	iso, err := store.IsolationOf(ctx, db, project)
	if err != nil {
		return false, fmt.Errorf("warrants: isolation of %s: %w", project, err)
	}
	return iso.FencesOutbound(), nil
}

// refusals rate-limits the access.refused events this package records: a
// caller hammering warrant_request must not fill the event log. Per key
// (reason, surface, tool, account) at most one event a window; the refusals
// in between ride the next as suppressed.
type refusals struct {
	mu   sync.Mutex
	keys map[string]*refusalKey
}

type refusalKey struct {
	last       time.Time
	suppressed int
}

const (
	refusalWindow  = 10 * time.Second
	refusalMaxKeys = 4096
)

func (l *refusals) allow(key string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil || len(l.keys) > refusalMaxKeys {
		l.keys = map[string]*refusalKey{}
	}
	k, ok := l.keys[key]
	if !ok {
		l.keys[key] = &refusalKey{last: now}
		return true, 0
	}
	if now.Sub(k.last) < refusalWindow {
		k.suppressed++
		return false, 0
	}
	n := k.suppressed
	k.last, k.suppressed = now, 0
	return true, n
}

// recordRefused records access.refused for a principal the config does not
// list for what it asked: the reason code, the surface, the tool and (for a
// restricted account) its account, which the recorder stamps from ctx. Never
// the arguments. Unlike write screening's refusals it records whether or not
// that feature is on: the warrants feature is its own opt-in, and its design
// asks for the event.
func (s *Service) recordRefused(ctx context.Context, reason, surface, tool, sessionID string) {
	if s.cfg.Events == nil {
		return
	}
	account := access.AccountOf(ctx)
	if account == "" {
		account = access.ExecutorOf(ctx)
	}
	ok, suppressed := s.refused.allow(reason+"\x00"+surface+"\x00"+tool+"\x00"+account, s.now())
	if !ok {
		return
	}
	payload := map[string]any{"reason": reason, "surface": surface, "tool": tool}
	if suppressed > 0 {
		payload["suppressed"] = suppressed
	}
	if exec := access.ExecutorOf(ctx); exec != "" {
		payload["executor"] = exec
	}
	if _, err := s.cfg.Events.Record(ctx, core.Event{Kind: core.EventAccessRefused, SessionID: sessionID, Payload: payload}); err != nil {
		s.logger.Warn("warrants: record access.refused", "error", err)
	}
}
