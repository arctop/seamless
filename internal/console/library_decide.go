package console

// Deciding several rows of the Library at once (plan:console-next S4). Every
// decision is one POST over the rows the owner chose, each named by its id and
// the hash of what the page showed of it (libPick). It lands whole or not at
// all: every file is read again under its lock, and one that changed since,
// or that the decision cannot take, refuses it for all with the reason, before
// anything is written. What landed is taken back by one Undo, which is the
// opposite decision over the same rows, guarded by the hashes the decision
// left behind.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/lifecycle"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

const (
	libraryDecidePath = "/console/library/decide"
	libraryUndoPath   = "/console/library/undo"
)

// maxLibDecide bounds one decision: its rows are locked together, and its
// Undo names each of them in a header (maxGroupUndo's reason).
const maxLibDecide = 200

// The decisions. unmerge and moveback are only ever an Undo's.
const (
	libArchive  = "archive"
	libRestore  = "restore"
	libStar     = "star"
	libUnstar   = "unstar"
	libMove     = "move"
	libKind     = "kind"
	libMerge    = "merge"
	libUnmerge  = "unmerge"
	libMoveBack = "moveback"
	libKindBack = "kindback"
)

var (
	libDecisions = []string{libArchive, libRestore, libStar, libUnstar, libMove, libKind, libMerge}
	libUndos     = []string{libArchive, libRestore, libStar, libUnstar, libMoveBack, libKindBack, libUnmerge}
)

// libDecision is one decision as its form states it.
type libDecision struct {
	Do    string
	Items []*libChosen
	// Project (global as "") is where a move goes, Kind what a change of kind
	// gives, Keep the memory a merge keeps.
	Project, Kind, Keep string
	// undo says this takes an earlier decision back.
	undo bool
}

// libChosen is one chosen item: what the form said of it, and what its file
// holds, read under its lock.
type libChosen struct {
	ID string
	// Hash is the start of the content hash the owner saw; Was what an Undo
	// puts back: the project it left, or its kind.
	Hash, Was string

	note bool
	path string
	mem  core.Memory
	n    core.Note
	// after is the file's hash once the decision landed; "" when the
	// decision left the item as it was.
	after string
}

// Name is what the owner reads the item as.
func (c *libChosen) Name() string {
	if c.note {
		return shownTitle(c.n.Title)
	}
	return c.mem.Name
}

func (c *libChosen) project() string {
	if c.note {
		return c.n.Project
	}
	return c.mem.Project
}

func (c *libChosen) favorite() bool {
	if c.note {
		return c.n.Favorite
	}
	return c.mem.Favorite
}

// kindWord is the item's type in a sentence and in an event.
func (c *libChosen) kindWord() string {
	if c.note {
		return core.ItemKindNote
	}
	return core.ItemKindMemory
}

// parseLibItem reads one item= value: the id, a dot and the hash's start, and
// for an Undo a dot and what to put back.
func parseLibItem(raw string, undo bool) (*libChosen, error) {
	id, rest, _ := strings.Cut(raw, ".")
	hash, was, more := strings.Cut(rest, ".")
	if id == "" || len(hash) != libPickHash || (more && !undo) {
		return nil, fmt.Errorf("invalid item %q: expected <id>.<hash> as the list wrote it", raw)
	}
	return &libChosen{ID: id, Hash: hash, Was: was}, nil
}

// parseLibDecision reads the form. A decision that names no row, too many, or
// a value outside its enum is an error, never a guess.
func parseLibDecision(r *http.Request, undo bool) (libDecision, error) {
	d := libDecision{Do: r.PostFormValue("do"), undo: undo}
	valid := libDecisions
	if undo {
		valid = libUndos
	}
	if !slices.Contains(valid, d.Do) {
		return d, fmt.Errorf("invalid do %q: valid values are %s", d.Do, strings.Join(valid, ", "))
	}
	seen := map[string]bool{}
	for _, raw := range r.PostForm["item"] {
		c, err := parseLibItem(raw, undo)
		if err != nil {
			return d, err
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			d.Items = append(d.Items, c)
		}
	}
	switch d.Do {
	case libMoveBack, libKindBack:
		for _, c := range d.Items {
			if c.Was == "" {
				return d, fmt.Errorf("item %s names nothing to put back: expected <id>.<hash>.<what it was>", c.ID)
			}
		}
	case libMove:
		to := strings.TrimSpace(r.PostFormValue("project"))
		if to == "" {
			return d, errors.New("project is required: a slug, or global")
		}
		if to != validate.GlobalProject {
			d.Project = to
		}
	case libKind:
		d.Kind = r.PostFormValue("kind")
		if !core.MemoryKind(d.Kind).Valid() {
			return d, fmt.Errorf("invalid kind %q", d.Kind)
		}
	case libMerge, libUnmerge:
		if d.Keep = r.PostFormValue("keep"); d.Keep == "" {
			return d, errors.New("keep is required: the id of the memory that stays")
		}
	}
	return d, nil
}

// moveTargets are the scopes a move may name: every project this request
// reads, after the global one.
func (s *Service) moveTargets(ctx context.Context) ([]libLink, error) {
	ps, err := store.ListProjects(ctx, s.db(ctx))
	if err != nil {
		return nil, err
	}
	out := []libLink{{Label: validate.GlobalProject, Value: validate.GlobalProject}}
	for _, p := range ps {
		out = append(out, libLink{Label: p.Slug, Value: p.Slug})
	}
	return out, nil
}

// libraryDecide answers POST /console/library/decide.
func (s *Service) libraryDecide(w http.ResponseWriter, r *http.Request) { s.libraryPost(w, r, false) }

// libraryUndo answers POST /console/library/undo: a decision taken back, as
// its answer named it.
func (s *Service) libraryUndo(w http.ResponseWriter, r *http.Request) { s.libraryPost(w, r, true) }

func (s *Service) libraryPost(w http.ResponseWriter, r *http.Request, undo bool) {
	if s.cfg.Files == nil {
		s.serverError(w, r, errNoFiles)
		return
	}
	d, err := parseLibDecision(r, undo)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	next, ok := nextAddress(r.PostFormValue("next"))
	if !ok {
		next = libraryPath
	}
	back, err := url.Parse(next)
	if err != nil {
		back = &url.URL{Path: libraryPath}
	}
	q := back.Query()
	q.Del("notice")
	q.Del("error")
	back.RawQuery = q.Encode()

	err = s.decideLibrary(r.Context(), &d)
	var refusal *libRefusal
	switch {
	case errors.As(err, &refusal):
		libRefuse(w, r, back, refusal)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	do, fields := d.inverse()
	if !undo {
		// Undo lands where the decision did.
		fields.Set("next", back.String())
		offerUndo(w, r, libraryUndoPath, fields)
	}
	if wantsJSON(r) {
		ids := make([]string, 0, len(d.Items))
		for _, c := range d.landed() {
			ids = append(ids, c.ID)
		}
		out := map[string]any{"do": d.Do, "changed": ids}
		if !undo {
			out["undo"] = map[string]any{"path": libraryUndoPath, "do": do, "item": fields["item"], "keep": fields.Get("keep")}
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	http.Redirect(w, r, withNotice(back, d.notice()), http.StatusSeeOther)
}

// landed are the items the decision changed: one already in the state asked
// for is left as it was, and its Undo leaves it so.
func (d libDecision) landed() []*libChosen {
	var out []*libChosen
	for _, c := range d.Items {
		if c.after != "" {
			out = append(out, c)
		}
	}
	return out
}

// inverse is the decision that takes this one back, as the undo route's form.
func (d libDecision) inverse() (string, url.Values) {
	do := map[string]string{libArchive: libRestore, libRestore: libArchive, libStar: libUnstar, libUnstar: libStar,
		libMove: libMoveBack, libKind: libKindBack, libMerge: libUnmerge}[d.Do]
	v := url.Values{"do": {do}}
	if d.Do == libMerge {
		v.Set("keep", d.Keep)
	}
	for _, c := range d.landed() {
		if d.Do == libMerge && c.ID == d.Keep {
			continue // it stays as it is, with the stamps it gained
		}
		item := libPick(c.ID, c.after)
		switch d.Do {
		case libMove:
			item += "." + projectLabel(c.Was)
		case libKind:
			item += "." + c.Was
		}
		v.Add("item", item)
	}
	return do, v
}

// notice says what happened, and for a merge which one stays.
func (d libDecision) notice() string {
	items := d.landed()
	what := ""
	if notes := len(slices.DeleteFunc(slices.Clone(items), func(c *libChosen) bool { return !c.note })); len(items) == 1 {
		what = items[0].Name()
	} else if notes == len(items) {
		what = plural(notes, "note", "notes")
	} else if notes == 0 {
		what = plural(len(items), "memory", "memories")
	} else {
		what = plural(len(items)-notes, "memory", "memories") + " and " + plural(notes, "note", "notes")
	}
	switch d.Do {
	case libArchive:
		return "Archived " + what + "."
	case libRestore:
		return "Restored " + what + "."
	case libStar:
		return "Starred " + what + "."
	case libUnstar:
		return "Unstarred " + what + "."
	case libMove:
		return "Moved " + what + " to " + projectLabel(d.Project) + "."
	case libMoveBack:
		return "Moved " + what + " back."
	case libKind:
		return "Changed " + what + " to " + d.Kind + "."
	case libKindBack:
		return "Gave " + what + " the kind it had."
	case libMerge:
		var kept string
		var gone []*libChosen
		for _, c := range d.Items {
			if c.ID == d.Keep {
				kept = c.Name()
			} else {
				gone = append(gone, c)
			}
		}
		if len(gone) == 1 {
			return "Merged " + gone[0].Name() + " into " + kept + ", which stays."
		}
		return "Merged " + plural(len(gone), "memory", "memories") + " into " + kept + ", which stays."
	case libUnmerge:
		return "Took the merge back: " + what + " active again."
	}
	return ""
}

func refuseLib(format string, args ...any) error {
	return &libRefusal{msg: "Nothing changed: " + fmt.Sprintf(format, args...)}
}

// decideLibrary takes d over all its items or over none. d's items carry what
// they were and what they became when it returns.
func (s *Service) decideLibrary(ctx context.Context, d *libDecision) error {
	switch n := len(d.Items); {
	case n == 0:
		return refuseLib("no row was selected.")
	case n > maxLibDecide:
		return refuseLib("%d rows are more than one decision takes (%d).", n, maxLibDecide)
	}
	// Where a decision sends an item is a project this request reads, for an
	// Undo as for a move: the form names it, and a locked project's name says
	// nothing here but that there is none.
	known := map[string]bool{"": true}
	for _, c := range d.Items {
		to, _ := d.target(c) // "" for a decision that moves nothing
		if known[to] {
			continue
		}
		if _, found, err := store.ProjectBySlug(ctx, s.db(ctx), to); err != nil {
			return err
		} else if !found {
			return refuseLib("there is no project %s.", to)
		}
		known[to] = true
	}
	var paths []string
	for _, c := range d.Items {
		if err := s.findLibItem(ctx, c); err != nil {
			return err
		}
		paths = append(paths, c.path)
		if to, moves := d.target(c); moves {
			paths = append(paths, c.pathIn(to))
		}
	}
	return s.cfg.Files.MutatePaths(ctx, paths, func(ctx context.Context) error {
		// Once the first file is written the rest must follow, whatever the
		// browser does.
		ctx = context.WithoutCancel(ctx)
		for _, c := range d.Items {
			if err := s.reread(c); err != nil {
				return err
			}
			if err := s.libAllows(ctx, d, c); err != nil {
				return err
			}
		}
		return s.landLibrary(ctx, d)
	})
}

// findLibItem resolves c's id through the request's handle.
func (s *Service) findLibItem(ctx context.Context, c *libChosen) error {
	m, ok, err := store.MemoryByID(ctx, s.db(ctx), c.ID)
	if err != nil {
		return err
	}
	if ok {
		c.mem, c.path = m, m.FilePath
		return nil
	}
	n, ok, err := store.NoteByID(ctx, s.db(ctx), c.ID)
	if err != nil {
		return err
	}
	if !ok {
		return refuseLib("one of the selected rows is gone. The list is as it is now: select again.")
	}
	c.note, c.n, c.path = true, n, n.FilePath
	return nil
}

// target is the project c goes to, and whether the decision moves it.
func (d *libDecision) target(c *libChosen) (string, bool) {
	switch d.Do {
	case libMove:
		return d.Project, d.Project != c.project()
	case libMoveBack:
		to := c.Was
		if to == validate.GlobalProject {
			to = ""
		}
		return to, to != c.project()
	}
	return "", false
}

// pathIn is the file c would have in project.
func (c *libChosen) pathIn(project string) string {
	if c.note {
		return files.NoteRelPath(project, c.n.Slug)
	}
	return files.MemoryRelPath(project, c.mem.Name)
}

// reread reads c's file under its lock and holds it to the row the owner saw.
func (s *Service) reread(c *libChosen) error {
	name := c.Name()
	var id, hash string
	var err error
	if c.note {
		c.n, err = s.cfg.Files.Store().ReadNote(c.path)
		id, hash = c.n.ID, c.n.ContentHash
	} else {
		c.mem, err = s.cfg.Files.Store().ReadMemory(c.path)
		id, hash = c.mem.ID, c.mem.ContentHash
	}
	if errors.Is(err, fs.ErrNotExist) || (err == nil && (id != c.ID || !strings.HasPrefix(hash, c.Hash))) {
		return refuseLib("%s changed since this list was drawn. The list is as it is now: select again.", name)
	}
	return err
}

// libAllows says whether d can be taken for c, nil or a refusal that names it.
func (s *Service) libAllows(ctx context.Context, d *libDecision, c *libChosen) error {
	name := c.Name()
	if c.note && !slices.Contains([]string{libStar, libUnstar, libMove, libMoveBack}, d.Do) {
		return refuseLib("%s is a note. Only memories are archived, change kind or are merged.", name)
	}
	switch d.Do {
	case libRestore:
		if c.mem.SupersededBy != "" {
			return refuseLib("%s was replaced, not archived: its own page restores it.", name)
		}
		if c.mem.Active() {
			return refuseLib("%s is not archived.", name)
		}
	case libUnmerge:
		if c.mem.SupersededBy != d.Keep {
			return refuseLib("%s is no longer replaced by the memory it was merged into.", name)
		}
	case libStar, libUnstar:
		return nil // a star changes no content, and a retired memory keeps its own
	default:
		if !c.note && !c.mem.Active() {
			return refuseLib("%s is no longer active.", name)
		}
	}
	if why := s.heldBlock(ctx, c.ID, c.path, d.Do == libRestore || d.Do == libUnmerge); why != "" {
		return refuseLib("%s cannot be changed yet. %s", name, why)
	}
	if to, moves := d.target(c); moves {
		return s.libMayMove(ctx, d, c, to)
	}
	if d.Do == libMerge && c.ID != d.Keep {
		i := slices.IndexFunc(d.Items, func(o *libChosen) bool { return o.ID == d.Keep })
		if i < 0 {
			return refuseLib("the memory to keep is not one of the selected.")
		}
		// The survivor's name is written into the retired file, and the
		// survivor then stands for its content: both ways must be open.
		keep := d.Items[i]
		for _, way := range [][2]string{{c.project(), keep.project()}, {keep.project(), c.project()}} {
			if err := s.fenceOpen(ctx, name, way[0], way[1], "merged across"); err != nil {
				return err
			}
		}
	}
	return nil
}

// libMayMove says whether c may go to project to: the fence between the two
// is open, the name is free there, and no plan holds a note where it is.
func (s *Service) libMayMove(ctx context.Context, d *libDecision, c *libChosen, to string) error {
	name := c.Name()
	if c.note {
		for _, t := range c.n.Tags {
			if strings.HasPrefix(t, "plan:") {
				return refuseLib("%s is part of %s, whose notes and steps stay in one project.", name, t)
			}
		}
	}
	// A move back returns an item to where it came from, so the fence it
	// crossed on the way in does not hold it: but only while the log says
	// that is what this is.
	if d.Do != libMoveBack || !s.cameFrom(ctx, c, to) {
		if err := s.fenceOpen(ctx, name, c.project(), to, "moved to"); err != nil {
			return err
		}
	}
	path := c.pathIn(to)
	taken := s.cfg.Files.Store().Exists(path)
	for _, o := range d.Items {
		if o != c && o.note == c.note {
			if oto, moves := d.target(o); moves && o.pathIn(oto) == path {
				taken = true
			}
		}
	}
	if taken {
		return refuseLib("%s already has a %s named %s.", projectLabel(to), c.kindWord(), name)
	}
	return nil
}

// fenceOpen refuses a decision that would carry an item across an isolation
// fence, with the fence's reason. It is the rule every other write follows
// (store.CanWrite), asked for a write from the item's project into the other.
func (s *Service) fenceOpen(ctx context.Context, name, from, to, verb string) error {
	ok, err := store.CanWrite(ctx, s.writeDB(), from, to)
	if err != nil || ok {
		return err
	}
	why := "a family fence stands between them"
	if out, err := store.IsolationOf(ctx, s.writeDB(), from); err != nil {
		return err
	} else if out.FencesOutbound() {
		why = projectLabel(from) + " is " + string(out) + ", so nothing leaves it"
	} else if in, err := store.IsolationOf(ctx, s.writeDB(), to); err != nil {
		return err
	} else if in.FencesInbound() {
		why = projectLabel(to) + " is " + string(in) + ", so nothing enters it"
	}
	return refuseLib("%s cannot be %s %s: %s.", name, verb, projectLabel(to), why)
}

// libMoveLookback is how many moves and note writes back an Undo looks for
// the move it takes back: it is offered beside that move's own notice.
const libMoveLookback = 4 * maxLibDecide

// cameFrom reports whether the item's last recorded move, on this console,
// took it from project to where it is.
func (s *Service) cameFrom(ctx context.Context, c *libChosen, project string) bool {
	log := s.eventLog(ctx)
	if log == nil {
		return false
	}
	kind := core.EventMemoryMoved
	if c.note {
		kind = core.EventNoteWritten
	}
	evs, err := log.ByKinds(ctx, []core.EventKind{kind}, "", "", libMoveLookback)
	if err != nil {
		s.logger.Warn("console: library move lookup", "id", c.ID, "error", err)
		return false
	}
	for _, e := range evs {
		if e.ItemID == c.ID {
			return payloadStr(e.Payload, "by") == "console" && payloadStr(e.Payload, "from") == projectLabel(project) &&
				payloadStr(e.Payload, "to") == projectLabel(c.project())
		}
	}
	return false
}

// landLibrary writes d, already allowed for every item, under all their
// locks. A write that fails puts back what was written before it.
func (s *Service) landLibrary(ctx context.Context, d *libDecision) (err error) {
	now := time.Now().UTC()
	var back []func() error
	defer func() {
		if err == nil {
			return
		}
		for _, undo := range slices.Backward(back) {
			if uerr := undo(); uerr != nil {
				err = errors.Join(err, uerr)
			}
		}
	}()
	var evs []core.Event
	event := func(kind core.EventKind, c *libChosen, payload map[string]any) {
		payload["by"] = "console"
		evs = append(evs, core.Event{Kind: kind, ProjectSlug: c.project(), ItemID: c.ID, Payload: payload})
	}
	keepAt := slices.IndexFunc(d.Items, func(c *libChosen) bool { return c.ID == d.Keep })
	if d.Do == libMerge {
		// The survivor takes the retired ones' provenance stamps first
		// (lifecycle.UnionStamps' rule, whose lock this already holds).
		keep := d.Items[keepAt]
		merged, added := keep.mem, false
		for _, c := range d.Items {
			if c != keep {
				var more bool
				merged.MayContain, more = core.MergeStamps(merged.MayContain, c.mem.MayContain, merged.Project)
				added = added || more
			}
		}
		if added {
			back = append(back, s.putBack(ctx, keep, keep.path))
			if err = s.writeLib(ctx, keep, merged, keep.n); err != nil {
				return err
			}
		}
	}
	for i, c := range d.Items {
		if i == keepAt && d.Do == libMerge {
			continue
		}
		mem, n := c.mem, c.n
		from := c.path
		to, moves := d.target(c)
		switch d.Do {
		case libStar, libUnstar:
			if c.favorite() == (d.Do == libStar) {
				continue
			}
			mem.Favorite, n.Favorite = d.Do == libStar, d.Do == libStar
			event(core.EventFavoriteChanged, c, map[string]any{"kind": c.kindWord(), "id": c.ID, "favorite": d.Do == libStar})
		case libMove, libMoveBack:
			if !moves {
				continue
			}
			c.Was = c.project()
			mem.Project, n.Project, mem.Updated, n.Updated = to, to, now, now
		case libKind, libKindBack:
			kind := core.MemoryKind(d.Kind)
			if d.Do == libKindBack {
				kind = core.MemoryKind(c.Was)
			}
			if !kind.Valid() {
				return refuseLib("%q is no kind of memory.", string(kind))
			}
			if mem.Kind == kind {
				continue
			}
			c.Was = string(mem.Kind)
			mem.Kind, mem.Updated = kind, now
			event(core.EventMemoryWritten, c, map[string]any{"name": mem.Name, "kind_from": c.Was, "kind_to": string(kind)})
		case libArchive, libRestore, libMerge, libUnmerge:
			back = append(back, s.putBack(ctx, c, from))
			if c.mem, err = s.retire(ctx, d, c, keepAt, now); err != nil {
				return err
			}
			c.after = c.mem.ContentHash
			switch d.Do {
			case libArchive:
				event(core.EventMemoryArchived, c, map[string]any{"name": mem.Name})
			case libMerge:
				event(core.EventMemorySuperseded, c, map[string]any{"name": mem.Name, "superseded_by": d.Keep})
			case libRestore:
				event(core.EventMemoryWritten, c, map[string]any{"name": mem.Name, "restored": "archive"})
			case libUnmerge:
				event(core.EventMemoryWritten, c, map[string]any{"name": mem.Name, "restored": "supersede"})
			}
			continue
		}
		back = append(back, s.putBack(ctx, c, from))
		if err = s.writeLib(ctx, c, mem, n); err != nil {
			return err
		}
		if moves {
			if err = s.cfg.Files.Remove(ctx, from); err != nil {
				return err
			}
			payload := map[string]any{"from": projectLabel(c.Was), "to": projectLabel(to)}
			if c.note {
				payload["slug"], payload["title"] = n.Slug, n.Title
				event(core.EventNoteWritten, c, payload)
			} else {
				payload["name"] = mem.Name
				event(core.EventMemoryMoved, c, payload)
			}
		}
	}
	if len(d.landed()) == 0 {
		return refuseLib("%s.", d.already())
	}
	if log := s.eventLog(ctx); log != nil {
		for _, e := range evs {
			if _, rerr := log.Record(ctx, e); rerr != nil {
				s.logger.Warn("console: record library decision", "kind", e.Kind, "id", e.ItemID, "error", rerr)
			}
		}
	}
	return nil
}

// already says why a decision had nothing to do.
func (d *libDecision) already() string {
	it := "each of them is"
	if len(d.Items) == 1 {
		it = d.Items[0].Name() + " is"
	}
	switch d.Do {
	case libStar:
		return it + " starred already"
	case libUnstar:
		return it + " not starred"
	case libMove, libMoveBack:
		return it + " there already"
	case libKind, libKindBack:
		return it + " of that kind already"
	}
	return "one memory alone merges into nothing: select two or more"
}

// retire runs the lifecycle step d names over c: the one rule for each lives
// there.
func (s *Service) retire(ctx context.Context, d *libDecision, c *libChosen, keepAt int, now time.Time) (core.Memory, error) {
	switch d.Do {
	case libArchive:
		return lifecycle.Archive(ctx, s.cfg.Files, c.mem, "archived from console", now)
	case libRestore:
		return lifecycle.Unarchive(ctx, s.cfg.Files, c.mem, now)
	case libMerge:
		return lifecycle.Supersede(ctx, s.cfg.Files, c.mem, d.Items[keepAt].mem, now)
	}
	return lifecycle.Unsupersede(ctx, s.cfg.Files, c.mem, now)
}

// writeLib writes c's new content and keeps what was written.
func (s *Service) writeLib(ctx context.Context, c *libChosen, mem core.Memory, n core.Note) error {
	if c.note {
		out, err := s.cfg.Files.WriteNote(ctx, n)
		if err != nil {
			return err
		}
		c.n, c.after = out, out.ContentHash
		return nil
	}
	out, err := s.cfg.Files.WriteMemory(ctx, mem)
	if err != nil {
		return err
	}
	c.mem, c.after = out, out.ContentHash
	return nil
}

// putBack is what returns c to the content and the file it has now.
func (s *Service) putBack(ctx context.Context, c *libChosen, path string) func() error {
	note, mem, n := c.note, c.mem, c.n
	return func() error {
		var at string
		if note {
			if _, err := s.cfg.Files.WriteNote(ctx, n); err != nil {
				return err
			}
			at = c.n.FilePath
		} else {
			if _, err := s.cfg.Files.WriteMemory(ctx, mem); err != nil {
				return err
			}
			at = c.mem.FilePath
		}
		if at != path && s.cfg.Files.Store().Exists(at) {
			return s.cfg.Files.Remove(ctx, at)
		}
		return nil
	}
}
