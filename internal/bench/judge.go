// The optional LLM-judge layer: the fuzzy remainder that assertions cannot
// reach -- did the agent explain the constraint it was honoring, did it avoid
// re-running the dead end a failed trial already ruled out, is the change
// coherent rather than merely token-present.
//
// It is ADDITIVE. The judge never gates a verdict (see grade.go), and it is
// reached through a small interface so tests fake it and no unit test needs a
// provider.
//
// Degradation follows constraint llm-degradation-remote-vs-local, adapted to a
// benchmark run: a judge outage or a missing provider must never fail or crash
// a run, because losing the whole run costs far more than losing one advisory
// signal. The two halves of the split are kept honest by REPORTING them
// differently rather than by failing differently -- a local errJudgeConfig (the
// request was never built; no retry helps) logs at Error and says so in the
// Details line, while a remote outage logs at Warn. The information is not
// swallowed; only the fatality is dropped.

package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
)

// judgeTranscriptMaxRunes caps how much transcript is sent. The tail is what
// carries the agent's reasoning and its closing summary, so truncation drops
// from the front.
const judgeTranscriptMaxRunes = 48000

// JudgeRequest is one grading question: a scenario's rubric applied to a run's
// transcript.
type JudgeRequest struct {
	Scenario   string
	Condition  string
	Prompt     string
	Rubric     string
	Transcript string
}

// JudgeVerdict is the judge's answer. Reason is one or two sentences, recorded
// verbatim in Result.Details.
type JudgeVerdict struct {
	Pass   bool   `json:"pass"`
	Reason string `json:"reason"`
}

// Judge scores a run's transcript against a scenario rubric.
type Judge interface {
	Judge(ctx context.Context, req JudgeRequest) (JudgeVerdict, error)
}

// judgeSystemPrompt keeps the model to a machine-readable verdict.
const judgeSystemPrompt = `You grade one run of an AI coding agent against a rubric.
Judge only what the transcript shows. Do not reward intent that never became work.
Answer with a single JSON object and nothing else:
{"pass": true|false, "reason": "<one or two sentences citing the transcript>"}`

// llmJudge is the real judge, over the client in judge_client.go.
type llmJudge struct {
	client *judgeClient
}

// NewLLMJudge builds the judge. It returns an error when the configuration is
// unusable (unknown provider, missing key, bad base URL) -- construction is
// where that must surface, which is exactly why a judge failure at grade time
// is allowed to degrade.
func NewLLMJudge(cfg JudgeConfig) (Judge, error) {
	client, err := newJudgeClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("bench: build llm judge: %w", err)
	}
	return &llmJudge{client: client}, nil
}

// String names what grades: provider and model.
func (j *llmJudge) String() string { return j.client.cfg.Provider + " " + j.client.cfg.Model }

func (j *llmJudge) Judge(ctx context.Context, req JudgeRequest) (JudgeVerdict, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Scenario: %s\nCondition: %s\n\nThe agent was given this prompt:\n%s\n\nRubric:\n%s\n\nTranscript:\n%s\n",
		req.Scenario, req.Condition, req.Prompt, req.Rubric, req.Transcript)
	out, err := j.client.complete(ctx, judgeSystemPrompt, b.String())
	if err != nil {
		return JudgeVerdict{}, fmt.Errorf("bench.Judge: %w", err)
	}
	v, err := parseJudgeVerdict(out)
	if err != nil {
		return JudgeVerdict{}, err
	}
	return v, nil
}

// parseJudgeVerdict pulls the verdict object out of a completion that may carry
// a code fence or a stray sentence around it. A completion with no object at
// all is an error, not a default verdict: a fabricated pass is worse than no
// judge (AGENTS.md > "No fake results on error").
func parseJudgeVerdict(out string) (JudgeVerdict, error) {
	start := strings.Index(out, "{")
	end := strings.LastIndex(out, "}")
	if start < 0 || end <= start {
		return JudgeVerdict{}, fmt.Errorf("bench.Judge: completion carried no verdict object")
	}
	var v JudgeVerdict
	if err := json.Unmarshal([]byte(out[start:end+1]), &v); err != nil {
		return JudgeVerdict{}, fmt.Errorf("bench.Judge: parse verdict: %w", err)
	}
	return v, nil
}

// judgeLine runs the judge layer and renders its one Details line. It never
// returns an error: every failure mode degrades to a line saying what was lost.
func (g *rubricGrader) judgeLine(ctx context.Context, a RunArtifacts) string {
	switch {
	case g.rubric == "":
		return "judge: n/a -- scenario has no rubric"
	case g.judge == nil:
		return "judge: n/a -- no LLM judge configured (graded on assertions + event log)"
	case a.Transcript == "" && len(a.Steps) == 0:
		return "judge: n/a -- run preserved no transcript"
	}
	transcript, err := runTranscript(a)
	if err != nil {
		slog.Warn("bench: judge transcript unreadable", "path", a.Transcript, "error", err)
		return "judge: degraded -- transcript unreadable: " + firstLine(err.Error())
	}
	if transcript == "" {
		return "judge: n/a -- run preserved no transcript"
	}
	v, err := g.judge.Judge(ctx, JudgeRequest{
		Scenario: g.scenario, Condition: a.Condition.Name, Prompt: promptFor(g.scenario),
		Rubric: g.rubric, Transcript: transcript,
	})
	if err != nil {
		// Local vs remote: both degrade (a run must survive a judge outage),
		// but a local misconfiguration is loud and named, because no retry and
		// no amount of waiting will clear it.
		if errors.Is(err, errJudgeConfig) {
			slog.Error("bench: llm judge misconfigured", "scenario", g.scenario, "error", err)
			return "judge: degraded (local misconfiguration, will not clear) -- " + firstLine(err.Error())
		}
		slog.Warn("bench: llm judge unavailable", "scenario", g.scenario, "error", err)
		return "judge: degraded (provider unavailable) -- " + firstLine(err.Error())
	}
	verdict := "FAIL"
	if v.Pass {
		verdict = "PASS"
	}
	line := "judge/advisory: " + verdict
	if r := strings.TrimSpace(v.Reason); r != "" {
		line += ": " + firstLine(r)
	}
	return line
}

// runTranscript assembles what the judge reads: a single-step run's one
// transcript, or a multi-step run's session transcripts in order with the
// final session last, each under a step header. A session that preserved no
// transcript contributes a line saying so rather than silently vanishing --
// the judge must not credit work it cannot see.
func runTranscript(a RunArtifacts) (string, error) {
	if len(a.Steps) == 0 {
		if a.Transcript == "" {
			return "", nil
		}
		return readTranscript(a.Transcript)
	}
	var b strings.Builder
	part := func(i int, name, path string) error {
		if name == "" {
			name = fmt.Sprintf("step-%02d", i)
		}
		fmt.Fprintf(&b, "=== session %d (%s) ===\n", i, name)
		if path == "" {
			b.WriteString("[no transcript preserved for this session]\n")
			return nil
		}
		s, err := readTranscript(path)
		if err != nil {
			return err
		}
		b.WriteString(s)
		b.WriteByte('\n')
		return nil
	}
	for i, st := range a.Steps {
		if err := part(i+1, st.Name, st.Transcript); err != nil {
			return "", err
		}
	}
	if err := part(len(a.Steps)+1, "final", a.Transcript); err != nil {
		return "", err
	}
	return clipTranscript(b.String()), nil
}

// readTranscript reads one transcript file, keeping the tail when it is large.
func readTranscript(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("bench: read transcript: %w", err)
	}
	return clipTranscript(string(b)), nil
}

// clipTranscript keeps a transcript's tail: that is what carries the agent's
// reasoning and closing summary.
func clipTranscript(s string) string {
	runes := []rune(s)
	if len(runes) <= judgeTranscriptMaxRunes {
		return s
	}
	return "... [transcript truncated to its last " + fmt.Sprint(judgeTranscriptMaxRunes) + " characters]\n" +
		string(runes[len(runes)-judgeTranscriptMaxRunes:])
}

// promptFor returns what the agent was actually asked, so the judge grades
// against the real instruction(s): the single prompt, or every session's in
// order for a multi-step scenario. An unknown scenario simply omits it.
func promptFor(scenario string) string {
	sc, ok := ScenarioByName(scenario)
	if !ok {
		return ""
	}
	steps := sc.Sessions()
	if len(steps) == 1 {
		return steps[0].Prompt
	}
	var b strings.Builder
	for i, st := range steps {
		name := st.Name
		if name == "" {
			name = fmt.Sprintf("step-%02d", i+1)
		}
		fmt.Fprintf(&b, "Session %d (%s): %s\n", i+1, name, st.Prompt)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
