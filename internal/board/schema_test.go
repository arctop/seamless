package board

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	tTask    = "01M99AG6PM65CCDRG746CKTJGK"
	tWarrant = "01M99AF2BB4H0TMFZ68F842DXV"
	tNote    = "01M99DBFH9ZDQD20N8ZRP0ZBW2"
)

// decode gives fields the shapes a decoded JSON object holds (numbers as
// float64, lists as []any), as the MCP layer hands them over.
func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(s), &m))
	return m
}

// TestBoardSchema_StrictValidation is MB1's table over every control verb and
// the status schema: each valid message in its canonical form, and each kind
// of refusal -- an unknown field, a missing one, an unknown verb or enum
// value, a wrong type, an unknown version -- in words that say what the
// schema takes.
func TestBoardSchema_StrictValidation(t *testing.T) {
	valid := []struct {
		name   string
		kind   Kind
		fields string
		body   string
	}{
		{"pause", KindControl, `{"verb":"pause","task":"` + strings.ToLower(tTask) + `","until":"2026-12-08T07:00:29+01:00","reason":"budget"}`,
			`{"reason":"budget","schema":"control/1","task":"` + tTask + `","until":"2026-12-08T06:00:00Z","verb":"pause"}`},
		{"pause, reason alone", KindControl, `{"verb":"pause","reason":"owner_request"}`,
			`{"reason":"owner_request","schema":"control/1","verb":"pause"}`},
		{"resume", KindControl, `{"schema":"control/1","verb":"resume"}`, `{"schema":"control/1","verb":"resume"}`},
		{"resume a task", KindControl, `{"verb":"resume","task":"` + tTask + `"}`,
			`{"schema":"control/1","task":"` + tTask + `","verb":"resume"}`},
		{"wrap_up", KindControl, `{"verb":"wrap_up","by":"2026-12-08T05:59:31Z"}`,
			`{"by":"2026-12-08T06:00:00Z","schema":"control/1","verb":"wrap_up"}`},
		{"reread_task", KindControl, `{"verb":"reread_task","task":"` + tTask + `","revision":3}`,
			`{"revision":3,"schema":"control/1","task":"` + tTask + `","verb":"reread_task"}`},
		{"warrant_expiring", KindControl, `{"verb":"warrant_expiring","warrant":"` + tWarrant + `","expires_at":"2026-12-09T00:00:00Z"}`,
			`{"expires_at":"2026-12-09T00:00:00Z","schema":"control/1","verb":"warrant_expiring","warrant":"` + tWarrant + `"}`},
		{"pool_switch", KindControl, `{"verb":"pool_switch","pool":"pool-b","from":"pool_a"}`,
			`{"from":"pool_a","pool":"pool-b","schema":"control/1","verb":"pool_switch"}`},
		{"status", KindStatus, `{"state":"blocked","reason":"gate_open","task":"` + tTask + `","ids":["` + tNote + `"],"needs_owner":true}`,
			`{"ids":["` + tNote + `"],"needs_owner":true,"reason":"gate_open","schema":"status/1","state":"blocked","task":"` + tTask + `"}`},
		{"status, defaults dropped", KindStatus, `{"schema":"status/1","state":"ack","reason":"control_received","ids":[],"needs_owner":false}`,
			`{"reason":"control_received","schema":"status/1","state":"ack"}`},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			m, err := Parse(tc.kind, decode(t, tc.fields))
			require.NoError(t, err)
			require.Equal(t, tc.body, m.Body, "the canonical form: sorted keys, no whitespace, ids upper case, times to the minute")
			require.Equal(t, SchemaFor(tc.kind), m.Schema)
			again, err := Parse(tc.kind, decode(t, m.Body))
			require.NoError(t, err, "a canonical body parses again")
			require.Equal(t, m.Body, again.Body, "and is its own canonical form")
		})
	}

	refused := []struct {
		name   string
		kind   Kind
		fields string
		want   string
	}{
		{"unknown field", KindControl, `{"verb":"pause","reason":"budget","note":"hi"}`,
			`control/1 pause takes task (a task id), until (a time) and reason (one of owner_request, budget, ` +
				`warrant_expiring, conflict, maintenance, other); "note" is not one of its fields`},
		{"a status's unknown field", KindStatus, `{"state":"done","reason":"none","text":"all good"}`,
			`status/1 takes state (one of started, working, waiting, blocked, paused, wrapped_up, done, failed, idle, ack), ` +
				`reason (one of none, gate_open, dependency, conflict, test_failure, build_failure, budget, rate_limited, ` +
				`needs_review, needs_decision, control_received, error), task (a task id), ids (a list of at most 16 ids of ` +
				`tasks, notes, memories or messages) and needs_owner (true or false); "text" is not one of its fields`},
		{"another verb's field", KindControl, `{"verb":"resume","reason":"budget"}`,
			`control/1 resume takes task (a task id); "reason" is not one of its fields`},
		{"no verb", KindControl, `{"task":"` + tTask + `"}`,
			"control/1 takes verb, one of pause, resume, wrap_up, reread_task, warrant_expiring, pool_switch"},
		{"unknown verb", KindControl, `{"verb":"stop"}`, `"stop" is not a control/1 verb: one of pause, resume`},
		{"missing required", KindControl, `{"verb":"wrap_up"}`, "control/1 wrap_up needs by (a time)"},
		{"reread_task needs its task", KindControl, `{"verb":"reread_task"}`, "control/1 reread_task needs task (a task id)"},
		{"warrant_expiring needs its warrant", KindControl, `{"verb":"warrant_expiring","expires_at":"2026-12-09T00:00:00Z"}`,
			"control/1 warrant_expiring needs warrant (a warrant id)"},
		{"pool_switch needs its pool", KindControl, `{"verb":"pool_switch"}`, "control/1 pool_switch needs pool (a pool's token)"},
		{"status needs its state", KindStatus, `{"reason":"none"}`, "status/1 needs state (one of started"},
		{"status needs its reason", KindStatus, `{"state":"done"}`, "status/1 needs reason (one of none"},
		{"unknown pause reason", KindControl, `{"verb":"pause","reason":"because"}`,
			`control/1 pause's reason must be one of owner_request, budget, warrant_expiring, conflict, maintenance, other: "because"`},
		{"unknown state", KindStatus, `{"state":"great","reason":"none"}`, `status/1's state must be one of started`},
		{"unknown status reason", KindStatus, `{"state":"done","reason":"luck"}`, `status/1's reason must be one of none`},
		{"not a time", KindControl, `{"verb":"wrap_up","by":"tomorrow"}`,
			`control/1 wrap_up's by must be a time (RFC 3339, as 2026-12-08T06:00:00Z): "tomorrow"`},
		{"a number for a time", KindControl, `{"verb":"wrap_up","by":1733616000}`, `control/1 wrap_up's by must be a time`},
		{"not an id", KindControl, `{"verb":"resume","task":"fix the flake"}`,
			`control/1 resume's task must be a task id (a ULID): "fix the flake"`},
		{"a fraction for a revision", KindControl, `{"verb":"reread_task","task":"` + tTask + `","revision":1.5}`,
			`control/1 reread_task's revision must be a revision number (a whole number, 0 or more): 1.5`},
		{"a negative revision", KindControl, `{"verb":"reread_task","task":"` + tTask + `","revision":-1}`,
			`control/1 reread_task's revision must be a revision number`},
		{"a string for a revision", KindControl, `{"verb":"reread_task","task":"` + tTask + `","revision":"3"}`,
			`control/1 reread_task's revision must be a revision number (a whole number, 0 or more): "3"`},
		{"not a token", KindControl, `{"verb":"pool_switch","pool":"Pool B"}`,
			`control/1 pool_switch's pool must be a pool's token (lower-case letters, digits, _ and -, at most 32`},
		{"a string for a bool", KindStatus, `{"state":"done","reason":"none","needs_owner":"yes"}`,
			`status/1's needs_owner must be true or false: "yes"`},
		{"ids not a list", KindStatus, `{"state":"done","reason":"none","ids":"` + tNote + `"}`, `status/1's ids must be a list`},
		{"an id that is not one", KindStatus, `{"state":"done","reason":"none","ids":["` + tNote + `","nope"]}`,
			`ids[1] is not an id: "nope"`},
		{"a repeated id", KindStatus, `{"state":"done","reason":"none","ids":["` + tNote + `","` + strings.ToLower(tNote) + `"]}`,
			"ids[1] repeats ids[0]"},
		{"too many ids", KindStatus, `{"state":"done","reason":"none","ids":[` + strings.TrimSuffix(strings.Repeat(`"`+tNote+`",`, 17), ",") + `]}`,
			"not 17"},
		{"unknown version", KindControl, `{"schema":"control/2","verb":"resume"}`,
			`schema "control/2" is not one this server takes: a control message is control/1`},
		{"the other kind's version", KindStatus, `{"schema":"control/1","state":"done","reason":"none"}`,
			`schema "control/1" is not one this server takes: a status message is status/1`},
		{"a number for a version", KindStatus, `{"schema":1,"state":"done","reason":"none"}`, "schema 1 is not one this server takes"},
	}
	for _, tc := range refused {
		t.Run("refused/"+tc.name, func(t *testing.T) {
			_, err := Parse(tc.kind, decode(t, tc.fields))
			require.Error(t, err)
			require.True(t, errors.Is(err, ErrInvalid))
			require.Contains(t, err.Error(), tc.want)
		})
	}

	_, err := Parse(Kind("text"), map[string]any{})
	require.ErrorIs(t, err, ErrInvalid, "text is no typed kind")
}

// The ids a message names come back for the caller's existence checks, and
// needs_owner for the store's column.
func TestBoardSchema_NamedIDs(t *testing.T) {
	m, err := Parse(KindStatus, decode(t, `{"state":"blocked","reason":"needs_decision","task":"`+tTask+`","ids":["`+
		strings.ToLower(tNote)+`"],"needs_owner":true}`))
	require.NoError(t, err)
	require.Equal(t, tTask, m.Task)
	require.Equal(t, []string{tNote}, m.IDs)
	require.True(t, m.NeedsOwner)
	require.Equal(t, "blocked", m.State)
	require.Equal(t, "needs_decision", m.Reason)

	m, err = Parse(KindControl, decode(t, `{"verb":"warrant_expiring","warrant":"`+tWarrant+`","expires_at":"2026-12-09T00:00:00Z"}`))
	require.NoError(t, err)
	require.Equal(t, tWarrant, m.Warrant)
	require.Equal(t, "warrant_expiring", m.Verb)
	require.Empty(t, m.Task)
	require.False(t, m.NeedsOwner)
}

// FieldOrder is schema order, verb first; FieldValue types a command line's
// values the way the schema takes them.
func TestBoardSchema_FieldOrderAndValues(t *testing.T) {
	require.Equal(t, []string{"verb", "task", "until", "reason"}, FieldOrder(KindControl, "pause"))
	require.Equal(t, []string{"state", "reason", "task", "ids", "needs_owner"}, FieldOrder(KindStatus, ""))
	require.Equal(t, []string{"verb"}, FieldOrder(KindControl, "stop"))

	for _, tc := range []struct {
		kind     Kind
		key, raw string
		want     any
	}{
		{KindControl, "revision", "3", int64(3)},
		{KindStatus, "needs_owner", "true", true},
		{KindStatus, "ids", tNote + ", " + tTask, []string{tNote, tTask}},
		{KindControl, "verb", "pause", "pause"},
		{KindControl, "pool", "123", "123"},
	} {
		got, err := FieldValue(tc.kind, tc.key, tc.raw)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	_, err := FieldValue(KindControl, "revision", "three")
	require.ErrorContains(t, err, "revision takes a whole number")
	_, err = FieldValue(KindStatus, "needs_owner", "maybe")
	require.ErrorContains(t, err, "needs_owner takes true or false")

	// The values FieldValue gives are ones Parse takes.
	rev, err := FieldValue(KindControl, "revision", "3")
	require.NoError(t, err)
	_, err = Parse(KindControl, map[string]any{"verb": "reread_task", "task": tTask, "revision": rev})
	require.NoError(t, err)
	ids, err := FieldValue(KindStatus, "ids", tNote)
	require.NoError(t, err)
	_, err = Parse(KindStatus, map[string]any{"state": "done", "reason": "none", "ids": ids})
	require.NoError(t, err)
}
