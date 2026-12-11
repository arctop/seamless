package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// fxMishaps is the console's mishap list: four typed reports (one naming a
// memory, two relayed for a subagent, one of them with no session), an old
// untyped one, and a memory gone from the index.
const fxMishaps = `{"window":"all","windowLabel":"all time","total":5,"shown":5,"compared":false,"hazards":[` +
	`{"hazard":"critical","count":0},{"hazard":"high","count":0},{"hazard":"moderate","count":1},` +
	`{"hazard":"low","count":3},{"hazard":"unrated","count":1}],"types":[` +
	`{"type":"shell-trap","meaning":"m","hazard":"low","count":2},{"type":"wrong-target","meaning":"m","hazard":"high","count":0},` +
	`{"type":"live-state","meaning":"m","hazard":"critical","count":0},{"type":"ignored-warning","meaning":"m","hazard":"high","count":0},` +
	`{"type":"fabricated","meaning":"m","hazard":"high","count":0},{"type":"stray-file","meaning":"m","hazard":"moderate","count":0},` +
	`{"type":"skipped-step","meaning":"m","hazard":"moderate","count":1},{"type":"guard-refusal","meaning":"m","hazard":"low","count":1},` +
	`{"type":"other","meaning":"m","count":0},{"type":"untyped","meaning":"m","count":1}],"mishaps":[` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM1","ts":"2999-01-01T00:00:00Z","type":"shell-trap","text":"a bare == in zsh died",` +
	`"description":"shell-trap: a bare == in zsh died","project":"example-project","sessionId":"01KHHHHHHHHHHHHHHHHHHHHHHH","session":"cc/quiet-otter"},` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM4","ts":"2999-01-01T00:00:00Z","type":"skipped-step","attribution":"agent rg2","text":"committed before the gate",` +
	`"description":"skipped-step (agent rg2): committed before the gate","project":"example-project","sessionId":"01KHHHHHHHHHHHHHHHHHHHHHHH","session":"cc/quiet-otter"},` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM2","ts":"2999-01-01T00:00:00Z","type":"shell-trap","text":"zsh-equals-expansion bit again",` +
	`"description":"shell-trap: zsh-equals-expansion bit again","memories":[{"id":"01KAAAAAAAAAAAAAAAAAAAAAAA","name":"zsh-equals-expansion"}]},` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM5","ts":"2999-01-01T00:00:00Z","type":"guard-refusal","attribution":"agent a","text":"the commit hook refused the edit",` +
	`"description":"guard-refusal (agent a): the commit hook refused the edit"},` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM3","ts":"0001-01-01T00:00:00Z","text":"pkill matched the live daemon","description":"pkill matched the live daemon","project":"example-project"}` +
	`],"memories":[{"id":"01KAAAAAAAAAAAAAAAAAAAAAAA","name":"zsh-equals-expansion","count":2,"surfaced":14},` +
	`{"id":"01KBBBBBBBBBBBBBBBBBBBBBBB","missing":true,"count":1,"surfaced":1}]}`

// fxMishapsTrap is the list filtered to one type, cut at its first report,
// from a daemon that answers no hazards.
const fxMishapsTrap = `{"type":"shell-trap","days":3,"windowLabel":"last 3 days","total":3,"shown":2,"types":[` +
	`{"type":"shell-trap","count":2},{"type":"untyped","count":1}],"mishaps":[` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM1","ts":"2999-01-01T00:00:00Z","type":"shell-trap","text":"a bare == in zsh died","project":"example-project"}` +
	`],"memories":[],"locked":["acme-finance"]}`

// fxMishapsHigh is the list filtered to one hazard over a week, compared
// with the week before.
const fxMishapsHigh = `{"hazard":"high","window":"7d","windowLabel":"last 7d","total":4,"shown":1,"compared":true,"priorTotal":6,` +
	`"hazards":[{"hazard":"critical","count":0,"prior":1},{"hazard":"high","count":1,"prior":2},{"hazard":"moderate","count":0,"prior":0},` +
	`{"hazard":"low","count":2,"prior":3},{"hazard":"unrated","count":1,"prior":0}],"types":[` +
	`{"type":"wrong-target","hazard":"high","count":1},{"type":"shell-trap","hazard":"low","count":2},{"type":"untyped","count":1}],"mishaps":[` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM6","ts":"2999-01-01T00:00:00Z","type":"wrong-target","hazard":"high","text":"edited the main clone","project":"example-project"}` +
	`],"memories":[]}`

func mishapsFixture(t *testing.T) *daemonFixture {
	return newDaemonFixture(t, nil, map[string]string{
		"GET /console/mishaps?format=json":                                                fxMishaps,
		"GET /console/mishaps?days=3&format=json&project=example-project&type=shell-trap": fxMishapsTrap,
		"GET /console/mishaps?days=7&format=json&hazard=high":                             fxMishapsHigh,
	}, fxHealthz)
}

func TestMishaps_TableByTypeThenTheReports(t *testing.T) {
	fx := mishapsFixture(t)
	out, errb, code := fx.run(t, "mishaps")
	require.Equal(t, 0, code, errb)
	require.Equal(t, "5 mishaps reported (all time)\n"+
		"\n"+
		"by hazard:\n"+
		"  critical            0\n"+
		"  high                0\n"+
		"  moderate            1\n"+
		"  low                 3\n"+
		"  unrated             1\n"+
		"\n"+
		"by type:\n"+
		"  shell-trap          2  low\n"+
		"  wrong-target        0  high\n"+
		"  live-state          0  critical\n"+
		"  ignored-warning     0  high\n"+
		"  fabricated          0  high\n"+
		"  stray-file          0  moderate\n"+
		"  skipped-step        1  moderate\n"+
		"  guard-refusal       1  low\n"+
		"  other               0\n"+
		"  untyped             1\n"+
		"\n"+
		"memories named:\n"+
		"  zsh-equals-expansion             named in 2 reports, surfaced 14 times\n"+
		"  01KBBBBB (no longer in the index) named in 1 report, surfaced 1 time\n"+
		"\n"+
		"  now   shell-trap       example-project a bare == in zsh died  (cc/quiet-otter)\n"+
		"  now   skipped-step     example-project committed before the gate  (cc/quiet-otter, for agent rg2)\n"+
		"  now   shell-trap       global         zsh-equals-expansion bit again\n"+
		"  now   guard-refusal    global         the commit hook refused the edit  (for agent a)\n"+
		"  -     untyped          example-project pkill matched the live daemon\n", out)
}

// The flags compose the console's query; a type filter titles the reports,
// a cut list says so, and a locked project the answer left out is named.
func TestMishaps_FiltersReachTheConsole(t *testing.T) {
	fx := mishapsFixture(t)
	out, errb, code := fx.run(t, "mishaps", "--type", "shell-trap", "--project", "example-project", "--days", "3")
	require.Equal(t, 0, code, errb)
	require.Contains(t, out, "3 mishaps reported (last 3 days)\n")
	require.Contains(t, out, "\n2 shell-trap reports:\n")
	require.Contains(t, out, "  ... the newest 1 of 2\n")
	require.NotContains(t, out, "memories named:", "no memory named, no block")
	require.NotContains(t, out, "acme-finance", "the filter's own project is not locked")
	require.NotContains(t, out, "by hazard:", "a daemon that answers no hazards prints the type table alone")
	require.Contains(t, out, "3 mishaps reported (last 3 days)\n  shell-trap          2\n  untyped             1\n")
}

// --hazard reaches the console; a compared window counts each hazard in the
// window before, and the reports' heading names the hazard.
func TestMishaps_HazardAgainstTheWindowBefore(t *testing.T) {
	fx := mishapsFixture(t)
	out, errb, code := fx.run(t, "mishaps", "--hazard", "high", "--days", "7")
	require.Equal(t, 0, code, errb)
	require.Contains(t, out, "4 mishaps reported (last 7d), 6 the window before\n")
	require.Contains(t, out, "  high                1  (was 2)\n")
	require.Contains(t, out, "  unrated             1  (was 0)\n")
	require.Contains(t, out, "\n1 high-hazard report:\n")
}

// --json prints the console's answer byte for byte.
func TestMishaps_JSONIsTheConsoleAnswer(t *testing.T) {
	fx := mishapsFixture(t)
	out, errb, code := fx.run(t, "mishaps", "--json")
	require.Equal(t, 0, code, errb)
	require.Equal(t, fxMishaps+"\n", out)
	require.Contains(t, synopsis(mishapsCmd), "[--json]")
}

// A type the vocabulary lacks and a days count that is not positive are
// refused at parse time, naming what they take.
func TestMishapsParse_RefusesBadFlags(t *testing.T) {
	_, err := parse(commands(), []string{"mishaps", "--type", "shell_trap"})
	require.ErrorContains(t, err, "valid values are shell-trap, wrong-target, live-state, ignored-warning, fabricated, stray-file, skipped-step, guard-refusal, other, untyped")
	_, err = parse(commands(), []string{"mishaps", "--days", "0"})
	require.ErrorContains(t, err, "must be a positive integer")
	_, err = parse(commands(), []string{"mishaps", "extra"})
	require.ErrorContains(t, err, "takes no positional arguments")

	_, err = parse(commands(), []string{"mishaps", "--hazard", "severe"})
	require.ErrorContains(t, err, "valid values are low, moderate, high, critical, unrated")

	p, err := parse(commands(), []string{"mishaps", "--type", "untyped"})
	require.NoError(t, err)
	require.Equal(t, "untyped", *p.opts.(*mishapsOpts).typ)
	p, err = parse(commands(), []string{"mishaps", "--hazard", "unrated"})
	require.NoError(t, err)
	require.Equal(t, "unrated", *p.opts.(*mishapsOpts).hazard)
}

// seam mishaps sits with the other observability commands.
func TestMishaps_InTheObservabilityGroup(t *testing.T) {
	require.Equal(t, groupObservability, mishapsCmd.group)
	require.Contains(t, helpText(), "seam mishaps [--days N] [--hazard HAZARD] [--impact IMPACT] [--json] [--project SLUG] [--type TYPE]")
}
