package gardener

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// Memories named in mishap reports that carry no tool-time rule: a computed
// signal, not a pass. A memory agents' mishap reports keep naming is one that
// did not prevent what it warns against: it was in the briefing, or a recall
// away, and the agent ran the command anyway. A tool-time rule (a trigger, the
// tool_rules optional feature) puts it in front of the agent when it runs the
// command. This says which memories that is true of. It proposes nothing and
// writes nothing: the rule itself is written by whoever knows the command, and
// the mishaps impact review suggests one (internal/console/mishaps_impact.go).
//
// The fences: a report counts for a memory only when the report's project may
// write into the memory's (the same project, or store.CanWrite). A
// confidential project's reports therefore never show through a memory outside
// it. A project-less report (a session bound to no project) counts for
// nothing: it is no project's, and no global item either.

const (
	// UnruledReports is how many reports must name a memory within the last
	// UnruledDays days before it is listed.
	UnruledReports = 3
	UnruledDays    = 30
	// unruledScanLimit bounds the reports one read takes, newest first.
	unruledScanLimit = 5000
)

// UnruledMemory is an active memory with no trigger that the window's mishap
// reports keep naming.
type UnruledMemory struct {
	ID, Project, Name string
	// Reports is how many of the window's reports count for it (the fences
	// above), and Newest the newest of them.
	Reports int
	Newest  time.Time
}

// UnruledMemories lists the active memories with no trigger of any kind that
// at least UnruledReports mishap reports of the UnruledDays days before now
// named, most-named first, then the one named last. It reads db alone, so on
// the console's filtered handle a locked project's reports and memories are
// absent. It does not ask whether tool-time rules are on: the caller does.
func UnruledMemories(ctx context.Context, db *sql.DB, now time.Time) ([]UnruledMemory, error) {
	reports, err := store.ListMishaps(ctx, db, store.MishapFilter{
		Since: now.UTC().Add(-UnruledDays * 24 * time.Hour), Limit: unruledScanLimit,
	})
	if err != nil {
		return nil, err
	}
	named := map[string][]store.MishapReport{}
	var order []string
	for _, r := range reports {
		if r.Project == "" {
			continue // no project's report (see above)
		}
		for i, id := range r.ItemIDs {
			if slices.Contains(r.ItemIDs[:i], id) {
				continue
			}
			if _, ok := named[id]; !ok {
				order = append(order, id)
			}
			named[id] = append(named[id], r)
		}
	}
	type pair struct{ from, into string }
	writes := map[pair]bool{}
	mayWrite := func(from, into string) (bool, error) {
		if from == into {
			return true, nil
		}
		k := pair{from, into}
		if ok, done := writes[k]; done {
			return ok, nil
		}
		ok, err := store.CanWrite(ctx, db, from, into)
		if err != nil {
			return false, err
		}
		writes[k] = ok
		return ok, nil
	}
	var out []UnruledMemory
	for _, id := range order {
		if len(named[id]) < UnruledReports {
			continue
		}
		m, ok, err := store.MemoryByID(ctx, db, id)
		if err != nil {
			return nil, err
		}
		if !ok || !m.Active() {
			continue
		}
		u := UnruledMemory{ID: m.ID, Project: m.Project, Name: m.Name}
		for _, r := range named[id] {
			ok, err := mayWrite(r.Project, m.Project)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			if u.Reports == 0 {
				u.Newest = r.At // the listing is newest first
			}
			u.Reports++
		}
		if u.Reports < UnruledReports {
			continue
		}
		// Any trigger at all, valid or not, is a rule someone wrote (the
		// mirror holds every entry).
		rows, err := store.MemoryTriggerRows(ctx, db, id)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			continue
		}
		out = append(out, u)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Reports != out[j].Reports {
			return out[i].Reports > out[j].Reports
		}
		if !out[i].Newest.Equal(out[j].Newest) {
			return out[i].Newest.After(out[j].Newest)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
