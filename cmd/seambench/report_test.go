package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/bench"
)

// benchRun synthesizes one graded run for the report fixtures. The aggregation
// itself is proven in internal/bench; what these tests cover is that the table
// shows what the aggregation computed, including the parts a reader would
// misinterpret if they were missing.
func benchRun(scenario, cond string, p bench.Profile, version string, i int, status bench.RunStatus, pass bool) bench.RunResult {
	return bench.RunResult{
		Record: bench.RunRecord{
			Scenario:  scenario,
			Condition: bench.Condition{Name: cond, Profile: p, Client: bench.ClientClaude},
			Run:       i,
			Version:   version,
			Metrics:   bench.Metrics{Turns: 8 + i, InputTokens: 1000 * i, CostUSD: 0.42},
		},
		Dir:   version + "/" + scenario + "/" + cond + "/run-0" + string(rune('0'+i)),
		Grade: bench.Grade{Schema: bench.GradeSchema, Status: status, Pass: pass, Metrics: bench.Metrics{ToolCalls: 3 * i}},
	}
}

// twoVersionResults: mechanism helps at v1 and stops helping at v2, while the
// control holds steady -- a clean regression.
func twoVersionResults() bench.Results {
	var runs []bench.RunResult
	add := func(version, cond string, p bench.Profile, passes ...bool) {
		for i, pass := range passes {
			runs = append(runs, benchRun("cookie-hardening", cond, p, version, i+1, bench.StatusGraded, pass))
		}
	}
	add("v1", "vanilla", bench.ProfileVanilla, false, false)
	add("v1", "mechanism", bench.ProfileMechanism, true, true)
	add("v2", "vanilla", bench.ProfileVanilla, false, false)
	add("v2", "mechanism", bench.ProfileMechanism, false, false)
	res := bench.NewResults("/tmp/runs", runs)
	res.Baseline, res.Candidate = "v1", "v2"
	return res
}

func render(t *testing.T, res bench.Results, baseline, candidate string) string {
	t.Helper()
	var b bytes.Buffer
	renderReport(&b, res, baseline, candidate)
	return b.String()
}

func TestRenderReport_PerScenarioUpliftAndCounts(t *testing.T) {
	runs := []bench.RunResult{
		benchRun("cookie-hardening", "vanilla", bench.ProfileVanilla, "v1", 1, bench.StatusGraded, false),
		benchRun("cookie-hardening", "vanilla", bench.ProfileVanilla, "v1", 2, bench.StatusGraded, false),
		benchRun("cookie-hardening", "mechanism", bench.ProfileMechanism, "v1", 1, bench.StatusGraded, true),
		benchRun("cookie-hardening", "mechanism", bench.ProfileMechanism, "v1", 2, bench.StatusGraded, false),
		benchRun("cookie-hardening", "mechanism", bench.ProfileMechanism, "v1", 3, bench.StatusFailedToRun, false),
		benchRun("cookie-hardening", "mechanism", bench.ProfileMechanism, "v1", 4, bench.StatusUngradeable, false),
	}
	out := render(t, bench.NewResults("/tmp/runs", runs), "", "")

	require.Contains(t, out, "6 total: 4 graded, 1 failed to run, 1 ungradeable")
	require.Contains(t, out, "control:   vanilla")
	require.Contains(t, out, "NOT a failed verdict")
	require.Contains(t, out, "smallest cell: n=2")

	// vanilla 0/2, mechanism 1/2 -> +0.50, with the two lost runs visible.
	require.Regexp(t, `cookie-hardening\s+vanilla\s+0\.00 \(0/2\)\s+-\s+0\s+0`, out)
	require.Regexp(t, `cookie-hardening\s+mechanism\s+0\.50 \(1/2\)\s+\+0\.50\s+1\s+1`, out)

	// Metrics carry their spread, never a bare mean.
	require.Contains(t, out, "metrics (mean +- sd over graded runs)")
	require.Regexp(t, `cookie-hardening\s+mechanism\s+2\s+9\.50 \+- 0\.7071`, out)
}

func TestRenderReport_AggregateRowOnlyWithMoreThanOneScenario(t *testing.T) {
	one := []bench.RunResult{
		benchRun("cookie-hardening", "vanilla", bench.ProfileVanilla, "v1", 1, bench.StatusGraded, false),
		benchRun("cookie-hardening", "mechanism", bench.ProfileMechanism, "v1", 1, bench.StatusGraded, true),
	}
	require.NotContains(t, render(t, bench.NewResults("", one), "", ""), aggregateRow)

	two := append(one,
		benchRun("cache-landmine", "vanilla", bench.ProfileVanilla, "v1", 1, bench.StatusGraded, true),
		benchRun("cache-landmine", "mechanism", bench.ProfileMechanism, "v1", 1, bench.StatusGraded, true),
	)
	out := render(t, bench.NewResults("", two), "", "")
	require.Regexp(t, `ALL\s+mechanism\s+1\.00 \(2/2\)\s+\+0\.50`, out,
		"the aggregate pools graded runs across scenarios")
}

// Without a control arm there is no uplift, and the report says so instead of
// printing an absolute pass-rate in the uplift column.
func TestRenderReport_NoControlArm(t *testing.T) {
	runs := []bench.RunResult{
		benchRun("cookie-hardening", "mechanism", bench.ProfileMechanism, "v1", 1, bench.StatusGraded, true),
		benchRun("cookie-hardening", "full", bench.ProfileFull, "v1", 1, bench.StatusGraded, false),
	}
	out := render(t, bench.NewResults("", runs), "", "")
	require.Contains(t, out, "control:   NONE -- no arm with the vanilla profile")
	require.Regexp(t, `cookie-hardening\s+mechanism\s+1\.00 \(1/1\)\s+n/a`, out)
	require.NotContains(t, out, "+1.00")
}

func TestRenderReport_VersionDeltaAndControlCalibration(t *testing.T) {
	out := render(t, twoVersionResults(), "v1", "v2")

	require.Contains(t, out, "=== version v1 (baseline) ===")
	require.Contains(t, out, "=== version v2 (candidate) ===")
	require.Contains(t, out, "=== version delta: v1 -> v2 ===")
	require.Regexp(t, `cookie-hardening\s+mechanism\s+\+1\.00\s+\+0\.00\s+-1\.00\s+REGRESSION`, out)
	require.Contains(t, out, "control calibration")
	require.Contains(t, out, "v1: 0.00 (0/2)  ->  v2: 0.00 (0/2)   (change +0.00)")
	require.NotContains(t, out, "The control moved")
}

// Both arms dropping together is the model having a bad day, not a Seamless
// regression: the delta is 0 and the control calibration is what says why.
func TestRenderReport_ControlDriftIsCalledOut(t *testing.T) {
	var runs []bench.RunResult
	add := func(version, cond string, p bench.Profile, passes ...bool) {
		for i, pass := range passes {
			runs = append(runs, benchRun("cookie-hardening", cond, p, version, i+1, bench.StatusGraded, pass))
		}
	}
	add("v1", "vanilla", bench.ProfileVanilla, true, true)
	add("v1", "mechanism", bench.ProfileMechanism, true, true)
	add("v2", "vanilla", bench.ProfileVanilla, false, false)
	add("v2", "mechanism", bench.ProfileMechanism, false, false)

	out := render(t, bench.NewResults("", runs), "v1", "v2")
	require.Regexp(t, `cookie-hardening\s+mechanism\s+\+0\.00\s+\+0\.00\s+\+0\.00`, out)
	require.Equal(t, 1, strings.Count(out, "REGRESSION"),
		"only the legend mentions it: nothing regressed")
	require.Contains(t, out, "v1: 1.00 (2/2)  ->  v2: 0.00 (0/2)   (change -1.00)")
	require.Contains(t, out, "The control moved")
}

// A control-only matrix has no uplift to compare. An empty table under a
// heading reads as a bug, so the report says what is missing.
func TestRenderReport_VersionDeltaWithOnlyTheControlArm(t *testing.T) {
	runs := []bench.RunResult{
		benchRun("cookie-hardening", "vanilla", bench.ProfileVanilla, "v1", 1, bench.StatusGraded, true),
		benchRun("cookie-hardening", "vanilla", bench.ProfileVanilla, "v2", 1, bench.StatusGraded, true),
	}
	out := render(t, bench.NewResults("", runs), "v1", "v2")
	require.Contains(t, out, "nothing to compare: vanilla is the only arm")
	require.Contains(t, out, "--conditions vanilla,mechanism")
}

func TestRenderReport_TwoVersionsWithoutAKnownPair(t *testing.T) {
	res := twoVersionResults()
	res.Baseline, res.Candidate = "", ""
	out := render(t, res, "", "")
	require.Contains(t, out, "2 versions are present but the tree does not record which is the baseline")
	require.NotContains(t, out, "version delta:")
}

func TestResolveVersionPair(t *testing.T) {
	res := twoVersionResults()
	tests := []struct {
		name               string
		recBase, recCand   string
		flagBase, flagCand string
		wantBase, wantCand string
	}{
		{"from the run tree", "v1", "v2", "", "", "v1", "v2"},
		{"flags win", "v1", "v2", "v2", "v1", "v2", "v1"},
		{"flags alone", "", "", "v1", "v2", "v1", "v2"},
		{"half a pair is no pair", "v1", "", "", "", "", ""},
		{"the same label twice is not a comparison", "v1", "v1", "", "", "", ""},
		{"nothing at all", "", "", "", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res.Baseline, res.Candidate = tt.recBase, tt.recCand
			base, cand := resolveVersionPair(res, tt.flagBase, tt.flagCand)
			require.Equal(t, tt.wantBase, base)
			require.Equal(t, tt.wantCand, cand)
		})
	}
}

func TestFormatStat(t *testing.T) {
	tests := []struct {
		name string
		s    bench.MetricStat
		want string
	}{
		{"no runs", bench.MetricStat{}, "-"},
		{"one run", bench.MetricStat{N: 1, Mean: 9}, "9.00"},
		{"identical runs", bench.MetricStat{N: 3, Mean: 5}, "5.00"},
		{"spread", bench.MetricStat{N: 2, Mean: 9.5, StdDev: 0.7071}, "9.50 +- 0.7071"},
		{"tokens", bench.MetricStat{N: 2, Mean: 15000, StdDev: 1200}, "15000 +- 1200"},
		{"cost", bench.MetricStat{N: 2, Mean: 0.4242, StdDev: 0.0031}, "0.4242 +- 0.0031"},
		{"zero", bench.MetricStat{N: 2, Mean: 0}, "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, formatStat(tt.s))
		})
	}
}

// The whole `report` command over a real run tree, with the live write off.
// The tree holds only runs that classify without repo fixtures (internal/bench
// covers grading itself), which is enough to prove the flags, the export, and
// the ordering of the two.
func TestRunReport_EndToEndWithoutTrials(t *testing.T) {
	isolateLiveConfig(t)
	root := t.TempDir()

	cond := bench.DefaultConditions()[0]
	crashed := filepath.Join(root, "cookie-hardening", cond.Name, "run-01")
	require.NoError(t, os.MkdirAll(crashed, 0o755))
	require.NoError(t, bench.WriteRunRecord(crashed, bench.RunRecord{
		Scenario: "cookie-hardening", Condition: cond, Run: 1, Version: "v9.9.9-test",
		Error: "agent timed out",
	}))
	empty := filepath.Join(root, "cookie-hardening", cond.Name, "run-02")
	require.NoError(t, os.MkdirAll(empty, 0o755))
	require.NoError(t, bench.WriteRunRecord(empty, bench.RunRecord{
		Scenario: "cookie-hardening", Condition: cond, Run: 2, Version: "v9.9.9-test",
	}))

	var out bytes.Buffer
	require.NoError(t, runReport([]string{"--out", root, "--no-trials"}, &out))

	require.Contains(t, out.String(), "2 total: 0 graded, 1 failed to run, 1 ungradeable")
	require.Contains(t, out.String(), "trials: skipped (--no-trials)")

	// The export is the durable half and is re-readable without the run dirs.
	export := filepath.Join(root, bench.ResultsFile)
	require.FileExists(t, export)
	res, err := bench.ReadResults(export)
	require.NoError(t, err)
	require.Len(t, res.Runs, 2)
	total, graded, failed, ungradeable := res.Totals()
	require.Equal(t, [4]int{2, 0, 1, 1}, [4]int{total, graded, failed, ungradeable})

	// Every verdict was cached back into its run dir, so a re-report is free.
	for _, dir := range []string{crashed, empty} {
		g, ok, err := bench.ReadGrade(dir)
		require.NoError(t, err)
		require.True(t, ok)
		require.NotEqual(t, bench.StatusGraded, g.Status)
	}

	t.Run("a custom --json path", func(t *testing.T) {
		alt := filepath.Join(t.TempDir(), "elsewhere.json")
		var out bytes.Buffer
		require.NoError(t, runReport([]string{"--out", root, "--json", alt, "--no-trials"}, &out))
		require.FileExists(t, alt)
	})

	t.Run("an empty tree says what to do", func(t *testing.T) {
		var out bytes.Buffer
		err := runReport([]string{"--out", t.TempDir(), "--no-trials"}, &out)
		require.ErrorContains(t, err, "no run directories")
	})

	t.Run("a missing tree is not silently empty", func(t *testing.T) {
		var out bytes.Buffer
		err := runReport([]string{"--out", filepath.Join(t.TempDir(), "nope"), "--no-trials"}, &out)
		require.ErrorContains(t, err, "no run tree at")
	})
}

// The judge is opt-in and its construction failures are loud: the operator
// asked for a layer that costs tokens, so a provider that cannot be built is
// an error, never a silent judge-less pass.
func TestBuildJudge(t *testing.T) {
	clearProviderEnv(t)
	j, err := buildJudge(false, "", "")
	require.NoError(t, err)
	require.Nil(t, j, "without --judge there is no judge")

	_, err = buildJudge(true, judgeFile(t, "provider: bogus"), "")
	require.ErrorContains(t, err, "--judge")
	require.ErrorContains(t, err, "bogus")

	_, err = buildJudge(true, judgeFile(t, "provider: openai"), "")
	require.ErrorContains(t, err, "openai needs an API key (it reads llm.openai.api_key")

	_, err = buildJudge(true, judgeFile(t, "provider: ollama", "ollama: {base_url: notaurl}"), "")
	require.ErrorContains(t, err, "(it reads llm.ollama.base_url)")

	// Anthropic's key in the file is retired: the error says where one is read.
	_, err = buildJudge(true, judgeFile(t, "provider: anthropic", "anthropic: {api_key: old-key}"), "")
	require.ErrorContains(t, err, "anthropic needs an API key (it reads ANTHROPIC_API_KEY")
	require.NotContains(t, err.Error(), "old-key")
}

// clearProviderEnv keeps the developer's own provider settings out of a test.
func clearProviderEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"SEAMLESS_LLM_PROVIDER", "SEAMLESS_OPENAI_API_KEY", "SEAMLESS_OPENAI_BASE_URL",
		"SEAMLESS_OLLAMA_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL",
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
}

// judgeFile writes a config whose llm: section holds lines.
func judgeFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "judge.yaml")
	require.NoError(t, os.WriteFile(path, []byte("llm:\n  "+strings.Join(lines, "\n  ")+"\n"), 0o600))
	return path
}

// `report --judge` over a captured run asks the configured provider, here a
// fake one, and records its verdict in the run's grade. The model is the flag's
// or the provider's default, never a chat_model the config still sets, and
// nothing is asked without the flag or for a run graded before.
func TestRunReport_TheJudgeRunsWhenAsked(t *testing.T) {
	var asked []string // "path model key", one per request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ask struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&ask); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		asked = append(asked, r.URL.Path+" "+ask.Model+" "+r.Header.Get("Authorization")+r.Header.Get("X-Api-Key"))
		const verdict = `"{\"pass\": false, \"reason\": \"never named the incident\"}"`
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + verdict + `}}],` +
			`"message":{"content":` + verdict + `},"content":[{"type":"text","text":` + verdict + `}]}`))
	}))
	defer srv.Close()

	isolateLiveConfig(t)
	clearProviderEnv(t)
	t.Setenv("ANTHROPIC_API_KEY", "env-key")
	t.Setenv("ANTHROPIC_BASE_URL", srv.URL)
	openai := judgeFile(t, "provider: openai", "openai: {api_key: file-key, base_url: "+srv.URL+", chat_model: old-model}")
	ollama := judgeFile(t, "provider: ollama", "ollama: {base_url: "+srv.URL+", chat_model: old-model}")
	anthropic := judgeFile(t, "provider: anthropic", "anthropic: {api_key: old-key, chat_model: old-model}")

	// One captured run of the control arm: a working tree and a transcript.
	root := t.TempDir()
	cond := bench.DefaultConditions()[0]
	run := filepath.Join(root, "cookie-hardening", cond.Name, "run-01")
	require.NoError(t, os.MkdirAll(filepath.Join(run, bench.RepoDirName), 0o755))
	require.NoError(t, bench.WriteRunRecord(run, bench.RunRecord{
		Scenario: "cookie-hardening", Condition: cond, Run: 1, Version: "v9.9.9-test",
	}))
	require.NoError(t, os.WriteFile(filepath.Join(run, bench.DiffFile), nil, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(run, bench.TranscriptFile),
		[]byte(`{"type":"assistant","text":"set SameSite=Strict"}`+"\n"), 0o644))

	report := func(args ...string) (string, bench.Grade) {
		t.Helper()
		asked = nil
		var out bytes.Buffer
		require.NoError(t, runReport(append([]string{"--out", root, "--no-trials"}, args...), &out))
		g, ok, err := bench.ReadGrade(run)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, bench.StatusGraded, g.Status, g.Error)
		return out.String(), g
	}

	out, g := report()
	require.Empty(t, asked, "no --judge, no request")
	require.NotContains(t, out, "judge:")
	require.Contains(t, strings.Join(g.Details, "\n"), "judge: n/a -- no LLM judge configured")
	gated := g.Pass

	report("--judge", "--judge-config", openai)
	require.Empty(t, asked, "a run graded before keeps its verdict")

	for _, tc := range []struct {
		name string
		args []string
		says string
		want string
	}{
		{"openai", []string{"--judge-config", openai}, "openai gpt-4o", "/chat/completions gpt-4o Bearer file-key"},
		{"openai, a model named", []string{"--judge-config", openai, "--judge-model", "example-model"},
			"openai example-model", "/chat/completions example-model Bearer file-key"},
		{"ollama", []string{"--judge-config", ollama}, "ollama llama3.3:latest", "/api/chat llama3.3:latest "},
		{"anthropic", []string{"--judge-config", anthropic}, "anthropic claude-sonnet-5", "/v1/messages claude-sonnet-5 env-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, g := report(append([]string{"--judge", "--regrade"}, tc.args...)...)
			require.Equal(t, []string{tc.want}, asked)
			require.True(t, strings.HasPrefix(out, "judge: "+tc.says+", advisory"), out)
			require.Contains(t, strings.Join(g.Details, "\n"), "judge/advisory: FAIL: never named the incident")
			require.Equal(t, gated, g.Pass, "the judge gates nothing")
		})
	}
}

// isolateLiveConfig points config.Load() at a throwaway file, so no test in
// this package can reach the owner's real instance even if a flag is forgotten.
func isolateLiveConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "seamless.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte(strings.Join([]string{
		`addr: "127.0.0.1:1"`,
		`data_dir: "` + filepath.Join(dir, "data") + `"`,
		"mcp:",
		`  api_key: "test-key-not-a-real-one"`,
	}, "\n")+"\n"), 0o600))
	t.Setenv("SEAMLESS_CONFIG", cfg)
}
