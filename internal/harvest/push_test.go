package harvest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A body carries a push only under Field; anything else -- no field, a JSON
// null, a body that is not an object -- is no push, as tolerant as the hooks'
// own decode. A present push decodes whole or not at all.
func TestDecodePush(t *testing.T) {
	head := strings.Repeat("0a", 20)
	tokens := core.TokenUsage{Input: 1, Cached: 2, CacheCreation: 3, Output: 4, Total: 10}
	for _, tc := range []struct {
		name    string
		body    string
		want    Push
		present bool
		invalid bool
	}{
		{name: "no field", body: `{"session_id":"s"}`},
		{name: "null", body: `{"seamless_capture":null}`},
		{name: "not an object", body: `[1,2]`},
		{name: "not json", body: `nope`},
		{name: "empty body", body: ``},
		{name: "marker", body: `{"seamless_capture":{"version":1}}`, want: Push{Version: 1}, present: true},
		{name: "full", present: true,
			body: `{"session_id":"s","seamless_capture":{"version":1,"model":"claude-x","findings":"(auto-harvested) done",` +
				`"tokens":{"input":1,"cached":2,"cacheCreation":3,"output":4,"total":10},"git_head":"` + head + `",` +
				`"plan":{"basename":"example-plan","content":"# Plan"},"prompt":"p","report":"r","later":"ignored"}}`,
			want: Push{Version: 1, Model: "claude-x", Findings: "(auto-harvested) done", Tokens: &tokens, GitHead: head,
				Plan: &PlanFile{Basename: "example-plan", Content: "# Plan"}, Prompt: "p", Report: "r"}},
		{name: "no version", body: `{"seamless_capture":{"findings":"x"}}`, invalid: true},
		{name: "a later version", body: `{"seamless_capture":{"version":2}}`, invalid: true},
		{name: "wrong type", body: `{"seamless_capture":{"version":"1"}}`, invalid: true},
		{name: "not an object push", body: `{"seamless_capture":"x"}`, invalid: true},
		{name: "short head", body: `{"seamless_capture":{"version":1,"git_head":"abc1234"}}`, invalid: true},
		{name: "upper-case head", body: `{"seamless_capture":{"version":1,"git_head":"` + strings.ToUpper(head) + `"}}`, invalid: true},
		{name: "a ref, not a commit", body: `{"seamless_capture":{"version":1,"git_head":"refs/heads/main"}}`, invalid: true},
		{name: "unsafe basename", body: `{"seamless_capture":{"version":1,"plan":{"basename":"../x"}}}`, invalid: true},
		{name: "empty basename", body: `{"seamless_capture":{"version":1,"plan":{"basename":""}}}`, invalid: true},
		{name: "model with a newline", body: `{"seamless_capture":{"version":1,"model":"a\nb"}}`, invalid: true},
		{name: "synthetic model", body: `{"seamless_capture":{"version":1,"model":"<synthetic>"}}`, invalid: true},
		{name: "negative tokens", body: `{"seamless_capture":{"version":1,"tokens":{"input":-1,"total":-1}}}`, invalid: true},
		{name: "a total that is not the sum", body: `{"seamless_capture":{"version":1,"tokens":{"input":1,"total":9}}}`, invalid: true},
		{name: "findings past the cap",
			body: `{"seamless_capture":{"version":1,"findings":"` + strings.Repeat("x", MaxFindingsRunes+1) + `"}}`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, present, err := DecodePush([]byte(tc.body))
			if tc.invalid {
				require.ErrorIs(t, err, ErrInvalidPush)
				require.False(t, present)
				require.Equal(t, Push{}, got, "never a partial push")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.present, present)
			require.Equal(t, tc.want, got)
		})
	}
}

// Pushed usage rows ride with the totals they sum to, and each one must hold:
// a quarter-hour's start, a known thread, a model id or none, no negative
// count, a minute mask within the bucket, agent minutes none or from the
// mask's minutes to the row's messages, no two for one key, at most
// MaxUsageRows. A push that breaks any of it is refused whole.
func TestDecodePush_Usage(t *testing.T) {
	bucket := time.Date(2026, 11, 20, 9, 15, 0, 0, time.UTC)
	row := core.UsageBucket{Bucket: bucket, Model: "claude-x", Thread: core.UsageThreadMain, Input: 1, Cached: 2,
		CacheCreation: 3, Output: 4, Messages: 2, MinuteMask: 0b101}
	tokens := row.Tokens()
	body := func(rows []core.UsageBucket, tok *core.TokenUsage) []byte {
		raw, err := json.Marshal(map[string]any{"session_id": "s", Field: Push{Version: 1, Tokens: tok, Usage: rows}})
		require.NoError(t, err)
		return raw
	}
	got, present, err := DecodePush(body([]core.UsageBucket{row}, &tokens))
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, []core.UsageBucket{row}, got.Usage)
	require.True(t, got.Carries())
	require.True(t, Push{Version: 1, Usage: []core.UsageBucket{row}}.Carries())

	with := func(edit func(*core.UsageBucket)) []core.UsageBucket {
		r := row
		edit(&r)
		return []core.UsageBucket{r}
	}
	tooMany := make([]core.UsageBucket, MaxUsageRows+1)
	for i := range tooMany {
		tooMany[i] = core.UsageBucket{Bucket: bucket.Add(time.Duration(i) * core.UsageBucketWidth), Thread: core.UsageThreadMain}
	}
	zero := core.TokenUsage{}
	for name, b := range map[string][]byte{
		"no totals":                      body([]core.UsageBucket{row}, nil),
		"not the totals":                 body([]core.UsageBucket{row}, &core.TokenUsage{Input: 1, Total: 1}),
		"unaligned":                      body(with(func(r *core.UsageBucket) { r.Bucket = bucket.Add(time.Minute) }), &tokens),
		"before 2000":                    body(with(func(r *core.UsageBucket) { r.Bucket = time.Date(1999, 12, 31, 23, 45, 0, 0, time.UTC) }), &tokens),
		"unknown thread":                 body(with(func(r *core.UsageBucket) { r.Thread = "sidechain" }), &tokens),
		"no thread":                      body(with(func(r *core.UsageBucket) { r.Thread = "" }), &tokens),
		"synthetic model":                body(with(func(r *core.UsageBucket) { r.Model = "<synthetic>" }), &tokens),
		"negative message":               body(with(func(r *core.UsageBucket) { r.Messages = -1 }), &tokens),
		"mask past 15":                   body(with(func(r *core.UsageBucket) { r.MinuteMask = 1 << 15 }), &tokens),
		"agent minutes below the mask's": body(with(func(r *core.UsageBucket) { r.AgentMinutes = 1 }), &tokens),
		"agent minutes past messages":    body(with(func(r *core.UsageBucket) { r.AgentMinutes = 3 }), &tokens),
		"negative agent minutes":         body(with(func(r *core.UsageBucket) { r.AgentMinutes = -1 }), &tokens),
		"duplicate":                      body([]core.UsageBucket{row, {Bucket: bucket, Model: "claude-x", Thread: core.UsageThreadMain}}, &tokens),
		"past the cap":                   body(tooMany, &zero),
	} {
		got, present, err := DecodePush(b)
		require.ErrorIs(t, err, ErrInvalidPush, name)
		require.False(t, present, name)
		require.Equal(t, Push{}, got, name)
	}
	negative := []byte(`{"seamless_capture":{"version":1,"tokens":{"input":0,"total":0},` +
		`"usage":[{"bucket":"2026-11-20T09:15:00Z","thread":"main","input":-1,"output":1}]}}`)
	_, _, err = DecodePush(negative)
	require.ErrorIs(t, err, ErrInvalidPush, "a negative count")
	// An unknown model names none: the row counts, unattributed.
	_, _, err = DecodePush(body(with(func(r *core.UsageBucket) { r.Model = "" }), &tokens))
	require.NoError(t, err)
	// Agent minutes from the mask's two up to the row's two messages hold, and
	// an older client's row, which sends none, holds too.
	got, _, err = DecodePush(body(with(func(r *core.UsageBucket) { r.AgentMinutes = 2 }), &tokens))
	require.NoError(t, err)
	require.Equal(t, 2, got.Usage[0].AgentMinutes)
	require.Equal(t, 0, row.AgentMinutes, "the row above, as an older client pushes it")
}

// Pushed run rows ride with usage rows, and each must hold: a quarter-hour's
// start, 1 to 900 seconds, a background part within them, no bucket twice, at
// most MaxUsageRows. A push that breaks any of it is refused whole, and one
// with none leaves the session's run time to what the daemon holds.
func TestDecodePush_Run(t *testing.T) {
	bucket := time.Date(2026, 11, 20, 9, 15, 0, 0, time.UTC)
	row := core.UsageBucket{Bucket: bucket, Model: "claude-x", Thread: core.UsageThreadMain, Input: 1, Output: 1, Messages: 1}
	tokens := row.Tokens()
	run := core.RunBucket{Bucket: bucket, Seconds: 600, Background: 120}
	body := func(usage []core.UsageBucket, rows []core.RunBucket) []byte {
		p := Push{Version: 1, Run: rows}
		if usage != nil {
			p.Tokens, p.Usage = &tokens, usage
		}
		raw, err := json.Marshal(map[string]any{"session_id": "s", Field: p})
		require.NoError(t, err)
		return raw
	}
	usage := []core.UsageBucket{row}
	got, present, err := DecodePush(body(usage, []core.RunBucket{run}))
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, []core.RunBucket{run}, got.Run)
	got, _, err = DecodePush(body(usage, nil))
	require.NoError(t, err)
	require.Nil(t, got.Run, "an older client sends none")

	with := func(edit func(*core.RunBucket)) []core.RunBucket {
		r := run
		edit(&r)
		return []core.RunBucket{r}
	}
	tooMany := make([]core.RunBucket, MaxUsageRows+1)
	for i := range tooMany {
		tooMany[i] = core.RunBucket{Bucket: bucket.Add(time.Duration(i) * core.UsageBucketWidth), Seconds: 1}
	}
	for name, b := range map[string][]byte{
		"without usage rows":    body(nil, []core.RunBucket{run}),
		"unaligned":             body(usage, with(func(r *core.RunBucket) { r.Bucket = bucket.Add(time.Second) })),
		"no seconds":            body(usage, with(func(r *core.RunBucket) { r.Seconds, r.Background = 0, 0 })),
		"past the bucket":       body(usage, with(func(r *core.RunBucket) { r.Seconds = 901 })),
		"negative background":   body(usage, with(func(r *core.RunBucket) { r.Background = -1 })),
		"background past it":    body(usage, with(func(r *core.RunBucket) { r.Background = 601 })),
		"two for one bucket":    body(usage, []core.RunBucket{run, {Bucket: bucket, Seconds: 5}}),
		"past the cap":          body(usage, tooMany),
		"before 2000 (aligned)": body(usage, with(func(r *core.RunBucket) { r.Bucket = time.Date(1999, 12, 31, 23, 45, 0, 0, time.UTC) })),
	} {
		got, present, err := DecodePush(b)
		require.ErrorIs(t, err, ErrInvalidPush, name)
		require.False(t, present, name)
		require.Equal(t, Push{}, got, name)
	}
}

// What the parsers produce always validates: the client never builds a push
// the daemon would refuse from an ordinary transcript.
func TestPush_ParserOutputValidates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.jsonl")
	long := strings.Repeat("y", MaxRunes*2)
	line := `{"type":"assistant","timestamp":"2026-11-20T09:01:00Z","message":{"id":"m","role":"assistant","model":"claude-x","content":[{"type":"text","text":"` +
		long + `"}],"usage":{"input_tokens":3,"output_tokens":4}}}`
	sub := `{"type":"assistant","isSidechain":true,"message":{"id":"s","role":"assistant","model":"claude-y","usage":{"input_tokens":1}}}`
	require.NoError(t, os.WriteFile(path, []byte(line+"\n"+sub+"\n"), 0o600))
	usage, rows, ok := ClaudeUsage(path)
	require.True(t, ok)
	require.Len(t, rows, 2)
	p := Push{Version: PushVersion, Findings: Findings(path), Model: TranscriptModel(path), Tokens: &usage, Usage: rows}
	require.NoError(t, p.Validate())
	require.Len(t, []rune(p.Findings), MaxFindingsRunes)
	require.NoError(t, Push{Version: PushVersion, Findings: Fallback}.Validate())
	require.NoError(t, Push{Version: PushVersion, Findings: CodexStopFindings(long, "")}.Validate())
}

// The wire names are a frozen, additive contract between `seam hook` and the
// daemon: a rename here strands every client of the other release.
func TestPush_WireNames(t *testing.T) {
	row := core.UsageBucket{Bucket: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC), Model: "m", Thread: core.UsageThreadMain,
		Input: 1, Cached: 1, CacheCreation: 1, Output: 1, Messages: 1, MinuteMask: 1}
	raw, err := json.Marshal(Push{Version: 1, Model: "m", Findings: "f", Tokens: &core.TokenUsage{}, GitHead: "h",
		Plan: &PlanFile{Basename: "b", Content: "c"}, Prompt: "p", Report: "r", Usage: []core.UsageBucket{row}})
	require.NoError(t, err)
	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &keys))
	got := make([]string, 0, len(keys))
	for k := range keys {
		got = append(got, k)
	}
	require.ElementsMatch(t, []string{"version", "model", "findings", "tokens", "git_head", "plan", "prompt", "report", "usage"}, got)
	require.Equal(t, "seamless_capture", Field)
	require.Equal(t, "X-Seamless-Capture-Refused", RefusedHeader)
	// A usage row's own names.
	var rows []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(keys["usage"], &rows))
	require.Len(t, rows, 1)
	rowKeys := make([]string, 0, len(rows[0]))
	for k := range rows[0] {
		rowKeys = append(rowKeys, k)
	}
	require.ElementsMatch(t, []string{"bucket", "model", "thread", "input", "cached", "cacheCreation", "output",
		"messages", "minuteMask"}, rowKeys)
	require.JSONEq(t, `"2026-11-20T09:00:00Z"`, string(rows[0]["bucket"]))
}

func TestPlanFilePath(t *testing.T) {
	plans := filepath.Join(string(filepath.Separator)+"home", "owner", ".claude", "plans")
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{filepath.Join(plans, "example-plan.md"), filepath.Join(plans, "example-plan.md"), true},
		{filepath.Join(plans, "sub", "example-plan.md"), "", false},
		{filepath.Join(plans, "example-plan.txt"), "", false},
		{filepath.Join(plans, "..", "example-plan.md"), "", false},
		{filepath.Join(plans, "bad:name.md"), "", false},
		{"", "", false},
	} {
		got, ok := PlanFilePath(plans, tc.raw)
		require.Equal(t, tc.ok, ok, tc.raw)
		require.Equal(t, tc.want, got, tc.raw)
	}
	_, ok := PlanFilePath("", filepath.Join(plans, "example-plan.md"))
	require.False(t, ok, "no plans dir: nothing is a plan file")
	require.Equal(t, "example-plan", PlanBasename(filepath.Join(plans, "example-plan.md")))
}
