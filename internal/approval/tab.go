package approval

// Tab grants (plan dispatcher-hub, DA-T3): one agent tab of a family-shaped
// restricted account asks the owner for a project its entry lists under
// grantable (access.View.Grantable) -- a compartment of its family, or a
// standalone fenced project. The request is a grant request (kind grant,
// keyed on the tab's agent process, read and write) marked with the account
// (store.GrantRequest.Account), and it shares the request core every request
// does: one waiting request per asker and project, a refusal's ask after the
// owner's denial files nothing, an explicit ask always files, and its reason
// fills in a waiting request's missing one.
//
// Who may ask, and for what, is judged before anything is filed:
//
//   - the caller is that account's family-shaped socket view with a
//     kernel-verified chain (access.View.TabAsks); its anchor is the tab's
//     agent process in that chain, under the anchor rule a lease's follows
//     (never a multiplexer, a terminal, a login, sshd or launchd);
//   - the project is on the entry's grantable list, registered, and a
//     compartment of the entry's family or a standalone fenced project:
//     anything else is refused in the shaped entries' neutral words, the same
//     for a project that does not exist (access.TabNotGrantable);
//   - a sealed project is refused, and says so: it is reached only by its own
//     sessions (fenced-sessions N3, until the owner decides otherwise).
//
// The daemon states the facts: the account, the tab's session and agent
// process, the project, read and write inside it, and the duration choices
// (until the session ends, 1 h, 4 h), each capped by peer_auth.max_lease. Its
// carry is the tab's label and the project, writing only into the project:
// approving clears each label entry into it, and nothing out of it.
//
// Only the owner's proof approves it (Grants.Approve): a passkey, seam
// approve in a terminal of the owner's own, or, with the phones feature on, a
// paired phone's key (Service.provePhone). The in-session Touch ID dialog is
// not offered (Service.Ways) and a Touch ID proof is refused (Service.prove):
// its key lives in the owner's account, and the asking agent runs in another.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// ErrNotATab is a tab request from anyone but a family-shaped restricted
// account's agent tab whose entry lists projects under grantable, with a
// kernel-verified chain: the owner's agents, and every other account, ask as
// they always did.
var ErrNotATab = errors.New("only an agent tab of a restricted account whose entry lists projects under grantable asks " +
	"for one of them")

// ErrTouchIDTab is a Touch ID proof offered for a tab request: its key lives
// in the owner's account, and the asking agent runs in a restricted one, so
// only the owner's own proofs approve one.
var ErrTouchIDTab = errors.New("a restricted account's tab request is approved with a passkey, or with seam approve in a " +
	"terminal of the owner's own " + access.NotBang + ": " + access.NoTouchIDForTabs)

// WarnTab is a tab request's line (TabLine): who the grant opens the project
// to, until when, and what the tab can write while it lasts and after.
const WarnTab = "tab"

// TabLine is what approving a tab request lets happen, as its facts state it
// on a server where no phone approves it: the phones feature is off, or the
// owner's switch keeps phones from the locked project it opens. These are the
// words every install had before phones, and has still with phones off.
func TabLine(account, project string) string {
	return tabLine(account, project, "Only a passkey or seam approve in a terminal of your own approves it")
}

// TabLinePhone is TabLine on a server where a paired phone approves a tab
// request too (Service.tabProofs): the proofs it names are the ones that
// approve one there.
func TabLinePhone(account, project string) string {
	return tabLine(account, project, "Only a passkey, a paired phone or seam approve in a terminal of your own approves it")
}

func tabLine(account, project, proofs string) string {
	return "this opens " + project + " to one agent tab of restricted account " + account + ", reading and writing " +
		"inside " + project + ", until that tab's session ends or the time chosen, whichever comes first; while it " +
		"lasts the tab writes only inside " + project + ", and after it ends the tab writes nowhere. " + proofs + ": " +
		access.NoTouchIDForTabs
}

// tabProofs makes a tab request's line (WarnTab) name the proofs that
// approve it on this server: TabLinePhone where a paired phone's key does.
//
// The line is inside the facts and their digest, and a phone draws it from
// the facts it signs, so it must be true, and it must not move while a
// request waits. It therefore follows what is fixed for the life of the
// daemon, the phones feature and the owner's switch (both read from the file
// once, at the start), and the one thing the facts state themselves, whether
// the target is locked (Facts.Locked). It does not follow whether a phone is
// paired right now: pairing or revoking one would move the digest of every
// tab request that waits, and refuse an approval the owner is in the middle
// of. So with the feature on the line names a paired phone as a rule, whether
// or not one is paired at the moment; the remedies, which are outside the
// digest, name it only while one is (Service.Ways).
func (s *Service) tabProofs(f *Facts) {
	if f.Account == "" || !s.cfg.Phones || (s.cfg.PhonesKeptOut && f.Locked) {
		return
	}
	for i := range f.Warnings {
		if f.Warnings[i].Code == WarnTab {
			f.Warnings[i].Text = TabLinePhone(f.Account, f.Project)
		}
	}
}

// TabInput is one agent tab's ask for a grantable project.
type TabInput struct {
	// Project is the project asked for.
	Project string
	// SessionID is the session the call is bound to, "" when none; then the
	// session stamped with AgentProcess on Host stands in, when exactly one of
	// the account's own is live. The grant's session is that session's
	// conversation's own row, whose end is the tab's.
	SessionID          string
	AgentProcess, Host string
	// Reason is the agent's own words, at most store.MaxAccessReasonRunes.
	Reason string
	// Via says how it was filed: ViaRefusal (a refused session_start) or
	// ViaRequest (access_request, the default).
	Via string
}

// RequestTab files (or finds) the pending tab request of the tab ctx speaks
// for, for in.Project (see the file comment). A pending request of that tab
// for that project is returned as it is (an explicit ask's reason fills in a
// missing one). A refusal's ask whose tab's last request for the project the
// owner denied files nothing: the answer is a *DeniedError, until an explicit
// ask files a new one. A tab that already holds a live grant of the project
// files nothing while more than access.ExpiryWarning of it remains: the answer
// is an *AccessLiveError naming it. Anything the rules refuse files nothing,
// and is an access refusal (errors.Is access.ErrNotReachable) in words the
// agent may read.
func (g *Grants) RequestTab(ctx context.Context, in TabInput) (store.AccessApproval, error) {
	a, err := g.requestTab(ctx, in)
	if err != nil {
		return store.AccessApproval{}, fmt.Errorf("approval.RequestTab: %w", err)
	}
	return a, nil
}

func (g *Grants) requestTab(ctx context.Context, in TabInput) (store.AccessApproval, error) {
	v, hasView := access.FromContext(ctx)
	if g.advisory || !hasView {
		// A tab grant keys on a kernel-verified process: peer_auth's alone.
		return store.AccessApproval{}, ErrNoProcess
	}
	account := v.Account()
	if account == "" || !v.TabAsks() {
		return store.AccessApproval{}, ErrNotATab
	}
	db, now := g.svc.cfg.DB, g.svc.cfg.Now()
	target := strings.TrimSpace(in.Project)
	if !v.Grantable(target) {
		return store.AccessApproval{}, access.TabNotGrantable(account, target)
	}
	if _, registered, err := store.ProjectBySlug(ctx, db, target); err != nil {
		return store.AccessApproval{}, err
	} else if !registered {
		return store.AccessApproval{}, access.TabNotGrantable(account, target)
	}
	fence, err := store.FenceOf(ctx, db, target)
	if err != nil {
		return store.AccessApproval{}, err
	}
	family, _ := v.FamilyShaped()
	switch {
	case fence.Inner == core.IsolationSealed:
		// Its own isolation (what a compartment presents to its family, and a
		// standalone project to everyone) is sealed.
		return store.AccessApproval{}, access.TabSealedRefusal(account, target)
	case fence.Compartment && fence.Family == family:
	case fence.Family == "" && fence.Outer.FencesOutbound():
	default:
		// A plain member, another family's member, an open project: no grant
		// is ever its way in.
		return store.AccessApproval{}, access.TabNotGrantable(account, target)
	}
	if live, ok := v.TabGrant(target); ok && live.Expires.Sub(now) > access.ExpiryWarning {
		out := &AccessLiveError{Project: target, From: live.From, AccessID: live.ID, Expires: live.Expires}
		if row, err := store.AccessGrantByID(ctx, db, live.ID); err == nil {
			out.ApprovalID = row.ApprovalID
		}
		return store.AccessApproval{}, out
	}

	p := v.Principal()
	got, err := g.svc.anchorIn(ctx, p, p.Chain, in.SessionID, in.AgentProcess, in.Host)
	if err != nil {
		return store.AccessApproval{}, err
	}
	if got.sessionID == "" {
		return store.AccessApproval{}, ErrNoSession
	}
	sess, ok, err := store.SessionByID(ctx, db, got.sessionID)
	if err != nil {
		return store.AccessApproval{}, err
	}
	if !ok || sess.Status == core.SessionCompleted || !access.SessionAccountOK(ctx, sess.Account) {
		return store.AccessApproval{}, ErrNoSession
	}
	// The tab's own row: its conversation's ambient session, whose end
	// (SessionEnd, /clear, session_end) is the tab's and ends the grant.
	home := sess
	if sess.ExternalClient != "" && sess.ExternalSessionID != "" {
		amb, found, err := store.AmbientSessionByExternalIdentity(ctx, db, sess.ExternalClient, sess.ExternalSessionID)
		if err != nil {
			return store.AccessApproval{}, err
		}
		if found && amb.Status != core.SessionCompleted && access.SessionAccountOK(ctx, amb.Account) {
			home = amb
		}
	}
	from := home.ProjectSlug
	switch from {
	case "":
		return store.AccessApproval{}, ErrNoProject
	case target:
		return store.AccessApproval{}, fmt.Errorf("%w: this agent already works in %s", ErrIsHome, target)
	}

	holder, err := store.HolderOfProcess(got.token.Key())
	if err != nil {
		return store.AccessApproval{}, err
	}
	if pending, ok, err := holderRequest(ctx, g.svc, holder, target, from, true, now); err != nil {
		return store.AccessApproval{}, err
	} else if ok {
		return g.svc.explained(ctx, pending, in.Via, in.Reason, now)
	}
	if in.Via == ViaRefusal {
		last, ok, err := holderRequest(ctx, g.svc, holder, target, from, false, now)
		if err != nil {
			return store.AccessApproval{}, err
		}
		if ok && last.Status == store.ApprovalDenied {
			return store.AccessApproval{}, &DeniedError{Request: last}
		}
	}
	reason := strings.TrimSpace(in.Reason)
	if utf8.RuneCountInString(reason) > store.MaxAccessReasonRunes {
		return store.AccessApproval{}, fmt.Errorf("%w: the reason is limited to %d characters",
			store.ErrInvalidAccessRequest, store.MaxAccessReasonRunes)
	}
	carry, err := g.tabCarry(ctx, v, holder, from, target, now)
	if err != nil {
		return store.AccessApproval{}, err
	}
	a, err := store.CreateGrantRequest(ctx, db, store.GrantRequest{
		Project: target, From: from, Lease: g.svc.leaseCap(), TTL: RequestTTL,
		PeerUID: p.UID, PeerPID: got.token.PID, ProcessKey: got.token.Key(), Program: got.program,
		SessionID: home.ID, SessionName: home.Name, CWD: home.CWD, Repo: repoName(home.CWD), Model: home.Model,
		Reason: reason, Access: store.GrantAccessWrite, Carry: carry, Account: account,
	}, now)
	if err != nil {
		return store.AccessApproval{}, err
	}
	via := in.Via
	if via == "" {
		via = ViaRequest
	}
	g.svc.record(ctx, core.Event{Kind: core.EventAccessRequested, ItemID: a.ID, SessionID: a.SessionID, ProjectSlug: a.Project,
		Payload: map[string]any{"kind": store.AccessKindGrant, "via": via, "from_project": from,
			"access": store.GrantAccessWrite, "account": account}})
	return a, nil
}

// tabCarry is a tab request's carry: home from, the tab's label -- as the
// clearance judges it for the chain ctx speaks for, and every hop's own
// label (store.HolderLabel) -- plus target, writing only into target. Its
// approval clears each label entry into target, and nothing out of it.
func (g *Grants) tabCarry(ctx context.Context, v access.View, holder store.Holder, from, target string, now time.Time) (store.Carry, error) {
	held, err := heldBy(ctx, g.svc.cfg.DB, v, holder, core.Session{})
	if err != nil {
		return store.Carry{}, err
	}
	holds := []string{target}
	for chunk := range slices.Chunk(held, holderChunk) {
		label, err := store.HolderLabel(ctx, g.svc.cfg.DB, chunk, from)
		if err != nil {
			return store.Carry{}, err
		}
		for _, e := range label {
			holds = append(holds, e.Project)
		}
	}
	judged, err := store.ConversationClearance(ctx, g.svc.cfg.DB, store.ConversationRef{}, now)
	if err != nil {
		return store.Carry{}, err
	}
	holds = append(holds, judged.Label()...)
	return store.CarryOf(from, holds, []string{target})
}
