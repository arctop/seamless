package main

// seam approve C-XXXX -- the owner's terminal path for a board conversation
// (plan dispatcher-hub, DA-T4): an agent's session asked to talk, across a
// fence, with a session working in another project, and only the owner opens
// one. It shows the request's facts (the requester's words quoted and labeled
// as its own), lists the live sessions working in the project to pick from,
// asks for a duration and whether to release what the requester hears into
// its own home's unit (no, unless the owner says yes), says what opening it
// lets happen, and commits through sudo -k to the daemon's account, as every
// other terminal approval does: seamlessd approve C-XXXX --session <id> --for
// <d> --digest <facts digest> [--release].

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
)

// conversationParty is one session as the daemon shows it to the owner
// (approval.ConversationParty).
type conversationParty struct {
	Session string    `json:"session_id"`
	Name    string    `json:"session"`
	Account string    `json:"account"`
	Home    string    `json:"home"`
	Model   string    `json:"model"`
	CWD     string    `json:"cwd"`
	Started time.Time `json:"started"`
}

// conversationFacts mirrors approval.ConversationFacts.
type conversationFacts struct {
	ID          string              `json:"id"`
	Short       string              `json:"short_id"`
	State       string              `json:"state"`
	Project     string              `json:"project"`
	Isolation   string              `json:"isolation"`
	Reason      string              `json:"reason"`
	Reach       string              `json:"reach"`
	Duration    string              `json:"duration"`
	Default     string              `json:"default"`
	Durations   []string            `json:"durations"`
	MaxLease    string              `json:"max_lease"`
	Requester   conversationParty   `json:"requester"`
	Suggested   string              `json:"suggested"`
	Candidates  []conversationParty `json:"candidates"`
	Counterpart *conversationParty  `json:"counterpart"`
	Limits      struct {
		MaxMessages  int `json:"max_messages"`
		MaxBytes     int `json:"max_bytes"`
		MaxTextBytes int `json:"max_text_bytes"`
	} `json:"limits"`
	ReleaseLine string    `json:"release_line"`
	NoRelease   bool      `json:"no_release"`
	Line        string    `json:"line"`
	ExpiresAt   time.Time `json:"expires_at"`
	EndReason   string    `json:"end_reason"`
	Digest      string    `json:"digest"`
}

// conversationOne is GET /console/board/conversations/<ref>?format=json.
type conversationOne struct {
	Conversation conversationFacts `json:"conversation"`
	Page         string            `json:"page"`
	Terminal     *terminalApprover `json:"terminal"`
}

// conversationRequested is the state a conversation request waits in.
const conversationRequested = "requested"

// conversationDigest is the shape of a conversation's facts digest.
var conversationDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// conversationShortID reports whether ref is a conversation's short id.
func conversationShortID(ref string) bool {
	return len(ref) > 2 && strings.EqualFold(ref[:2], "C-")
}

// conversationOnePath is the console route of conversation ref's facts.
func conversationOnePath(ref string) string {
	return "/console/board/conversations/" + url.PathEscape(ref) + "?format=json"
}

// approveConversation is seam approve for the conversation ref (C-XXXX).
func approveConversation(ctx context.Context, e *env, cfg config.Config, daemon verifiedDaemon, unverified error,
	o *approveOpts, in *bufio.Reader, ref string) error {
	if o.access.set {
		return errors.New("--access is a grant's: a conversation asks which session, for how long and whether to release")
	}
	var one conversationOne
	if err := accessGetVia(daemon.client, cfg, conversationOnePath(ref), &one); err != nil {
		return err
	}
	f := one.Conversation
	short := printable(f.Short)
	if *o.passkey {
		return openConversationPage(ctx, e, one)
	}
	if unverified != nil {
		return unverified
	}
	if onClientComputer(e, cfg) {
		return fmt.Errorf("on a client computer nothing runs sudo: open %s on its passkey page instead (seam approve --passkey %s)",
			short, short)
	}
	if f.State != conversationRequested {
		return fmt.Errorf("%s is %s, not waiting for a decision: nothing to approve", short, printable(f.State))
	}
	t, err := conversationTerminal(one)
	if err != nil {
		return err
	}
	if err := daemon.accountIsPeer(e, t.Account); err != nil {
		return err
	}
	duration := o.duration.val
	if o.duration.set && !slices.Contains(f.Durations, duration) {
		return fmt.Errorf("invalid value %q for --for: valid values are %s", duration, strings.Join(f.Durations, ", "))
	}

	renderConversationFacts(e, f)
	pick, denied, err := pickCounterpart(e, in, f)
	switch {
	case err != nil:
		return err
	case denied:
		return commitConversation(ctx, e, t, f, sudoArgv(t, f.ID, "--deny"), "denial", "denied")
	case pick == nil:
		fmt.Fprintln(e.stdout, "Nothing changed.")
		return nil
	}
	if !o.duration.set {
		d, got, err := askDurationFrom(e, in, f.Durations, f.MaxLease, conversationDefault(f))
		switch {
		case err != nil:
			return err
		case got == durationNoAnswer:
			fmt.Fprintln(e.stdout, "Nothing changed.")
			return nil
		case got == durationDenied:
			return commitConversation(ctx, e, t, f, sudoArgv(t, f.ID, "--deny"), "denial", "denied")
		}
		duration = d
	}
	if !durationArg.MatchString(duration) {
		return fmt.Errorf("the daemon offered %q as a duration, which seamlessd approve could not take", duration)
	}
	fmt.Fprintln(e.stdout, "Release: "+printable(f.ReleaseLine)+".")
	release := false
	if !f.NoRelease { // a converse conversation carries none: nothing to ask
		ans, _ := prompt(e, in, "Release what the requester hears into "+printable(f.Requester.Home)+"'s unit? [y/N] ")
		release = strings.EqualFold(ans, "y") || strings.EqualFold(ans, "yes")
	}

	line := strings.Replace(printable(f.Line), "a session working in "+printable(f.Project), partyWords(*pick), 1)
	fmt.Fprintf(e.stdout, "If approved: %s; for %s.\n", line, durationWords(duration, f.MaxLease))
	if release {
		fmt.Fprintln(e.stdout, "With the release: "+printable(f.ReleaseLine)+".")
	}
	answer, _ := prompt(e, in, "Open "+short+"? [y/N/d=deny] ")
	switch strings.ToLower(answer) {
	case "y", "yes":
		tail := []string{f.ID, "--session", pick.Session, "--for", duration, "--digest", f.Digest}
		if release {
			tail = append(tail, "--release")
		}
		return commitConversation(ctx, e, t, f, sudoArgv(t, tail...), "opening", "opened")
	case "d", "deny":
		return commitConversation(ctx, e, t, f, sudoArgv(t, f.ID, "--deny"), "denial", "denied")
	}
	fmt.Fprintln(e.stdout, "Nothing changed.")
	return nil
}

// conversationDefaultDuration is a conversation's default duration when its
// request names none the daemon offers (approval.ConversationDefault).
const conversationDefaultDuration = "2h"

// conversationDefault is the duration an empty answer opens f for: the
// daemon's default for it (what its requester asked, 2h unless it asked
// otherwise; 1h for a converse conversation), as the console's page starts at
// it -- what its requester asked from a daemon that names no default. A fixed
// length max_lease leaves out grants what the cap grants, so it reads as the
// longest one offered, as on the page.
func conversationDefault(f conversationFacts) string {
	ds := offeredDurations(f.Durations, f.MaxLease)
	want := f.Default
	if want == "" {
		want = f.Duration
	}
	if !slices.Contains(f.Durations, want) {
		want = conversationDefaultDuration
	}
	if slices.Contains(ds, want) {
		return want
	}
	if _, err := time.ParseDuration(want); err != nil {
		return ""
	}
	for i := len(ds) - 1; i >= 0; i-- {
		if _, err := time.ParseDuration(ds[i]); err == nil {
			return ds[i]
		}
	}
	return ""
}

// conversationTerminal is how to reach the terminal commit for one, checked
// as terminalOf checks an access request's.
func conversationTerminal(one conversationOne) (terminalApprover, error) {
	f := one.Conversation
	t, err := terminalOf(accessOne{Terminal: one.Terminal, Page: one.Page,
		Request: accessFacts{ID: f.ID, Short: f.Short, Digest: "0"}})
	if err != nil {
		return terminalApprover{}, err
	}
	if !conversationDigest.MatchString(f.Digest) {
		return terminalApprover{}, fmt.Errorf("the daemon sent no usable digest of %s's facts", printable(f.Short))
	}
	for _, c := range f.Candidates {
		if !requestID.MatchString(c.Session) {
			return terminalApprover{}, fmt.Errorf("the daemon named %q as a session's id, which is not an id", c.Session)
		}
	}
	return t, nil
}

// renderConversationFacts shows the owner a conversation request.
func renderConversationFacts(e *env, f conversationFacts) {
	rows := [][2]string{
		{"Conversation", printable(f.Short) + " (" + printable(f.ID) + ")"},
		{"Asked by", partyWords(f.Requester) + ", working in " + printable(orUnknown(f.Requester.Home))},
		{"Into", printable(f.Project) + isolationWords(f.Isolation) + reachWords(f.Reach, f.Project)},
		{"Asked for", durationWords(f.Duration, f.MaxLease)},
		{"Limits", fmt.Sprintf("%d messages, %d bytes in all, %d bytes a text message", f.Limits.MaxMessages,
			f.Limits.MaxBytes, f.Limits.MaxTextBytes)},
		{"Request ends", clockTime(f.ExpiresAt)},
	}
	if f.Requester.Model != "" {
		rows = append(rows, [2]string{"Model", printable(f.Requester.Model)})
	}
	if f.Requester.CWD != "" {
		rows = append(rows, [2]string{"Directory", printable(f.Requester.CWD)})
	}
	for _, line := range alignFacts(rows) {
		fmt.Fprintln(e.stdout, line)
	}
	reason := f.Reason
	if reason == "" {
		reason = "(none given)"
	}
	fmt.Fprintln(e.stdout, "The agent's own words: \""+printable(reason)+"\"")
	fmt.Fprintln(e.stdout, selfReportedNote)
}

// reachWords says how the requester was let to ask, after the project: ""
// for an ordinary conversation.
func reachWords(reach, project string) string {
	if reach != "converse" {
		return ""
	}
	return ", through the account's converse list alone: this conversation, and nothing else of " + printable(project)
}

// isolationWords names a project's isolation in parentheses, "" when unknown.
func isolationWords(iso string) string {
	if iso == "" {
		return ""
	}
	return " (" + printable(iso) + ")"
}

// partyWords names a session for the owner: its name (or id) and, for a
// restricted account's, the account.
func partyWords(p conversationParty) string {
	name := p.Name
	if name == "" {
		name = p.Session
	}
	if p.Account != "" {
		return printable(name) + " (account " + printable(p.Account) + ")"
	}
	return printable(name)
}

// pickCounterpart lists the live sessions working in the project and asks
// which one the conversation is with: a number, the default being the
// requester's suggestion when it is among them; d denies, and no answer
// decides nothing.
func pickCounterpart(e *env, in *bufio.Reader, f conversationFacts) (pick *conversationParty, denied bool, err error) {
	if len(f.Candidates) == 0 {
		fmt.Fprintf(e.stdout, "No live session works in %s now, so there is nobody to open it with.\n", printable(f.Project))
		ans, _ := prompt(e, in, "Deny "+printable(f.Short)+"? [y/N] ")
		return nil, strings.EqualFold(ans, "y") || strings.EqualFold(ans, "yes"), nil
	}
	def := -1
	fmt.Fprintf(e.stdout, "Sessions working in %s:\n", printable(f.Project))
	for i, c := range f.Candidates {
		mark := ""
		if c.Session == f.Suggested {
			def, mark = i, " (the requester's suggestion)"
		}
		fmt.Fprintf(e.stdout, "  %d  %s, started %s%s\n", i+1, partyWords(c), clockTime(c.Started), mark)
	}
	q := fmt.Sprintf("Which session [1-%d; d to deny it]: ", len(f.Candidates))
	if def >= 0 {
		q = fmt.Sprintf("Which session [1-%d; Enter for %d; d to deny it]: ", len(f.Candidates), def+1)
	}
	for {
		ans, ok := prompt(e, in, q)
		switch {
		case !ok:
			return nil, false, nil
		case ans == "" && def >= 0:
			return &f.Candidates[def], false, nil
		case strings.EqualFold(ans, "d"), strings.EqualFold(ans, denyWord):
			return nil, true, nil
		}
		if n, err := strconv.Atoi(ans); err == nil && n >= 1 && n <= len(f.Candidates) {
			return &f.Candidates[n-1], false, nil
		}
		fmt.Fprintf(e.stderr, "answer with a number from 1 to %d, or d to deny it\n", len(f.Candidates))
	}
}

// commitConversation runs the terminal commit argv through sudo -k, as the
// access requests' does.
func commitConversation(ctx context.Context, e *env, t terminalApprover, f conversationFacts, argv []string,
	what, done string) error {
	passwordless, err := warnPasswordless(ctx, e, t)
	if err != nil {
		return err
	}
	if !passwordless {
		fmt.Fprintf(e.stdout, "sudo asks for your Touch ID or password next: it commits the %s as %s.\n", what, t.Account)
	}
	code, err := e.run(ctx, argv, e.stdin, e.stdout, e.stderr)
	if err != nil {
		return fmt.Errorf("run sudo: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("the %s of %s did not complete: nothing was %s (sudo exited with status %d)",
			what, printable(f.Short), done, code)
	}
	return nil
}

// openConversationPage opens one's passkey page in the browser.
func openConversationPage(ctx context.Context, e *env, one conversationOne) error {
	short := printable(one.Conversation.Short)
	if one.Page == "" {
		return fmt.Errorf("%s has no passkey page: this daemon offers no passkey approval, so decide it here: seam approve %s",
			short, short)
	}
	u, err := url.Parse(one.Page)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("the daemon named %q as %s's passkey page, which is not a web address: not opening it", one.Page, short)
	}
	page := u.String()
	if code, err := e.run(ctx, openerArgv(e.platform(), page), nil, io.Discard, io.Discard); err != nil || code != 0 {
		fmt.Fprintf(e.stdout, "Could not open a browser. Open this page to decide %s with a passkey:\n  %s\n", short, page)
		return nil
	}
	fmt.Fprintf(e.stdout, "Opened %s in the browser: decide %s there with a passkey.\n", page, short)
	return nil
}
