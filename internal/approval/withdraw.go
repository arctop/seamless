package approval

// Withdrawing a request: the agent that filed one takes it back while the
// owner has not decided it. A call refused at a lock or a fence files a
// request by itself, so an agent that only looked asks the owner for something
// it never wanted; this is how it says so, rather than leaving the owner to
// decline it.
//
// Only the asker withdraws. It is settled exactly as filing settles it, never
// from the request's id:
//
//   - under peer_auth, the agent process anchored in the connection's
//     kernel-verified chain (anchorIn): the request's own process, or the
//     process the filing session is stamped with now (a session resumed in a
//     new process). A program the asker started is not the asker: an agent
//     running under another one has an anchor of its own;
//   - in the advisory tier, the conversation (its client and the session id it
//     issued) or, when it names none, the session (Grants.askerOf).
//
// A request that is not the caller's answers as one that does not exist
// (ErrNotAsker), so asking after an id tells nobody what another agent asked
// for. The owner withdraws nothing: they deny (Service.Deny).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// ErrNotAsker is a withdrawal of a request this agent did not file, or that
// does not exist: the two read the same.
var ErrNotAsker = errors.New("no request of this agent's has that id")

// SettledError is a withdrawal of the agent's own request that no longer
// waits: approved, denied, withdrawn or expired. It unwraps to
// store.ErrApprovalNotPending.
type SettledError struct {
	Request store.AccessApproval
	// Status is where the request stands: its row's status, or expired once
	// its wait ran out undecided.
	Status string
}

func (e *SettledError) Error() string {
	what := "was already " + e.Status
	if e.Status == store.ApprovalExpired {
		what = "already expired"
	}
	return fmt.Sprintf("%s %s: only a request still waiting for the owner can be withdrawn", ShortID(e.Request.ID), what)
}

func (e *SettledError) Unwrap() error { return store.ErrApprovalNotPending }

// WithdrawRefusal words why Withdraw refused ref, for the agent that asked:
// access_request and the console's route answer with the same sentence. ok is
// false for a failure that is no refusal (a store error).
func WithdrawRefusal(ref string, err error) (msg string, ok bool) {
	const only = "only the agent that filed a request can withdraw it"
	var (
		settled *SettledError
		anchor  *AnchorError
	)
	switch {
	case errors.As(err, &settled):
		return settled.Error(), true
	case errors.Is(err, ErrNotAsker):
		return fmt.Sprintf("this agent filed no request %q: %s, while it waits for the owner", ref, only), true
	case errors.Is(err, ErrRestricted):
		return ErrRestricted.Error(), true
	case errors.Is(err, store.ErrInvalidAccessRequest):
		_, detail, _ := strings.Cut(err.Error(), store.ErrInvalidAccessRequest.Error()+": ")
		return "nothing was withdrawn: " + detail, true
	case errors.As(err, &anchor), errors.Is(err, ErrNoProcess), errors.Is(err, ErrNoSession), errors.Is(err, ErrNoAnchor),
		errors.Is(err, ErrAnchorNotInChain), errors.Is(err, ErrRelayUnnamed):
		return "nothing was withdrawn: " + only + ", and no agent session names this connection's agent process; " +
			"withdraw it from the agent's own session or shell", true
	}
	return "", false
}

// WithdrawInput is one agent's withdrawal of a request it filed.
type WithdrawInput struct {
	// Ref is the request's id or short id (R-7F3K, any case).
	Ref string
	// SessionID, AgentProcess and Host name the asker as filing does
	// (RequestInput, GrantInput).
	SessionID, AgentProcess, Host string
}

// Withdraw takes back the pending request in.Ref names, which the agent
// calling in ctx filed (see the file comment). The request is recorded as
// withdrawn and leaves the owner's queue; nothing is opened, and a later call
// refused at the same project files a new one. The agent's request that no
// longer waits is a *SettledError, any other ErrNotAsker.
//
// A restricted account withdraws only what it can file: its agent tab's own
// request (tab.go).
func (s *Service) Withdraw(ctx context.Context, in WithdrawInput) (store.AccessApproval, error) {
	const op = "approval.Withdraw"
	v, _ := access.FromContext(ctx)
	who, account := v.Principal(), v.Account()
	if account != "" && !v.TabAsks() {
		return store.AccessApproval{}, fmt.Errorf("%s: %w", op, ErrRestricted)
	}
	if !who.Socket || len(who.Chain) == 0 || (account == "" && who.Kind != access.KindOwner) {
		return store.AccessApproval{}, fmt.Errorf("%s: %w", op, ErrNoProcess)
	}
	got, err := s.anchorIn(ctx, who, who.Chain, in.SessionID, in.AgentProcess, in.Host)
	if err != nil {
		return store.AccessApproval{}, fmt.Errorf("%s: %w", op, err)
	}
	// The session counts only when its hook stamped it with the anchor: one
	// the call merely names is a claim.
	sessionID := ""
	if got.sess.AgentProcess != "" && got.sess.AgentProcess == got.token.AgentID() {
		sessionID = got.sessionID
	}
	a, err := s.withdraw(ctx, in.Ref, func(a store.AccessApproval) bool {
		return a.ProcessKey != "" && a.Account == account &&
			(a.ProcessKey == got.token.Key() || (sessionID != "" && a.SessionID == sessionID))
	})
	if err != nil {
		return store.AccessApproval{}, fmt.Errorf("%s: %w", op, err)
	}
	return a, nil
}

// Withdraw is Service.Withdraw under peer_auth. In the advisory tier the asker
// is the conversation, or the session, as it is for filing.
func (g *Grants) Withdraw(ctx context.Context, in WithdrawInput) (store.AccessApproval, error) {
	if !g.advisory {
		return g.svc.Withdraw(ctx, in)
	}
	const op = "approval.Grants.Withdraw"
	who, err := g.askerOf(ctx, GrantInput{SessionID: in.SessionID, AgentProcess: in.AgentProcess, Host: in.Host}, askAuto)
	if err != nil {
		return store.AccessApproval{}, fmt.Errorf("%s: %w", op, err)
	}
	a, err := g.svc.withdraw(ctx, in.Ref, func(a store.AccessApproval) bool {
		return a.ProcessKey == "" && slices.Contains(who.held, a.Holder())
	})
	if err != nil {
		return store.AccessApproval{}, fmt.Errorf("%s: %w", op, err)
	}
	return a, nil
}

// withdraw takes back the pending request ref names among those mine accepts.
// The ones it does not accept are never looked at further, so neither their
// existence nor a short id they share reaches the caller.
func (s *Service) withdraw(ctx context.Context, ref string, mine func(store.AccessApproval) bool) (store.AccessApproval, error) {
	ref = strings.TrimSpace(ref)
	now := s.cfg.Now()
	recent, err := store.AccessApprovalsSince(ctx, s.cfg.DB, now.Add(-ShortIDMemory))
	if err != nil {
		return store.AccessApproval{}, err
	}
	var waiting, settled []store.AccessApproval
	for _, a := range recent {
		if (a.ID != ref && !strings.EqualFold(ShortID(a.ID), ref)) || !mine(a) {
			continue
		}
		if a.Status == store.ApprovalPending && a.ExpiresAt.After(now) {
			waiting = append(waiting, a)
		} else {
			settled = append(settled, a)
		}
	}
	switch {
	case len(waiting) > 1:
		return store.AccessApproval{}, fmt.Errorf("%w: %q names %d of this agent's requests: use the full id",
			store.ErrInvalidAccessRequest, ref, len(waiting))
	case len(waiting) == 0 && len(settled) > 0:
		return store.AccessApproval{}, settledError(settled[0])
	case len(waiting) == 0:
		return store.AccessApproval{}, ErrNotAsker
	}
	a := waiting[0]
	werr := store.WithdrawAccess(ctx, s.cfg.DB, a.ID, now)
	got, err := store.AccessApprovalByID(ctx, s.cfg.DB, a.ID)
	if err != nil {
		return store.AccessApproval{}, err
	}
	if errors.Is(werr, store.ErrApprovalNotPending) || errors.Is(werr, store.ErrApprovalExpired) {
		// The owner decided it, or its wait ran out, since it was read.
		return store.AccessApproval{}, settledError(got)
	}
	if werr != nil {
		return store.AccessApproval{}, werr
	}
	s.record(ctx, core.Event{Kind: core.EventAccessWithdrawn, ItemID: got.ID, SessionID: got.SessionID, ProjectSlug: got.Project,
		Payload: map[string]any{"kind": got.Kind}})
	return got, nil
}

// settledError is the refusal to withdraw a, which no longer waits: a row
// still marked pending is one whose wait ran out.
func settledError(a store.AccessApproval) *SettledError {
	status := a.Status
	if status == store.ApprovalPending {
		status = store.ApprovalExpired
	}
	return &SettledError{Request: a, Status: status}
}
