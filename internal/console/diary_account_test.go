package console

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"html"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
)

// A restricted local account's agent wears its model's color, striped: the
// slots go to the month's bases (harness and model, the account's agent's
// weight added to its model's), and every agent wears its base's slot. An
// account's agent on a model the owner never ran still gets that model's
// slot. Without accounts every base is one agent's own key, so the slots are
// the ones assignSlots gives the agents' keys.
func TestDiary_AnAccountsAgentWearsItsModelsSlot(t *testing.T) {
	const account = "_example_agent"
	month := []diary.AgentUsage{
		{Key: "codex/b", Harness: "codex", Model: "b", Minutes: 400},
		{Key: "claude-code/a", Harness: "claude-code", Model: "a", Minutes: 300},
		{Key: "claude-code/a@" + account, Harness: "claude-code", Model: "a", Account: account, Minutes: 250},
		{Key: "codex/c@" + account, Harness: "codex", Model: "c", Account: account, Minutes: 50},
		{Key: "claude-code/d", Harness: "claude-code", Model: "d", Minutes: 60},
	}
	slots := agentSlots(month, nil)
	require.Equal(t, 1, slots["claude-code/a"], "the account's time adds to its model's: 550 minutes lead the month")
	require.Equal(t, 1, slots["claude-code/a@"+account], "the account's agent wears its model's slot")
	require.Equal(t, 2, slots["codex/b"])
	require.Equal(t, 3, slots["claude-code/d"])
	require.Equal(t, 4, slots["codex/c@"+account], "a model only the account ran is still a base of its own")

	day := []diary.AgentUsage{{Key: "claude-code/e@" + account, Harness: "claude-code", Model: "e", Account: account, Minutes: 5}}
	require.Zero(t, agentSlots(month, day)["claude-code/e@"+account], "a model the month never colored folds into Other")
	require.Equal(t, map[string]int{"claude-code/e": 1, "claude-code/e@" + account: 1}, agentSlots(nil, day),
		"a month that names no agent leaves the day's own order to pick, by base")

	plain := []diary.AgentUsage{
		{Key: "claude-code/a", Harness: "claude-code", Model: "a", Minutes: 9},
		{Key: "codex/b", Harness: "codex", Model: "b", Minutes: 12, Tokens: core.TokenUsage{Total: 4}},
		{Key: "/c", Model: "c", Tokens: core.TokenUsage{Total: 400}},
	}
	weights := map[string]int64{}
	for _, a := range plain {
		weights[a.Key] = agentWeight(a)
	}
	require.Equal(t, assignSlots(weights), agentSlots(plain, nil), "without accounts the slots are the agents' own")

	require.Equal(t, "cc · opus-5-5 · "+account, agentLabel(diary.AgentUsage{Harness: "claude-code", Model: "claude-opus-5-5", Account: account}))
	require.Equal(t, agentName("claude-code", "claude-opus-5-5"), agentLabel(diary.AgentUsage{Harness: "claude-code", Model: "claude-opus-5-5"}))
}

// dyWorkedSession writes a session that worked minutes from start on model,
// a ledger row per quarter-hour with every minute active, its totals the sum
// of its rows, as the ledger's writers keep them.
func dyWorkedSession(t *testing.T, db *sql.DB, id, name, account, model string, start time.Time, minutes, output int) {
	t.Helper()
	ctx := context.Background()
	end := start.Add(time.Duration(minutes) * time.Minute)
	_, err := db.ExecContext(ctx, `INSERT INTO sessions (id, name, project_slug, status, findings, claude_session_id,
		external_client, cwd, source, model, ambient, created_at, updated_at, account)
		VALUES (?, ?, 'example-ops', 'completed', '', ?, 'claude-code', '/work/example-ops', 'startup', ?, 1, ?, ?, ?)`,
		id, name, id, model, core.FormatTime(start), core.FormatTime(end), account)
	require.NoError(t, err)
	perMinute := output / minutes
	for at, left := start.UTC(), minutes; left > 0; {
		bucket := core.UsageBucketStart(at)
		first := int(at.Sub(bucket) / time.Minute)
		n := min(core.UsageMinutes-first, left)
		mask := (1<<n - 1) << first
		out := perMinute * n
		_, err := db.ExecContext(ctx, `INSERT INTO session_usage (session_id, bucket, model, thread, input_tokens,
			cached_input_tokens, cache_creation_tokens, output_tokens, messages, minute_mask)
			VALUES (?, ?, ?, 'main', ?, ?, 0, ?, ?, ?)`, id, core.FormatTime(bucket), model, out/2, out*10, out, n, mask)
		require.NoError(t, err)
		left -= n
		at = bucket.Add(core.UsageBucketWidth)
	}
	_, err = db.ExecContext(ctx, `UPDATE sessions SET
		input_tokens = (SELECT SUM(input_tokens) FROM session_usage WHERE session_id = sessions.id),
		cached_input_tokens = (SELECT SUM(cached_input_tokens) FROM session_usage WHERE session_id = sessions.id),
		output_tokens = (SELECT SUM(output_tokens) FROM session_usage WHERE session_id = sessions.id)
		WHERE id = ?`, id)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE sessions SET total_tokens = input_tokens + cached_input_tokens + output_tokens WHERE id = ?`, id)
	require.NoError(t, err)
}

// A day with a restricted account's session beside the owner's on the same
// model: its agent is its own series in the model's color, striped, named
// with the account in the legend, the readouts and the tables; its session
// line says which account wrote it; and the JSON answer adds the account,
// leaving the owner's agent and session as they were.
func TestDiary_ADayWithARestrictedAccountsSession(t *testing.T) {
	const account = "_example_agent"
	db, mux := newConsoleFeatures(t, config.Features{Diary: true})
	day := dyMidnight(time.Now()).AddDate(0, 0, -1)
	const (
		owner  = "01KSESS0000000000000000001"
		theirs = "01KSESS0000000000000000002"
	)
	dyWorkedSession(t, db, owner, "cc/owner-session", "", "claude-opus-5-5", day.Add(9*time.Hour), 60, 60_000)
	dyWorkedSession(t, db, theirs, account+":cc/agent-session", account, "claude-opus-5-5", day.Add(9*time.Hour+30*time.Minute),
		45, 30_000)

	raw, data := dyAnswer(t, mux, dyDayPath(day))
	require.Len(t, data.Usage.Agents, 2, "the account's agent is not merged into the owner's")
	mine, agent := data.Usage.Agents[0], data.Usage.Agents[1]
	require.Equal(t, "claude-code/claude-opus-5-5", mine.Key)
	require.Empty(t, mine.Account)
	require.Equal(t, "claude-code/claude-opus-5-5@"+account, agent.Key)
	require.Equal(t, account, agent.Account)
	require.Equal(t, data.Usage.Minutes, mine.Minutes+agent.Minutes)
	require.Equal(t, data.Usage.Tokens.Total, mine.Tokens.Total+agent.Tokens.Total)
	var flat bytes.Buffer
	require.NoError(t, json.Compact(&flat, raw))
	require.Equal(t, 1+1+1, strings.Count(flat.String(), `"account":"`+account+`"`), "its agent in the day and the month, and its session")
	require.Equal(t, 2, strings.Count(flat.String(), `"key":"claude-code/claude-opus-5-5","harness":"claude-code","model":"claude-opus-5-5","minutes"`),
		"the owner's agent carries no account field, in the day and in its month")

	main := dyMain(t, dyPage(t, mux, dyDayPath(day)))
	mineName, theirName := "cc · opus-5-5", "cc · opus-5-5 · "+account
	require.Contains(t, main, `<li class="chart-legend-row series-1" data-lit="0"><i class="chart-swatch" aria-hidden="true"></i><span class="chart-legend-name">`+mineName+`</span>`)
	require.Contains(t, main, `<li class="chart-legend-row series-1 series-striped" data-lit="1"><i class="chart-swatch" aria-hidden="true"></i><span class="chart-legend-name">`+theirName+`</span>`,
		"the model's color, striped, named with the account")
	require.Contains(t, main, `<pattern id="chart-ring-stripe-1" `)
	require.Contains(t, main, `<pattern id="chart-rhythm-stripe-1" `)
	require.Contains(t, main, `stroke:url(#chart-ring-stripe-1)`)
	require.Contains(t, main, `style="fill:url(#chart-rhythm-stripe-1)"`)
	require.Contains(t, main, `<li class="series-1 series-striped"><i class="chart-swatch" aria-hidden="true"></i>`+theirName+`</li>`, "the rhythm's key")
	require.Contains(t, main, `<th scope="row">`+theirName+`</th>`, "the agents table")
	require.Contains(t, main, `<th scope="col" class="num">`+theirName+`</th>`, "the rhythm's table")
	require.Contains(t, html.UnescapeString(main),
		theirName+" "+chartShare(int64(agent.Tokens.Total), int64(data.Usage.Tokens.Total))+" (", "the ring's summary names the account")

	sessions := map[string]string{}
	for _, li := range strings.Split(main, `<li class="dy-sess">`)[1:] {
		li = li[:strings.Index(li, `</li>`)]
		for _, id := range []string{owner, theirs} {
			if strings.Contains(li, "/console/sessions/"+id) {
				sessions[id] = li
			}
		}
	}
	require.Len(t, sessions, 2)
	require.Contains(t, sessions[theirs], accountChip(account), "the account's session line names it, as the Sessions screen does")
	require.NotContains(t, sessions[owner], "data-account", "the owner's line is as it was")
}
