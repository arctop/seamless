package console

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/markdown"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

// The detail handlers here serve a single entity three ways: JSON for the CLI,
// an HTML fragment for the reading panel (?peek=1), and -- by default -- for
// a memory, a note and a task, the item's own page (itempage.go: the item
// alone in one reading frame, a shareable, no-JS URL). A memory's and a note's
// fragment is the page's own item-sheet; a task has a reader fragment too
// (?reader=1). Entity references
// across the console link to these routes; a plain click on one reads its
// ?peek=1 fragment in the reading panel (static/panel.js) without a page
// navigation, or, on the Diary and Interactions, in their detail pane. Each
// fragment's root names its project (data-panel-project) for the panel's
// header.

// memoryRef is a compact pointer to another memory (a supersession neighbor),
// enough to render a peek link.
type memoryRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Project string `json:"project,omitempty"`
}

// memoryDetail is the payload for a single memory's peek/detail. Body is the
// rendered markdown HTML the template shows; BodyText is the raw source (JSON +
// the no-files fallback), so the two never double-escape each other.
type memoryDetail struct {
	ID           string        `json:"id"`
	Kind         string        `json:"kind"`
	Name         string        `json:"name"`
	Description  string        `json:"description"`
	Project      string        `json:"project"`
	Status       string        `json:"status"` // active|superseded|archived
	Body         template.HTML `json:"-"`
	BodyText     string        `json:"body"`
	BodyLoaded   bool          `json:"bodyAvailable"`
	Tags         []string      `json:"tags,omitempty"`
	Created      time.Time     `json:"created"`
	Updated      time.Time     `json:"updated"`
	Injects      int           `json:"injects"`
	Reads        int           `json:"reads"`
	LastInjected *time.Time    `json:"lastInjected,omitempty"`
	LastRead     *time.Time    `json:"lastRead,omitempty"`
	// Utility is the normalized time-decayed demand score ranking feeds on;
	// UtilityParts is its per-signal breakdown so the number is inspectable.
	Utility      float64                  `json:"utility,omitempty"`
	UtilityParts *store.UtilityComponents `json:"utilityParts,omitempty"`
	// SurfacedAge is how long ago this memory last entered an agent context
	// ("4m", "47d", or "never"), and SurfacedTone the staleness verdict behind
	// its chip. These two -- utility and staleness -- are the decision signals
	// a reader needs first, so the reader leads with them and demotes the rest.
	SurfacedAge  string `json:"-"`
	SurfacedTone string `json:"-"` // "ok" (<=7d) | "" (7d to staleDays) | "warn" (past staleDays, or long-unseen)
	// BodyIsEcho reports that the stored body adds nothing to the description:
	// absent, or the same sentence again. The reader says so instead of
	// printing one sentence twice and calling the second one the body.
	BodyIsEcho   bool         `json:"-"`
	Source       string       `json:"sourceSession,omitempty"`   // session name
	SourceID     string       `json:"sourceSessionId,omitempty"` // resolved ULID, for a link
	SourceFace   *bdFace      `json:"-"`                         // that session's face (agent_face.go)
	Model        string       `json:"model,omitempty"`           // producing model, as the provider names it
	Harness      string       `json:"harness,omitempty"`         // producing client, resolved from the source session
	Account      string       `json:"account,omitempty"`         // restricted account that wrote the content ("" = owner)
	Favorite     bool         `json:"favorite,omitempty"`
	MayContain   []core.Stamp `json:"mayContain,omitempty"` // the file's provenance stamps (console stamp.go)
	ReplacedBy   string       `json:"replacedBy,omitempty"` // name of the superseder
	ReplacedByID string       `json:"replacedById,omitempty"`
	Supersedes   []memoryRef  `json:"supersedes,omitempty"` // reverse: memories this replaced
	FilePath     string       `json:"filePath"`
	AbsPath      string       `json:"absPath"`
	// Level is the console level, for the item's one gate (the utility
	// score): the panel's fragment has no page around it to ask.
	// Presentation only -- never in the JSON.
	Level      level        `json:"-"`
	EditURL    template.URL `json:"-"`
	CanArchive bool         `json:"-"`
	// Restore is the inactive banner's restore control (restoreViewOf,
	// memories.go). Presentation only.
	Restore restoreView `json:"-"`
	// file is the memory as its file was read for Body (zero when it was
	// not): what Confirm this content confirms (toolrules.go).
	file core.Memory
}

// memoryDetailData projects an index row into the full detail payload: body
// from the file, retrieval stats, provenance, and supersession both ways.
func (s *Service) memoryDetailData(ctx context.Context, m core.Memory) (memoryDetail, error) {
	status := "active"
	if !m.Active() {
		if m.SupersededBy != "" {
			status = "superseded"
		} else {
			status = "archived"
		}
	}
	abs, edit := absAndEditURL(s.cfg.DataDir, m.FilePath)
	d := memoryDetail{
		Level: s.consoleLevel(ctx).Level,
		ID:    m.ID, Kind: string(m.Kind), Name: m.Name, Description: m.Description,
		Project: m.Project, Status: status, Tags: m.Tags,
		Created: m.Created, Updated: m.Updated, Model: m.Model,
		Account: m.Account, Favorite: m.Favorite,
		FilePath: m.FilePath, AbsPath: abs, EditURL: edit,
		CanArchive: s.cfg.Files != nil && m.Active(),
	}

	// Body lives in the file, not the index. A nil Files subsystem or a read
	// error leaves the metadata intact with the body simply unavailable.
	if s.cfg.Files != nil {
		if full, ferr := s.cfg.Files.Store().ReadMemory(m.FilePath); ferr != nil {
			s.logger.Warn("console: read memory body", "id", m.ID, "error", ferr)
		} else {
			d.BodyText = full.Body
			d.BodyLoaded = true
			d.file = full
			d.Body = s.renderBody(ctx, full.Body, m.Project)
			d.MayContain = core.StampsShown(full.MayContain, m.Project)
		}
	} else {
		d.MayContain = s.itemStamps(ctx, core.ItemKindMemory, m.ID, m.Project)
	}

	if stat, found, serr := store.GetRetrievalStat(ctx, s.db(ctx), m.ID); serr != nil {
		s.logger.Warn("console: memory retrieval stat", "id", m.ID, "error", serr)
	} else if found {
		d.Injects, d.Reads = stat.InjectCount, stat.ReadCount
		d.LastInjected, d.LastRead = stat.LastInjectedAt, stat.LastReadAt
		d.Utility = stat.Utility
		if !stat.Components.IsZero() {
			c := stat.Components
			d.UtilityParts = &c
		}
	}
	d.SurfacedAge, d.SurfacedTone = surfacedStaleness(d.LastInjected, m.Created, time.Now(), s.staleDays())
	d.BodyIsEcho = bodyEchoesDescription(d.BodyText, m.Description)

	// Provenance: SourceSession holds a session name (ambient stamps) or a
	// session ULID (bound stamps); resolve either to the row for the link and
	// the harness half of the attribution pill.
	resolve := s.sourceSessionResolver(ctx)
	if sess := resolve(m.SourceSession); sess.ID != "" {
		d.SourceID, d.SourceFace = sess.ID, faceIn(sess)
	}
	d.Source = sourceSessionLabel(resolve, m.SourceSession)
	d.Harness = harnessOfSource(resolve, m.SourceSession)

	// Supersession, both directions.
	if m.SupersededBy != "" {
		if by, found, serr := store.MemoryByID(ctx, s.db(ctx), m.SupersededBy); serr != nil {
			s.logger.Warn("console: memory superseder", "id", m.SupersededBy, "error", serr)
		} else if found {
			d.ReplacedBy, d.ReplacedByID = by.Name, by.ID
		}
	}
	s.withholdUnreadSuccessor(ctx, &d, m)
	superseded, err := store.MemoriesSuperseding(ctx, s.db(ctx), m.ID)
	if err != nil {
		return memoryDetail{}, err
	}
	for _, sm := range superseded {
		d.Supersedes = append(d.Supersedes, memoryRef{
			ID: sm.ID, Name: sm.Name, Kind: string(sm.Kind), Project: sm.Project,
		})
	}
	d.Restore = s.restoreViewOf(ctx, m)
	return d, nil
}

// memoryDetailByID loads a memory and projects it into its detail payload.
// found=false means no such memory.
func (s *Service) memoryDetailByID(ctx context.Context, id string) (memoryDetail, bool, error) {
	m, ok, err := store.MemoryByID(ctx, s.db(ctx), id)
	if err != nil || !ok {
		return memoryDetail{}, ok, err
	}
	d, err := s.memoryDetailData(ctx, m)
	if err != nil {
		return memoryDetail{}, false, err
	}
	return d, true, nil
}

func (s *Service) memoryDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	m, ok, err := store.MemoryByID(ctx, s.db(ctx), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r, "No memory with id "+id+".")
		return
	}
	if part := r.URL.Query().Get("part"); part != "" {
		if part != memorySessionsPart {
			s.badRequest(w, r, fmt.Sprintf("invalid part %q: valid values are %s (or omit)", part, memorySessionsPart))
			return
		}
		s.renderBlock(w, r, s.fragments["memory"], "memory-sessions", s.surfacedToOf(ctx, id))
		return
	}
	// The memory's own page shows how it is in use: its numbers are as fresh
	// as the Memories list's were (the JSON and the fragments read them as
	// they are, as they always did).
	q := r.URL.Query()
	if !wantsJSON(r) && q.Get("peek") != "1" {
		s.freshRetrievalStats(ctx)
	}
	d, err := s.memoryDetailData(ctx, m)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, d)
		return
	}
	compare, err := comparedWith(q, d)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	if q.Get("peek") == "1" {
		page, err := s.memoryItemOf(ctx, d, "", compare, true)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.renderFragment(w, r, "memory", page)
		return
	}
	// The memory's own page reads the list's state from the URL
	// (itempage.go), never the list.
	lq, v, ok := s.parseMemoryRequest(w, r)
	if !ok {
		return
	}
	s.memoryItemPage(w, r, d, lq, v, compare)
}

// noteDetail is the payload for a single note's peek/detail.
type noteDetail struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Slug        string        `json:"slug"`
	Description string        `json:"description"`
	Project     string        `json:"project"`
	Body        template.HTML `json:"-"`
	BodyText    string        `json:"body"`
	BodyLoaded  bool          `json:"bodyAvailable"`
	Words       int           `json:"words,omitempty"`
	Tags        []string      `json:"tags,omitempty"`
	SourceURL   string        `json:"sourceUrl,omitempty"`
	Model       string        `json:"model,omitempty"`   // producing model, as the provider names it
	Account     string        `json:"account,omitempty"` // restricted account that wrote the content ("" = owner)
	Favorite    bool          `json:"favorite,omitempty"`
	MayContain  []core.Stamp  `json:"mayContain,omitempty"` // the file's provenance stamps (console stamp.go)
	Created     time.Time     `json:"created"`
	Updated     time.Time     `json:"updated"`
	FilePath    string        `json:"filePath"`
	AbsPath     string        `json:"absPath"`
	EditURL     template.URL  `json:"-"`
	// Delete is the reader's delete control (deleteViewOf, notes.go).
	// Presentation only.
	Delete noteDeletion `json:"-"`
}

// noteDetailData projects an index row into the full detail payload, reading
// the body from the file (a nil Files subsystem degrades to metadata only).
func (s *Service) noteDetailData(ctx context.Context, n core.Note) noteDetail {
	abs, edit := absAndEditURL(s.cfg.DataDir, n.FilePath)
	d := noteDetail{
		ID: n.ID, Title: n.Title, Slug: n.Slug, Description: n.Description,
		Project: n.Project, Tags: n.Tags, SourceURL: n.SourceURL, Model: n.Model,
		Account: n.Account, Favorite: n.Favorite, Created: n.Created, Updated: n.Updated,
		FilePath: n.FilePath, AbsPath: abs, EditURL: edit,
	}
	if s.cfg.Files != nil {
		if full, ferr := s.cfg.Files.Store().ReadNote(n.FilePath); ferr != nil {
			s.logger.Warn("console: read note body", "id", n.ID, "error", ferr)
		} else {
			d.BodyText = full.Body
			d.BodyLoaded = true
			d.Words = len(strings.Fields(full.Body))
			d.Body = s.renderBody(ctx, full.Body, n.Project)
			d.MayContain = core.StampsShown(full.MayContain, n.Project)
		}
	} else {
		d.MayContain = s.itemStamps(ctx, core.ItemKindNote, n.ID, n.Project)
	}
	d.Delete = s.deleteViewOf(ctx, n)
	return d
}

// noteDetailByID loads a note and projects it into its detail payload.
// found=false means no such note.
func (s *Service) noteDetailByID(ctx context.Context, id string) (noteDetail, bool, error) {
	n, ok, err := store.NoteByID(ctx, s.db(ctx), id)
	if err != nil || !ok {
		return noteDetail{}, ok, err
	}
	return s.noteDetailData(ctx, n), true, nil
}

func (s *Service) noteDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	n, ok, err := store.NoteByID(ctx, s.db(ctx), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r, "No note with id "+id+".")
		return
	}
	d := s.noteDetailData(ctx, n)
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, d)
		return
	}
	if r.URL.Query().Get("peek") == "1" {
		s.renderFragment(w, r, "note", s.noteItemOf(ctx, d, "", true))
		return
	}
	// The note's own page reads the list's state from the URL
	// (itempage_note.go), never the list.
	lq, v, ok := s.parseNoteRequest(w, r)
	if !ok {
		return
	}
	s.noteItemPage(w, r, d, lq, v)
}

// taskRef is a compact pointer to a related task (a dependency or a dependent).
type taskRef struct {
	ID     string        `json:"id"`
	Title  string        `json:"title"`
	Status string        `json:"status"`
	Kind   string        `json:"kind,omitempty"` // "gate" for a gate, "" for a step
	Gate   *taskGateView `json:"gate,omitempty"`
	Word   taskWord      `json:"word"` // its state in the owner's words (taskwords.go)
	// project is the linked task's own project, which may be another than the
	// task's: the owner API names it then (phoneElsewhere).
	project string
}

// taskDetail is the payload for a single task's peek/detail. Unlike the Tasks
// list rows, it renders the task Body and resolves both dependency directions.
type taskDetail struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Project  string `json:"project"`
	Status   string `json:"status"`
	Favorite bool   `json:"favorite,omitempty"`
	// Body is the rendered markdown HTML the template shows; BodyText is the raw
	// source (JSON output), so the two never double-escape each other.
	Body        template.HTML `json:"-"`
	BodyText    string        `json:"body"`
	PlanSlug    string        `json:"planSlug,omitempty"`
	CreatedBy   string        `json:"createdBy,omitempty"`
	ClaimedBy   string        `json:"claimedBy,omitempty"`
	LeaseExpiry *time.Time    `json:"leaseExpiry,omitempty"`
	ClaimLive   bool          `json:"claimLive,omitempty"` // lease unexpired as of render time
	Deps        []taskRef     `json:"deps,omitempty"`      // tasks this one depends on
	Blocks      []taskRef     `json:"blocks,omitempty"`    // tasks that depend on this one
	// Word is the task's state in the owner's words (taskwords.go). Creator
	// and Holder are the sessions created_by and claimed_by name, resolved to
	// a name and a link where the request reads them; Lease says where the
	// claim's lease stands ("lease live, 12m left", "lapsed 3m ago").
	Word    taskWord     `json:"word"`
	Creator *taskSession `json:"creator,omitempty"`
	Holder  *taskSession `json:"holder,omitempty"`
	Lease   string       `json:"lease,omitempty"`
	// LockedBlockers are this task's unfinished blockers in a locked project
	// the request does not read, one project slug per
	// blocker (markLockedBlockers' rule): the request's handle hides them
	// and their edges, so Deps leaves them out. nil while nothing is locked.
	LockedBlockers []string   `json:"lockedBlockers,omitempty"`
	Created        time.Time  `json:"created"`
	Updated        time.Time  `json:"updated"`
	Closed         *time.Time `json:"closed,omitempty"`
	// Account is the restricted local account that created the task and
	// UpdatedAccount the one whose rewrite of its title or body the text may
	// still carry (never a status flip or a claim); "" for the owner.
	Account        string `json:"account,omitempty"`
	UpdatedAccount string `json:"updatedAccount,omitempty"`
	// Filed is "filed via <label> for <session id>" for a task a warrant
	// executor filed for a requester (tasks_file), "" for every other; and
	// FiledEdited says its title or body changed since the filing, when the
	// line reads "filed via <label>, edited since filing" instead.
	Filed       string `json:"filed,omitempty"`
	FiledEdited bool   `json:"filedEdited,omitempty"`
	// MayContain is the task's provenance stamps, from the index (console
	// stamp.go).
	MayContain []core.Stamp `json:"mayContain,omitempty"`
	// Kind is "gate" for a gate-kind task, "" for a step; Gate is what the
	// task waits on outside Seamless, open or cleared, nil when nothing.
	Kind string        `json:"kind,omitempty"`
	Gate *taskGateView `json:"gate,omitempty"`
	// History is what happened to the task, oldest first, from its
	// task.transition events read through the request's handle (taskHistory):
	// created, claimed, released, reopened, closed, its gate set and cleared,
	// each by whom and when. HistoryMore says older events were left out.
	History     []taskHistoryEntry `json:"history,omitempty"`
	HistoryMore bool               `json:"historyMore,omitempty"`
	// Revisions are the task's earlier bodies, newest first (migration 054):
	// each body a tasks_update replaced or appended to. Read through the
	// request's handle (s.db), which hides them with their task; nil while
	// the body was never replaced, so the page renders nothing for them.
	Revisions []taskRevisionView `json:"revisions,omitempty"`
	// Next is where this fragment's owner actions (star, release, close,
	// reopen, mark as handled) return to, when the surface that fetched it
	// asked for one. Empty leaves each action on its own default -- the task
	// page or the tasks library.
	Next string `json:"-"`
	// Actions are the owner's actions the task offers as of the read
	// (actionsFor): presentation only, never in the JSON.
	Actions taskActions `json:"-"`
}

// taskRevisionView is one of a task's earlier bodies on the task page: the
// body rendered like the task's own, the change that replaced it (replace or
// append), when, and the session whose call made it.
type taskRevisionView struct {
	Revision       int           `json:"revision"`
	Body           template.HTML `json:"-"`
	BodyText       string        `json:"body"`
	Change         string        `json:"change"`
	ReplacedAt     time.Time     `json:"replacedAt"`
	ReplacedBy     string        `json:"replacedBy,omitempty"`
	UpdatedAccount string        `json:"updatedAccount,omitempty"`
	// Face is the face of the session that made the change (agent_face.go).
	Face *bdFace `json:"-"`
}

// DependsOn counts every blocker the detail names: the readable ones and the
// ones a locked project holds.
func (d taskDetail) DependsOn() int { return len(d.Deps) + len(d.LockedBlockers) }

// LockedIn is each locked project that blocks this task, once.
func (d taskDetail) LockedIn() []string { return slices.Compact(slices.Clone(d.LockedBlockers)) }

// taskDetailData projects a task into the full detail payload, resolving both
// dependency directions, the sessions it names, and the words for it and for
// each task it links.
func (s *Service) taskDetailData(ctx context.Context, t core.Task) (taskDetail, error) {
	now := time.Now().UTC()
	namer := s.sessionNamer(ctx)
	d := taskDetail{
		ID: t.ID, Title: t.Title, Project: t.ProjectSlug, Status: string(t.Status),
		Favorite: t.Favorite,
		BodyText: t.Body, PlanSlug: t.PlanSlug, CreatedBy: t.CreatedBy,
		ClaimedBy: t.ClaimedBy, LeaseExpiry: t.LeaseExpiresAt,
		Account: t.Account, UpdatedAccount: t.UpdatedAccount, Filed: t.Filed.Line(), FiledEdited: t.Filed.Edited(),
		ClaimLive: t.ClaimLive(now),
		Created:   t.CreatedAt, Updated: t.UpdatedAt, Closed: t.ClosedAt,
		Kind: taskKind(t), Gate: gateView(t),
		Creator: s.creatorLink(ctx, t.CreatedBy, namer),
		Holder:  holderLink(t.ClaimedBy, namer),
	}
	d.Actions = actionsFor(t, d.ClaimLive)
	if t.ClaimedBy != "" {
		d.Lease = claimLease(t.LeaseExpiresAt, d.ClaimLive, now)
	}
	// Task bodies get the same markdown + wiki-link treatment as memory/note
	// bodies, scoped to the task's project.
	d.Body = s.renderBody(ctx, t.Body, t.ProjectSlug)
	d.MayContain = s.itemStamps(ctx, core.ItemKindTask, t.ID, t.ProjectSlug)
	revs, err := store.TaskBodyRevisions(ctx, s.db(ctx), t.ID)
	if err != nil {
		return taskDetail{}, err
	}
	for _, r := range revs {
		d.Revisions = append(d.Revisions, taskRevisionView{Revision: r.Revision,
			Body: s.renderBody(ctx, r.Body, t.ProjectSlug), BodyText: r.Body, Change: string(r.Change),
			ReplacedAt: r.ReplacedAt, ReplacedBy: r.ReplacedBy, UpdatedAccount: r.UpdatedAccount,
			Face: faceIn(namer(r.ReplacedBy))})
	}
	if d.History, d.HistoryMore, err = s.taskHistory(ctx, t.ID, namer); err != nil {
		return taskDetail{}, err
	}
	var linked []core.Task // the tasks this one links, worded together below
	for _, depID := range t.DependsOn {
		dep, derr := store.TaskByID(ctx, s.db(ctx), depID)
		if derr != nil {
			if errors.Is(derr, store.ErrTaskNotFound) {
				continue // a dangling dep edge should not 500 the page
			}
			return taskDetail{}, derr
		}
		linked = append(linked, dep)
		d.Deps = append(d.Deps, taskRef{ID: dep.ID, Title: dep.Title, Status: string(dep.Status),
			Kind: taskKind(dep), Gate: gateView(dep), project: dep.ProjectSlug})
	}
	// A blocker in a locked project this request does not read: the main
	// handle names its project, never its content (markLockedBlockers).
	if locked := lockedProjects(ctx); len(locked) > 0 {
		by, err := store.OpenBlockerProjects(ctx, s.writeDB(), []string{t.ID}, locked)
		if err != nil {
			return taskDetail{}, err
		}
		d.LockedBlockers = by[t.ID]
	}
	blocks, err := store.TasksBlockedBy(ctx, s.db(ctx), t.ID)
	if err != nil {
		return taskDetail{}, err
	}
	for _, b := range blocks {
		linked = append(linked, b)
		d.Blocks = append(d.Blocks, taskRef{ID: b.ID, Title: b.Title, Status: string(b.Status),
			Kind: taskKind(b), Gate: gateView(b), project: b.ProjectSlug})
	}
	// The task itself rides along: its dependencies are linked already, so
	// its own word costs no further read.
	words, err := s.wordTasks(ctx, append(linked, t), now)
	if err != nil {
		return taskDetail{}, err
	}
	d.Word = words[t.ID]
	for i := range d.Deps {
		d.Deps[i].Word = words[d.Deps[i].ID]
	}
	for i := range d.Blocks {
		d.Blocks[i].Word = words[d.Blocks[i].ID]
	}
	return d, nil
}

// taskDetailByID loads a task and projects it into its detail payload.
// found=false means no such task.
func (s *Service) taskDetailByID(ctx context.Context, id string) (taskDetail, bool, error) {
	t, err := store.TaskByID(ctx, s.db(ctx), id)
	if err != nil {
		if errors.Is(err, store.ErrTaskNotFound) {
			return taskDetail{}, false, nil
		}
		return taskDetail{}, false, err
	}
	d, err := s.taskDetailData(ctx, t)
	if err != nil {
		return taskDetail{}, false, err
	}
	return d, true, nil
}

func (s *Service) taskDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	t, err := store.TaskByID(ctx, s.db(ctx), id)
	if err != nil {
		if errors.Is(err, store.ErrTaskNotFound) {
			s.notFound(w, r, "No task with id "+id+".")
			return
		}
		s.serverError(w, r, err)
		return
	}
	d, err := s.taskDetailData(ctx, t)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, d)
		return
	}
	if r.URL.Query().Get("peek") == "1" {
		// An embedding surface (the project workspace's step dossier) passes the
		// view it wants the fragment's actions to land back on.
		if next := strings.TrimSpace(r.URL.Query().Get("next")); next != "" {
			d.Next = safeNext(next)
		}
		s.renderFragment(w, r, "task", d)
		return
	}
	// The reader and the page carry the Tasks page's state (taskQuery): the
	// reader's actions return to the task with it, and the page's place and
	// its k / j follow the list it names.
	if r.URL.Query().Get("reader") == "1" {
		q, err := parseTaskQuery(r.URL.Query())
		if err != nil {
			s.badRequest(w, r, err.Error())
			return
		}
		d.Next = q.listNext(d.ID)
		s.renderReader(w, r, "tasks", "task-reader", d)
		return
	}
	q, ok := s.taskQueryOf(w, r)
	if !ok {
		return
	}
	s.taskItemPage(w, r, t, d, q)
}

// taskPageTitle is a task page's tab title: the task's own title, so two tabs
// tell their tasks apart; "Task <short id>" for a task with none.
func taskPageTitle(t core.Task) string {
	if title := strings.TrimSpace(t.Title); title != "" {
		return title
	}
	return "Task " + shortID(t.ID)
}

// projectDetail is the payload for a single project's peek/detail: its metadata
// plus live per-channel counts, each linking to the filtered screen.
type projectDetail struct {
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Memories    int       `json:"memories"`
	Sessions    int       `json:"sessions"`
	OpenTasks   int       `json:"openTasks"`
	Notes       int       `json:"notes"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
	// The agent-facing fence, so the CLI's read path (`seam project isolation
	// <slug>` with no state) can print the state and its promise without a POST.
	Isolation        core.Isolation `json:"isolation"`
	IsolationPromise string         `json:"isolationPromise"`
}

// The project detail handler (dispatcher + tabbed workspace) lives in
// project_detail.go; the thin projectDetail struct above is the peek/CLI summary
// it renders via projectSummary.

// renderBody renders a memory/note/task body -- or session findings -- as
// sanitized markdown HTML for the peek panel and the no-JS detail page. [[name]]
// references resolve to memory peek links (data-peek), scoped to the item's
// project with a global fallback (the same rule recall uses); unresolved
// references stay as literal text. The raw source is kept separately in each
// detail's BodyText field, so rendered and raw never double-escape each other.
func (s *Service) renderBody(ctx context.Context, body, project string) template.HTML {
	return markdown.Render(body, s.wikiResolver(ctx, project))
}

// wikiResolver maps a normalized [[name]] reference to a memory peek link,
// resolving the name against the store scoped to project with a global fallback.
// It is the by-name read every agent surface makes (retrieve.MemoryByNameRead),
// so a restricted account's project memory steps aside for the global rule of
// that name it would shadow: the owner following [[name]] lands on the rule the
// agents read, and the account's memory stays in the Memories list, labeled.
// The global scope is always visible here; the request's handle (s.db) hides
// whatever the request may not read, the global rule included.
func (s *Service) wikiResolver(ctx context.Context, project string) markdown.WikiResolver {
	return func(name string) (string, bool) {
		r, err := retrieve.MemoryByNameRead(ctx, s.db(ctx), project, name, true)
		if err != nil {
			s.logger.Warn("console: resolve wiki-link", "name", name, "error", err)
			return "", false
		}
		if !r.Found {
			return "", false
		}
		return "/console/memories/" + r.Memory.ID, true
	}
}
