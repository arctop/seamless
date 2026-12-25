package retrieve

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/llm"
	"github.com/arctop/seamless/internal/store"
)

// searchSourceDepth is how many candidates each leg contributes before fusion.
// It is deliberately deeper than recallSourceDepth: a human search can range
// over every project at once, so the candidate set has to be wide enough that a
// large scope does not crowd out a match that ranks mid-pack in its own project.
const searchSourceDepth = 60

// SearchInput parameterizes a human-facing search over durable knowledge.
//
// Projects nil means every project -- the difference that makes this a separate
// entry point from Recall, which is always bound to one session's scope.
// Semantic false runs the FTS leg only, for a caller that fires a query per
// keystroke and must not pay a remote embedding round-trip each time.
type SearchInput struct {
	Query    string
	Scope    string    // all | memories | notes
	Projects []string  // nil = every project
	Limit    int       // default 20
	Semantic bool      // false = FTS-only (the palette's fast path)
	Since    time.Time // zero = all time; otherwise updated at/after this instant
	// PerKind, when set, caps each knowledge kind on its own instead of Limit
	// capping one fused ranking of both: PerKind[core.ItemKindMemory] and
	// PerKind[core.ItemKindNote] (a kind absent or <= 0 takes Limit). Each kind
	// is then ranked by its own candidate legs, at a depth of at least its cap,
	// so one kind's matches never crowd the other's out and a count below the
	// cap is the whole count: a caller asking one more than it shows learns,
	// per kind, whether there are more. The hits come grouped, memories first.
	PerKind map[string]int
	// Starred is how starred items rank (store.StarredFirst, StarredOnly). Both
	// are decided before any cap: the starred items of a kind are ranked on
	// their own, ahead of the rest (StarredFirst) or alone (StarredOnly), so a
	// cap can never cut a starred match in favor of an unstarred one. It needs
	// PerKind; the shared-Limit ranking keeps its own order.
	Starred store.SearchStarred
	// Exclude are projects whose hits are left out before any cap, the way a
	// hit the caller's view may not read is (access.Visible): a caller that
	// reads with a wider view than its answer may show -- the console, for a
	// browser whose unlock opens some locked projects but not all -- names
	// the ones still hidden, so their matches never take a kind's slots and
	// leave its count short. The candidate legs still read them, so they can
	// fill a leg's depth: the caller's view is what keeps a project out of
	// the legs themselves.
	Exclude []string
	// MemKind keeps the memories of one frontmatter kind (the console's kind
	// chip). A note has no such kind, so it leaves the notes out. Like
	// Projects it runs inside the candidate queries, before any cap.
	MemKind string
	// Tag keeps the memories and notes that carry the tag (the console's tag
	// chip). The tagged items are ranked on their own, whole, the way the
	// starred ones are, so no depth and no cap is taken by an untagged match.
	// It needs PerKind.
	//
	// With MemKind, Tag or Projects set, Query may be empty: the items are then
	// listed newest first (starred first under StarredFirst), not ranked, and
	// their Source is "browse". That needs PerKind too.
	Tag string
}

// Search finds memories and notes for a human searching the console. It shares
// Recall's candidate queries, RRF fusion, and embedder-degradation contract (see
// candidates) but deliberately drops three Recall behaviors that are wrong for
// this caller:
//
//   - No token budgeting. Recall packs into an agent's context budget and
//     silently truncates; a search page owes the observer every hit it found, up
//     to the limit they asked for.
//   - No post-fusion scope guard. Recall re-checks each hit against its single
//     bound project, which would discard every project-scoped hit of an
//     all-projects search. Scope here is enforced only where it belongs -- in the
//     candidate queries, via Projects.
//   - No link expansion. [[name]] resolution is single-project by construction,
//     and a linked neighbor does not textually match the query, so it reads as
//     noise to someone who typed a search term.
//
// Snippet is populated for hits the FTS leg found; a semantic-only hit has none
// (there is no matched term to quote), and the caller falls back to the item's
// description.
//
// Search adds one guard Recall does not have: the semantic floor
// (search.semantic_floor). The cosine leg is pure nearest-neighbor -- there is
// always a "nearest" item, however far, so without a floor any query fills the
// page to its limit with noise. A semantic-only hit below the floor is dropped;
// a hit the lexical leg also matched earned its place regardless of distance.
// Recall keeps every neighbor on purpose: an agent can judge a weak hit, an
// observer reads "20 results" as 20 matches. Similarity is set on every hit the
// semantic leg found, so the caller can show where relevance falls off.
func (s *Service) Search(ctx context.Context, in SearchInput) ([]Hit, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if in.PerKind != nil {
		return s.searchPerKind(ctx, in, limit)
	}
	if in.Starred != store.StarredAny {
		return nil, errors.New("retrieve.Search: Starred needs PerKind")
	}
	if in.Tag != "" {
		return nil, errors.New("retrieve.Search: Tag needs PerKind")
	}

	acc, err := s.searchCandidates(ctx, in, scopeKinds(in.Scope), searchSourceDepth)
	if err != nil {
		return nil, err
	}
	out, err := s.takeHits(ctx, rankSearch(acc), acc, limit, in.Exclude)
	if err != nil {
		return nil, err
	}
	if err := s.attachStamps(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// nameVote is the weight of a name hit's vote in the fusion: the same
// reciprocal-rank vote a candidate leg gives, at this weight. A memory name or
// a note slug that holds every word of the query says the item is about it,
// so it counts; it counts for less than the text or the meaning of the item,
// because a name is a few words and the leg behind it has no measure of how
// well the rest of the item answers.
const nameVote = 0.5

// searchCandidates runs the identifier lane and both candidate legs over kinds
// at depth, and fuses them into one accumulator.
func (s *Service) searchCandidates(ctx context.Context, in SearchInput, kinds []string, depth int) (map[string]*fusedItem, error) {
	identifierHits, err := store.SearchKnowledgeIdentifiersIn(ctx, s.db, in.Query, store.KnowledgeScope{
		Kinds: kinds, Projects: in.Projects, MemKind: in.MemKind, Since: in.Since,
	}, depth)
	if err != nil {
		return nil, err
	}
	// The console's search speaks for no bound session, and its kinds are
	// knowledge alone (scopeKinds), so it searches as the project-less caller.
	acc, err := s.candidates(ctx, in.Query, "", kinds, in.Projects, in.MemKind, in.Since, depth, in.Semantic, "retrieve.Search")
	if err != nil {
		return nil, err
	}
	fuseIdentifiers(acc, identifierHits)
	return acc, nil
}

// fuseIdentifiers adds the identifier lane's hits (in the store's order) to
// acc. A promoted match -- a whole id, the start or the end of one, a whole
// name or slug -- marks its item for the lane rankSearch puts first. A name
// hit is no reference: it adds a vote to the item's fused score (nameVote), in
// the order the store ranked the names, so it is a boost inside the relevance
// order and nothing more.
func fuseIdentifiers(acc map[string]*fusedItem, hits []store.KnowledgeIdentifierHit) {
	named := 0
	for i, hit := range hits {
		f := acc[hit.ItemID]
		if f == nil {
			f = &fusedItem{kind: hit.Kind}
			acc[hit.ItemID] = f
		}
		if !hit.Match.Promoted() {
			f.score += nameVote / float64(rrfK+named+1)
			named++
			if f.identifierMatch == "" {
				f.identifierMatch = hit.Match
			}
			continue
		}
		if !f.identifierMatch.Promoted() || store.IdentifierMatchPriority(hit.Match) < store.IdentifierMatchPriority(f.identifierMatch) {
			f.identifierMatch = hit.Match
			f.identifierOrder = i
		}
	}
}

// takeHits walks ordered (rankSearch's order) and keeps up to limit hits: a
// semantic-only hit below the floor drops, and so does one the caller may not
// read or one in a project it excludes (SearchInput.Exclude) -- before it
// counts toward limit.
func (s *Service) takeHits(ctx context.Context, ordered []string, acc map[string]*fusedItem, limit int, exclude []string) ([]Hit, error) {
	hyd, err := s.hydrate(ctx, ordered, acc)
	if err != nil {
		return nil, err
	}

	// The requested limit can come from a library caller. Capacity only needs to
	// cover the finite candidate set; bounding it here avoids a disproportionate
	// allocation even when the caller supplies an unusually large limit.
	out := make([]Hit, 0, min(limit, len(ordered)))
	for _, id := range ordered {
		if len(out) >= limit {
			break
		}
		f := acc[id]
		if f.identifierMatch == "" && f.semantic && !f.fts && f.cosine < s.search.SemanticFloor {
			continue
		}
		h, ok := hyd.hit(id, f.kind)
		// peer_auth: the identifier leg reads every project, so the caller's
		// reach is applied to the hydrated hit -- the console owner's search must
		// not surface a locked project without a lease.
		if !ok || !access.Visible(ctx, h.Project) || slices.Contains(exclude, h.Project) {
			continue
		}
		// IdentifierMatch carries a name hit too (store.IdentifierMatchIdentifier),
		// so the caller can say the query is in the item's name; only a promoted
		// match is an identifier lookup.
		h.IdentifierMatch = f.identifierMatch
		if f.identifierMatch.Promoted() {
			h.Source = "identifier"
		} else {
			h.Source = fusedSource(f)
		}
		h.Score = f.score
		h.Snippet = f.snippet
		if f.semantic {
			h.Similarity = f.cosine
		}
		out = append(out, h)
	}
	return out, nil
}

// searchPerKind is Search with PerKind set: each knowledge kind in scope is
// ranked and capped on its own (see SearchInput.PerKind and Starred).
//
// The legs run at a depth of at least the kind's cap. That is what makes a
// short count whole: a kind with fewer matches than its cap has all of them
// inside every leg's depth -- all its lexical matches, all its name hits, and
// all its semantic neighbors above the floor, since the cosine leg is ordered
// by similarity -- so the caller can tell "12" from "12 and the depth ran
// out".
//
// A kind reads one of three ways. With a Tag, its tagged items are a list
// ranked whole (searchWithin), like the starred lane. With no Query, the
// items the filters keep are listed newest first. Otherwise the candidate
// legs rank it.
func (s *Service) searchPerKind(ctx context.Context, in SearchInput, limit int) ([]Hit, error) {
	run := s
	if s.embedder != nil && in.Semantic {
		// One embedding per search, however many kinds and lanes ask for it.
		cp := *s
		cp.embedder = &onceEmbedder{inner: s.embedder, slot: &cp.embedder}
		run = &cp
	}
	in.Query = strings.TrimSpace(in.Query)
	if in.Query == "" && in.MemKind == "" && in.Tag == "" && len(in.Projects) == 0 {
		// Nothing to rank by and nothing to list: no hits, as an empty query
		// always answered.
		return nil, nil
	}
	var out []Hit
	for _, kind := range scopeKinds(in.Scope) {
		if in.MemKind != "" && kind != core.ItemKindMemory {
			continue
		}
		kindLimit := limit
		if n := in.PerKind[kind]; n > 0 {
			kindLimit = n
		}
		listing := store.KnowledgeListing{
			KnowledgeScope: store.KnowledgeScope{Projects: in.Projects, MemKind: in.MemKind, Since: in.Since},
			Tag:            in.Tag, Exclude: in.Exclude,
		}
		var hits []Hit
		var starred map[string]bool
		if in.Starred != store.StarredAny {
			var err error
			if hits, starred, err = run.searchStarred(ctx, in, kind, listing, kindLimit); err != nil {
				return nil, err
			}
		}
		if in.Starred != store.StarredOnly && len(hits) < kindLimit {
			var (
				rest []Hit
				err  error
			)
			switch {
			case in.Tag != "" || in.Query == "":
				// A list of its own: the tagged items, ranked whole, or -- with no
				// words to rank by -- the newest of what the filters keep. The
				// starred lane already placed the starred ones.
				scan := 0
				if in.Tag == "" {
					scan = kindLimit + len(starred)
				}
				var items []store.StarredItem
				if items, err = store.ListKnowledge(ctx, s.db, kind, listing, scan); err != nil {
					return nil, err
				}
				items = slices.DeleteFunc(items, func(it store.StarredItem) bool { return starred[it.ID] })
				rest, err = run.searchWithin(ctx, in, kind, items, kindLimit-len(hits))
			default:
				depth := kindLimit
				if in.Semantic {
					depth = max(searchSourceDepth, kindLimit)
				}
				var acc map[string]*fusedItem
				if acc, err = run.searchCandidates(ctx, in, []string{kind}, depth); err != nil {
					return nil, err
				}
				// The starred lane already placed every starred item of this kind.
				for id := range starred {
					delete(acc, id)
				}
				rest, err = run.takeHits(ctx, rankSearch(acc), acc, kindLimit-len(hits), in.Exclude)
			}
			if err != nil {
				return nil, err
			}
			hits = append(hits, rest...)
		}
		out = append(out, hits...)
	}
	if err := s.attachStamps(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// searchStarred ranks one kind's starred items alone (searchWithin), so no
// depth can cut a starred match. It returns the hits (up to limit) and every
// starred id of the kind that listing keeps, for the unstarred lane to leave
// out.
func (s *Service) searchStarred(ctx context.Context, in SearchInput, kind string, listing store.KnowledgeListing, limit int) ([]Hit, map[string]bool, error) {
	listing.Starred = store.StarredOnly
	items, err := store.ListKnowledge(ctx, s.db, kind, listing, 0)
	if err != nil || len(items) == 0 {
		return nil, nil, err
	}
	starred := make(map[string]bool, len(items))
	for _, it := range items {
		starred[it.ID] = true
	}
	hits, err := s.searchWithin(ctx, in, kind, items, limit)
	return hits, starred, err
}

// searchWithin ranks items -- one kind's, a list small enough to score whole
// -- by the same identifier lane, name votes, lexical and semantic legs, and
// reciprocal-rank fusion as the full search, and returns up to limit hits.
// With no Query there is nothing to rank by: the hits are items in the order
// given (the store lists newest first).
func (s *Service) searchWithin(ctx context.Context, in SearchInput, kind string, items []store.StarredItem, limit int) ([]Hit, error) {
	if len(items) == 0 || limit <= 0 {
		return nil, nil
	}
	ids := make([]string, len(items))
	acc := make(map[string]*fusedItem, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	if in.Query == "" {
		// Listed, not ranked: no leg ran, so there is no floor to apply and
		// the source is the listing itself.
		ids = ids[:min(len(ids), limit)]
		for _, id := range ids {
			acc[id] = &fusedItem{kind: kind}
		}
		hits, err := s.takeHits(ctx, ids, acc, limit, in.Exclude)
		for i := range hits {
			hits[i].Source = "browse"
		}
		return hits, err
	}
	entry := func(id string) *fusedItem {
		f := acc[id]
		if f == nil {
			f = &fusedItem{kind: kind}
			acc[id] = f
		}
		return f
	}

	lexical, err := store.FTSSearchSnippetsWithin(ctx, s.db, in.Query, ids)
	if err != nil {
		return nil, err
	}
	for rank, h := range lexical {
		f := entry(h.ItemID)
		f.score += 1.0 / float64(rrfK+rank+1)
		f.fts = true
		if f.snippet == "" {
			f.snippet = h.Snippet
		}
	}

	if in.Semantic && s.embedder != nil {
		qvec, err := s.searchVector(ctx, in.Query)
		if err != nil {
			return nil, err
		}
		if qvec != nil {
			vecs, err := store.EmbeddingsFor(ctx, s.db, s.embedder.Model(), ids)
			if err != nil {
				return nil, err
			}
			type scored struct {
				id  string
				cos float64
			}
			near := make([]scored, 0, len(vecs))
			for _, id := range ids {
				if v, ok := vecs[id]; ok && len(v) == len(qvec) {
					near = append(near, scored{id, store.Cosine(qvec, v)})
				}
			}
			sort.Slice(near, func(i, j int) bool {
				if near[i].cos != near[j].cos {
					return near[i].cos > near[j].cos
				}
				return near[i].id < near[j].id
			})
			for rank, n := range near {
				f := entry(n.id)
				f.score += 1.0 / float64(rrfK+rank+1)
				f.semantic, f.cosine = true, n.cos
			}
		}
	}

	// The identifier lane, in SearchKnowledgeIdentifiersIn's order.
	fuseIdentifiers(acc, store.RankKnowledgeIdentifiers(in.Query, items))

	return s.takeHits(ctx, rankSearch(acc), acc, limit, in.Exclude)
}

// searchVector embeds the query for the starred lane under candidates'
// degradation contract: a local configuration error surfaces, any other
// failure means a lexical-only lane (nil vector). Under searchPerKind the
// embedder is a onceEmbedder, so this asks the provider at most once per
// search, together with the unstarred lane's own call.
func (s *Service) searchVector(ctx context.Context, query string) ([]float32, error) {
	qvec, err := s.embedder.Embed(ctx, query)
	switch {
	case errors.Is(err, llm.ErrConfig):
		return nil, fmt.Errorf("retrieve.Search: %w", err)
	case err != nil:
		s.logger.Warn("retrieve.Search: embed failed, FTS only", "error", err)
		return nil, nil
	default:
		return qvec, nil
	}
}

// onceEmbedder remembers one query's embedding (or its failure), so the
// several lanes of one search cost one provider round-trip. It lives for one
// Search call, on one goroutine. slot is that search's own embedder field: a
// provider failure empties it, so the lane that asked warns about it and the
// lanes after it run lexical-only without asking again (and warning again).
type onceEmbedder struct {
	inner llm.Embedder
	slot  *llm.Embedder
	text  string
	vec   []float32
	err   error
	done  bool
}

func (e *onceEmbedder) Model() string { return e.inner.Model() }

func (e *onceEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	if e.done && text == e.text {
		return e.vec, e.err
	}
	e.text, e.done = text, true
	if e.vec, e.err = e.inner.Embed(ctx, text); e.err != nil && !errors.Is(e.err, llm.ErrConfig) {
		*e.slot = nil
	}
	return e.vec, e.err
}

// rankSearch promotes the identifier lane ahead of the fused relevance order.
// The lane is the promoted matches alone -- a whole id, a whole name or slug,
// the start or the end of an id -- and the store already ordered it; its
// ordinal preserves the deterministic newest/id ordering within each tier.
// Every other candidate, a name hit included, is ordered by its fused score
// (the text and semantic legs, plus the name vote), then by id, as Recall
// orders its own.
func rankSearch(acc map[string]*fusedItem) []string {
	ids := make([]string, 0, len(acc))
	for id := range acc {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := acc[ids[i]], acc[ids[j]]
		pa := store.IdentifierMatchPriority(a.identifierMatch)
		pb := store.IdentifierMatchPriority(b.identifierMatch)
		if pa != pb {
			return pa < pb
		}
		if a.identifierMatch.Promoted() && a.identifierOrder != b.identifierOrder {
			return a.identifierOrder < b.identifierOrder
		}
		if a.score != b.score {
			return a.score > b.score
		}
		return ids[i] < ids[j]
	})
	return ids
}

// Semantic reports whether this service can match by meaning: an embedder is
// configured. Without one every search is by keyword alone, which the console
// says once under its search box instead of on every row.
func (s *Service) Semantic() bool { return s.embedder != nil }
