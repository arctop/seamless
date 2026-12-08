package access

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/config"
)

// KindExecutor is a warrant executor (warrants.executors, plan
// family-fences-board-warrants, WR1 Q2): a program outside Seamless that
// lists, claims and receipts the warrants addressed to it and declares its
// catalogs, in an OS account of its own on the socket. It is a principal kind
// of its own because it is neither the owner nor an agent: its View reaches
// no project at all, not even the global scope, and the transport serves it
// the MCP endpoint alone, where only the warrant tools answer it -- and, for
// an executor whose entry lists control projects (FF5b), the task reads of
// those projects' metadata (Controls).
const KindExecutor Kind = KindRestricted + 1

// Executor is one configured executor as the policy resolved it.
type Executor struct {
	Account Account
	// Name is the executor's name, the audience its warrants carry.
	Name string
	// Control are the projects whose tasks it reads as metadata only, sorted
	// (warrants.executors control; View.Controls).
	Control []string
}

// WithExecutors returns a copy of p that also knows the warrant executors
// entries lists, each resolved to its uid. An executor's uid may be no other
// principal's: not the owner's, not a restricted account's, and not another
// executor's (config load refused the same by name; a numeric entry and a
// name can still meet here). serve calls it once, before any request, so a
// Policy stays immutable while it serves.
func (p *Policy) WithExecutors(entries []config.WarrantExecutor, resolve Resolver) (*Policy, error) {
	if resolve == nil {
		resolve = LookupAccount
	}
	out := *p
	out.executors = make(map[uint32]Executor, len(entries))
	for _, e := range entries {
		if strings.Contains(e.Account, "@") || !config.ValidWarrantName(e.Name) {
			return nil, fmt.Errorf("%w: warrants.executors %q: an OS account on this machine and an executor's name", ErrInvalidPolicy, e.Account)
		}
		acct, err := resolve(strings.TrimSpace(e.Account))
		if err != nil {
			return nil, fmt.Errorf("%w: warrants.executors %s: %w", ErrInvalidPolicy, e.Account, err)
		}
		switch _, restricted := p.restricted[acct.UID]; {
		case acct.UID == p.owner.UID:
			return nil, fmt.Errorf("%w: warrants.executors %s is uid %d, the owner's: the owner's account is never an executor",
				ErrInvalidPolicy, e.Account, acct.UID)
		case restricted:
			return nil, fmt.Errorf("%w: warrants.executors %s is uid %d, a peer_auth.restricted account's: an executor's account "+
				"is listed nowhere else", ErrInvalidPolicy, e.Account, acct.UID)
		}
		if prev, dup := out.executors[acct.UID]; dup {
			return nil, fmt.Errorf("%w: warrants.executors lists uid %d twice (%s and %s): one executor per account",
				ErrInvalidPolicy, acct.UID, prev.Name, e.Name)
		}
		out.executors[acct.UID] = Executor{Account: acct, Name: e.Name, Control: sortedSlugs(e.Control)}
	}
	return &out, nil
}

// Executors returns the executors the policy knows, sorted by uid, for
// doctor and the startup log.
func (p *Policy) Executors() []Executor {
	uids := slices.Sorted(maps.Keys(p.executors))
	out := make([]Executor, 0, len(uids))
	for _, uid := range uids {
		out = append(out, p.executors[uid])
	}
	return out
}

// executorView is the view of a socket connection whose peer is a configured
// executor: no project, no lease, no reach -- only the control list its entry
// names, read as task metadata (Controls).
func (p *Policy) executorView(uid uint32) (View, bool) {
	e, ok := p.executors[uid]
	if !ok {
		return View{}, false
	}
	var controls map[string]bool
	for _, slug := range e.Control {
		controls = setAdd(controls, slug)
	}
	return View{policy: p, executor: e.Name, controls: controls,
		who: Principal{Kind: KindExecutor, UID: uid, HasUID: true, User: e.Account.Name, Socket: true}}, true
}

// executorControls reports whether v, an executor's view, reads project's
// task metadata: its entry's control list names it and the owner has not
// locked it. A locked project is never an agent's without a lease, and an
// executor holds none, so it reads as any project outside the list does.
func (v View) executorControls(project string) bool {
	return project != "" && v.controls[project] && (v.policy == nil || !v.policy.ownerLocked[project])
}

// ExecutorControl reports whether v is an executor whose entry lists control
// projects: the MCP surface then offers it the task reads beside the warrant
// tools. It judges no lock (Controls does, per project), so the tools a
// connection is offered never change with one.
func (v View) ExecutorControl() bool {
	return v.who.Kind == KindExecutor && len(v.controls) > 0
}

// ExecutorControl is View.ExecutorControl for the View in ctx.
func ExecutorControl(ctx context.Context) bool {
	v, _ := FromContext(ctx)
	return v.ExecutorControl()
}

// Executor returns the executor this view speaks for -- its configured name,
// the audience its warrants carry -- and "" for every other view.
func (v View) Executor() string {
	if v.who.Kind != KindExecutor {
		return ""
	}
	return v.executor
}

// ExecutorOf is View.Executor for the View in ctx: the executor a request
// speaks for, or "".
func ExecutorOf(ctx context.Context) string {
	v, _ := FromContext(ctx)
	return v.Executor()
}

// executorRefusal is an executor's refusal at any project: it reaches none.
// It never names the project asked for, so a project outside an executor's
// control list and one that does not exist are refused in the same words.
func executorRefusal(name string, control bool) error {
	if control {
		return &RefusalError{msg: fmt.Sprintf("this connection is warrant executor %s, which reaches no project: besides "+
			"the warrant tools it reads only the task metadata of the projects its control list names, one task by id "+
			"(tasks_list id=) or one listed project's tasks (tasks_list or tasks_ready with project=)", name)}
	}
	return &RefusalError{msg: fmt.Sprintf("this connection is warrant executor %s, which reaches no project: an executor "+
		"lists, claims and receipts the warrants addressed to it and declares its catalogs, with the warrant tools only", name)}
}

// RequesterName is the name warrants.requesters lists for the principal ctx
// speaks for: "owner" for the owner, a restricted account's label for one
// (its name, or <account>@<relay>), and "" for anyone else (an executor, no
// View at all). It comes from the transport, never from a request field.
func RequesterName(ctx context.Context) string {
	v, ok := FromContext(ctx)
	if !ok {
		return ""
	}
	switch v.who.Kind {
	case KindOwner:
		return config.WarrantOwnerRequester
	case KindRestricted:
		return v.who.User
	default:
		return ""
	}
}

// RequesterUID is the uid of a restricted account on this machine's socket,
// for a requester entry that names the account by its numeric uid; ok is
// false for anyone else.
func RequesterUID(ctx context.Context) (uint32, bool) {
	v, ok := FromContext(ctx)
	if !ok || v.who.Kind != KindRestricted || v.who.Relay != "" || !v.who.HasUID {
		return 0, false
	}
	return v.who.UID, true
}
