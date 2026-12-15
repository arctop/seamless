package main

// seam board conversations -- the owner's terminal list of the board
// conversations across a fence (plan dispatcher-hub): what the console's
// Board screen lists, read from the console's JSON
// (GET /console/board/conversations) through the daemon the kernel names, as
// seam approve reads. It decides nothing: seam approve C-XXXX does. The same
// list feeds seam approve --watch's conversation requests.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
)

var boardConversationsCmd = spec("board conversations", groupBoard,
	"list the board conversations across a fence, as the console's Board screen does (the owner's)",
	noArgs(), bindBoardConversations, runBoardConversations).withLong(`Lists the board conversations across a fence that agents asked the owner
for (board_conversation), as the console's Board screen lists them: the
waiting and open ones first, then newest first, at most 50. Each line gives
the short id, the state (requested, open, ended, denied or lapsed), the
project it was asked into, the requesting session with its account and home,
the session picked there with its account, when it was asked or opened and
until when it waits, lasts or lasted, how it ended, and the messages and
bytes it carried; released marks one whose requester may write what it heard
into its own home's unit. --state keeps one state, judged now (a request past
its deadline is lapsed), across every conversation the daemon keeps. --json
prints the daemon's answer as-is.

It reads the console through the daemon the kernel names, as seam approve
does, and changes nothing: seam approve C-XXXX decides a request, and the
console's page for it closes an open one. Any process gets the answer the
console would give it. It needs peer_auth, under which conversations exist,
and the message board switched on.`)

// conversationStates are the states a board conversation reads as
// (store.BoardConversationStates).
var conversationStates = []string{"requested", "open", "ended", "denied", "lapsed"}

type boardConversationsOpts struct {
	state  *string
	asJSON *bool
}

func bindBoardConversations(fs *flag.FlagSet) *boardConversationsOpts {
	return &boardConversationsOpts{
		state:  fs.String("state", "", "only the conversations in `STATE`: "+strings.Join(conversationStates, ", ")),
		asJSON: jsonFlag(fs, jsonUsage),
	}
}

// listedConversation is one board conversation as the Board screen lists it
// (console bdFence).
type listedConversation struct {
	ID                 string    `json:"id"`
	Short              string    `json:"short_id"`
	State              string    `json:"state"`
	Project            string    `json:"project"`
	Requester          string    `json:"requester"`
	RequesterAccount   string    `json:"requester_account"`
	RequesterHome      string    `json:"requester_home"`
	Counterpart        string    `json:"counterpart"`
	CounterpartAccount string    `json:"counterpart_account"`
	At                 time.Time `json:"at"`
	Until              time.Time `json:"until"`
	EndReason          string    `json:"end_reason"`
	Messages           int       `json:"messages"`
	Bytes              int       `json:"bytes"`
	Release            bool      `json:"release"`
}

// listedConversations is GET /console/board/conversations?format=json.
type listedConversations struct {
	Conversations []listedConversation `json:"conversations"`
}

// conversationsPath is the list route for conversations in state ("" for
// any).
func conversationsPath(state string) string {
	q := url.Values{"format": {"json"}}
	if state != "" {
		q.Set("state", state)
	}
	return "/console/board/conversations?" + q.Encode()
}

func runBoardConversations(ctx context.Context, e *env, o *boardConversationsOpts, _ []string) error {
	state := strings.TrimSpace(*o.state)
	if state != "" && !slices.Contains(conversationStates, state) {
		return fmt.Errorf("invalid value %q for --state: valid values are %s", state, strings.Join(conversationStates, ", "))
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	client, err := readOnlyClient(ctx, e, cfg)
	if err != nil {
		return err
	}
	raw, err := accessCallVia(client, cfg, http.MethodGet, conversationsPath(state), nil)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, raw)
	}
	var list listedConversations
	if err := decodeConsole(conversationsPath(state), raw, &list); err != nil {
		return err
	}
	if len(list.Conversations) == 0 {
		if state != "" {
			fmt.Fprintf(e.stdout, "No board conversation is %s.\n", state)
			return nil
		}
		fmt.Fprintln(e.stdout, "No board conversations.")
		return nil
	}
	now := e.clock()
	for _, c := range list.Conversations {
		renderListedConversation(e.stdout, c, now)
	}
	return nil
}

// readOnlyClient is the client a read that builds no sudo command line goes
// through: the verified daemon's, as seam approve checks it, or cfg's own
// for a TCP server_url, which nothing can verify (seam approve --watch reads
// the same way). A failed check on a socket refuses the read: a planted
// socket could forge what it lists.
func readOnlyClient(ctx context.Context, e *env, cfg config.Config) (*http.Client, error) {
	daemon, err := verifyDaemon(ctx, e, cfg)
	switch {
	case errors.Is(err, errServerNotSocket):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return daemon.client, nil
}

// renderListedConversation prints one conversation in two lines: what it is
// and between whom, then when and how much. Every value is the daemon's and
// printed escaped.
func renderListedConversation(w io.Writer, c listedConversation, now time.Time) {
	fmt.Fprintf(w, "%-8s %-9s %s\n", printable(c.Short), printable(c.State), printable(c.Project))
	from := printable(c.Requester)
	if from == "" {
		from = "a session"
	}
	fmt.Fprintf(w, "  from %s (%s, home %s)", from, accountWords(c.RequesterAccount), printable(c.RequesterHome))
	if c.Counterpart != "" {
		fmt.Fprintf(w, " with %s (%s)", printable(c.Counterpart), accountWords(c.CounterpartAccount))
	}
	fmt.Fprintln(w)
	line := conversationWhen(c, now)
	if c.Messages > 0 || c.State == conversationOpen || c.State == "ended" {
		line += fmt.Sprintf("; %d message%s, %d byte%s", c.Messages, bdPlural(c.Messages), c.Bytes, bdPlural(c.Bytes))
	}
	if c.Release {
		line += "; released"
	}
	fmt.Fprintln(w, "  "+line)
}

// conversationOpen is the state of an open conversation.
const conversationOpen = "open"

// accountWords names a party's account: a restricted account by name, ""
// the owner's own.
func accountWords(account string) string {
	if account == "" {
		return "your account"
	}
	return "account " + printable(account)
}

// conversationWhen says when c was asked or opened and until when it waits,
// lasts or lasted, by its state.
func conversationWhen(c listedConversation, now time.Time) string {
	at, until := whenWords(c.At, now), whenWords(c.Until, now)
	reason := ""
	if c.EndReason != "" {
		reason = " (" + printable(c.EndReason) + ")"
	}
	switch c.State {
	case conversationRequested:
		return "asked " + at + ", waits until " + until
	case conversationOpen:
		return "open since " + at + ", until " + until
	case "ended":
		return "opened " + at + ", ended " + until + reason
	case "denied":
		return "asked " + at + ", denied " + until
	case "lapsed":
		return "asked " + at + ", lapsed " + until + " without a decision"
	default:
		return printable(c.State) + " " + at + ", until " + until + reason
	}
}

// whenWords is a time as the owner's wall clock: the time alone today, the
// date as well on any other day.
func whenWords(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	l, n := t.Local(), now.Local()
	if l.Year() == n.Year() && l.YearDay() == n.YearDay() {
		return l.Format("15:04")
	}
	return l.Format("2006-01-02 15:04")
}

// --- seam approve --watch ---

// conversationRequestLine is a conversation request as --watch prints it,
// in the columns an access request's line has (requestLine).
func conversationRequestLine(c listedConversation) string {
	from := printable(c.Requester)
	if from == "" {
		from = "a session"
	}
	return fmt.Sprintf("%-8s %-24s %-24s %-12s waits until %s",
		printable(c.Short), printable(c.Project), from, "conversation", clockTime(c.Until))
}

// announceConversation prints one new conversation request and raises a
// notification for it. Its reason, the agent's own words, is never shown.
func announceConversation(ctx context.Context, e *env, c listedConversation) {
	fmt.Fprintln(e.stdout, conversationRequestLine(c))
	fmt.Fprintf(e.stdout, "  %s, working in %s, asks to talk with a session there; decide it with: seam approve %s\n",
		conversationAsker(c), printable(c.RequesterHome), printable(c.Short))
	msg := conversationAsker(c) + " asks to talk into " + safeToken(c.Project) + ": seam approve " + safeToken(c.Short)
	notifyWith(ctx, e, conversationNotifyScript, msg)
}

// conversationAsker names who asks in a conversation request's notice: an
// agent of a restricted account, by its account's name kept to the
// characters an account is made of, or an agent of the owner's own.
func conversationAsker(c listedConversation) string {
	if account := safeToken(c.RequesterAccount); account != "" {
		return "An agent of " + account
	}
	return "An agent of your account"
}

// conversationNotifyScript is notifyScript for a conversation request.
var conversationNotifyScript = []string{"-e", "on run argv", "-e",
	`display notification (item 1 of argv) with title "Seamless conversation request"`, "-e", "end run"}
