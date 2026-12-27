package console

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/store"
)

// What crosses projects beyond the default, in one short list (plan:console-
// next S8). By default a project's agents get the global memories and nothing
// of another project; the page that said so once for every project was ten
// screens of near-identical cards. A row here is an edge the owner made (a
// parent, a family, a standing flow, a split) or a warning about one, and says
// where to change it.

// contextException is one row.
type contextException struct {
	Icon string
	// Name is what crosses, or what the warning is about, and Href its page.
	Name, Href string
	Text       string
	// Warn marks a warning; Off an edge the briefing settings switch off.
	Warn, Off bool
}

// contextCrossings is the list with the default it departs from.
type contextCrossings struct {
	Global, Projects int
	Rows             []contextException
	// Warnings is how many of the rows are one.
	Warnings int
	// Plain is how many of the projects no row names get the global memories,
	// Sealed how many get nothing: a sealed project's sessions read none.
	Plain, Sealed int
}

// contextExceptions reads the list. The warnings come first.
func (s *Service) contextExceptions(ctx context.Context) (contextCrossings, error) {
	data, _, err := s.buildContextData(ctx, "")
	if err != nil {
		return contextCrossings{}, err
	}
	fenced, err := store.FencedFamilies(ctx, s.writeDB())
	if err != nil {
		return contextCrossings{}, fmt.Errorf("console.contextExceptions: fenced families: %w", err)
	}
	flows, err := s.memoryFlows(ctx)
	if err != nil {
		return contextCrossings{}, fmt.Errorf("console.contextExceptions: %w", err)
	}
	out := contextCrossings{Global: data.Rules.GlobalMemories, Projects: len(data.Projects)}
	var edges []contextException
	named := map[string]bool{}
	warn := func(name, href, text string) {
		out.Rows = append(out.Rows, contextException{Icon: "triangle-alert", Name: name, Href: href, Text: text, Warn: true})
	}
	for _, p := range data.Projects {
		for _, text := range p.Warnings {
			warn(p.Slug, p.Href, text)
			named[p.Slug] = true
		}
		if p.ParentSlug == "" {
			continue
		}
		named[p.Slug] = true
		e := contextException{Icon: "git-branch", Name: p.Slug, Href: p.Href, Off: !data.Rules.ParentEnabled,
			Text: "Reads its parent " + p.ParentSlug + ": " + plural(p.ParentMemories, "memory", "memories") + "."}
		if e.Off {
			e.Text = "Has the parent " + p.ParentSlug + ", and parent memories are switched off in Settings, Briefing."
		}
		edges = append(edges, e)
	}
	for _, f := range data.Families {
		href := familyHref(f.Name)
		for _, text := range f.Warnings {
			warn(f.Name, href, text)
		}
		slugs := make([]string, 0, len(f.Members))
		for _, m := range f.Members {
			slugs = append(slugs, m.Slug)
			named[m.Slug] = true
		}
		if len(slugs) < 2 {
			continue // its warning says so
		}
		edges = append(edges, contextException{Icon: "share-2", Name: f.Name, Href: href, Off: !f.FindingsEnabled && !f.MemoriesEnabled,
			Text: "A family: " + approval.JoinAnd(slugs) + " " + familyShares(f) + "."})
	}
	for _, f := range fenced {
		for _, flow := range f.Flows {
			edges = append(edges, contextException{Icon: "arrow-up-right", Name: f.Name, Href: familyHref(f.Name),
				Text: "A standing flow out of its fence, into " + flow.To + ", for " + strings.Join(flow.Kinds, ", ") + "."})
		}
	}
	for _, l := range data.Lineages {
		if len(l.Destinations) == 0 {
			continue
		}
		to := make([]string, 0, len(l.Destinations))
		for _, d := range l.Destinations {
			to = append(to, d.Scope.Slug)
			if !d.Scope.Global && d.Scope.FocusHref == "" {
				warn(l.Source.Slug, projectContextHref(l.Source.Slug),
					"It was split into "+d.Scope.Slug+", which is no longer known here.")
			}
		}
		named[l.Source.Slug] = true
		edges = append(edges, contextException{Icon: "split", Name: l.Source.Slug, Href: projectContextHref(l.Source.Slug),
			Text: "Retired and split: " + plural(l.Moves, "memory", "memories") + " moved to " + approval.JoinAnd(to) + "."})
	}
	out.Warnings = len(out.Rows)
	out.Rows = append(out.Rows, edges...)
	for _, p := range data.Projects {
		switch {
		case named[p.Slug]:
		case slices.Contains(flows.NoGlobal, p.Slug):
			out.Sealed++
		default:
			out.Plain++
		}
	}
	return out, nil
}

// familyShares is what a family's members carry into each other's briefings.
func familyShares(f contextFamily) string {
	switch {
	case f.FindingsEnabled && f.MemoriesEnabled:
		return "share recent findings and memories"
	case f.FindingsEnabled:
		return "share recent findings"
	case f.MemoriesEnabled:
		return "share memories"
	}
	return "share nothing: both channels are off in Settings, Briefing"
}
