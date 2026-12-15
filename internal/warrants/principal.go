package warrants

import (
	"context"
	"database/sql"
	"fmt"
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
	// RefusedConverse: a requester whose tab heard a converse conversation
	// (access.Grants.ConverseHeard), which requests no warrant in any catalog.
	RefusedConverse = "warrant.converse"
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
// This is plan R5's hook. The default (DefaultCleared) is the clearance rule
// itself (access.Grants.ClearsExecutor); a Config may pass another for tests.
type ClearedFunc func(ctx context.Context, exec config.WarrantExecutor, project string) (bool, error)

// DefaultCleared is plan R5's rule: the conversation's Grants must clear the
// destination executor:<name> for a write of kind warrant, the executor's
// cleared_for read as standing flows into it -- a family label as that
// family's, a project slug as a flow out of that project
// (access.Grants.ClearsExecutor) -- through the same clearance every write
// meets, normalized through the fence topology. The conversation is the one
// the request carries judged (access.GrantsFrom: isolation.requests, or a
// family-shaped account's chain), plus its session's project when that is
// fenced; a request that carries none is judged by that project alone
// (access.HeldGrants). An open project's conversation that holds nothing
// fenced is cleared for any executor, an empty cleared_for clears only that.
func DefaultCleared(db *sql.DB) ClearedFunc {
	return func(ctx context.Context, exec config.WarrantExecutor, project string) (bool, error) {
		g, err := conversationGrants(ctx, db, project)
		if err != nil {
			return false, err
		}
		return g.ClearsExecutor(exec.Name, exec.ClearedFor), nil
	}
}

// conversationGrants is the judged conversation in ctx, also holding project
// when it is fenced; with none judged, the conversation project alone holds.
func conversationGrants(ctx context.Context, db *sql.DB, project string) (access.Grants, error) {
	var held []string
	if project != "" {
		fenced, err := projectFenced(ctx, db, project)
		if err != nil {
			return access.Grants{}, err
		}
		if fenced {
			held = []string{project}
		}
	}
	if g, ok := access.GrantsFrom(ctx); ok && g.Judged() {
		return g.WithHeld(held...), nil
	}
	topo, err := store.FenceTopology(ctx, db)
	if err != nil {
		return access.Grants{}, fmt.Errorf("warrants: %w", err)
	}
	return access.HeldGrants(held, topo), nil
}

// heldLabel is the label the requesting conversation holds as it files a
// warrant (store.Warrant.Held): the judged conversation's label, with its
// session's project when that is fenced (conversationGrants), the same state
// DefaultCleared judges. A task a filing executor files for the warrant is
// stamped with it (filing.go). The owner's renewal from the console is no
// conversation's, and holds nothing.
func (s *Service) heldLabel(ctx context.Context, a requestActor) ([]string, error) {
	if a.console {
		return nil, nil
	}
	g, err := conversationGrants(ctx, s.cfg.DB, a.project)
	if err != nil {
		return nil, err
	}
	return g.Label(), nil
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
