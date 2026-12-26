package console

import (
	"context"
	"strings"

	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// The empty states that depend on what the daemon is doing: the Gardener's,
// and the screen a switched-off feature answers with. The lists' own are in
// kit.go's emptyStates; all of them draw through templates/empty_shared.html.

func init() {
	// The canon's hint (words.go) and the shared empty state (kit.go), added
	// here so render.go's table takes no line of theirs.
	funcs["term"] = term
	funcs["emptyFor"] = emptyFor
	funcs["gardenerEmpty"] = gardenerEmpty
	funcs["featureOffEmpty"] = featureOffEmpty
}

// gardenerEmpty is the Gardener's empty state for a status: that nothing
// waits (the status's own sentence, which says when a pass is still running
// or did not finish), what a pass looks for, and who changes anything. It
// promises only what this daemon does: duplicates are named only while the
// dedup pass runs, a request only while the request box is drawn (canRequest),
// and "nothing changes until someone applies it" only while no kind applies
// by itself (auto).
func gardenerEmpty(st *gardenerStatusView, auto, canRequest bool) emptyState {
	e := emptyState{ID: "gardener", Icon: "sprout", What: "Nothing to review."}
	proposing, dedup := true, true
	if st != nil {
		if st.Empty != "" {
			e.What = st.Empty
		}
		proposing = st.Proposing
		for _, p := range st.Line {
			if strings.HasPrefix(p.Text, gardener.PassDedup+" skipped") {
				dedup = false
			}
		}
	}
	var how []string
	if proposing {
		looks := "duplicate, stale and unused memories"
		if !dedup {
			looks = "stale and unused memories"
			e.Link = &emptyLink{Label: "Finding duplicates needs embeddings", Href: "/console/settings?s=engine"}
		}
		how = append(how, "Background passes look for "+looks+", and for plans and tasks left behind, and list here what they would change.")
		if auto {
			how = append(how, "Only the kinds set to apply by themselves change anything before you decide.")
		} else {
			how = append(how, "Nothing changes until someone applies it.")
		}
	}
	if canRequest {
		how = append(how, "You can also ask for a cleanup above.")
	}
	e.How = strings.Join(how, " ")
	return e
}

// featureOffEmpty is the screen a switched-off feature answers with: its
// name, what it is in the one line Settings > Features shows, and the way to
// its switch. kept, when given, is what the feature still holds from an
// earlier time ("12 trials kept"): only then does the screen say that nothing
// was deleted, since an owner who never turned it on lost nothing to be
// reassured about.
func featureOffEmpty(key, label, href string, kept ...string) emptyState {
	e := emptyState{ID: "feature-off", Icon: "power", Title: true, What: label + " is off."}
	if f, ok := features.Get(features.Key(key)); ok {
		e.How = f.Line
		href += "#feature-" + string(f.Key)
	}
	if len(kept) > 0 && strings.TrimSpace(kept[0]) != "" {
		e.How = strings.TrimSpace(e.How + " Nothing was deleted: " + kept[0] + ".")
	}
	e.Link = &emptyLink{Label: "Turn it on in Settings", Href: href, Primary: true}
	return e
}

// featureOffKept is what a switched-off feature still holds, in the words of
// its Settings row's chip ("12 trials kept"), "" when it holds nothing. It
// reads the raw counts: the sidebar's are zeroed for a feature that is off.
// Best-effort, as that chip is: a count that fails costs the line.
func (s *Service) featureOffKept(ctx context.Context, key features.Key) string {
	raw, err := store.GetNavCounts(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: feature-off counts", "error", err)
		return ""
	}
	held, err := store.CountPendingHolds(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: feature-off held count", "error", err)
		return ""
	}
	return featureKept(key, navCounts{Labs: raw.Labs, Trials: raw.Trials, Held: held})
}
