package main

// seam access request -- an agent asks the owner for a locked project, or --
// with isolation.requests on -- to read a confidential one.
//
// Under peer_auth a locked project is closed to every owner
// request until the owner approves a lease for the asking agent's process. A
// refused call already files a pending request by itself; this is the explicit
// form, with the agent's own reason attached. The owner decides it with seam
// approve (approve.go) in their own terminal, or on the console's passkey page.
//
// A confidential project's fence works the same way when the daemon offers
// read grants (isolation.requests): the request asks for read-only access to
// that one project for the asking session's own project. --write asks for what
// the agent's home and the project call for: a grant that asks for read and
// write between confidential projects, or a move into the project.
//
// The routes are the console's /console/access family. They are 404 with a JSON
// message when the daemon locks nothing, and that message is the answer the
// caller needs ("no project is locked"), so these requests surface a 404's body
// rather than consoleRequest's bare "not found".

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/config"
)

// maxReasonRunes is the daemon's limit on an access request's reason
// (store.MaxAccessReasonRunes, pinned by a test): refused here before connecting,
// so a reason that cannot be filed never reaches the daemon at all.
const maxReasonRunes = 200

// accessFacts mirrors approval.Facts: everything the owner is shown about one
// request. Every field is the daemon's fact except Reason, which is the agent's
// own words. The keys are pinned against the daemon's struct by a test, since
// this CLI must not import internal/approval (it pulls in SQLite).
type accessFacts struct {
	ID          string          `json:"id"`
	Short       string          `json:"short_id"`
	Project     string          `json:"project"`
	Isolation   string          `json:"isolation"`
	Access      string          `json:"access"`
	Kind        string          `json:"kind"`
	Program     string          `json:"program"`
	Agent       string          `json:"agent,omitempty"`
	PID         int32           `json:"pid"`
	UID         uint32          `json:"uid"`
	Session     string          `json:"session"`
	SessionID   string          `json:"session_id"`
	CWD         string          `json:"cwd"`
	Repo        string          `json:"repo"`
	Model       string          `json:"model"`
	Reason      string          `json:"reason"`
	Warnings    []accessWarning `json:"warnings"`
	RequestedAt time.Time       `json:"requested_at"`
	ExpiresAt   time.Time       `json:"expires_at"`
	Digest      string          `json:"digest"`
	From        string          `json:"from,omitempty"`
	// The grant's and move's facts (isolation.requests): what the request
	// carries, the accesses the owner may choose between with what read and
	// write adds, and whether approving opens a lock too.
	Carry         *accessCarry `json:"carry,omitempty"`
	AccessChoices []string     `json:"access_choices,omitempty"`
	AskedAccess   string       `json:"asked_access,omitempty"`
	ReadWrite     string       `json:"read_write,omitempty"`
	Locked        bool         `json:"locked,omitempty"`
	// Account is the restricted account a tab request asks for (a
	// family-shaped entry's grantable list): only a passkey or seam approve
	// decides it, never the agent's Touch ID dialog.
	Account string `json:"account,omitempty"`
}

// accessCarry mirrors approval.CarryFacts: the home a request leaves or asks
// from ("" for the global scope), every fenced project the conversation holds
// once approved, and every project it may write to once approved.
type accessCarry struct {
	Home    string   `json:"home"`
	Holds   []string `json:"holds"`
	WriteTo []string `json:"write_to"`
}

// accessWarning mirrors approval.Warning.
type accessWarning struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// terminalApprover mirrors console.TerminalApprover: how the terminal path
// reaches its commit -- the daemon's account, its seamlessd, and its config.
type terminalApprover struct {
	Account   string `json:"account"`
	Seamlessd string `json:"seamlessd"`
	Config    string `json:"config"`
}

// accessList is GET /console/access?format=json.
type accessList struct {
	Requests  []accessFacts     `json:"requests"`
	Terminal  *terminalApprover `json:"terminal"`
	Durations []string          `json:"durations"`
	MaxLease  string            `json:"max_lease"`
	// Advisory marks the daemon as the tier without peer_auth (accessOne's
	// Advisory, for the whole list).
	Advisory bool `json:"advisory"`
}

// accessOne is GET /console/access/{id}?format=json.
type accessOne struct {
	Request   accessFacts       `json:"request"`
	Status    string            `json:"status"`
	Page      string            `json:"page"`
	Terminal  *terminalApprover `json:"terminal"`
	Durations []string          `json:"durations"`
	MaxLease  string            `json:"max_lease"`
	// Advisory marks a read grant request on a daemon without peer_auth:
	// seam approve commits it over the console with the bearer key, and any
	// process holding the key could.
	Advisory bool `json:"advisory"`
}

// accessFiled is POST /console/access/request's answer. Filed and Reason
// mirror the access_request tool's answer: Filed is absent from a daemon that
// predates them, which is why it is a pointer; Reason is added, kept or none
// (approval.ReasonAdded and friends, pinned by a test).
type accessFiled struct {
	ID      string `json:"id"`
	Short   string `json:"short_id"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	From    string `json:"from"`
	Filed   *bool  `json:"filed"`
	Reason  string `json:"reason"`
	Page    string `json:"page"`
	// Access is write for a grant that asks for read and write (--write).
	Access string `json:"access"`
}

// The Reason values of accessFiled the answer says something about; "none"
// says nothing.
const (
	reasonAdded = "added"
	reasonKept  = "kept"
)

// The kinds of a fenced project's requests (store.AccessKindGrant and
// store.AccessKindMove), and a grant's read-and-write access
// (store.GrantAccessWrite).
const (
	kindGrant   = "grant"
	kindMove    = "move"
	accessWrite = "write"
)

// The paths of the access routes.
const (
	accessListPath    = "/console/access?format=json"
	accessRequestPath = "/console/access/request?format=json"
)

func accessOnePath(ref string) string {
	return "/console/access/" + url.PathEscape(ref) + "?format=json"
}

func accessWithdrawPath(ref string) string {
	return "/console/access/" + url.PathEscape(ref) + "/withdraw?format=json"
}

// accessCall performs one access-route request and returns the body of a 200.
//
// It sends the header set every MCP request of this CLI sends (mcpHeaders): the
// bearer key, this machine's name and the agent process that launched seam. The
// request route needs the last two -- they are how the daemon finds the asking
// agent's session -- and consoleRequest sends neither. form, when non-nil, is the
// URL-encoded body the console's POST routes read.
//
// Any status but 200 is an error carrying the handler's JSON message, 404
// included: "no project is locked" and "no such access request" are the answer,
// where consoleRequest would report a bare "not found".
func accessCall(cfg config.Config, method, path string, form url.Values) ([]byte, error) {
	return accessCallVia(nil, cfg, method, path, form)
}

// accessCallVia is accessCall through client: a verifiedDaemon's, whose every
// connection the kernel has named. A nil client is cfg's own, which checks
// nothing about who answers.
func accessCallVia(client *http.Client, cfg config.Config, method, path string, form url.Values) ([]byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, cfg.ServerURL()+path, body)
	if err != nil {
		return nil, err
	}
	for k, v := range mcpHeaders(cfg) {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if client == nil {
		if client, err = cfg.HTTPClient(consoleTimeout); err != nil {
			return nil, err
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("console unreachable at %s: %w", cfg.DaemonAddress(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(consoleError(resp))
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("unreadable console response from %s: %w", path, err)
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("unreadable console response from %s: not JSON", path)
	}
	return b, nil
}

// accessGet fetches an access route and decodes it into v.
func accessGet(cfg config.Config, path string, v any) error {
	return accessGetVia(nil, cfg, path, v)
}

// accessGetVia is accessGet through client (accessCallVia).
func accessGetVia(client *http.Client, cfg config.Config, path string, v any) error {
	b, err := accessCallVia(client, cfg, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	return decodeConsole(path, b, v)
}

// --- access request ---

var accessRequestCmd = spec("access request", groupAccess,
	"ask the owner for a locked project (from the agent's own shell)",
	exactly(1, "project"), bindAccessRequest, runAccessRequest).withLong(
	`Files an access request for a locked project, naming the
agent that runs this command: run it from the agent's own shell, where seam
names the agent that started it. A refused call files one by itself; this is
the explicit form, with a reason the owner sees labeled as the agent's words
(at most 200 characters).

On a daemon that offers read grants (isolation.requests), a confidential or
sealed project can be asked for the same way, as its fence's refusal asks: from
a confidential project a read-only grant, from an open project or for a sealed
one a move into the project for good. --write asks to change
the project too: from a confidential project it asks for a read-and-write
grant (the owner may still approve it read-only); from an open project, or
for a sealed one, it asks to move the conversation into the project for good,
after which it can no longer write where it works now.

Asking again while a request is pending answers with that request and says
what became of this call's reason. The owner decides it with seam approve
<short id> in a terminal of their own (not ! in an agent's session: it needs a
real terminal), or on the console's passkey page when the daemon names one.`)

type accessRequestOpts struct {
	reason *string
	write  *bool
	asJSON *bool
}

func bindAccessRequest(fs *flag.FlagSet) *accessRequestOpts {
	return &accessRequestOpts{
		reason: fs.String("reason", "", "why it needs the project, in the agent's own `TEXT` (at most 200 characters)"),
		write: fs.Bool("write", false, "ask to change the project too: a read-and-write grant between confidential "+
			"projects, else a move into it (read grants on)"),
		asJSON: jsonFlag(fs, jsonUsage),
	}
}

func runAccessRequest(_ context.Context, e *env, o *accessRequestOpts, pos []string) error {
	reason := strings.TrimSpace(*o.reason)
	if n := utf8.RuneCountInString(reason); n > maxReasonRunes {
		return fmt.Errorf("the reason is limited to %d characters (this one has %d)", maxReasonRunes, n)
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	form := url.Values{"project": {pos[0]}}
	if reason != "" {
		form.Set("reason", reason)
	}
	if *o.write {
		form.Set("write", "true")
	}
	b, err := accessCall(cfg, http.MethodPost, accessRequestPath, form)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, b)
	}
	var got accessFiled
	if err := json.NewDecoder(bytes.NewReader(b)).Decode(&got); err != nil {
		return fmt.Errorf("unreadable console response from %s: %w", accessRequestPath, err)
	}
	short := printable(got.Short)
	waiting := got.Filed != nil && !*got.Filed
	switch {
	case got.Kind == kindMove && waiting:
		fmt.Fprintf(e.stdout, "A move into %s (%s) was already waiting. The owner approves it with: seam approve %s\n",
			printable(got.Project), short, short)
	case got.Kind == kindMove:
		fmt.Fprintf(e.stdout, "Requested a move into %s from %s (%s). The owner approves it with: seam approve %s\n",
			printable(got.Project), homeWords(got.From), short, short)
		fmt.Fprintf(e.stdout, "Record what belongs in %s now: once the move is approved, this agent cannot write there.\n",
			homeWords(got.From))
	case got.Kind == kindGrant && got.Access == accessWrite && waiting:
		fmt.Fprintf(e.stdout, "Read and write access to %s for %s (%s) was already waiting. The owner approves it with: seam approve %s\n",
			printable(got.Project), printable(got.From), short, short)
	case got.Kind == kindGrant && got.Access == accessWrite:
		fmt.Fprintf(e.stdout, "Requested read and write access to %s for %s (%s; the owner may approve it read-only). "+
			"The owner approves it with: seam approve %s\n", printable(got.Project), printable(got.From), short, short)
	case got.Kind == kindGrant && waiting:
		fmt.Fprintf(e.stdout, "Read access to %s for %s (%s, read-only) was already waiting. The owner approves it with: seam approve %s\n",
			printable(got.Project), printable(got.From), short, short)
	case got.Kind == kindGrant:
		fmt.Fprintf(e.stdout, "Requested read access to %s for %s (%s, read-only). The owner approves it with: seam approve %s\n",
			printable(got.Project), printable(got.From), short, short)
	case waiting:
		fmt.Fprintf(e.stdout, "%s for %s (%s) was already waiting. The owner approves it with: seam approve %s\n",
			short, printable(got.Project), printable(got.Kind), short)
	default:
		fmt.Fprintf(e.stdout, "Requested %s for %s (%s). The owner approves it with: seam approve %s\n",
			short, printable(got.Project), printable(got.Kind), short)
	}
	switch got.Reason {
	case reasonAdded:
		fmt.Fprintln(e.stdout, "Your reason was added to it.")
	case reasonKept:
		fmt.Fprintln(e.stdout, "It already had a reason, so yours was not used.")
	}
	if got.Page != "" {
		fmt.Fprintf(e.stdout, "or with a passkey: %s\n", printable(got.Page))
	}
	return nil
}

// --- access withdraw ---

var accessWithdrawCmd = spec("access withdraw", groupAccess,
	"take back a request this agent filed, before the owner decides (from the agent's own shell)",
	exactly(1, "id"), bindAccessWithdraw, runAccessWithdraw).withLong(
	`Withdraws an access request the agent that runs this command
filed, while it still waits for the owner: run it from the agent's own shell,
as seam access request is. <id> is the request's id or short id (R-7F3K). A
call refused at a locked project or a fence files a request by itself, and
the refusal names it: when the agent did not mean to ask, this takes it out
of the owner's queue, recorded as withdrawn.

Only the agent that filed a request withdraws it. One the owner decided, one
that expired and another agent's are refused. A later call refused at the
same project files a new request.`)

type accessWithdrawOpts struct{ asJSON *bool }

func bindAccessWithdraw(fs *flag.FlagSet) *accessWithdrawOpts {
	return &accessWithdrawOpts{asJSON: jsonFlag(fs, jsonUsage)}
}

func runAccessWithdraw(_ context.Context, e *env, o *accessWithdrawOpts, pos []string) error {
	ref := strings.TrimSpace(pos[0])
	if ref == "" {
		return errors.New("name the request to withdraw: its id or short id (R-7F3K)")
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	path := accessWithdrawPath(ref)
	b, err := accessCall(cfg, http.MethodPost, path, url.Values{})
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, b)
	}
	var got accessFiled
	if err := json.Unmarshal(b, &got); err != nil {
		return fmt.Errorf("unreadable console response from %s: %w", path, err)
	}
	fmt.Fprintf(e.stdout, "Withdrew %s for %s: the owner is no longer asked.\n", printable(got.Short), printable(got.Project))
	return nil
}

// homeWords names a home for the owner: its slug, or the global scope.
func homeWords(home string) string {
	if home == "" {
		return "the global scope"
	}
	return printable(home)
}
