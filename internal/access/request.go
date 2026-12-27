package access

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Access requests at the lock (the 2026-11-06 design, step 6): a call refused
// at a locked project files a pending request automatically, and the refusal
// names it, so the agent can tell the owner exactly what to approve. Asking
// needs no privilege. Filing touches the database and knows the session, so it
// is not this package's: the surface that serves the request plants a
// LockRequester in its context, and Refusal(ctx, project) calls it. A context
// without one -- background work, the TCP key, peer_auth off -- refuses as
// before.
//
// Every refusal at a lock is two lines: the rule, then the remedy. When a
// request was filed, the remedy names it and how the owner approves it.

// LockRequest is the pending request a lock refusal names.
type LockRequest struct {
	// ID is the request's id; Short its short form (R-7F3K) for a person.
	ID, Short string
	// Refresh reports a request from a tree that already holds a lease on
	// the project: approving it replaces that lease.
	Refresh bool
	// Page is the request's passkey approval page, "" unless a passkey can
	// approve it there (passkeys set up, one enrolled: approval.Service.Ways).
	Page string
	// TouchID reports an enrolled Touch ID key: the approval dialog can
	// approve the request with it. TouchIDIf, when set, is the condition the
	// remedy hedges that offer with (Ways.TouchIDIf).
	TouchID   bool
	TouchIDIf string
	// Phone reports a paired phone that may approve the request (Ways.Phone).
	Phone bool
	// Ended is when this tree's last lease on the project ended (expired or
	// revoked), zero when it never held one: the refusal then says when
	// access ended, so the agent can tell a lapsed approval from none.
	Ended time.Time
	// Unfiled, set instead of ID, is why no request was filed for this
	// process: its anchor is one no approval may name (approval.AnchorError),
	// so the refusal says why and what to do, on its two lines, and names no
	// request. UnfiledRemedy is that remedy.
	Unfiled, UnfiledRemedy string
	// Denied reports that ID names this process's last request for the
	// project, which the owner denied at DeniedAt (zero when not known):
	// nothing new was filed (approval.ErrDenied), and the refusal says so and
	// how the agent asks again once the owner tells it to (AskAgain).
	// DeniedWhat names its kind ("access request", "refresh request").
	Denied     bool
	DeniedAt   time.Time
	DeniedWhat string
}

// NotBang follows every owner-only command a remedy or a dialog in an agent's
// session names (seam approve, in a terminal of the owner's own). Claude Code
// teaches agents to offer `! <command>` for a command the owner runs, and `!`
// runs it in the agent's own shell, where it has no terminal: an agent that
// relayed "seam approve R-QBC0 in their own terminal" as "run `! seam approve
// R-QBC0` here" sent the owner down a dead end (P13, 2026-11-14).
const NotBang = "(not `!` in an agent's session: it needs a real terminal)"

// OwnTerminal is where the owner runs an owner-only command, as every remedy
// says it: "the owner approves it " + OwnTerminal + " with `seam approve`".
const OwnTerminal = "in a terminal of their own"

// Ways are the approval paths a daemon offers the owner for one request, as
// every remedy names them; approval.Service.Ways fills them in. The owner's
// own terminal (`seam approve`) is always one and is not listed.
type Ways struct {
	// TouchID reports an enrolled Touch ID key. It approves only in the
	// approval dialog Seamless shows in an agent's session (the agent's MCP
	// bridge launches the helper), so the words say where.
	TouchID bool
	// TouchIDIf, when set, is the condition the Touch ID offer is hedged
	// with: a surface that cannot see whether the client shows the dialog
	// (the SessionStart hook runs before MCP connects) says so rather than
	// promising a path that may not be there. "" offers it plainly.
	TouchIDIf string
	// Passkey reports that passkeys are set up and one is enrolled; Page is
	// the request's passkey page ("" before a request exists).
	Passkey bool
	Page    string
	// Phone reports a paired phone whose approver key may approve this
	// request (the phones feature, off by default): the owner decides it in
	// the app, with a biometric. False on every install without the feature
	// or without a paired phone, and for a request the owner's switch keeps
	// phones from, so the words are then what they always were.
	Phone bool
}

// ways is the request's approval paths.
func (r LockRequest) ways() Ways {
	return Ways{TouchID: r.TouchID, TouchIDIf: r.TouchIDIf, Passkey: r.Page != "", Page: r.Page, Phone: r.Phone}
}

// OwnerApproves says how the owner approves request short, offering only the
// paths w holds: Touch ID in the approval dialog, a terminal of their own
// (always, never `!` in the agent's session: NotBang), a passkey, a paired
// phone. With short "" -- no request filed yet -- the words name "the
// request's id" instead.
func (w Ways) OwnerApproves(short string) string {
	terminal := OwnTerminal + " with `seam approve " + short + "` " + NotBang
	if short == "" {
		terminal = OwnTerminal + " with `seam approve` and the request's id " + NotBang
	}
	var ways []string
	if w.TouchID {
		touch := "with Touch ID in the approval dialog"
		if w.TouchIDIf != "" {
			touch += " " + w.TouchIDIf
		}
		ways = append(ways, touch)
	}
	ways = append(ways, terminal)
	switch {
	case w.Page != "":
		ways = append(ways, "with a passkey at "+w.Page)
	case w.Passkey:
		ways = append(ways, "with a passkey on the request's console page")
	}
	if w.Phone {
		ways = append(ways, OnPairedPhone)
	}
	return "the owner approves it " + orList(ways)
}

// OnPairedPhone is how a remedy names the owner's paired phone as a way to
// approve: the request shows in the app, and the phone's key signs the
// decision. Said only where Ways.Phone is set.
const OnPairedPhone = "on a paired phone"

// StillPending says how the owner may still decide request short once an
// approval dialog ended without a decision: a terminal of their own (always;
// NotBang), a passkey, Touch ID in the next dialog, a paired phone.
func (w Ways) StillPending(short string) string {
	ways := []string{"`seam approve " + short + "` " + OwnTerminal + " " + NotBang}
	if w.Page != "" {
		ways = append(ways, "a passkey at "+w.Page)
	}
	if w.TouchID {
		ways = append(ways, "Touch ID in the next approval dialog")
	}
	if w.Phone {
		ways = append(ways, "a paired phone")
	}
	return orList(ways)
}

// AskAgain is how an agent whose request the owner denied asks again, once
// the owner tells it to (after correcting what it asked for, say): an
// explicit request with a reason, which always files a new one. tool reports
// that this daemon offers the access_request tool (it locks a project);
// without it the shell's command is the way.
func AskAgain(project string, tool bool) string {
	cmd := "`seam access request " + project + " --reason \"...\"` with your own shell tool"
	if tool {
		return "if the owner asks you to request again, call access_request with a reason, or run " + cmd
	}
	return "if the owner asks you to request again, run " + cmd
}

// DeniedRemedy is the remedy of a refusal whose last request the owner
// denied: what was denied and when, that nothing new was filed, and how to
// ask again (AskAgain). what names the request ("access request R-7F3K").
func DeniedRemedy(what string, at time.Time, project string, tool bool) string {
	when := ""
	if !at.IsZero() {
		when = " at " + clockDay(at)
	}
	return "the owner denied " + what + when + ", so nothing new was filed; keep to other projects, and " +
		AskAgain(project, tool) + "."
}

// WithdrawHint is the sentence of a remedy that names request short, which a
// refused call filed by itself: how the agent takes it back when it did not
// mean to ask (`seam access withdraw`, from its own shell).
func WithdrawHint(short string) string {
	return "If you did not mean to ask, withdraw it: `seam access withdraw " + short + "` with your own shell tool."
}

// orList joins choices as prose: "a", "a, or b", "a, b, or c".
func orList(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + ", or " + items[1]
	}
	return strings.Join(items[:len(items)-1], ", ") + ", or " + items[len(items)-1]
}

// LockRequester files, or finds, the pending access request for a locked
// project on behalf of the request in ctx.
type LockRequester func(ctx context.Context, project string) (LockRequest, error)

type lockRequesterKey struct{}

// WithLockRequester returns ctx carrying f.
func WithLockRequester(ctx context.Context, f LockRequester) context.Context {
	return context.WithValue(ctx, lockRequesterKey{}, f)
}

// lockRequest files the request for a locked project when ctx carries a
// requester and the view is the owner's socket view; false otherwise.
func lockRequest(ctx context.Context, v View, project string) (LockRequest, bool) {
	if !v.Locked(project) || !v.who.Socket {
		return LockRequest{}, false
	}
	f, ok := ctx.Value(lockRequesterKey{}).(LockRequester)
	if !ok || f == nil {
		return LockRequest{}, false
	}
	req, err := f(ctx, project)
	if err != nil || (req.ID == "" && req.Unfiled == "") {
		return LockRequest{}, false
	}
	return req, true
}

// Locked is View.Locked for the View in ctx; with no View nothing is locked.
func Locked(ctx context.Context, project string) bool {
	v, _ := FromContext(ctx)
	return v.Locked(project)
}

// RefusalFor is the refusal for a locked project that names req, the request
// a surface filed for it itself (the SessionStart hook files one for the
// session it is creating). A request with no id -- none could be filed -- is
// the plain refusal (View.Refusal).
func (v View) RefusalFor(project string, req LockRequest) error {
	if (req.ID == "" && req.Unfiled == "") || !v.Locked(project) {
		return v.Refusal(project)
	}
	return lockedRefusalFor(project, req)
}

// lockedRefusalFor is the refusal for a locked project that names the request
// filed for it, and how the owner approves it: the rule on one line, the
// remedy on the next.
func lockedRefusalFor(project string, req LockRequest) error {
	if req.Unfiled != "" {
		return &RefusalError{msg: fmt.Sprintf("project %s is locked: even the owner's own agents need the owner's "+
			"approval, and %s.", project, req.Unfiled) + "\nRemedy: " + req.UnfiledRemedy}
	}
	rule := fmt.Sprintf("project %s is locked: even the owner's own agents need the owner's approval, "+
		"and this session holds none.", project)
	if !req.Ended.IsZero() {
		rule = fmt.Sprintf("project %s is locked (access ended at %s): even the owner's own agents need the owner's "+
			"approval, and this session's approval has ended.", project, clockDay(req.Ended))
	}
	if req.Denied {
		what := req.DeniedWhat
		if what == "" {
			what = "access request"
		}
		// A lock is peer_auth's, whose daemon offers access_request.
		return &RefusalError{msg: rule + "\nRemedy: " + DeniedRemedy(what+" "+req.Short, req.DeniedAt, project, true)}
	}
	what := "access request " + req.Short
	if req.Refresh {
		what = "refresh request " + req.Short
	}
	how := req.ways().OwnerApproves(req.Short)
	return &RefusalError{msg: rule + "\nRemedy: " + what + " is waiting -- " + how +
		"; retry once it is approved, and keep to other projects until then. " + WithdrawHint(req.Short)}
}
