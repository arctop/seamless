package mcp_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The gate on a step another session holds clears over the claim -- the gate
// waits on a person, not on the holder -- and the holder learns it once, in
// its next tool result, with the step's id and never the gate's note. The
// clearer is told nothing, the claim stays as it was, and the task.transition
// records the clearing as always. A holder clearing its own gate is told
// nothing.
func TestClaimNotice_GateClearedOnAHeldStepIsToldOnce(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	holder := seedAgentAmbient(t, ctx, db, "cc/holder", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/clearer", "demo", "/work/demo", "200.2")
	h := dialAgent(t, ctx, url, "100.1")
	c := dialAgent(t, ctx, url, "200.2")

	gated := func(title string) string {
		t.Helper()
		id, _ := callJSON(t, ctx, h, "tasks_add", map[string]any{"title": title})["id"].(string)
		require.NotEmpty(t, id)
		callJSON(t, ctx, h, "tasks_claim", map[string]any{"id": id})
		callJSON(t, ctx, h, "tasks_update", map[string]any{"id": id, "gate_who": "owner", "gate_what": "approve the copy"})
		return id
	}
	step := gated("held step")

	res := clNoticeCall(t, ctx, c, "tasks_update", map[string]any{"id": step, "gate_clear": true, "gate_note": "approved: ship it"})
	require.False(t, res.IsError, resultText(t, res))
	require.Empty(t, clNoticeTexts(res), "the clearer is told nothing")
	got, err := store.TaskByID(ctx, db, step)
	require.NoError(t, err)
	require.False(t, got.Gate.Open())
	require.Equal(t, "cc/clearer", got.Gate.ClearedBy)
	require.Equal(t, core.TaskInProgress, got.Status, "the claim stays as it was")
	require.Equal(t, holder, got.ClaimedBy)

	notices := clNoticeTexts(clNoticeCall(t, ctx, h, "tasks_list", map[string]any{"id": step}))
	require.Len(t, notices, 1)
	require.True(t, strings.HasPrefix(notices[0], "Gate cleared: the gate on task "+step+" in project demo was cleared at "), notices[0])
	require.True(t, strings.HasSuffix(notices[0], ". Read it with tasks_list id="+step+"."), notices[0])
	require.NotContains(t, notices[0], "approved: ship it", "never the gate's note")
	require.Empty(t, clNoticeTexts(clNoticeCall(t, ctx, h, "tasks_list", map[string]any{"id": step})), "told once")

	var payload string
	require.NoError(t, db.QueryRow(`SELECT payload FROM events WHERE kind = ? AND item_id = ? ORDER BY ts DESC, id DESC LIMIT 1`,
		string(core.EventTaskTransition), step).Scan(&payload))
	require.JSONEq(t, `{"to":"in_progress","from":"in_progress","gate":"cleared"}`, payload)

	// Anything more than the clearing keeps the holder lock.
	other := gated("held step two")
	text := resultText(t, clNoticeCall(t, ctx, c, "tasks_update", map[string]any{"id": other, "gate_clear": true, "title": "renamed"}))
	require.Contains(t, text, "held by")
	open, err := store.TaskByID(ctx, db, other)
	require.NoError(t, err)
	require.True(t, open.Gate.Open())

	// The holder clearing its own gate is told nothing.
	callJSON(t, ctx, h, "tasks_update", map[string]any{"id": other, "gate_clear": true})
	require.Empty(t, clNoticeTexts(clNoticeCall(t, ctx, h, "tasks_list", map[string]any{"id": other})))
	pending, err := store.PendingClaimNotices(ctx, db, holder)
	require.NoError(t, err)
	require.Empty(t, pending)
}
