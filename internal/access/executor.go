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
// the MCP endpoint alone, where only the warrant tools answer it.
const KindExecutor Kind = KindRestricted + 1

// Executor is one configured executor as the policy resolved it.
type Executor struct {
	Account Account
	// Name is the executor's name, the audience its warrants carry.
	Name string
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
		out.executors[acct.UID] = Executor{Account: acct, Name: e.Name}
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
// executor: no project, no lease, no reach.
func (p *Policy) executorView(uid uint32) (View, bool) {
	e, ok := p.executors[uid]
	if !ok {
		return View{}, false
	}
	return View{policy: p, executor: e.Name, who: Principal{Kind: KindExecutor, UID: uid, HasUID: true, User: e.Account.Name, Socket: true}}, true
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
func executorRefusal(name string) error {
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
