package harvest

// The mid-session usage push (the Diary's, peer_auth): a live Claude Code
// session's usage ledger rows, while the daemon may not read the transcript
// itself. A Claude Code session reports its usage at SessionEnd, and sessions
// stay open for hours or days, so while the Diary is on the daemon keeps the
// ledger current from UserPromptSubmit, the hook Claude Code fires on every
// prompt, and Stop, the one it fires at every turn's end (internal/hooks
// usage_live.go).
//
// The daemon decides when: only while the Diary is on, for the caller's own
// conversation, at most once per the daemon's own throttle. It may ask at a
// prompt, at a turn's end, and at the hooks that fire inside a long turn: a
// subagent's start or stop, and an edit's usage nudge (`seam hook` sends one
// at most once per UsageNudgeInterval for a session; see UsageLiveHeader). Where it may read
// the transcript it does so itself, after answering. On the peer_auth socket
// its answer carries UsageWantedHeader instead, and `seam hook` -- the
// owner's account, beside the agent -- hands the read to a detached
// `seam hook-usage`, which reads the transcript the hook's payload named
// with ClaudeHarvest and posts the rows to UsageEndpoint: a hook-shaped body
// naming the agent client's session_id, the push under Field (Version, Tokens,
// Usage and Run, validated as a SessionEnd push is). The answer is a
// UsagePushAnswer. Only an answer that asked carries the header, so the
// client needs no probe, and the hook's own answer waits for none of it.
//
// The format is additive, like the push's.

import "time"

// UsageWantedHeader is the response header a daemon sets on a hook's answer
// (a prompt's, a turn end's, a subagent's, a nudge's) that asks for the
// session's usage (see the file header). Its value is UsageWanted; a client
// reads any other value as no ask.
const UsageWantedHeader = "X-Seamless-Usage-Wanted"

// UsageWanted is UsageWantedHeader's value.
const UsageWanted = "1"

// UsageEndpoint is the route the mid-session usage push posts to.
const UsageEndpoint = "/api/hooks/usage"

// The edit's usage nudge. Claude Code fires PostToolUse on every Write, Edit
// and MultiEdit, and `seam hook` sends none of them on unless it is a plan
// capture -- except, at most once per UsageNudgeInterval for a session, a
// nudge: a post-tool-use body holding only the session_id, transcript_path
// and hook_event_name (no tool name, no file), which asks the daemon for
// nothing but the conversation's usage. So a turn that runs for hours keeps
// its ledger current without a prompt. The client keeps the interval itself,
// one marker file a session, and a nudge's answer that carries
// UsageLiveHeader set to UsageLiveOff -- the daemon will not keep this
// conversation's usage current: the Diary is off, the session is not the
// caller's, or nothing can read it -- holds the session's next nudge back for
// UsageNudgeOffInterval instead.
const (
	// UsageNudgeInterval is how often a session's edits may nudge: the
	// daemon's own throttle (usageLiveInterval), so a nudge it throttles is
	// rare.
	UsageNudgeInterval = 3 * time.Minute
	// UsageNudgeOffInterval is how long a session's edits wait after an
	// answer said UsageLiveOff.
	UsageNudgeOffInterval = time.Hour
	// UsageLiveHeader is the response header on a nudge's answer that says
	// the daemon will not keep the conversation's usage current; its value is
	// UsageLiveOff, and a client reads any other as no word.
	UsageLiveHeader = "X-Seamless-Usage-Live"
	// UsageLiveOff is UsageLiveHeader's value.
	UsageLiveOff = "off"
)

// UsagePushTimeout bounds one mid-session usage push: the detached sender
// reads the transcript and sends the rows within it, and gives up at it. The
// daemon keeps its ask open for at least as long.
const UsagePushTimeout = time.Minute

// The words a UsagePushAnswer's Result takes.
const (
	// UsageWritten: the conversation's ledger now holds the rows pushed.
	UsageWritten = "written"
	// UsageUnchanged: the ledger already held exactly those rows.
	UsageUnchanged = "unchanged"
	// UsageBehind: the rows count fewer messages than the ledger holds -- a
	// later harvest landed first -- so nothing is written.
	UsageBehind = "behind"
)

// UsagePushAnswer is the daemon's answer to a mid-session usage push.
type UsagePushAnswer struct {
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}
