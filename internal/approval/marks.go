package approval

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// ErrNoTree is a family-shaped restricted account's request with no process
// tree to record a read against: a connection whose chain the kernel did not
// give, or a relay's that names no programs. No fenced project's text is
// answered to it.
var ErrNoTree = errors.New("this connection's process tree could not be read")

// Marks records what a family-shaped restricted account's process trees read
// (store.MarkTree), for the hooks and the MCP edge alike: one judge picks the
// processes (TreeFor), and a read is recorded before it is answered. Every
// method does nothing, and reads nothing, for any other request -- the
// owner's, a bare restricted account's, one without peer_auth.
type Marks struct {
	DB *sql.DB
	// Programs names a process as this machine's kernel does (nil:
	// access.ProgramOf), and Ended reports one known to have ended (nil:
	// access.Ended).
	Programs func(access.ProcessToken) string
	Ended    func(access.ProcessToken) bool
	Now      func() time.Time
	// Jobs is what keeps access.unanchored to one event a job; nil records
	// every answer.
	Jobs *Jobs
}

// Reader is a family-shaped restricted request and the tree its reads are
// recorded against. OK is false when nothing can be marked.
type Reader struct {
	Tree
	OK      bool
	Account string
	who     access.Principal
}

// Reader returns the request's Reader, hint being the agent process its
// client named; shaped is false for every request Marks does nothing for.
func (m Marks) Reader(ctx context.Context, hint string) (r Reader, shaped bool) {
	v, ok := access.FromContext(ctx)
	if !ok || m.DB == nil || v.Principal().Kind != access.KindRestricted {
		return Reader{}, false
	}
	if _, family := v.FamilyShaped(); !family {
		return Reader{}, false
	}
	r = Reader{Account: v.Account(), who: v.Principal()}
	r.Tree, r.OK = TreeFor(r.who, m.Programs, hint)
	return r, true
}

// InChain reports whether the process a session row names (its agent process
// identity) is one of the request's own chain.
func (r Reader) InChain(stamp string) bool { return InChain(r.who, stamp) }

// KeyInChain is InChain for a process's whole key.
func (r Reader) KeyInChain(key string) bool { return KeyInChain(r.who, key) }

// StampEnded reports whether the process a session row names is known to have
// ended (the function of that name, asked of the request's computer).
func (m Marks) StampEnded(r Reader, stamp string) bool {
	return StampEnded(r.who, stamp, m.Ended)
}

// Conversation names a client's conversation as a session row does; the zero
// value names none.
type Conversation struct{ Client, ID string }

func (c Conversation) named() bool { return c.Client != "" && c.ID != "" }

// Read records that the text of project is about to be answered to the
// request's process tree, speaking as c. It is nil, and may be answered, once
// every process of the tree is marked, and for a project that is not fenced;
// any error means the text must not be answered. unanchored is not nil when
// the tree has no agent program in it and its job was not answered the project
// before (Jobs): the caller records it. A request Marks does nothing for is
// nil.
func (m Marks) Read(ctx context.Context, project string, c Conversation) (unanchored *Unanchored, err error) {
	all, err := m.ReadAll(ctx, []string{project}, c)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	return all[0], nil
}

// ReadAll is Read for an answer drawn from several projects: the tree is
// marked with every fenced one of them in one write, or with none.
func (m Marks) ReadAll(ctx context.Context, projects []string, c Conversation) (unanchored []*Unanchored, err error) {
	r, shaped := m.Reader(ctx, "")
	if !shaped {
		return nil, nil
	}
	var fenced []string
	for _, project := range projects {
		is, err := store.Fenced(ctx, m.DB, project)
		if err != nil {
			return nil, err
		}
		if is && !slices.Contains(fenced, project) {
			fenced = append(fenced, project)
		}
	}
	if len(fenced) == 0 {
		return nil, nil
	}
	if err := m.hold(ctx, r, fenced, c); err != nil {
		return nil, err
	}
	for _, project := range fenced {
		if u := m.unanchored(r, project); u != nil {
			unanchored = append(unanchored, u)
		}
	}
	return unanchored, nil
}

// AgentHolds reports whether the agent program the request's tree runs under,
// and every process of the tree above it, is marked with every one of projects
// already. Their text answered to such a tree reaches an agent whose label
// counts it whatever is recorded now; what ReadAll would still add are the hops
// below the agent, the hook's own process and a shell between. It only reads.
// It is false for a request Marks does nothing for, for a tree that is not
// known or has no agent program in it, for no project, and when the marks could
// not be read.
func (m Marks) AgentHolds(ctx context.Context, projects ...string) bool {
	r, shaped := m.Reader(ctx, "")
	if !shaped || !r.OK || r.NoAgent || len(projects) == 0 || slices.Contains(projects, "") {
		return false
	}
	agent := slices.Index(r.Hops, r.Agent)
	if agent < 0 {
		return false
	}
	left, err := store.Unmarked(ctx, m.DB, r.Account, r.Keys()[agent:], projects)
	return err == nil && len(left) == 0
}

// Unanchored is a job's first answer of a fenced project's text: a tree with
// no agent program in it. Jobs has the job as told from here on, so its caller
// writes the Event, and says so when it could not (Lost).
type Unanchored struct {
	Project               string
	account, job, process string
	jobs                  *Jobs
}

// unanchored returns r's Unanchored when it is a tree with no agent program in
// it whose job is answered project's text for the first time, else nil.
func (m Marks) unanchored(r Reader, project string) *Unanchored {
	if !r.NoAgent {
		return nil
	}
	u := &Unanchored{Project: project, account: r.Account, job: r.Hops[len(r.Hops)-1].Key(), process: r.Agent.AgentID(), jobs: m.Jobs}
	if !m.Jobs.first(u.account, u.job, project) {
		return nil
	}
	return u
}

// Event is u's access.unanchored event: which surface and tool, the project
// and the process -- never the text.
func (u *Unanchored) Event(surface, tool, sessionID string) core.Event {
	return core.Event{Kind: core.EventAccessUnanchored, ProjectSlug: u.Project, SessionID: sessionID,
		Payload: map[string]any{"surface": surface, "tool": tool, "process": u.process}}
}

// Lost says that u's event was not written: the job's next answer of the
// project is its first again, so it is on record then.
func (u *Unanchored) Lost() { u.jobs.forget(u.account, u.job, u.Project) }

// Hold is Read for a call that may be answered the text of every project in
// held: the fenced projects its conversation's label was drawn from
// (access.Grants.Held). A call reads by what its whole chain holds, so each
// process of its tree is marked with all of it before the call runs, and
// keeps it once the chain above it is gone; a tree marked before costs one
// read. unanchored are what Read would return for each.
func (m Marks) Hold(ctx context.Context, held []string) (unanchored []*Unanchored, err error) {
	r, shaped := m.Reader(ctx, "")
	if !shaped || len(held) == 0 {
		return nil, nil
	}
	if err := m.hold(ctx, r, held, Conversation{}); err != nil {
		return nil, err
	}
	for _, project := range held {
		if u := m.unanchored(r, project); u != nil {
			unanchored = append(unanchored, u)
		}
	}
	return unanchored, nil
}

// hold marks r's tree, speaking as c, with those of projects it is not marked
// with yet.
func (m Marks) hold(ctx context.Context, r Reader, projects []string, c Conversation) error {
	if !r.OK {
		return ErrNoTree
	}
	fresh, err := store.Unmarked(ctx, m.DB, r.Account, r.Keys(), projects)
	if err != nil || len(fresh) == 0 {
		return err
	}
	return store.MarkTree(ctx, m.DB, store.TreeMark{Account: r.Account, Processes: r.Keys(), Projects: fresh,
		Client: c.Client, Conversation: c.ID}, m.now())
}

// freshStarts are the SessionStart sources whose conversation holds nothing
// yet. Every other one -- a resume, a fork, a compaction, a word of a later
// client -- may carry text the process never read.
var freshStarts = map[string]bool{"startup": true, "clear": true}

// Start records a SessionStart of c from the request's tree, before anything
// is answered to it: what c already holds is carried to the tree, whatever
// its session row says, and c is named from now on. A start that may carry
// the text of a conversation no record names -- a resume of an unknown one, or
// a fork in a process no start was recorded for -- carries every project the
// account's record names, so it never begins with less than it holds.
func (m Marks) Start(ctx context.Context, c Conversation, source string) error {
	r, shaped := m.Reader(ctx, "")
	if !shaped {
		return nil
	}
	if !r.OK {
		return ErrNoTree
	}
	mark := store.TreeMark{Account: r.Account, Processes: r.Keys(), Client: c.Client, Conversation: c.ID}
	if !freshStarts[source] {
		o, err := store.TreeOrigin(ctx, m.DB, r.Account, c.Client, c.ID, r.Agent.Key(), r.Agent.AgentID())
		if err != nil {
			return err
		}
		mark.Unknown = !o.Known && (source == "resume" || !o.Started)
	}
	if !c.named() {
		if !mark.Unknown {
			return nil
		}
		mark.Client, mark.Conversation = "", ""
	} else {
		mark.Started = r.Agent.Key()
	}
	return store.MarkTree(ctx, m.DB, mark, m.now())
}

// Speak records that the request's tree speaks as c, a conversation whose
// session is not the tree's own or is not on record: a hook of a process no
// SessionStart was recorded for, or of a second process running the same
// conversation. What c holds is carried to the tree, as Start carries it, and
// once for each process.
func (m Marks) Speak(ctx context.Context, c Conversation) error {
	r, shaped := m.Reader(ctx, "")
	if !shaped || !c.named() {
		return nil
	}
	if !r.OK {
		return ErrNoTree
	}
	o, err := store.TreeOrigin(ctx, m.DB, r.Account, c.Client, c.ID, r.Agent.Key(), r.Agent.AgentID())
	if err != nil || o.Speaks {
		return err
	}
	return store.MarkTree(ctx, m.DB, store.TreeMark{Account: r.Account, Processes: r.Keys(), Client: c.Client, Conversation: c.ID,
		Started: r.Agent.Key(), Unknown: !o.Known && !o.Started}, m.now())
}

// Stamp makes the ambient session id, of conversation c, name the request's
// own agent process (Tree.Agent) in place of the one it names now, and reports
// whether it does. The caller has judged that the request may take the
// session. The process it named before keeps what the conversation holds: it
// is marked with it first. moved false with no error means another process
// took the session meanwhile, or there is no tree.
func (m Marks) Stamp(ctx context.Context, id string, c Conversation, hint string) (moved bool, err error) {
	r, shaped := m.Reader(ctx, hint)
	if !shaped || !r.OK {
		return false, nil
	}
	rows, err := store.SessionAgentProcesses(ctx, m.DB, []string{id})
	if err != nil {
		return false, err
	}
	was, want := rows[id].AgentProcess, r.Agent.AgentID()
	if was == want {
		return true, nil
	}
	if was != "" {
		if !r.InChain(was) && !m.StampEnded(r, was) {
			return false, nil
		}
		if key := StampKey(r.who, was); key != "" && c.named() {
			if err := store.MarkTree(ctx, m.DB, store.TreeMark{Account: r.Account, Processes: []string{key},
				Client: c.Client, Conversation: c.ID}, m.now()); err != nil {
				return false, fmt.Errorf("mark the process the session named: %w", err)
			}
		}
	}
	return store.MoveSessionAgentProcess(ctx, m.DB, id, was, want)
}

func (m Marks) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}
