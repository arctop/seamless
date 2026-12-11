package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// fxPending is the console's pending answer: a week with three reports, one
// rated, two to rate, the oldest one shown.
const fxPending = `{"window":{"since":"2026-12-03T00:00:00Z","until":"2026-12-10T00:00:00Z","label":"last 7 days"},` +
	`"reports":3,"rated":1,"unrated":2,"selected":2,"limit":1,"estimateTokens":12345,"items":[` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM1","ts":"2999-01-01T00:00:00Z","project":"example-project","type":"shell-trap",` +
	`"text":"a bare == in zsh died","memories":["zsh-equals-expansion"]}],` +
	`"causes":[{"key":"shell-quoting","count":4,"last":"2999-01-01T00:00:00Z"}],` +
	`"actions":[{"key":"quote-the-equals","title":"t","kind":"memory-edit","state":"open","analysis":"01KAAAAAAAAAAAAAAAAAAAAAAA"},` +
	`{"key":"old-one","title":"t","kind":"process","state":"done","analysis":"01KAAAAAAAAAAAAAAAAAAAAAAA"}],` +
	`"lastAnalysis":{"id":"01KAAAAAAAAAAAAAAAAAAAAAAA","at":"2999-01-01T00:00:00Z","since":"","until":"2026-12-03T00:00:00Z"},` +
	`"scale":[],"actionKinds":[],"memoryVerdicts":[]}`

const fxPendingNone = `{"window":{"since":"","until":"2026-12-10T00:00:00Z","label":"all time"},"reports":4,"rated":4,"unrated":0,` +
	`"selected":0,"limit":50,"estimateTokens":0,"items":[],"causes":[],"actions":[],"scale":[],"actionKinds":[],"memoryVerdicts":[]}`

func mishapsImpactFixture(t *testing.T) *daemonFixture {
	return newDaemonFixture(t, nil, map[string]string{
		"GET /console/mishaps/pending?limit=1&since=7d":   fxPending,
		"GET /console/mishaps/pending?project=global":     fxPendingNone,
		"POST /console/mishaps/ratings":                   `{"rated":2,"rerated":1}`,
		"POST /console/mishaps/analyses":                  `{"id":"01KAAAAAAAAAAAAAAAAAAAAAAB","href":"/console/mishaps?tab=insights&analysis=01KAAAAAAAAAAAAAAAAAAAAAAB","reports":9,"rated":8,"unrated":1}`,
		"POST /console/mishaps/actions?format=json":       `{"key":"quote-the-equals","state":"done"}`,
		"GET /console/mishaps?format=json&impact=unrated": fxMishapsRated,
	}, fxHealthz)
}

// fxMishapsRated is a list where a review rated one report of two.
const fxMishapsRated = `{"windowLabel":"all time","total":2,"shown":2,"types":[],"mishaps":[` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM1","ts":"2999-01-01T00:00:00Z","type":"shell-trap","text":"a bare == in zsh died","project":"example-project",` +
	`"rating":{"impact":"minor","why":"w","ratedAt":"2999-01-01T00:00:00Z"}},` +
	`{"id":"01KMMMMMMMMMMMMMMMMMMMMMM2","ts":"2999-01-01T00:00:00Z","text":"pkill matched the live daemon","project":"example-project"}` +
	`],"memories":[]}`

// pending prints the window, its counts, the estimate, each report with the
// id a rating names, and what the review reuses.
func TestMishapsPending_WindowEstimateAndIDs(t *testing.T) {
	fx := mishapsImpactFixture(t)
	out, errb, code := fx.run(t, "mishaps", "pending", "--since", "7d", "--limit", "1")
	require.Equal(t, 0, code, errb)
	require.Contains(t, out, "last 7 days: 3 reports, 1 rated, 2 not rated\n")
	require.Contains(t, out, "window: since 2026-12-03T00:00:00Z until 2026-12-10T00:00:00Z\n")
	require.Contains(t, out, "rating 2 reports and writing the analysis takes about 12k tokens\n")
	require.Contains(t, out, "to rate, the oldest 1 of 2:\n  01KMMMMMMMMMMMMMMMMMMMMMM1  ")
	require.Contains(t, out, "a bare == in zsh died  (names zsh-equals-expansion)\n")
	require.Contains(t, out, "cause keys in use: shell-quoting (4)\n")
	require.Contains(t, out, "open actions: quote-the-equals\n")
	require.NotContains(t, out, "old-one", "a done action is not open")
	require.Contains(t, out, "last analysis: 01KAAAAAAAAAAAAAAAAAAAAAAA")

	out, errb, code = fx.run(t, "mishaps", "pending", "--project", "global")
	require.Equal(t, 0, code, errb)
	require.Contains(t, out, "all time: 4 reports, 4 rated, 0 not rated\n")
	require.Contains(t, out, "since the first report")
	require.Contains(t, out, "Nothing to rate.")

	out, errb, code = fx.run(t, "mishaps", "pending", "--since", "7d", "--limit", "1", "--json")
	require.Equal(t, 0, code, errb)
	require.Equal(t, fxPending+"\n", out)
}

// rate and analysis send the file's document as the form's doc field and
// print what the daemon did; - reads stdin; a missing --file is refused
// before anything is sent.
func TestMishapsRateAndAnalysis_SendTheDocument(t *testing.T) {
	fx := mishapsImpactFixture(t)
	dir := t.TempDir()
	ratings := `{"ratings":[{"id":"01KMMMMMMMMMMMMMMMMMMMMMM1","impact":"minor","why":"w"}]}`
	path := filepath.Join(dir, "ratings.json")
	require.NoError(t, os.WriteFile(path, []byte(ratings), 0o600))
	out, errb, code := fx.run(t, "mishaps", "rate", "--file", path)
	require.Equal(t, 0, code, errb)
	require.Equal(t, "rated 2 reports (1 rated again)\n", out)
	require.Equal(t, ratings, fx.form("POST /console/mishaps/ratings").Get("doc"))

	analysis := `{"headline":"h"}`
	path = filepath.Join(dir, "analysis.json")
	require.NoError(t, os.WriteFile(path, []byte(analysis), 0o600))
	out, errb, code = fx.run(t, "mishaps", "analysis", "--file", path)
	require.Equal(t, 0, code, errb)
	require.Equal(t, "saved analysis 01KAAAAAAAAAAAAAAAAAAAAAAB over 9 reports (8 rated, 1 not rated)\n"+
		"the console shows it at /console/mishaps?tab=insights&analysis=01KAAAAAAAAAAAAAAAAAAAAAAB\n", out)
	require.Equal(t, analysis, fx.form("POST /console/mishaps/analyses").Get("doc"))

	_, errb, code = fx.run(t, "mishaps", "rate")
	require.NotEqual(t, 0, code)
	require.Contains(t, errb, "--file is required")
}

// action posts the key, the state and the analysis; a state outside the
// three is refused before anything is sent.
func TestMishapsAction_PostsTheDecision(t *testing.T) {
	fx := mishapsImpactFixture(t)
	out, errb, code := fx.run(t, "mishaps", "action", "quote-the-equals", "done", "--analysis", "01KAAAAAAAAAAAAAAAAAAAAAAA")
	require.Equal(t, 0, code, errb)
	require.Equal(t, "action quote-the-equals: done\n", out)
	form := fx.form("POST /console/mishaps/actions?format=json")
	require.Equal(t, "quote-the-equals", form.Get("key"))
	require.Equal(t, "done", form.Get("state"))
	require.Equal(t, "01KAAAAAAAAAAAAAAAAAAAAAAA", form.Get("analysis"))

	_, errb, code = fx.run(t, "mishaps", "action", "quote-the-equals", "finished", "--analysis", "01KAAAAAAAAAAAAAAAAAAAAAAA")
	require.NotEqual(t, 0, code)
	require.Contains(t, errb, `invalid state "finished": valid values are done, dismissed, open`)
	_, errb, code = fx.run(t, "mishaps", "action", "quote-the-equals", "done")
	require.NotEqual(t, 0, code)
	require.Contains(t, errb, "--analysis is required")
}

// --impact reaches the console, and once a review rated a listed report each
// line says its impact ("-" for one not rated).
func TestMishaps_ImpactColumnOnceRated(t *testing.T) {
	fx := mishapsImpactFixture(t)
	out, errb, code := fx.run(t, "mishaps", "--impact", "unrated")
	require.Equal(t, 0, code, errb)
	require.Contains(t, out, "\n2 unrated reports:\n")
	require.Contains(t, out, "  now   minor     shell-trap       example-project a bare == in zsh died\n")
	require.Contains(t, out, "  now   -         untyped          example-project pkill matched the live daemon\n")

	_, err := parse(commands(), []string{"mishaps", "--impact", "catastrophic"})
	require.ErrorContains(t, err, "valid values are near-miss, minor, major, severe, unrated")
}
