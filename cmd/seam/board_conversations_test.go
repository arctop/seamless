package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// seam board conversations: the owner's terminal list of the board
// conversations across a fence, as the console's Board screen lists them,
// read through the daemon the kernel names; and seam approve --watch's
// announcement of a conversation request. Generic names only.

const (
	lcWaiting = "01M9VCONVERSATION00000WAIT"
	lcOpen    = "01M9VCONVERSATION00000OPEN"
	lcEnded   = "01M9VCONVERSATION0000ENDED"
)

func lcWaitingOne() listedConversation {
	return listedConversation{ID: lcWaiting, Short: "C-WAIT", State: "requested", Project: "example-co-vault",
		Requester: "_example_hub:cc/hub-a", RequesterAccount: "_example_hub", RequesterHome: "example-co-app",
		At: fixedNow.Add(-2 * time.Minute), Until: fixedNow.Add(13 * time.Minute)}
}

func bcListJSON(t *testing.T, cs ...listedConversation) string {
	t.Helper()
	if cs == nil {
		cs = []listedConversation{}
	}
	return mustJSON(t, listedConversations{Conversations: cs})
}

func lcFixture(t *testing.T) string {
	t.Helper()
	open := listedConversation{ID: lcOpen, Short: "C-OPEN", State: "open", Project: "example-co-safe",
		Requester: "cc/app-b", RequesterHome: "example-co-app", Counterpart: "cc/safe-a",
		At: fixedNow.Add(-time.Hour), Until: fixedNow.Add(time.Hour), Messages: 3, Bytes: 812, Release: true}
	ended := listedConversation{ID: lcEnded, Short: "C-DONE", State: "ended", Project: "example-co-safe\x1b[31m",
		Requester: "cc/app-c", RequesterHome: "example-co-app", Counterpart: "_example_hub:cc/hub-z",
		CounterpartAccount: "_example_hub", At: fixedNow.Add(-50 * time.Hour), Until: fixedNow.Add(-49 * time.Hour),
		EndReason: "owner", Messages: 1, Bytes: 40}
	return bcListJSON(t, lcWaitingOne(), open, ended)
}

func runBoardConversationsRig(rig *approveRig, argv ...string) int {
	return dispatch(context.Background(), rig.e, append([]string{"board", "conversations"}, argv...))
}

func TestBoardConversations_ListsWhatTheBoardScreenLists(t *testing.T) {
	rig := newApproveRig(t, routes(t, map[string]string{"GET /console/board/conversations": lcFixture(t)}), "")
	require.Equal(t, 0, runBoardConversationsRig(rig), rig.errb.String())
	out := rig.out.String()
	day := func(d time.Duration) string { return whenWords(fixedNow.Add(d), fixedNow) }
	require.Equal(t, ""+
		"C-WAIT   requested example-co-vault\n"+
		"  from _example_hub:cc/hub-a (account _example_hub, home example-co-app)\n"+
		"  asked "+day(-2*time.Minute)+", waits until "+day(13*time.Minute)+"\n"+
		"C-OPEN   open      example-co-safe\n"+
		"  from cc/app-b (your account, home example-co-app) with cc/safe-a (your account)\n"+
		"  open since "+day(-time.Hour)+", until "+day(time.Hour)+"; 3 messages, 812 bytes; released\n"+
		"C-DONE   ended     example-co-safe\\x1b[31m\n"+
		"  from cc/app-c (your account, home example-co-app) with _example_hub:cc/hub-z (account _example_hub)\n"+
		"  opened "+day(-50*time.Hour)+", ended "+day(-49*time.Hour)+" (owner); 1 message, 40 bytes\n", out)
	require.Contains(t, day(-50*time.Hour), "-", "another day carries its date")

	reqs := rig.ac.requests()
	require.Len(t, reqs, 1)
	require.Equal(t, "/console/board/conversations?format=json", reqs[0].uri)
	require.Equal(t, http.MethodGet, reqs[0].method)
	require.Empty(t, rig.runner.recorded(), "nothing runs")
}

func TestBoardConversations_StateJSONAndEmpty(t *testing.T) {
	// --state is the server's filter, judged there.
	rig := newApproveRig(t, routes(t, map[string]string{"GET /console/board/conversations": bcListJSON(t)}), "")
	require.Equal(t, 0, runBoardConversationsRig(rig, "--state", "open"), rig.errb.String())
	require.Equal(t, "No board conversation is open.\n", rig.out.String())
	require.Equal(t, "/console/board/conversations?format=json&state=open", rig.ac.requests()[0].uri)

	rig = newApproveRig(t, routes(t, map[string]string{"GET /console/board/conversations": bcListJSON(t)}), "")
	require.Equal(t, 0, runBoardConversationsRig(rig), rig.errb.String())
	require.Equal(t, "No board conversations.\n", rig.out.String())

	// --json prints the daemon's answer as-is.
	body := lcFixture(t)
	rig = newApproveRig(t, routes(t, map[string]string{"GET /console/board/conversations": body}), "")
	require.Equal(t, 0, runBoardConversationsRig(rig, "--json"), rig.errb.String())
	require.Equal(t, strings.TrimSuffix(body, "\n")+"\n", rig.out.String())

	// A state that is none is refused before anything is asked.
	rig = newApproveRig(t, routes(t, nil), "")
	require.Equal(t, 1, runBoardConversationsRig(rig, "--state", "waiting"))
	require.Contains(t, rig.errb.String(), `invalid value "waiting" for --state: valid values are requested, open, ended, denied, lapsed`)
	require.Empty(t, rig.ac.requests())

	// The daemon's refusal is the answer: no peer_auth, the board off.
	rig = newApproveRig(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"board conversations need peer_auth"}`))
	}, "")
	require.Equal(t, 1, runBoardConversationsRig(rig))
	require.Contains(t, rig.errb.String(), "board conversations need peer_auth")
}

// Who answers is checked before anything it lists is read, as seam approve
// checks it: root, or the caller's own uid, is refused with nothing asked.
func TestBoardConversations_RefusesADaemonItCannotTrust(t *testing.T) {
	rig := newApproveRig(t, routes(t, map[string]string{"GET /console/board/conversations": lcFixture(t)}), "")
	rig.e.dialDaemon = fakeDaemonPeer(0)
	require.Equal(t, 1, runBoardConversationsRig(rig))
	require.Contains(t, rig.errb.String(), "refusing to trust the daemon")
	require.Contains(t, rig.errb.String(), "root (uid 0)")
	require.Empty(t, rig.out.String())
	require.Empty(t, rig.ac.requests())
}

// It is a read, so it takes no terminal: an agent's process gets the answer
// the console gives it.
func TestBoardConversations_NeedsNoTerminal(t *testing.T) {
	rig := newApproveRig(t, routes(t, map[string]string{"GET /console/board/conversations": bcListJSON(t, lcWaitingOne())}), "")
	rig.e.terminal = func() bool { return false }
	require.Equal(t, 0, runBoardConversationsRig(rig), rig.errb.String())
	require.Contains(t, rig.out.String(), "C-WAIT   requested example-co-vault\n")
}

// --watch announces a board conversation request once, with its own
// notification, beside the access requests, and never the agent's words.
func TestApprove_WatchAnnouncesConversationRequests(t *testing.T) {
	a := factsOf(reqA, "R-7F3K", "example-finance")
	waiting := lcWaitingOne()
	var convPolls atomic.Int32
	rig := newApproveRig(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/console/access":
			_, _ = w.Write([]byte(listJSON(t, a)))
		case "/console/board/conversations":
			require.Equal(t, "requested", r.URL.Query().Get("state"))
			if convPolls.Add(1) == 1 {
				_, _ = w.Write([]byte(bcListJSON(t)))
				return
			}
			_, _ = w.Write([]byte(bcListJSON(t, waiting)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}, "")
	tick := make(chan time.Time)
	rig.e.tick = func(time.Duration) (<-chan time.Time, func()) { return tick, func() {} }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- dispatch(ctx, rig.e, []string{"approve", "--watch"}) }()
	tick <- time.Time{}
	tick <- time.Time{}
	tick <- time.Time{}
	cancel()
	require.Equal(t, 0, <-done)

	out := rig.out.String()
	require.True(t, strings.HasPrefix(out,
		"Watching for access requests and board conversation requests every 3s (Ctrl-C to stop).\n"), out)
	require.Equal(t, 1, strings.Count(out, "C-WAIT   example-co-vault"), out)
	require.Contains(t, out, "C-WAIT   example-co-vault         _example_hub:cc/hub-a    conversation waits until "+
		clockTime(waiting.Until)+"\n")
	require.Contains(t, out, "  An agent of _example_hub, working in example-co-app, asks to talk with a session there; "+
		"decide it with: seam approve C-WAIT\n")

	script := []string{"osascript", "-e", "on run argv", "-e",
		`display notification (item 1 of argv) with title "Seamless conversation request"`, "-e", "end run"}
	calls := rig.runner.recorded()
	require.Len(t, calls, 2, "the access request once, the conversation request once")
	require.Equal(t, append(slices.Clone(script), "An agent of _example_hub asks to talk into example-co-vault: seam approve C-WAIT"),
		calls[1])
}

// A daemon that lists no conversations (no peer_auth, the board off, an
// older release) leaves them unwatched, says so once, and the watch goes on.
func TestApprove_WatchWithoutConversationsSaysSo(t *testing.T) {
	a := factsOf(reqA, "R-7F3K", "example-finance")
	rig := newApproveRig(t, routes(t, map[string]string{"GET /console/access": listJSON(t, a)}), "")
	require.Equal(t, 0, watchOnePoll(t, rig))
	out := rig.out.String()
	require.True(t, strings.HasPrefix(out, "Watching for access requests every 3s (Ctrl-C to stop); not for board "+
		"conversation requests: no such access request.\n"), out)
	require.Contains(t, out, "R-7F3K   example-finance")
	require.Empty(t, rig.errb.String())
}
