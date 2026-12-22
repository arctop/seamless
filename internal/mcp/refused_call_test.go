package mcp_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
)

// A call refused for its binding changes nothing on the session it named,
// and is filed under the caller's own session or nobody.

// A session_start refused after it bound leaves nothing on the session it
// named: not its model, not a session.started event, not a heartbeat, and
// the call is filed under nobody.
func TestRefusedCall_SessionStartLeavesTheSessionAsItWas(t *testing.T) {
	r := newSJRig(t, frmVault)
	r.wait()
	forged := r.dial("_example_agent", []access.ProcessToken{sjProc(50)}, sjProc(20).AgentID())
	before := r.state()
	res := clNoticeCall(t, r.ctx, forged, "session_start", map[string]any{"model": "another-model"})
	require.True(t, res.IsError, resultText(t, res))
	require.Empty(t, clNoticeTexts(res))
	require.NotEqual(t, "another-model", r.session(r.recipient.ID).Model)
	osSame(t, before, r.state(), "the session it named is as it was, its heartbeat too")
	require.Empty(t, r.rows(`SELECT kind FROM events WHERE session_id = '`+r.recipient.ID+`'`),
		"no event is filed under the session it named")
	require.Len(t, r.rows(`SELECT kind FROM events WHERE kind = 'tool.call' AND session_id = '' AND project_slug = ''`), 1,
		"the refused call is filed under nobody")
	osOwnStillGets(t, r)

	// The session's own start stamps its model, as before.
	require.Equal(t, r.recipient.ID, callJSON(t, r.ctx, r.own, "session_start", map[string]any{"model": "its-model"})["session_id"])
	require.Equal(t, "its-model", r.session(r.recipient.ID).Model)
	require.NotEmpty(t, r.rows(`SELECT kind FROM events WHERE kind = 'session.started' AND session_id = '`+r.recipient.ID+`'`))
}

// A call refused for its binding is filed under nobody when the session it
// named is not the caller's own, and moves no heartbeat; one refused on the
// caller's own session is still that session's call.
func TestRefusedCall_IsFiledUnderNoOtherSession(t *testing.T) {
	r := newSJRig(t, frmVault)
	r.wait()
	before := r.state()
	inVault := r.rows(`SELECT id FROM events WHERE project_slug = '` + frmVault + `'`)
	calls := len(r.rows(`SELECT id FROM events WHERE kind = 'tool.call'`))
	for _, arg := range []string{"session", "session_id"} {
		res := clNoticeCall(t, r.ctx, r.callers[sjOther], "session_update",
			map[string]any{"findings": "words from outside", arg: r.recipient.ID})
		require.True(t, res.IsError, resultText(t, res))
	}
	osSame(t, before, r.state(), "nothing written, and the session's heartbeat did not move")
	require.Empty(t, r.rows(`SELECT kind FROM events WHERE session_id = '`+r.recipient.ID+`'`),
		"no event is filed under the session it named")
	require.Equal(t, inVault, r.rows(`SELECT id FROM events WHERE project_slug = '`+frmVault+`'`), "nor under its project")
	require.Len(t, r.rows(`SELECT id FROM events WHERE kind = 'tool.call'`), calls+2, "each refused call is still recorded")

	// The session's own call is its own, heartbeat and event.
	clNoticeCall(t, r.ctx, r.own, "project_list", nil)
	require.NotEqual(t, before["sessions"], r.state()["sessions"], "its own call moves its heartbeat")
	require.Len(t, r.rows(`SELECT id FROM events WHERE kind = 'tool.call' AND session_id = '`+r.recipient.ID+`'`), 1)
}
