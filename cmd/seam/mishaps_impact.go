package main

// seam mishaps pending|rate|analysis|action -- the impact review's agent
// side (the seam-mishaps skill): list the reports a rating pass rates, send
// the ratings, save the analysis, and record what was done about one of its
// actions. Each goes through the console's JSON routes, as seam mishaps does.

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// mishapsDocMax bounds a ratings or analysis document read from a file or
// stdin: the console's own limit on the form that carries it.
const mishapsDocMax = 500 << 10

// --- mishaps pending ---

var mishapsPendingCmd = spec("mishaps pending", groupObservability,
	"list the mishap reports an impact review rates next, with its cost",
	noArgs(), bindMishapsPending, runMishapsPending).
	withLong(`Lists the mishap reports not rated yet in a window, oldest first, for an
impact review: the work of the seam-mishaps skill, which an agent runs to rate
what each report actually cost and to save an analysis of the causes that keep
coming back. It says how many reports the window holds, how many are rated, and
a rough count of the model tokens rating the rest and writing the analysis
takes: state that count to the owner before a large backfill.

The review, step by step:

  1. seam mishaps pending --since 7d --json
     The window's reports (at most --limit, default 50), the cause keys earlier
     ratings used, the actions earlier analyses suggested with the owner's
     decision on each, and the impact scale. Keep window.since and
     window.until: every later call of the same review passes them, so the
     window does not move while you work.
  2. seam mishaps rate --file ratings.json
     {"session": "<your Seam session>", "model": "<your model>",
      "ratings": [{"id": "<report id>", "impact": "minor",
                   "why": "<one line>", "cause": "<cause key>",
                   "suggestedType": "<a type, for an untyped report>"}]}
     Impact is near-miss, minor, major or severe; reuse an earlier cause key
     for the same cause. Rating a report again replaces its rating. The
     report itself is never changed. Repeat 1 and 2 (with --since and --until
     from the first call) until nothing is pending.
  3. seam mishaps analysis --file analysis.json
     {"session", "model", "since", "until" (from step 1), "project" (when
      scoped), "headline", "summary", "causes": [{"key", "title",
      "explanation", "prevention", "memories"}], "actions": [{"key", "kind",
      "title", "why", "causes", "memory", "trigger", "instruction"}],
      "memories": [{"name", "verdict", "note"}]}
     The server counts the reports, impacts and causes itself; the document
     holds the words. Keep an earlier action's key when you suggest it again.

--since takes a span (24h, 7d, 4w, 3m), a date (2026-11-01), an RFC 3339 time,
all, or last: since the newest analysis's window ended (all time before the
first analysis), the choice of a scheduled run. --until ends the window (now by
default). --all lists the rated reports too, to rate them again. --project
keeps one project's reports (global: the global scope's).`)

type mishapsPendingOpts struct {
	since, until, project *string
	limit                 *int
	all, asJSON           *bool
}

func bindMishapsPending(fs *flag.FlagSet) *mishapsPendingOpts {
	return &mishapsPendingOpts{
		since:   fs.String("since", "", "the window's start: `WHEN` is a span (7d), a date, an RFC 3339 time, all or last (default: all)"),
		until:   fs.String("until", "", "the window's end, `TIME` as RFC 3339 (default: now)"),
		project: fs.String("project", "", "only the reports from project `SLUG` (global: the global scope)"),
		limit:   posIntFlag(fs, "limit", 0, "list at most `N` reports, 1 to 200 (default 50)"),
		all:     fs.Bool("all", false, "list the rated reports too, to rate them again"),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

// mishapsPendingAnswer is the console's pending answer, as this command
// prints it.
type mishapsPendingAnswer struct {
	Window struct {
		Since string `json:"since"`
		Until string `json:"until"`
		Label string `json:"label"`
	} `json:"window"`
	Project        string `json:"project"`
	Reports        int    `json:"reports"`
	Rated          int    `json:"rated"`
	Unrated        int    `json:"unrated"`
	Selected       int    `json:"selected"`
	Limit          int    `json:"limit"`
	EstimateTokens int    `json:"estimateTokens"`
	Items          []struct {
		ID       string    `json:"id"`
		At       time.Time `json:"ts"`
		Project  string    `json:"project"`
		Type     string    `json:"type"`
		Text     string    `json:"text"`
		Memories []string  `json:"memories"`
		Rating   *struct {
			Impact string `json:"impact"`
			Cause  string `json:"cause"`
		} `json:"rating"`
	} `json:"items"`
	Causes []struct {
		Key   string `json:"key"`
		Count int    `json:"count"`
	} `json:"causes"`
	Actions []struct {
		Key   string `json:"key"`
		Title string `json:"title"`
		State string `json:"state"`
	} `json:"actions"`
	LastAnalysis *struct {
		ID    string    `json:"id"`
		At    time.Time `json:"at"`
		Until time.Time `json:"until"`
	} `json:"lastAnalysis"`
}

func runMishapsPending(_ context.Context, e *env, o *mishapsPendingOpts, _ []string) error {
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	v := url.Values{}
	for k, s := range map[string]string{"since": *o.since, "until": *o.until, "project": *o.project} {
		if s = strings.TrimSpace(s); s != "" {
			v.Set(k, s)
		}
	}
	if *o.limit > 0 {
		v.Set("limit", strconv.Itoa(*o.limit))
	}
	if *o.all {
		v.Set("all", "1")
	}
	path := "/console/mishaps/pending"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	if *o.asJSON {
		return printConsoleJSON(e, cfg, path)
	}
	var ans mishapsPendingAnswer
	if err := consoleJSON(cfg, path, &ans); err != nil {
		return err
	}
	printMishapsPending(e.stdout, ans)
	return nil
}

// printMishapsPending renders the pending answer: the window and its counts,
// the estimate, the reports with their ids, and what a review reuses.
func printMishapsPending(out io.Writer, a mishapsPendingAnswer) {
	scope := ""
	if a.Project != "" {
		scope = " in " + printable(a.Project)
	}
	fmt.Fprintf(out, "%s%s: %s, %d rated, %d not rated\n", a.Window.Label, scope, countNoun(a.Reports, "report", "reports"), a.Rated, a.Unrated)
	fmt.Fprintf(out, "window: since %s until %s\n", cmp.Or(a.Window.Since, "the first report"), a.Window.Until)
	if a.Selected == 0 {
		fmt.Fprintln(out, "\nNothing to rate.")
		return
	}
	fmt.Fprintf(out, "rating %s and writing the analysis takes about %s tokens\n", countNoun(a.Selected, "report", "reports"), roundTokens(a.EstimateTokens))
	head := "\nto rate, oldest first:"
	if len(a.Items) < a.Selected {
		head = fmt.Sprintf("\nto rate, the oldest %d of %d:", len(a.Items), a.Selected)
	}
	fmt.Fprintln(out, head)
	for _, it := range a.Items {
		t := cmp.Or(it.Type, "untyped")
		line := fmt.Sprintf("  %s  %-5s %-16s %-14s %s", it.ID, agoShort(it.At), t, printable(it.Project), printable(it.Text))
		if it.Rating != nil {
			line += fmt.Sprintf("  [rated %s, %s]", it.Rating.Impact, printable(it.Rating.Cause))
		}
		if len(it.Memories) > 0 {
			line += "  (names " + printable(strings.Join(it.Memories, ", ")) + ")"
		}
		fmt.Fprintln(out, line)
	}
	if len(a.Causes) > 0 {
		keys := make([]string, 0, min(len(a.Causes), 12))
		for _, c := range a.Causes[:min(len(a.Causes), 12)] {
			keys = append(keys, fmt.Sprintf("%s (%d)", printable(c.Key), c.Count))
		}
		fmt.Fprintf(out, "\ncause keys in use: %s\n", strings.Join(keys, ", "))
	}
	var open []string
	for _, act := range a.Actions {
		if act.State == "open" {
			open = append(open, printable(act.Key))
		}
	}
	if len(open) > 0 {
		fmt.Fprintf(out, "open actions: %s\n", strings.Join(open, ", "))
	}
	if a.LastAnalysis != nil {
		fmt.Fprintf(out, "last analysis: %s, %s, its window ending %s\n", a.LastAnalysis.ID, agoShort(a.LastAnalysis.At)+" ago",
			a.LastAnalysis.Until.UTC().Format(time.RFC3339))
	}
	fmt.Fprintln(out, "\nnext: seam mishaps rate --file <ratings.json>; seam mishaps pending --help shows the documents")
}

// roundTokens is n tokens as an owner reads an estimate ("44k", "1.2M").
func roundTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
	case n >= 1000:
		return strconv.Itoa((n+500)/1000) + "k"
	}
	return strconv.Itoa(n)
}

// --- mishaps rate ---

var mishapsRateCmd = spec("mishaps rate", groupObservability,
	"send an impact review's ratings of mishap reports",
	noArgs(), bindMishapsDoc, runMishapsRate).
	withLong(`Sends ratings of mishap reports, the JSON document seam mishaps pending --help
describes, from --file (- reads stdin): each report's impact (near-miss, minor,
major or severe), one line on why, and the cause key it shares with other
reports. Every rating is checked first and every problem answered at once;
nothing is written unless all of them pass. A report rated before is rated
again. The agent.mishap report itself is never changed.`)

type mishapsDocOpts struct {
	file   *string
	asJSON *bool
}

func bindMishapsDoc(fs *flag.FlagSet) *mishapsDocOpts {
	return &mishapsDocOpts{
		file:   fs.String("file", "", "read the JSON document from `PATH` (- reads stdin; required)"),
		asJSON: jsonFlag(fs, jsonUsage),
	}
}

// mishapsDoc reads --file: the document, at most mishapsDocMax bytes.
func mishapsDoc(e *env, path string) (string, error) {
	var r io.Reader
	switch path = strings.TrimSpace(path); path {
	case "":
		return "", errors.New("--file is required: the JSON document's path, or - for stdin")
	case "-":
		r = e.stdin
	default:
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	raw, err := io.ReadAll(io.LimitReader(r, mishapsDocMax+1))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", cmp.Or(path, "stdin"), err)
	}
	if len(raw) > mishapsDocMax {
		return "", fmt.Errorf("the document is over %d bytes: send it in parts", mishapsDocMax)
	}
	return string(raw), nil
}

func runMishapsRate(_ context.Context, e *env, o *mishapsDocOpts, _ []string) error {
	doc, err := mishapsDoc(e, *o.file)
	if err != nil {
		return err
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	var ans struct {
		Rated   int `json:"rated"`
		Rerated int `json:"rerated"`
	}
	raw, err := consolePOSTForm(cfg, "/console/mishaps/ratings", url.Values{"doc": {doc}}, &ans)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, raw)
	}
	line := "rated " + countNoun(ans.Rated, "report", "reports")
	if ans.Rerated > 0 {
		line += fmt.Sprintf(" (%d rated again)", ans.Rerated)
	}
	fmt.Fprintln(e.stdout, line)
	return nil
}

// --- mishaps analysis ---

var mishapsAnalysisCmd = spec("mishaps analysis", groupObservability,
	"save an impact review's analysis of the rated mishap reports",
	noArgs(), bindMishapsDoc, runMishapsAnalysis).
	withLong(`Saves an analysis of the rated mishap reports in a window, the JSON document
seam mishaps pending --help describes, from --file (- reads stdin): a headline,
a summary, the recurring causes (keyed as the ratings key them), the actions
that would stop them, each with the instruction an agent follows to carry it
out, and a verdict on the memories they concern. The server counts the
window's reports, impacts and causes from the ratings; the document is the
words. The console's Insights tab draws it, and its actions wait there for the
owner.`)

func runMishapsAnalysis(_ context.Context, e *env, o *mishapsDocOpts, _ []string) error {
	doc, err := mishapsDoc(e, *o.file)
	if err != nil {
		return err
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	var ans struct {
		ID      string `json:"id"`
		Href    string `json:"href"`
		Reports int    `json:"reports"`
		Rated   int    `json:"rated"`
		Unrated int    `json:"unrated"`
	}
	raw, err := consolePOSTForm(cfg, "/console/mishaps/analyses", url.Values{"doc": {doc}}, &ans)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, raw)
	}
	fmt.Fprintf(e.stdout, "saved analysis %s over %s (%d rated, %d not rated)\n", ans.ID, countNoun(ans.Reports, "report", "reports"), ans.Rated, ans.Unrated)
	fmt.Fprintf(e.stdout, "the console shows it at %s\n", ans.Href)
	return nil
}

// --- mishaps action ---

// mishapActionStates are the decisions on a suggested action.
var mishapActionStates = []string{"done", "dismissed", "open"}

var mishapsActionCmd = spec("mishaps action", groupObservability,
	"record a decision on an action a mishap analysis suggested",
	exactly(2, "KEY", "STATE"), bindMishapsAction, runMishapsAction).
	withLong(`Records the decision on an action an analysis suggested, by its key: done once
it is carried out, dismissed when it is not worth doing, or open to undo
either. --analysis names the analysis that suggested it, as the instruction the
console copies does. The Insights tab then counts the action's causes' reports
after the decision against the span before it, and the next analysis sees it.`)

type mishapsActionOpts struct {
	analysis *string
	asJSON   *bool
}

func bindMishapsAction(fs *flag.FlagSet) *mishapsActionOpts {
	return &mishapsActionOpts{
		analysis: fs.String("analysis", "", "the `ID` of the analysis that suggested the action (required)"),
		asJSON:   jsonFlag(fs, jsonUsage),
	}
}

func runMishapsAction(_ context.Context, e *env, o *mishapsActionOpts, args []string) error {
	key, state := strings.TrimSpace(args[0]), strings.TrimSpace(args[1])
	if !slices.Contains(mishapActionStates, state) {
		return fmt.Errorf("invalid state %q: valid values are %s", state, strings.Join(mishapActionStates, ", "))
	}
	if strings.TrimSpace(*o.analysis) == "" {
		return errors.New("--analysis is required: the id of the analysis that suggested the action")
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	form := url.Values{"key": {key}, "state": {state}, "analysis": {strings.TrimSpace(*o.analysis)}}
	raw, err := consolePOSTForm(cfg, "/console/mishaps/actions?format=json", form, nil)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, raw)
	}
	fmt.Fprintf(e.stdout, "action %s: %s\n", printable(key), state)
	return nil
}
