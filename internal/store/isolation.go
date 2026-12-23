// Project isolation: the policy fence against agent-to-agent knowledge
// leakage. Every enforcement point (write funnel, read funnel, by-id paths,
// briefing, gardener) routes through CanRead/CanWrite so the whole matrix
// lives here and in one table-driven test. Like the favorite setters, the
// state UPDATE never bumps updated_at -- isolation is owner curation, not
// authorship, and must not churn recency sorts.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// ErrProjectNotFound is returned when a slug has no projects-table row.
var ErrProjectNotFound = errors.New("project not found")

// ErrIsolationHasChildren is returned by TightenProjectIsolation when the
// project still has child projects. Isolation requires a standalone project,
// and re-parenting someone else's children is not this call's decision to make.
var ErrIsolationHasChildren = errors.New("project has child projects")

// ErrNotATighten is returned when the requested state is not tighter than the
// current one. Loosening is immediate and ceremony-free -- nothing has leaked
// while the fence was up -- so it goes through SetProjectIsolation instead.
var ErrNotATighten = errors.New("not a tighten")

// ErrIsolationStandalone is returned by SetProjectParent when either side of a
// parent link is isolated. It is the same topology rule ErrIsolationHasChildren
// enforces from the tighten side, judged from the link side: isolation requires
// a standalone project, so a fenced project may neither take a parent nor be
// one.
//
// It is deliberately NOT an alias of gardener.ErrIsolatedProject: that sentinel
// answers a different question (whether a fenced project may be SPLIT), and one
// name for two refusals would make errors.Is agree where the two do not.
var ErrIsolationStandalone = errors.New("isolation requires a standalone project")

// ErrFamilyMember is returned when a change that is a family change is asked
// of a fenced family's member by another route: its own isolation is its role
// in the family (open for a plain member, confidential or sealed for a
// compartment), so SetProjectIsolation, TightenProjectIsolation and
// LoosenProjectIsolation refuse it, and the open-family writers refuse to add
// it (a fenced member belongs to no other family). Change its role on the
// family page (ApplyFamilyChange).
var ErrFamilyMember = errors.New("project is a member of a fenced family")

// SetProjectIsolation sets a project's isolation state without bumping
// updated_at. Unlike the favorite setters it does NOT treat an unknown slug as
// a no-op: a fence the owner believes is up but never applied fails open, so
// not-found is an error here. A fenced family's member is refused
// (ErrFamilyMember): its isolation is its role in the family. The check and
// the write are one statement, so a member attached in between is still
// refused.
func SetProjectIsolation(ctx context.Context, db *sql.DB, slug string, state core.Isolation) error {
	if !state.Valid() {
		return fmt.Errorf("store.SetProjectIsolation: invalid isolation %q", state)
	}
	res, err := db.ExecContext(ctx, `UPDATE projects SET isolation = ? WHERE slug = ?
		AND slug NOT IN (SELECT project_slug FROM fenced_family_members)`, string(state), slug)
	if err != nil {
		return fmt.Errorf("store.SetProjectIsolation: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store.SetProjectIsolation: %w", err)
	}
	if n == 0 {
		if f, err := fenceOfTx(ctx, db, slug); err == nil && f.Family != "" {
			return fmt.Errorf("store.SetProjectIsolation: %q %w %s: change its role on the family page", slug, ErrFamilyMember, f.Family)
		}
		return fmt.Errorf("store.SetProjectIsolation: %w: %q", ErrProjectNotFound, slug)
	}
	return nil
}

// IsolationOf returns the isolation a project presents to the outside: its
// fence's Outer level (FenceOf). For a standalone project that is its own
// state; a fenced family's member presents its family's level, a compartment
// the tighter of its own and its family's. Every caller -- the label, record
// routing, receipts, the approval kinds, the gardener -- judges a member by
// what it presents to the outside. The global scope ("") is never isolated,
// and an unregistered slug is open by construction -- a project must have a
// projects-table row before it can be fenced.
func IsolationOf(ctx context.Context, db *sql.DB, slug string) (core.Isolation, error) {
	state, err := isolationOfTx(ctx, db, slug)
	if err != nil {
		return "", fmt.Errorf("store.IsolationOf: %w", err)
	}
	return state, nil
}

// isolationOfTx is IsolationOf over any read executor, so a topology mutator can
// judge the fence inside the transaction it is about to write under rather than
// on the pool, where a tighten could land between the check and the UPDATE.
func isolationOfTx(ctx context.Context, q rowQuerier, slug string) (core.Isolation, error) {
	f, err := fenceOfTx(ctx, q, slug)
	if err != nil {
		return "", err
	}
	return f.Outer, nil
}

// CanRead reports whether a session bound to callerProject may read
// targetProject's knowledge ("" is the global scope). A scope always reads
// itself; a fenced (confidential or sealed) target never leaks to another
// scope; a sealed caller reads nothing outside itself, global included.
//
// Before any of that, the request's peer_auth View (internal/access) has the
// first word: a project the caller's OS account may not reach is unreadable
// whatever the binding says -- and that includes the caller's OWN bound
// project, so a binding to a sealed project that slipped past every other gate
// still reads nothing. With peer_auth off no View is set and this check is a
// no-op.
//
// Family fences (FF1 section 2.2): each side is judged by the level it
// presents to the other (Fence.Facing). One unit -- plain members of one
// fenced family -- reads itself freely. Inside one family a compartment is
// judged as today's confidential or sealed target, and a plain target is
// readable unless the caller is a sealed compartment. Across families, or
// for standalone projects, today's steps run on the Outer levels. With no
// fenced family every fence is the project's own state, and this is exactly
// today's matrix.
//
// After the View, and only for a CONFIDENTIAL target, a live grant
// (isolation.requests) opens the target to the one caller project it was
// approved from (access.ReadGranted over the grants the request carries). A
// live read-and-write grant is a live grant: it reads as a read grant does. It
// never opens a sealed target, and a sealed caller still reads nothing outside
// itself. With isolation.requests off no request carries grants and this is a
// no-op too.
//
// The fences are read through the read pool (readHandle): Bash's pre-tool-use
// judges the global scope's on every match, within its 500 ms. A topology
// mutator judges inside its own transaction instead (isolationOfTx).
func CanRead(ctx context.Context, db *sql.DB, callerProject, targetProject string) (bool, error) {
	if !access.Visible(ctx, targetProject) || !access.Visible(ctx, callerProject) {
		return false, nil
	}
	if callerProject == targetProject {
		return true, nil
	}
	caller, target, err := fencePair(ctx, readHandle(db), callerProject, targetProject)
	if err != nil {
		return false, fmt.Errorf("store.CanRead: %w", err)
	}
	return readsFence(caller, target, access.ReadGranted(ctx, callerProject, targetProject)), nil
}

// readsFence is the read matrix over two fences: may caller read target,
// granted reporting a live grant of target to caller (access.ReadGranted). It
// reads nothing else, so the matrix, the family-change preview and the tests
// share one implementation.
func readsFence(caller, target Fence, granted bool) bool {
	if caller.SameUnit(target) {
		return true
	}
	t := target.Facing(caller)
	if t.FencesOutbound() && (t != core.IsolationConfidential || !granted) {
		return false
	}
	return !caller.Facing(target).FencesInbound()
}

// CanReadMeta reports whether a session bound to callerProject may read
// targetProject's metadata: ids, enums, times and hashes -- the fixed fields
// of a control view's row, a dependency edge's {id, status}, a board's typed
// message -- never a byte an agent wrote (R3, the one "metadata" read class).
// Reading metadata adds nothing to the caller's label, as an aggregate count
// does not. It is CanRead, plus a caller in the same fenced family as the
// target: a family's members see the state of each other's items, its
// compartments' included, plus a restricted account's control view
// (access.Controls: a project its entry's control list names, which it never
// reads or writes otherwise), and a warrant executor's (its entry's control
// list, FF5b: it acts in no scope at all, so its caller scope is not asked).
// The View still has the first word.
func CanReadMeta(ctx context.Context, db *sql.DB, callerProject, targetProject string) (bool, error) {
	if access.Controls(ctx, targetProject) && (access.Visible(ctx, callerProject) || access.ExecutorOf(ctx) != "") {
		return true, nil
	}
	ok, err := CanRead(ctx, db, callerProject, targetProject)
	if err != nil || ok {
		return ok, err
	}
	if !access.Visible(ctx, targetProject) || !access.Visible(ctx, callerProject) {
		return false, nil
	}
	caller, target, err := fencePair(ctx, db, callerProject, targetProject)
	if err != nil {
		return false, fmt.Errorf("store.CanReadMeta: %w", err)
	}
	return caller.SameFamily(target), nil
}

// ProposeRefusal is why CanPropose refused, for a refusal's copy: the target
// is no project the caller's control view holds, a standalone fenced project
// with no open standing flow of kind task from the caller's family, or a
// destination the caller's clearance does not clear.
type ProposeRefusal int

const (
	ProposeAllowed ProposeRefusal = iota
	ProposeNotControlled
	ProposeNoFlow
	ProposeNotCleared
)

// CanPropose reports whether a session bound to callerProject may file a
// proposed task into targetProject -- or adjust its own proposal there --
// through a restricted account's control view (FF5; FF1 section 5.3 as the
// G1 answers revised it). A proposal is a write of kind task into a project
// the caller never reads, held until the owner approves it, so it needs:
//
//   - the control view of the target (access.Controls) and a caller scope the
//     View reaches;
//   - a compartment of the caller's own fenced family (access.ShapedFamily),
//     or a standalone fenced project with an open standing flow of kind task
//     from that family to it (owner answer F10);
//   - the clearance (access.WriteClearedKind, kind task): a conversation that
//     read one compartment proposes nothing into another, and nothing out of
//     the family but what the flow carries.
//
// It answers why it refused too (ProposeRefusal). Nothing else of the matrix
// applies: a proposal enters nobody's reads before the owner approves it.
func CanPropose(ctx context.Context, db *sql.DB, callerProject, targetProject string) (bool, ProposeRefusal, error) {
	if !access.Controls(ctx, targetProject) || !access.Visible(ctx, callerProject) {
		return false, ProposeNotControlled, nil
	}
	family, ok := access.ShapedFamily(ctx)
	if !ok {
		return false, ProposeNotControlled, nil
	}
	tf, err := FenceOf(ctx, db, targetProject)
	if err != nil {
		return false, ProposeNotControlled, fmt.Errorf("store.CanPropose: %w", err)
	}
	switch {
	case tf.Family == family && tf.Compartment:
	case tf.Family == "" && tf.Outer.FencesOutbound():
		covers, err := StandingFlowCovers(ctx, db, family, targetProject, core.ItemKindTask)
		if err != nil {
			return false, ProposeNoFlow, fmt.Errorf("store.CanPropose: %w", err)
		}
		if !covers {
			return false, ProposeNoFlow, nil
		}
	default:
		return false, ProposeNotControlled, nil
	}
	if !access.WriteClearedKind(ctx, targetProject, core.ItemKindTask) {
		return false, ProposeNotCleared, nil
	}
	return true, ProposeAllowed, nil
}

// CanReadSession is CanRead for a session row: may a session bound to
// callerProject read a session recorded under sessionProject, its row, its
// name and its findings? A session's project says where it ran, not who it
// was written for, so "" on a session is not the global scope a memory or a
// note is written to on purpose. It is a session that never bound to a
// project: started in a directory no repository maps, or older than project
// binding. Its findings can be any project's work, a confidential or sealed
// one's included, so only a caller that is project-less itself reads it
// (ReadsUnboundSessions). Every other session row is CanRead's.
func CanReadSession(ctx context.Context, db *sql.DB, callerProject, sessionProject string) (bool, error) {
	if sessionProject == "" {
		return ReadsUnboundSessions(ctx, callerProject), nil
	}
	return CanRead(ctx, db, callerProject, sessionProject)
}

// ReadsUnboundSessions reports whether a caller bound to callerProject may
// read the project-less session rows (CanReadSession). Only a project-less
// caller may, and never a restricted account, whatever its binding
// (access.SessionVisible). A session bound to any project, open, confidential
// or sealed, reads none of them (owner decision, 2026-12-03).
func ReadsUnboundSessions(ctx context.Context, callerProject string) bool {
	return callerProject == "" && access.SessionVisible(ctx, "")
}

// ProjectIsolation pairs a project slug with its isolation state.
type ProjectIsolation struct {
	Slug  string         `json:"slug"`
	State core.Isolation `json:"state"`
}

// IsolatedSlugs returns the isolated projects among slugs, in the order given,
// each with the state that fences it. Topology writers call it to refuse a link
// before building one: isolation requires a standalone project, so a fenced slug
// may not join a family or take a parent. Blank and unregistered slugs are open
// by construction and never appear.
func IsolatedSlugs(ctx context.Context, db *sql.DB, slugs []string) ([]ProjectIsolation, error) {
	out, err := isolatedSlugsTx(ctx, db, slugs)
	if err != nil {
		return nil, fmt.Errorf("store.IsolatedSlugs: %w", err)
	}
	return out, nil
}

// Fenced reports whether project is fenced: its text labels whoever reads it
// (IsolatedSlugs for one slug, through the read pool: a hook asks before it
// answers). The global scope is not.
func Fenced(ctx context.Context, db *sql.DB, project string) (bool, error) {
	if project == "" {
		return false, nil
	}
	out, err := isolatedSlugsTx(ctx, readHandle(db), []string{project})
	if err != nil {
		return false, fmt.Errorf("store.Fenced: %w", err)
	}
	return len(out) > 0, nil
}

// isolatedSlugsTx is IsolatedSlugs over any read executor, for a topology writer
// that guards inside its own transaction (see SetProjectParent).
func isolatedSlugsTx(ctx context.Context, q rowQuerier, slugs []string) ([]ProjectIsolation, error) {
	var out []ProjectIsolation
	for _, slug := range slugs {
		slug = strings.TrimSpace(slug)
		if slug == "" {
			continue
		}
		state, err := isolationOfTx(ctx, q, slug)
		if err != nil {
			return nil, err
		}
		if state.FencesOutbound() {
			out = append(out, ProjectIsolation{Slug: slug, State: state})
		}
	}
	return out, nil
}

// isolatedLabels renders "<slug> is <state>" for each fenced project, joined for
// a refusal's copy. It names the slug and the state and NOTHING else: a topology
// refusal must not hide that the project exists (the owner needs to know which
// side to unfence) and must not echo a byte of what it holds.
func isolatedLabels(blocked []ProjectIsolation) string {
	parts := make([]string, len(blocked))
	for i, b := range blocked {
		parts[i] = fmt.Sprintf("%s is %s", b.Slug, b.State)
	}
	return strings.Join(parts, ", ")
}

// IsolationTightenEffects reports what tightening one project's isolation would
// change, or what blocks it. Isolation requires a standalone project (the
// topology rule), so a tighten detaches the project from every family and from
// its parent, and refuses outright while it still has children.
//
// PreviewIsolationTighten produces it without mutating anything -- the console's
// confirm panel and the CLI's --yes path describe the change from it -- and
// TightenProjectIsolation returns it again after performing exactly that.
type IsolationTightenEffects struct {
	// Project is the slug being tightened.
	Project string `json:"project"`
	// From is the project's current state, To the requested one.
	From core.Isolation `json:"from"`
	To   core.Isolation `json:"to"`
	// Families names every family the project would be removed from, sorted.
	Families []string `json:"families,omitempty"`
	// Parent is the parent slug the tighten would detach from, "" when the
	// project already has no parent.
	Parent string `json:"parent,omitempty"`
	// Children lists the slugs parented to this project, sorted. Non-empty means
	// the tighten is BLOCKED: they must be re-parented first, and an apply writes
	// nothing.
	Children []string `json:"children,omitempty"`
}

// Blocked reports whether child projects prevent the tighten.
func (e IsolationTightenEffects) Blocked() bool { return len(e.Children) > 0 }

// DetachesTopology reports whether applying would change topology (leave a
// family, clear the parent link) rather than just flip the isolation flag. It is
// what makes the confirm step consequential.
func (e IsolationTightenEffects) DetachesTopology() bool {
	return len(e.Families) > 0 || e.Parent != ""
}

// PreviewIsolationTighten reports what tightening slug to state would change,
// mutating nothing.
//
// Blocking children are part of the report, not an error: read Blocked() and
// render Children so the owner can re-parent them. Errors are reserved for what
// makes the question unanswerable -- an unknown slug (ErrProjectNotFound), an
// unrecognized state, or a state that is not tighter than the current one
// (ErrNotATighten; loosening needs no ceremony, call SetProjectIsolation).
// Requesting the state the project is already in is a legal no-op tighten: it
// re-asserts the standalone rule instead of erroring on a double submit.
func PreviewIsolationTighten(ctx context.Context, db *sql.DB, slug string, state core.Isolation) (IsolationTightenEffects, error) {
	return isolationTightenEffects(ctx, db, slug, state)
}

// TightenProjectIsolation applies exactly what PreviewIsolationTighten
// described, in one transaction: leave every family, clear the parent link, then
// set the isolation state. It recomputes the effects inside that transaction and
// returns them, so a caller that previewed first can see whether the world moved
// in between. With children present nothing is written and the error is
// ErrIsolationHasChildren -- the returned effects still list them.
//
// The isolation UPDATE never bumps updated_at (isolation is owner curation, not
// authorship, and must not churn recency sorts); the parent detach does, because
// that is a real topology change and SetProjectParent's contract.
//
// A fenced family's member is refused (ErrFamilyMember): its isolation is its
// role in the family, changed on the family page (ApplyFamilyChange).
func TightenProjectIsolation(ctx context.Context, db *sql.DB, slug string, state core.Isolation, now time.Time) (IsolationTightenEffects, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return IsolationTightenEffects{}, fmt.Errorf("store.TightenProjectIsolation: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit

	eff, err := isolationTightenEffects(ctx, tx, slug, state)
	if err != nil {
		return IsolationTightenEffects{}, err
	}
	if eff.Blocked() {
		return eff, fmt.Errorf("store.TightenProjectIsolation: %q %w: re-parent %s first",
			eff.Project, ErrIsolationHasChildren, strings.Join(eff.Children, ", "))
	}

	if len(eff.Families) > 0 {
		families, err := projectFamiliesTx(ctx, tx)
		if err != nil {
			return eff, fmt.Errorf("store.TightenProjectIsolation: %w", err)
		}
		for _, name := range eff.Families {
			// setProjectFamiliesTx drops a family left with no members.
			families[name] = slices.DeleteFunc(slices.Clone(families[name]),
				func(m string) bool { return m == eff.Project })
		}
		if err := setProjectFamiliesTx(ctx, tx, families); err != nil {
			return eff, fmt.Errorf("store.TightenProjectIsolation: %w", err)
		}
	}
	if eff.Parent != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE projects SET parent_slug = '', updated_at = ? WHERE slug = ?`,
			core.FormatTime(now.UTC()), eff.Project); err != nil {
			return eff, fmt.Errorf("store.TightenProjectIsolation: detach parent: %w", err)
		}
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE projects SET isolation = ? WHERE slug = ?`, string(eff.To), eff.Project)
	if err != nil {
		return eff, fmt.Errorf("store.TightenProjectIsolation: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return eff, fmt.Errorf("store.TightenProjectIsolation: %w", err)
	}
	if n == 0 {
		return eff, fmt.Errorf("store.TightenProjectIsolation: %w: %q", ErrProjectNotFound, eff.Project)
	}
	if err := tx.Commit(); err != nil {
		return eff, fmt.Errorf("store.TightenProjectIsolation: commit: %w", err)
	}
	return eff, nil
}

// isolationExecutor is the read+write subset shared by *sql.DB and *sql.Tx that
// the tighten path needs: the topology reads (rowQuerier) plus the families
// read-modify-write (settingsExecutor). It is what lets the preview run on the
// pool and the apply run the identical computation inside its transaction --
// the pool is capped at one connection (see Open), so an apply that reached for
// the *sql.DB helpers mid-transaction would deadlock rather than disagree.
type isolationExecutor interface {
	rowQuerier
	settingsExecutor
}

// isolationTightenEffects computes the tighten report via any executor. It is
// the single implementation behind both the preview and the apply, so what the
// owner confirms is what the transaction performs. A fenced family's member is
// ErrFamilyMember.
func isolationTightenEffects(ctx context.Context, q isolationExecutor, slug string, state core.Isolation) (IsolationTightenEffects, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		// The global scope has no row and is never isolated; guarding here also
		// keeps the children query off `parent_slug = ''`, which matches every
		// rootless project.
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: %w: %q", ErrProjectNotFound, slug)
	}
	if !state.Valid() {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: invalid isolation %q", state)
	}
	p, ok, err := projectBySlugTx(ctx, q, slug)
	if err != nil {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: %w", err)
	}
	if !ok {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: %w: %q", ErrProjectNotFound, slug)
	}
	f, err := fenceOfTx(ctx, q, slug)
	if err != nil {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: %w", err)
	}
	if f.Family != "" {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: %q %w %s: change its role on the family page",
			slug, ErrFamilyMember, f.Family)
	}
	from := p.Isolation
	if from == "" {
		from = core.IsolationOpen // core.Project documents "" as open
	}
	if !from.Valid() {
		return IsolationTightenEffects{}, fmt.Errorf(
			"store: tighten isolation: project %q holds unrecognized isolation %q", slug, p.Isolation)
	}
	if !state.FencesOutbound() || isolationRank(state) < isolationRank(from) {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: %s -> %s is %w", from, state, ErrNotATighten)
	}

	eff := IsolationTightenEffects{Project: slug, From: from, To: state, Parent: p.ParentSlug}

	rows, err := q.QueryContext(ctx,
		`SELECT slug FROM projects WHERE parent_slug = ? ORDER BY slug`, slug)
	if err != nil {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: children: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var child string
		if err := rows.Scan(&child); err != nil {
			return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: children: %w", err)
		}
		eff.Children = append(eff.Children, child)
	}
	if err := rows.Err(); err != nil {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: children: %w", err)
	}

	families, err := projectFamiliesTx(ctx, q)
	if err != nil {
		return IsolationTightenEffects{}, fmt.Errorf("store: tighten isolation: %w", err)
	}
	for name, members := range families {
		if slices.Contains(members, slug) {
			eff.Families = append(eff.Families, name)
		}
	}
	slices.Sort(eff.Families)
	return eff, nil
}

// isolationRank orders the states loosest-first so a tighten can be told from a
// loosen. core.Isolations is declared loosest-first, so the rank is its index.
func isolationRank(i core.Isolation) int { return slices.Index(core.Isolations, i) }

// GlobalMemoriesFromProjectSessions returns the ACTIVE global-scope memories
// whose source session was bound to project, newest-updated first. It is the
// provenance audit behind a tighten: knowledge this project's agents wrote
// OUTSIDE the fence before the fence existed, which no read/write check can
// reach afterwards because the memory itself is global.
//
// The source_session stamp is matched against both spellings a memory can carry
// -- the session NAME for ambient stamps (cc/ab12cd34), the session ULID for
// bound ones (see MemoriesForSession) -- via a UNION subquery rather than a
// JOIN, so a stamp can never match two session rows and duplicate a memory.
//
// It reports only; relocating is a gardener proposal the owner applies.
func GlobalMemoriesFromProjectSessions(ctx context.Context, db *sql.DB, project string) ([]core.Memory, error) {
	project = strings.TrimSpace(project)
	if project == "" {
		// project_slug = '' marks real global sessions, so "" would ask "which
		// global memories came from a global session" -- never the audit's
		// question, and silently answering it would overstate the leak.
		return nil, errors.New("store.GlobalMemoriesFromProjectSessions: empty project is ambiguous -- project_slug='' rows are real global sessions; pass an explicit slug")
	}
	rows, err := db.QueryContext(ctx, `SELECT `+memoryCols+`
		FROM memories_index
		WHERE project = '' AND invalid_at IS NULL AND source_session <> ''
		  AND source_session IN (
		      SELECT id FROM sessions WHERE project_slug = ?
		      UNION
		      SELECT name FROM sessions WHERE project_slug = ?
		  )
		ORDER BY updated_at DESC, id DESC`, project, project)
	if err != nil {
		return nil, fmt.Errorf("store.GlobalMemoriesFromProjectSessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	mems, err := scanMemories(rows)
	if err != nil {
		return nil, fmt.Errorf("store.GlobalMemoriesFromProjectSessions: %w", err)
	}
	return mems, nil
}

// CanWrite reports whether a session bound to callerProject may write into
// targetProject ("" is the global scope), for a write that names no item kind:
// CanWriteKind with kind "", which no standing flow carries.
func CanWrite(ctx context.Context, db *sql.DB, callerProject, targetProject string) (bool, error) {
	return CanWriteKind(ctx, db, callerProject, targetProject, "")
}

// CanWriteKind reports whether a session bound to callerProject may write an
// item of kind (core.ItemKind*, access.FlowKinds; "" for none) into
// targetProject ("" is the global scope). It asks, in this order:
//
//  1. The request's peer_auth View: a restricted account writes only into the
//     open projects it reaches (never the global scope), and the owner never
//     writes into a locked project without a lease. With peer_auth off no
//     View is set and this is a no-op.
//  2. Clearance (isolation.requests, access.WriteClearedKind), which only
//     refuses: the destination must be cleared for everything the
//     conversation the request speaks for holds -- every entry of its label
//     is the destination, or is cleared into it by its family, an approved
//     flow or a standing flow carrying kind, and an open project or the
//     global scope only while the label is empty (or through a standing
//     flow). It holds for the caller's own project too: a conversation
//     holding fenced content does not write it into an open project by
//     binding there. With isolation.requests off no request carries a
//     conversation, and nothing is refused here.
//  3. The caller's outbound fence, judged by the level it presents to the
//     target (Fence.Facing): a fenced caller writes nowhere else -- an
//     agent-initiated outside write, global included, is an outbound leak.
//     One unit (the same project, or plain members of one fenced family)
//     writes itself; a plain member writes into its family's compartments,
//     since the family's content may enter them. Two things open it: a live
//     read-and-write grant of the target approved from the conversation's
//     home, when the caller is that home and presents confidential
//     (access.WriteGranted, the mirror of ReadGranted in CanRead; a sealed
//     caller is never opened); and, for a plain member writing outside its
//     family, an open standing flow of the family into the target carrying
//     kind.
//  4. The target's inbound fence, judged by the level it presents to the
//     caller: a sealed target admits nothing from outside, and no grant ever
//     opens one, while a confidential target stays writable from outside
//     (relocating knowledge INTO the fence is how it gets there).
//
// With no fenced family every fence is the project's own state, and this is
// exactly today's matrix.
func CanWriteKind(ctx context.Context, db *sql.DB, callerProject, targetProject, kind string) (bool, error) {
	if !access.Writable(ctx, targetProject) || !access.Visible(ctx, callerProject) {
		return false, nil
	}
	if !access.WriteClearedKind(ctx, targetProject, kind) {
		return false, nil
	}
	if callerProject == targetProject {
		return true, nil
	}
	caller, target, err := fencePair(ctx, db, callerProject, targetProject)
	if err != nil {
		return false, fmt.Errorf("store.CanWriteKind: %w", err)
	}
	flowed := false
	if caller.Plain() && !caller.SameFamily(target) && caller.Facing(target).FencesOutbound() {
		if flowed, err = standingFlowCovers(ctx, db, caller.Family, targetProject, kind); err != nil {
			return false, fmt.Errorf("store.CanWriteKind: %w", err)
		}
	}
	return writesFence(caller, target, access.WriteGranted(ctx, callerProject, targetProject), flowed), nil
}

// writesFence is the write matrix's fence steps over two fences: may caller
// write into target, granted reporting a live read-and-write grant of target
// from the conversation's home (access.WriteGranted) and flowed an open
// standing flow of caller's family into target carrying the write's kind. It
// reads nothing else (the View and the clearance are CanWriteKind's), so the
// matrix, the family-change preview and the tests share one implementation.
func writesFence(caller, target Fence, granted, flowed bool) bool {
	if caller.SameUnit(target) {
		return true
	}
	if c := caller.Facing(target); c.FencesOutbound() {
		opened := c == core.IsolationConfidential && granted
		if caller.Plain() && !caller.SameFamily(target) && flowed {
			opened = true
		}
		if !opened {
			return false
		}
	}
	return !target.Facing(caller).FencesInbound()
}

// Relation is how one project stands to another across the family fences
// (FenceRelation): the one relation the board's edge policy reads beside the
// sender's clearance.
type Relation string

// Relations.
const (
	// RelationSameUnit: the same project, or plain members of one fenced
	// family.
	RelationSameUnit Relation = "same_unit"
	// RelationIntoCompartment: a plain member of a fenced family to one of
	// its compartments.
	RelationIntoCompartment Relation = "into_compartment"
	// RelationOutOfCompartment: a compartment to a plain member of its
	// family.
	RelationOutOfCompartment Relation = "out_of_compartment"
	// RelationCompartmentToCompartment: one compartment to another of the
	// same family.
	RelationCompartmentToCompartment Relation = "compartment_to_compartment"
	// RelationOutside: anything else -- two families, a family and a
	// standalone project, two standalone projects, the global scope.
	RelationOutside Relation = "outside"
)

// Relations is the canonical relation set.
var Relations = []Relation{RelationSameUnit, RelationIntoCompartment, RelationOutOfCompartment,
	RelationCompartmentToCompartment, RelationOutside}

// FenceRelation returns how from stands to to across the family fences, as
// the topology stands now. It reads no View and no clearance: the board reads
// it beside the sender's clearance (store.SessionClearance for a recipient's).
func FenceRelation(ctx context.Context, db *sql.DB, from, to string) (Relation, error) {
	f, t, err := fencePair(ctx, db, from, to)
	if err != nil {
		return "", fmt.Errorf("store.FenceRelation: %w", err)
	}
	return relationOf(f, t), nil
}

// relationOf is FenceRelation over two fences.
func relationOf(from, to Fence) Relation {
	switch {
	case from.SameUnit(to):
		return RelationSameUnit
	case !from.SameFamily(to):
		return RelationOutside
	case from.Plain():
		return RelationIntoCompartment
	case to.Plain():
		return RelationOutOfCompartment
	}
	return RelationCompartmentToCompartment
}

// RecordDestKind names where a conversation's own record goes
// (RecordDestinationOf).
type RecordDestKind uint8

const (
	// RecordDestAmbient: the conversation's ambient row, as always. A
	// conversation that holds no isolated project keeps its record there, and
	// so does one native to a confidential or sealed project, whatever it binds
	// itself to: its home keeps its record.
	RecordDestAmbient RecordDestKind = iota
	// RecordDestLink: the explicit session the conversation bound itself to,
	// with session_start, in the one isolated unit its links reach from an
	// ambient row outside every isolated project (one isolated project, or
	// the plain members of one fenced family). The record goes there for the
	// rest of the conversation, whatever it binds to afterwards.
	RecordDestLink
	// RecordDestWithheld: nowhere. From an ambient row outside every isolated
	// project, the conversation's links reach more than one isolated unit, so
	// a record written in any one of them could carry another's content into
	// it, and the ambient row's would carry them out.
	RecordDestWithheld
)

// RecordDestination is where one conversation's own record goes -- the
// SessionEnd harvest, Codex's Stop findings, and its plan and subagent
// captures -- and what that was decided from. A conversation is one client
// session id: its ambient row plus the explicit sessions session_start linked
// to it (LinkedSessionsByExternalIdentity).
type RecordDestination struct {
	Kind RecordDestKind
	// Session is the link the record goes to (RecordDestLink); the zero
	// Session otherwise.
	Session core.Session
	// Ambient is the conversation's ambient row, when HasAmbient.
	Ambient    core.Session
	HasAmbient bool
	// Links are the conversation's explicit sessions in any status, newest
	// first.
	Links []core.Session
	// Fenced lists the distinct isolated (confidential or sealed) projects the
	// conversation holds -- its ambient row's and its links' -- sorted. It
	// names projects only, never anything they hold.
	Fenced []string
}

// Holds reports whether project is one of the isolated projects the
// conversation holds.
func (d RecordDestination) Holds(project string) bool {
	return slices.Contains(d.Fenced, project)
}

// Home is the conversation's home when its record goes to its ambient row
// (RecordDestAmbient): that row's project, which after a move is the child's.
// With isolation.requests on, the hooks file the whole record there -- the
// harvest and the captures, wherever the hook's cwd is -- once the clearance
// clears it. ok is false for any other destination, and for a conversation
// with no ambient row.
func (d RecordDestination) Home() (string, bool) {
	if d.Kind != RecordDestAmbient || !d.HasAmbient {
		return "", false
	}
	return d.Ambient.ProjectSlug, true
}

// RecordDestinationOf decides where the conversation a client's full external
// identity names keeps its own record, from the projects of its ambient row and
// of every explicit session linked to it, in any status: a link the agent
// ended, or the idle reaper expired, still says where the conversation went.
//
// The isolated projects among them decide, judged by the matrix's own
// predicate on the level each presents to the outside (Outer, FencesOutbound:
// a session bound to the project may not write outside it). None: the ambient
// row, as always. The ambient row's own among them: the ambient row, whatever
// else the links reach, so a conversation native to an isolated project keeps
// its record at home. Otherwise they count by unit (Fence.Unit): the plain
// members of one fenced family are one unit, which shares its content freely,
// and every other isolated project, a compartment included, is a unit of its
// own. One unit: the newest link in it, since a record kept anywhere else
// would carry that unit's content out of it. Two or more: nowhere
// (RecordDestWithheld).
//
// It reads no View and no grant: where a conversation's record goes is a fact
// about the conversation, and the caller still judges whether it may write
// there (the hooks ask the View before writing into a link). The clearance
// rule agrees with it over the same rows (ConversationClearance): a fenced
// home is cleared for what its own sessions reach, the one fenced project an
// open home's links reach is cleared for itself, and two refuse each other.
// Grants it does not read: what one adds to the label the clearance judges,
// and with isolation.requests on the hooks ask the clearance of every
// destination before writing there -- the home included -- so a record the
// clearance refuses lands nowhere (internal/hooks home.go).
func RecordDestinationOf(ctx context.Context, db *sql.DB, externalClient, externalSessionID string) (RecordDestination, error) {
	if externalClient == "" || externalSessionID == "" {
		return RecordDestination{}, nil
	}
	ambient, found, err := AmbientSessionByExternalIdentity(ctx, db, externalClient, externalSessionID)
	if err != nil {
		return RecordDestination{}, fmt.Errorf("store.RecordDestinationOf: %w", err)
	}
	links, err := LinkedSessionsByExternalIdentity(ctx, db, externalClient, externalSessionID)
	if err != nil {
		return RecordDestination{}, fmt.Errorf("store.RecordDestinationOf: %w", err)
	}
	d, err := recordDestinationFrom(ctx, db, RecordDestination{Ambient: ambient, HasAmbient: found, Links: links})
	if err != nil {
		return RecordDestination{}, fmt.Errorf("store.RecordDestinationOf: %w", err)
	}
	return d, nil
}

// recordDestinationFrom decides d's Kind, Session and Fenced from its ambient
// row and links (RecordDestinationOf), reading the fences over any executor.
func recordDestinationFrom(ctx context.Context, q rowQuerier, d RecordDestination) (RecordDestination, error) {
	slugs := make([]string, 0, len(d.Links)+1)
	if d.HasAmbient {
		slugs = append(slugs, d.Ambient.ProjectSlug)
	}
	for _, l := range d.Links {
		slugs = append(slugs, l.ProjectSlug)
	}
	slices.Sort(slugs)
	d.Fenced = nil
	unitOf := map[string]string{}
	for _, slug := range slices.Compact(slugs) {
		slug = strings.TrimSpace(slug)
		if slug == "" {
			continue
		}
		f, err := fenceOfTx(ctx, q, slug)
		if err != nil {
			return RecordDestination{}, err
		}
		if f.Outer.FencesOutbound() {
			d.Fenced = append(d.Fenced, slug)
			unitOf[slug] = f.Unit()
		}
	}
	units := map[string]bool{}
	for _, u := range unitOf {
		units[u] = true
	}
	d.Kind, d.Session = RecordDestAmbient, core.Session{}
	switch {
	case len(d.Fenced) == 0:
	case d.HasAmbient && d.Holds(d.Ambient.ProjectSlug):
		// Native to an isolated project: its home keeps its record.
	case len(units) > 1:
		d.Kind = RecordDestWithheld
	default:
		// Links are newest first, so this is the newest link into the unit.
		// A slug that names none (the lookup trims, a stored slug never needs
		// it) is not a place to guess: nowhere.
		unit := unitOf[d.Fenced[0]]
		if i := slices.IndexFunc(d.Links, func(l core.Session) bool {
			u, ok := unitOf[l.ProjectSlug]
			return ok && u == unit
		}); i >= 0 {
			d.Kind, d.Session = RecordDestLink, d.Links[i]
		} else {
			d.Kind = RecordDestWithheld
		}
	}
	return d, nil
}
