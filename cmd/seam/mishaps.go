package main

// seam mishaps -- the mishaps agents self-reported at session_end, counted by
// type, with the memories they named, via the console's JSON
// (/console/mishaps?format=json), the way seam sessions reads its list.

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

var mishapsCmd = spec("mishaps", groupObservability, "list self-reported mishaps, counted by hazard and type",
	noArgs(), bindMishaps, runMishaps).
	withLong(`Lists the mishaps agents reported at session_end, newest first, under
tables of how many there are of each hazard and each type, and of the memories
the reports named: a memory many reports name is one that is not preventing its
mishap. Hazard is how much harm a kind of mishap can do, read from its type
alone: low, moderate, high or critical; the other type and untyped reports are
unrated. A window other than all time also counts each hazard in the window of
the same length before it, once reports reach back that far. Each memory
says how many reports named it and how many times it surfaced to agents in the
window: all time, as the retrieval statistics counted it at their last rebuild;
with --days, from the event log. A report names its type as a prefix
("shell-trap: ..."); one written before types existed, or without a prefix, is
untyped. A report relayed for a subagent names it in parentheses before the
colon ("shell-trap (agent x): ..."), and its line says who it is for.

Each report line says its impact when an impact review rated it (the
seam-mishaps skill; seam mishaps pending --help): near-miss, minor, major or
severe, what that one report actually cost.

All time unless --days narrows it. --type keeps one type's reports (untyped:
those that named none), --hazard one hazard's (unrated: other and untyped),
--impact one impact's (unrated: the reports no review rated yet) and --project
one project's (global: the global scope's); the filters combine, and the hazard
and type tables always count every report in the scope and window. --json adds
the reports over time and by project.`)

type mishapsOpts struct {
	typ     *string
	hazard  *string
	impact  *string
	project *string
	days    *int
	asJSON  *bool
}

func bindMishaps(fs *flag.FlagSet) *mishapsOpts {
	return &mishapsOpts{
		typ: enumFlag(fs, "type", "", "list only the reports of `TYPE` (untyped: the ones that named none)",
			append(enumOf(core.MishapTypes), core.MishapUntyped)),
		hazard: enumFlag(fs, "hazard", "", "list only the reports of `HAZARD` (unrated: other and untyped)",
			append(enumOf(core.MishapHazards), core.MishapUnrated)),
		impact: enumFlag(fs, "impact", "", "list only the reports an impact review rated `IMPACT` (unrated: the ones not rated yet)",
			append(enumOf(core.MishapImpacts), core.MishapNotRated)),
		project: fs.String("project", "", "list only the reports from project `SLUG` (global: the global scope)"),
		days:    posIntFlag(fs, "days", 0, "list only the last `N` days (default: all time)"),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

// mishapsAnswer is the console's mishap list, as this command reads it.
type mishapsAnswer struct {
	WindowLabel string `json:"windowLabel"`
	Total       int    `json:"total"`
	Shown       int    `json:"shown"`
	Compared    bool   `json:"compared"`
	PriorTotal  int    `json:"priorTotal"`
	Hazards     []struct {
		Hazard string `json:"hazard"`
		Count  int    `json:"count"`
		Prior  *int   `json:"prior"`
	} `json:"hazards"`
	Types []struct {
		Type   string `json:"type"`
		Hazard string `json:"hazard"`
		Count  int    `json:"count"`
	} `json:"types"`
	Mishaps []struct {
		ID          string    `json:"id"`
		When        time.Time `json:"ts"`
		Type        string    `json:"type"`
		Attribution string    `json:"attribution"`
		Text        string    `json:"text"`
		Project     string    `json:"project"`
		SessionID   string    `json:"sessionId"`
		Session     string    `json:"session"`
		Rating      *struct {
			Impact string `json:"impact"`
		} `json:"rating"`
	} `json:"mishaps"`
	Memories []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Missing  bool   `json:"missing"`
		Count    int    `json:"count"`
		Surfaced int    `json:"surfaced"`
	} `json:"memories"`
	// Locked names the locked projects whose reports the console left out
	// (peer_auth; absent otherwise).
	Locked []string `json:"locked"`
}

// mishapsPath is the console route for these filters.
func mishapsPath(o *mishapsOpts) string {
	v := url.Values{"format": {"json"}}
	if *o.typ != "" {
		v.Set("type", *o.typ)
	}
	if *o.hazard != "" {
		v.Set("hazard", *o.hazard)
	}
	if *o.impact != "" {
		v.Set("impact", *o.impact)
	}
	if *o.project != "" {
		v.Set("project", *o.project)
	}
	if *o.days > 0 {
		v.Set("days", strconv.Itoa(*o.days))
	}
	return "/console/mishaps?" + v.Encode()
}

func runMishaps(_ context.Context, e *env, o *mishapsOpts, _ []string) error {
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	path := mishapsPath(o)
	if *o.asJSON {
		return printConsoleJSON(e, cfg, path)
	}
	var data mishapsAnswer
	if err := consoleJSON(cfg, path, &data); err != nil {
		return err
	}
	printMishaps(e.stdout, data, cmp.Or(*o.typ, hazardFilterWords(*o.hazard), impactFilterWords(*o.impact)))
	if line := lockedSkipped(data.Locked, *o.project); line != "" {
		fmt.Fprintln(e.stdout, line)
	}
	return nil
}

// hazardFilterWords is a --hazard value as the words before "reports"
// ("high-hazard", "unrated"), "" for none.
func hazardFilterWords(h string) string {
	if h == "" || h == core.MishapUnrated {
		return h
	}
	return h + "-hazard"
}

// impactFilterWords is an --impact value as the words before "reports"
// ("major-impact", "unrated"), "" for none.
func impactFilterWords(i string) string {
	if i == "" || i == core.MishapNotRated {
		return i
	}
	return i + "-impact"
}

// printMishaps renders the answer: the count by hazard (against the window
// before, when the answer compares) and by type, the memories named with how
// many reports named each and how often it surfaced to agents in the window,
// then the reports, each naming its session and, when it was relayed for a
// subagent, who it is for. filter names the type or hazard filter ("" for
// none). An answer from a daemon without hazards prints the type table alone.
func printMishaps(out io.Writer, d mishapsAnswer, filter string) {
	head := fmt.Sprintf("%s reported (%s)", countNoun(d.Total, "mishap", "mishaps"), d.WindowLabel)
	if d.Compared {
		head += fmt.Sprintf(", %d the window before", d.PriorTotal)
	}
	fmt.Fprintln(out, head)
	if len(d.Hazards) > 0 {
		fmt.Fprintln(out, "\nby hazard:")
		for _, h := range d.Hazards {
			line := fmt.Sprintf("  %-16s %4d", h.Hazard, h.Count)
			if h.Prior != nil {
				line += fmt.Sprintf("  (was %d)", *h.Prior)
			}
			fmt.Fprintln(out, line)
		}
		fmt.Fprintln(out, "\nby type:")
	}
	for _, tc := range d.Types {
		fmt.Fprintln(out, strings.TrimRight(fmt.Sprintf("  %-16s %4d  %s", tc.Type, tc.Count, tc.Hazard), " "))
	}
	if len(d.Memories) > 0 {
		fmt.Fprintln(out, "\nmemories named:")
		for _, m := range d.Memories {
			name := printable(m.Name)
			if m.Missing {
				name = shortID(m.ID) + " (no longer in the index)"
			}
			fmt.Fprintf(out, "  %-32s named in %s, surfaced %s\n", name,
				countNoun(m.Count, "report", "reports"), countNoun(m.Surfaced, "time", "times"))
		}
	}
	if filter != "" {
		noun := "reports"
		if d.Shown == 1 {
			noun = "report"
		}
		fmt.Fprintf(out, "\n%d %s %s:\n", d.Shown, filter, noun)
	} else if len(d.Mishaps) > 0 {
		fmt.Fprintln(out)
	}
	// The impact column shows once a review rated any listed report.
	rated := false
	for _, m := range d.Mishaps {
		rated = rated || m.Rating != nil
	}
	for _, m := range d.Mishaps {
		t := m.Type
		if t == "" {
			t = core.MishapUntyped
		}
		project := m.Project
		if project == "" {
			project = "global"
		}
		line := fmt.Sprintf("  %-5s %-16s %-14s %s", agoShort(m.When), t, printable(project), printable(m.Text))
		if rated {
			impact := "-"
			if m.Rating != nil {
				impact = m.Rating.Impact
			}
			line = fmt.Sprintf("  %-5s %-9s %-16s %-14s %s", agoShort(m.When), impact, t, printable(project), printable(m.Text))
		}
		var by []string
		if m.Session != "" {
			by = append(by, printable(m.Session))
		}
		if m.Attribution != "" {
			by = append(by, "for "+printable(m.Attribution))
		}
		if len(by) > 0 {
			line += "  (" + strings.Join(by, ", ") + ")"
		}
		fmt.Fprintln(out, line)
	}
	if d.Shown > len(d.Mishaps) {
		fmt.Fprintf(out, "  ... the newest %d of %d\n", len(d.Mishaps), d.Shown)
	}
}

// countNoun is n with its noun ("1 mishap", "3 mishaps").
func countNoun(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}
