package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/console"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// seamlessd approve -- the terminal approval path's commit.
//
// The owner runs `seam approve` in their own terminal; it shows the request's
// facts, asks for a duration, and then runs
//
//	/usr/bin/sudo -k -u <daemon account> /usr/bin/env SEAMLESS_CONFIG=<config> <seamlessd> approve <id> --for <d> --digest <x>
//
// The sudo is the proof: it asks for the owner's Touch ID or password every
// time (-k leaves no cached ticket an agent could reuse), and becoming the
// daemon's account is what opens the database at all -- under peer_auth the
// data directory is that account's and 0700. This command checks it really
// runs as that account before it commits anything.

const approveUsage = `usage: seamlessd approve <request> --for <session|1h|4h> --digest <facts digest> [--access <read-only|read-write>]
       seamlessd approve <conversation> --session <session id> --for <session|1h|2h|4h> --digest <facts digest> [--release]
       seamlessd approve <request|conversation> --deny

Approves (or denies) an access request for a locked project, or -- with
access requests on (isolation.requests, or the family_fences feature) -- a
grant request for a confidential project or a move request into a fenced one. --access approves a grant between confidential
projects read and write (read-only is the default). A board conversation
request (C-XXXX) is opened with the session picked in its project
(--session), and --release also lets the requester write what it hears into
its own home's unit. Run it as the daemon's own account: seam approve, in
the owner's terminal, runs it through sudo -k with the digest of the facts
it showed.
`

func runApprove(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("seamlessd.approve: %w", err)
	}
	// Without peer_auth the database is this account's to read: whether
	// family_fences turned access requests on picks the words below.
	requests := cfg.Isolation.Requests
	if !cfg.PeerAuth.Enabled {
		requests = requestsOnServed(context.Background(), cfg)
	}
	if err := approverAccountCheckFor(cfg, defaultPeerAuthEnv(), requests); err != nil {
		// Said to the owner's terminal as one line, like every other outcome
		// here (ownerError), not as a log record.
		return &ownerError{msg: err.Error(), cause: err}
	}
	db, err := openServedDB(cfg, os.Stderr)
	if err != nil {
		return &ownerError{msg: err.Error(), cause: err}
	}
	defer func() { _ = db.Close() }()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	rec := events.NewRecorder(db)
	svc, err := newApprovals(cfg, db, rec, logger)
	if err != nil {
		return fmt.Errorf("seamlessd.approve: %w", err)
	}
	// Read grants (access requests: isolation.requests, or the family_fences
	// feature as the console set it): the same approve core and proof.
	var grants *approval.Grants
	if requestsOn(context.Background(), cfg, db) {
		grants = approval.NewGrants(approval.GrantsConfig{DB: db, Approvals: svc, Events: rec})
	}
	if err := approveWith(context.Background(), svc, grants, os.Stdout, args); err != nil {
		return fmt.Errorf("seamlessd.approve: %w", err)
	}
	return nil
}

// approverAccountCheck refuses unless this process runs as the daemon's own
// account under peer_auth: the data directory must be this account's and 0700,
// and this account must not be the owner's. Without peer_auth its refusal is
// worded by the config's isolation.requests.
func approverAccountCheck(cfg config.Config, env peerAuthEnv) error {
	return approverAccountCheckFor(cfg, env, cfg.Isolation.Requests)
}

// approverAccountCheckFor is approverAccountCheck with access requests as
// requestsOn found them (requests), which words the refusal without peer_auth:
// seamlessd approve's, where family_fences may have turned them on.
func approverAccountCheckFor(cfg config.Config, env peerAuthEnv, requests bool) error {
	pa := cfg.PeerAuth
	if !pa.Enabled && requests {
		return errors.New("peer_auth is off, so a read grant is approved over the console with the bearer key: run seam approve, which does that")
	}
	if !pa.Enabled {
		return errors.New("peer_auth is off, so there is nothing to approve")
	}
	facts, err := env.inspect(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("data_dir %s: %w (run this as the daemon's account)", cfg.DataDir, err)
	}
	if int(facts.uid) != env.euid || facts.mode.Perm() != 0o700 {
		return fmt.Errorf("this process is not the daemon's account (data_dir %s belongs to uid %d, mode %o): run it through `seam approve`, which uses sudo -k -u <daemon account>",
			cfg.DataDir, facts.uid, facts.mode.Perm())
	}
	owner, err := env.resolve(strings.TrimSpace(pa.Owner))
	if err == nil && int(owner.UID) == env.euid {
		return errors.New("this is the owner's account, not the daemon's: the terminal approval needs the sudo to the daemon's account")
	}
	return nil
}

// openServedDB opens the database a daemon serves, for a one-shot command:
// approvers, approve and console-open --unlock, run as the daemon's account, and
// family, unmap-repo, retire-project and map-repo. Unlike store.Open it never
// creates or migrates. The schema is the daemon's to move,
// at its own startup, and a newer binary run by hand must not move it under an
// older running daemon as a side effect of something else.
//
// So a database behind this binary is refused. One ahead of it needs no
// migration and is opened with a warning, as serve does, which keeps the
// terminal approval path and `approvers remove` working after a downgrade.
func openServedDB(cfg config.Config, warnings io.Writer) (*sql.DB, error) {
	path := cfg.DBPath()
	db, err := store.OpenExisting(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no database at %s: the daemon creates it when it first starts, so start the daemon, or set SEAMLESS_CONFIG to its config", path)
	}
	if err != nil {
		return nil, err
	}
	applied, err := store.SchemaVersion(db)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("read the schema version of %s: %w", path, err)
	}
	compiled := store.LatestSchemaVersion()
	if applied < compiled {
		_ = db.Close()
		return nil, fmt.Errorf("the database at %s is at schema v%d and this seamlessd expects v%d. "+
			"This command never migrates a database, so nothing changed: "+
			"run the seamlessd the daemon runs, or restart the daemon on this version first", path, applied, compiled)
	}
	if applied > compiled {
		fmt.Fprintf(warnings, "warning: the database at %s is at schema v%d, newer than this seamlessd's v%d: %s; %s\n",
			path, applied, compiled, schemaAheadCause, schemaAheadFix)
	}
	return db, nil
}

// approve is the testable core of runApprove, with read grants off.
func approve(ctx context.Context, svc *approval.Service, out io.Writer, args []string) error {
	return approveWith(ctx, svc, nil, out, args)
}

// approveWith is approve with the read grants (nil while access requests are
// off, requestsOn): a read grant request is decided by them, with the same
// proof.
func approveWith(ctx context.Context, svc *approval.Service, grants *approval.Grants, out io.Writer, args []string) error {
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	duration := fs.String("for", "", "the lease's duration: "+strings.Join(approval.Durations, ", ")+
		"; a conversation's: "+strings.Join(approval.ConversationDurations, ", "))
	digest := fs.String("digest", "", "the digest of the facts the owner was shown")
	accessChoice := fs.String("access", "", "a grant's access: read-only (the default) or read-write, where it offers the choice")
	counterpart := fs.String("session", "", "a conversation's: the session picked in its project, by id")
	release := fs.Bool("release", false, "a conversation's: let the requester write what it hears into its own home's unit")
	deny := fs.Bool("deny", false, "deny the request instead")
	var ref string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return fmt.Errorf("%w; usage:\n%s", err, strings.TrimSpace(approveUsage))
		}
		rest = fs.Args()
		if len(rest) > 0 {
			if ref != "" {
				return fmt.Errorf("one request at a time, got %q and %q", ref, rest[0])
			}
			ref, rest = rest[0], rest[1:]
		}
	}
	if ref == "" {
		return fmt.Errorf("name the request (R-XXXX, C-XXXX or its id); usage:\n%s", strings.TrimSpace(approveUsage))
	}
	conv := conversationChoice{counterpart: *counterpart, duration: *duration, digest: *digest, release: *release,
		deny: *deny}
	if c, ok, err := conversationOf(ctx, svc, ref); err != nil {
		return err
	} else if ok {
		if *accessChoice != "" {
			return errors.New("--access is a grant's: a conversation takes --session, --for, --digest and --release")
		}
		return approveConversation(ctx, svc, out, c, conv)
	}
	if *counterpart != "" || *release {
		return errors.New("--session and --release are a board conversation's (C-XXXX)")
	}
	a, err := svc.Resolve(ctx, ref)
	if err != nil {
		return err
	}
	grant := a.Kind == store.AccessKindGrant
	if *deny {
		if *duration != "" || *digest != "" || *accessChoice != "" {
			return errors.New("--deny takes no --for, --digest or --access")
		}
		if err := svc.Deny(ctx, a.ID, "daemon-account"); err != nil {
			return settled(ctx, svc, a, err)
		}
		if a.Kind == store.AccessKindMove {
			fmt.Fprintf(out, "Denied %s: the agent stays in %s, and %s stays closed to it.\n", approval.ShortID(a.ID),
				homeWords(a.FromProject), a.Project)
			return nil
		}
		fmt.Fprintf(out, "Denied %s: %s stays %s that session.\n", approval.ShortID(a.ID), a.Project, closedWord(grant))
		return nil
	}
	if *duration == "" || *digest == "" {
		return errors.New("an approval needs --for and --digest (seam approve supplies both)")
	}
	// Who asks, as the owner was shown: read before the decision, from the
	// facts the digest covers. A failure costs only the name.
	who := askerOf(ctx, svc, a)
	d := approval.Decision{ID: a.ID, Duration: *duration, Digest: *digest, Access: *accessChoice,
		Proof: approval.Proof{Kind: approval.ProofDaemon}}
	switch a.Kind {
	case store.AccessKindGrant:
		return approveGrant(ctx, svc, grants, out, a, who, d)
	case store.AccessKindMove:
		return approveMove(ctx, svc, grants, out, a, who, d)
	}
	lease, err := svc.Approve(ctx, d)
	if err != nil {
		return settled(ctx, svc, a, err)
	}
	fmt.Fprintf(out, "Approved %s: %s may read and write %s %s.\n", approval.ShortID(a.ID), who, a.Project,
		untilWords(*duration, lease.ExpiresAt))
	return nil
}

// conversationOf resolves ref as a board conversation: a short id C-XXXX
// always, an id when no access request has it. ok is false for a ref that
// names none, which is an access request's to resolve.
func conversationOf(ctx context.Context, svc *approval.Service, ref string) (store.BoardConversation, bool, error) {
	ref = strings.TrimSpace(ref)
	short := len(ref) > 2 && strings.EqualFold(ref[:2], "C-")
	if !short {
		if _, err := svc.Resolve(ctx, ref); !errors.Is(err, store.ErrApprovalNotFound) {
			return store.BoardConversation{}, false, nil
		}
	}
	c, err := svc.ResolveConversation(ctx, ref)
	switch {
	case err == nil:
		return c, true, nil
	case short:
		return store.BoardConversation{}, false, err
	case errors.Is(err, store.ErrBoardConversationNotFound), errors.Is(err, store.ErrBoardConversationInvalid):
		return store.BoardConversation{}, false, nil
	}
	return store.BoardConversation{}, false, err
}

// conversationChoice is what the owner chose for a conversation in seam
// approve: the session picked, the duration, the digest of the facts shown,
// the release, or a denial.
type conversationChoice struct {
	counterpart, duration, digest string
	release, deny                 bool
}

// approveConversation opens (or denies) the board conversation request c
// with the daemon account's proof: the facts the owner was shown must be the
// ones the request has now (the digest), and the proof covers exactly the
// session picked, the duration and the release (approval.ConversationOpenHash).
func approveConversation(ctx context.Context, svc *approval.Service, out io.Writer, c store.BoardConversation,
	ch conversationChoice) error {
	short := c.Short()
	if ch.deny {
		if ch.counterpart != "" || ch.duration != "" || ch.digest != "" || ch.release {
			return errors.New("--deny takes no --session, --for, --digest or --release")
		}
		if _, err := svc.DenyConversation(ctx, c.ID, "daemon-account"); err != nil {
			return conversationSettled(c, err)
		}
		fmt.Fprintf(out, "Denied %s: nothing crosses between %s and %s.\n", short, homeWords(c.Requester.Home), c.Project)
		return nil
	}
	if ch.counterpart == "" || ch.duration == "" || ch.digest == "" {
		return errors.New("opening a conversation needs --session, --for and --digest (seam approve supplies them)")
	}
	digest, err := approval.ConversationDigest(c)
	if err != nil {
		return err
	}
	if digest != ch.digest {
		return &ownerError{msg: "the facts of " + short + " changed since they were shown: run seam approve again and look at them first",
			cause: store.ErrBoardConversationChanged}
	}
	hash, err := svc.ConversationOpenHash(ctx, c.ID, ch.counterpart, ch.duration, ch.release)
	if err != nil {
		return conversationSettled(c, err)
	}
	opened, err := svc.ApproveConversation(ctx, approval.ConversationDecision{ID: c.ID, Counterpart: ch.counterpart,
		Duration: ch.duration, Release: ch.release, Hash: hash, Proof: approval.ProofDaemon})
	if err != nil {
		return conversationSettled(c, err)
	}
	released := ""
	if opened.Release {
		released = "; what the requester hears may also go into its own home's unit, stamped with " + short
	}
	fmt.Fprintf(out, "Opened %s: the session in %s and the session in %s may send each other free text %s%s.\n", short,
		homeWords(opened.Requester.Home), opened.Counterpart.Home, untilWords(ch.duration, opened.ExpiresAt), released)
	return nil
}

// conversationSettled rewords the conversation decisions the owner can act
// on, one line each; any other error is returned as it is.
func conversationSettled(c store.BoardConversation, err error) error {
	short := c.Short()
	switch {
	case errors.Is(err, store.ErrBoardConversationChanged):
		return &ownerError{msg: "the facts of " + short + " changed since they were shown: run seam approve again and look at them first", cause: err}
	case errors.Is(err, store.ErrBoardConversationNotPending):
		return &ownerError{msg: short + " is not waiting for a decision (it was decided, it lapsed, or its session ended): nothing changed", cause: err}
	case errors.Is(err, store.ErrBoardConversationInvalid):
		return &ownerError{msg: "that session is not a live session working in " + c.Project + ": pick one of the sessions seam approve shows", cause: err}
	}
	return err
}

// approveGrant commits a grant with the daemon account's proof: read-only,
// or read and write when d.Access chose it. It closes with the line that
// says where the target's content may go, as the facts said it.
func approveGrant(ctx context.Context, svc *approval.Service, grants *approval.Grants, out io.Writer, a store.AccessApproval,
	who string, d approval.Decision) error {
	short := approval.ShortID(a.ID)
	if grants == nil {
		return fmt.Errorf("%s is a read grant request, and read grants are off here (isolation.requests and the family_fences feature are both off): nothing to approve", short)
	}
	line := approval.CopyIntoLine(a.Project, a.FromProject)
	if f, err := svc.Facts(ctx, a.ID); err == nil {
		line = copyLineOf(f, d.Access)
	}
	g, err := grants.Approve(ctx, d)
	if err != nil {
		return settled(ctx, svc, a, err)
	}
	how := "may read " + a.Project + " (read-only)"
	if g.Access == store.GrantAccessWrite {
		how = "may read and write " + a.Project
	}
	fmt.Fprintf(out, "Approved %s: %s, working in %s, %s %s; %s.\n", short, who, a.FromProject, how,
		untilWords(d.Duration, g.ExpiresAt), line)
	return nil
}

// copyLineOf is the line a grant's facts say for the access chosen: the copy
// line for read-only (the default), the read-and-write line for read and
// write.
func copyLineOf(f approval.Facts, accessChoice string) string {
	if accessChoice == "read-write" && f.ReadWrite != "" {
		return f.ReadWrite
	}
	for _, w := range f.Warnings {
		if w.Code == approval.WarnCopyInto {
			return w.Text
		}
	}
	return approval.CopyIntoLine(f.Project, f.From)
}

// approveMove commits a move with the daemon account's proof: the agent works
// in the project from now on, as a new session continuing the one it left,
// and a locked project's lock opens to it for the duration chosen.
func approveMove(ctx context.Context, svc *approval.Service, grants *approval.Grants, out io.Writer, a store.AccessApproval,
	who string, d approval.Decision) error {
	short := approval.ShortID(a.ID)
	if grants == nil {
		return fmt.Errorf("%s is a move request, and moves are off here (isolation.requests and the family_fences feature are both off): nothing to approve", short)
	}
	done, err := grants.ApproveMove(ctx, d)
	if err != nil {
		return settled(ctx, svc, a, err)
	}
	fmt.Fprintf(out, "Approved %s: %s moved from %s into %s for good, as session %s", short, who, homeWords(a.FromProject),
		a.Project, done.Child.Name)
	if done.Lease != nil {
		fmt.Fprintf(out, "; its lock is open to it %s", untilWords(d.Duration, done.Lease.ExpiresAt))
	}
	fmt.Fprintln(out, ".")
	return nil
}

// homeWords names a home for the owner: its slug, or the global scope.
func homeWords(home string) string {
	if home == "" {
		return "the global scope"
	}
	return home
}

// untilWords says when an approval for duration, ending at expires, ends.
func untilWords(duration string, expires time.Time) string {
	if duration == approval.ForSession {
		return "until the session ends, at the latest " + access.Clock(expires)
	}
	return "until " + access.Clock(expires)
}

// askerOf names who asked, as the facts do: the agent the daemon names and
// its pid, else the pid alone. The program's own path is left out: it is the
// asking process's to choose, and this line goes to the owner's terminal
// unescaped. A request without a process (none under peer_auth) is its
// session's.
func askerOf(ctx context.Context, svc *approval.Service, a store.AccessApproval) string {
	agent := ""
	if f, err := svc.Facts(ctx, a.ID); err == nil {
		agent = f.Agent
	}
	switch {
	case a.PeerPID == 0:
		return "the asking session"
	case agent == "":
		return fmt.Sprintf("pid %d", a.PeerPID)
	default:
		return fmt.Sprintf("%s (pid %d)", agent, a.PeerPID)
	}
}

// closedWord is what a denial leaves the project: a lock's stays locked for
// the session, a confidential project's fence (a read grant) closed to it.
func closedWord(grant bool) string {
	if grant {
		return "closed to"
	}
	return "locked for"
}

// ownerError is a refusal in the owner's own words that still wraps its
// cause, so errors.Is finds the sentinel under the reworded text.
type ownerError struct {
	msg   string
	cause error
}

func (e *ownerError) Error() string { return e.msg }
func (e *ownerError) Unwrap() error { return e.cause }

// settled rewords the decisions the owner can act on, one line each: facts
// that changed since seam approve showed them, a request that expired before
// the decision reached it, one decided meanwhile (it is read again to say
// how). Any other error is returned as it is.
func settled(ctx context.Context, svc *approval.Service, a store.AccessApproval, err error) error {
	short := approval.ShortID(a.ID)
	status := a.Status
	if errors.Is(err, store.ErrApprovalNotPending) {
		if now, rerr := svc.Resolve(ctx, a.ID); rerr == nil {
			status = now.Status
		}
	}
	switch {
	case errors.Is(err, approval.ErrFactsChanged):
		return &ownerError{msg: "the facts of " + short + " changed since they were shown: run seam approve again and look at them first", cause: err}
	case errors.Is(err, store.ErrApprovalExpired), errors.Is(err, store.ErrApprovalNotPending) && status == store.ApprovalExpired:
		return &ownerError{msg: fmt.Sprintf("%s expired at %s, before this decision: nothing changed (the agent asks again with its next call to %s)",
			short, access.Clock(a.ExpiresAt), a.Project), cause: err}
	case errors.Is(err, store.ErrApprovalNotPending) && status != store.ApprovalPending:
		return &ownerError{msg: fmt.Sprintf("%s was already %s: nothing changed", short, status), cause: err}
	}
	return err
}

// terminalApprover tells seam approve how to run this daemon's terminal
// commit: the account it runs as, its own executable, and the config it
// loaded. Unknown parts are left empty, and seam approve says so.
func terminalApprover(cfg config.Config) *console.TerminalApprover {
	t := &console.TerminalApprover{Config: absConfigPath(cfg.SourcePath())}
	if u, err := user.Current(); err == nil {
		t.Account = u.Username
	}
	if exe, err := os.Executable(); err == nil {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			exe = resolved
		}
		t.Seamlessd = exe
	}
	return t
}
