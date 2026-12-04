package hooks

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/harvest"
	"github.com/arctop/seamless/internal/store"
)

// The hooks that fire inside a turn keep a live conversation's usage current
// too (usage_live.go's askLiveUsageDuring): a subagent's start and stop, and
// an edit's usage nudge.

// ledgerTurnSubagent is a subagent hook's body in conversation id, naming its
// main transcript as Claude Code does.
func ledgerTurnSubagent(id, transcript string) map[string]any {
	return map[string]any{"session_id": id, "transcript_path": transcript, "agent_id": "a1", "agent_type": "Explore",
		"cwd": "/work/demo", "agent_transcript_path": transcript + ".missing"}
}

// ledgerTurnNudge is an edit's usage nudge, as `seam hook` sends it: the
// session, its transcript, the event, and no tool.
func ledgerTurnNudge(id, transcript string) map[string]any {
	return map[string]any{"session_id": id, "transcript_path": transcript, "hook_event_name": "PostToolUse"}
}

// backdate moves conversation id's ambient row's last activity back, so a
// test can tell whether a hook moved it.
func (e *ledgerLiveEnv) backdate(id string) time.Time {
	e.t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	sess := requireAmbientSession(e.t, e.db, ClientClaudeCode, id)
	_, err := e.db.Exec(`UPDATE sessions SET updated_at = ? WHERE id = ?`, core.FormatTime(at), sess.ID)
	require.NoError(e.t, err)
	return requireAmbientSession(e.t, e.db, ClientClaudeCode, id).UpdatedAt
}

// With peer_auth off, a subagent's start and stop read the conversation's
// usage as a prompt does, on the same throttle: a long turn's ledger stays
// current with no prompt at all, run time beside it.
func TestTurnUsage_SubagentHooksKeepTheLedgerCurrent(t *testing.T) {
	e := newLedgerLiveEnv(t, true)
	path := writeTranscript(t, ledgerLiveTurn1)
	e.start("turn-sub-1", path)

	resp, _ := e.hook("subagent-start", "", ledgerTurnSubagent("turn-sub-1", path))
	e.h.Wait()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Empty(t, resp.Header.Get(harvest.UsageWantedHeader), "the daemon reads it itself")
	require.Equal(t, ledgerLiveRows(t, path), e.ledger("turn-sub-1"), "a subagent's start read it")
	sess := requireAmbientSession(t, e.db, ClientClaudeCode, "turn-sub-1")
	run, err := store.SessionRun(context.Background(), e.db, sess.ID)
	require.NoError(t, err)
	require.NotEmpty(t, run, "the run time came with it")

	ledgerLiveAppend(t, path, ledgerLiveTurn2)
	e.hook("subagent-stop", "", ledgerTurnSubagent("turn-sub-1", path))
	e.h.Wait()
	require.Len(t, e.ledger("turn-sub-1"), 1, "within the interval: not read again")

	e.advance(usageLiveInterval)
	e.hook("subagent-stop", "", ledgerTurnSubagent("turn-sub-1", path))
	e.h.Wait()
	require.Equal(t, ledgerLiveRows(t, path), e.ledger("turn-sub-1"), "the interval passed: a subagent's stop read it")

	// The Diary off: a subagent's hooks read nothing and keep no state.
	off := newLedgerLiveEnv(t, false)
	other := writeTranscript(t, ledgerLiveTurn1)
	off.start("turn-sub-2", other)
	off.hook("subagent-start", "", ledgerTurnSubagent("turn-sub-2", other))
	off.hook("subagent-stop", "", ledgerTurnSubagent("turn-sub-2", other))
	off.h.Wait()
	require.Empty(t, off.ledger("turn-sub-2"))
	require.Zero(t, off.h.live.asked())
}

// An edit's nudge asks for the usage and does nothing else: no heartbeat, no
// capture. Its answer says off where the daemon keeps none of the
// conversation's usage current -- the Diary off, no session -- and says
// nothing where it does, throttled or not.
func TestTurnUsage_TheNudge(t *testing.T) {
	e := newLedgerLiveEnv(t, true)
	path := writeTranscript(t, ledgerLiveTurn1)
	e.start("turn-nudge-1", path)

	resp, body := e.hook("post-tool-use", "", ledgerTurnNudge("turn-nudge-1", path))
	e.h.Wait()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.JSONEq(t, `{"continue":true,"suppressOutput":true}`, string(body), "a bare ack")
	require.Empty(t, resp.Header.Get(harvest.UsageLiveHeader))
	require.Equal(t, ledgerLiveRows(t, path), e.ledger("turn-nudge-1"), "the nudge read it")

	was := e.backdate("turn-nudge-1")
	resp, _ = e.hook("post-tool-use", "", ledgerTurnNudge("turn-nudge-1", path))
	e.h.Wait()
	require.Empty(t, resp.Header.Get(harvest.UsageLiveHeader), "throttled is still live")
	require.Equal(t, was, requireAmbientSession(t, e.db, ClientClaudeCode, "turn-nudge-1").UpdatedAt,
		"a nudge that writes nothing is no heartbeat")

	resp, _ = e.hook("post-tool-use", "", ledgerTurnNudge("turn-never-started", path))
	require.Equal(t, harvest.UsageLiveOff, resp.Header.Get(harvest.UsageLiveHeader), "no session: nothing to keep current")

	off := newLedgerLiveEnv(t, false)
	other := writeTranscript(t, ledgerLiveTurn1)
	off.start("turn-nudge-2", other)
	was = off.backdate("turn-nudge-2")
	resp, _ = off.hook("post-tool-use", "", ledgerTurnNudge("turn-nudge-2", other))
	off.h.Wait()
	require.Equal(t, harvest.UsageLiveOff, resp.Header.Get(harvest.UsageLiveHeader), "the Diary off")
	require.Empty(t, off.ledger("turn-nudge-2"))
	require.Zero(t, off.h.live.asked())
	require.Equal(t, was, requireAmbientSession(t, off.db, ClientClaudeCode, "turn-nudge-2").UpdatedAt)
}

// On the peer_auth socket a subagent's hooks and an edit's nudge ask, as a
// prompt's answer does, on the conversation's one throttle; with the Diary
// off a nudge's answer says off.
func TestTurnUsage_TheSocketAsks(t *testing.T) {
	e := newLedgerLiveSocket(t)
	path := writeTranscript(t, ledgerLiveTurn1)
	ledgerLiveHook(e, "session-start", "", map[string]any{"session_id": "turn-sock-1", "cwd": "/work/ops", "source": "startup",
		"transcript_path": path})
	sub := map[string]any{"session_id": "turn-sock-1", "transcript_path": path, "agent_id": "a1", "agent_type": "Explore",
		"cwd": "/work/ops"}

	resp, _ := ledgerLiveHook(e, "subagent-start", "", sub)
	require.Equal(t, harvest.UsageWanted, resp.Header.Get(harvest.UsageWantedHeader), "a subagent's start asks")
	resp, _ = ledgerLiveHook(e, "post-tool-use", "", ledgerTurnNudge("turn-sock-1", path))
	require.Empty(t, resp.Header.Get(harvest.UsageWantedHeader), "within the interval: no ask")
	require.Empty(t, resp.Header.Get(harvest.UsageLiveHeader), "but live")

	e.set(e.clock().Add(usageLiveInterval))
	resp, _ = ledgerLiveHook(e, "post-tool-use", "", ledgerTurnNudge("turn-sock-1", path))
	require.Equal(t, harvest.UsageWanted, resp.Header.Get(harvest.UsageWantedHeader), "a nudge asks")
	status, a := ledgerLivePush(e, "", "turn-sock-1", ledgerLiveRows(t, path))
	require.Equal(t, http.StatusOK, status, a.Error)
	require.Equal(t, harvest.UsageWritten, a.Result)

	e.set(e.clock().Add(usageLiveInterval))
	resp, _ = ledgerLiveHook(e, "subagent-stop", "", sub)
	require.Equal(t, harvest.UsageWanted, resp.Header.Get(harvest.UsageWantedHeader), "a subagent's stop asks")

	require.NoError(t, store.ClearFeaturesConfig(context.Background(), e.db))
	e.set(e.clock().Add(usageLiveInterval))
	resp, _ = ledgerLiveHook(e, "post-tool-use", "", ledgerTurnNudge("turn-sock-1", path))
	require.Empty(t, resp.Header.Get(harvest.UsageWantedHeader))
	require.Equal(t, harvest.UsageLiveOff, resp.Header.Get(harvest.UsageLiveHeader), "the Diary off")
}

// The client's nudges keep the daemon's interval, and the peek agrees with
// claim.
func TestUsageLive_TheNudgeIntervalAndThePeek(t *testing.T) {
	require.Equal(t, usageLiveInterval, harvest.UsageNudgeInterval)
	l := newLiveUsage()
	at := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	require.False(t, l.throttled("k", at))
	require.True(t, l.claim("k", liveRead, at))
	require.True(t, l.throttled("k", at.Add(usageLiveInterval)), "a read under way throttles past its interval")
	l.done("k")
	require.True(t, l.throttled("k", at.Add(usageLiveInterval-time.Nanosecond)))
	require.False(t, l.throttled("k", at.Add(usageLiveInterval)))
	require.True(t, l.claim("k", liveAsk, at.Add(usageLiveInterval)))
}
