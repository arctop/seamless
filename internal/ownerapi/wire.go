package ownerapi

// The wire: every answer of this package, as Go types. The JSON names are the
// contract (frozen under v1: a member is added, never renamed, retyped or
// removed), and each field's `doc` tag is its line on the reference page, so
// the page and the encoder cannot say different things (reference.go). A test
// holds every field to a doc tag and every answer to its golden file.

import (
	"encoding/base64"
	"time"
)

// Time is an instant: RFC 3339 in UTC, to the second, with a Z.
type Time string

// Day is a local day of the server: YYYY-MM-DD.
type Day string

// Hash is "sha256:" and 64 lowercase hex digits.
type Hash string

// Bytes is binary: base64url without padding.
type Bytes string

// Cursor is an opaque place in a list: what `next` gives and `after` takes.
type Cursor string

// Stamp is t on the wire, "" for the zero time.
func Stamp(t time.Time) Time {
	if t.IsZero() {
		return ""
	}
	return Time(t.UTC().Truncate(time.Second).Format(time.RFC3339))
}

// StampOf is Stamp for a time that may be absent.
func StampOf(t *time.Time) Time {
	if t == nil {
		return ""
	}
	return Stamp(*t)
}

// BytesOf is b on the wire.
func BytesOf(b []byte) Bytes { return Bytes(base64.RawURLEncoding.EncodeToString(b)) }

func bytesOf(b []byte) Bytes { return BytesOf(b) }

// Hello answers GET hello.
type Hello struct {
	Versions []int `json:"versions" doc:"The versions of the owner API this server serves, each under its own prefix (/api/owner/v1), lowest first."`
	Ending   []int `json:"ending" doc:"The versions among them that a later release of the server stops serving. An app built for one of them says that it needs an update."`
}

// Problem is every refusal's body.
type Problem struct {
	Error  string `json:"error" doc:"What went wrong, in words for a person. Not frozen: show it, never match on it."`
	Reason string `json:"reason" doc:"The fixed word of the refusal. Match on it and on the status."`
	// The members a few refusals add.
	Until   Time     `json:"until,omitempty" doc:"With paused: when this phone decides and unlocks again."`
	Changed []string `json:"changed,omitempty" doc:"With changed: the ids of the items that are not what the phone showed."`
	Items   []Item   `json:"items,omitempty" doc:"With changed: those items as they are now, each as GET item answers it without its detail. One that no longer waits is left out."`
	Project string   `json:"project,omitempty" doc:"With locked: the locked project the request named."`
}

// Signal is one wake row: something began to wait on the owner.
type Signal struct {
	ID   string `json:"id" doc:"The row's own id: the cursor that resumes the stream after it, and the id a push notification carries. It says nothing of the item."`
	Kind string `json:"kind" doc:"The item's kind."`
	At   Time   `json:"ts" doc:"When the wait was noticed."`
	Item string `json:"item,omitempty" doc:"The item's id. Absent in a reduced row: the item is in a locked project this phone has not opened, or of a kind the stream never names (a board conversation, a thing whose id is not a ULID)."`
}

// Wake is the wake rows as they stand, on the first page of the needs list.
type Wake struct {
	Cursor  string   `json:"cursor" doc:"The newest wake row's id (0 while there is none). Open the stream with after set to it and nothing is missed between this list and the stream."`
	Waiting []Signal `json:"waiting" doc:"The wake rows whose items still wait, oldest first. A reduced row (no item) is all this phone is told of something that waits where it cannot look."`
	More    int      `json:"more,omitempty" doc:"How many older wake rows were left out: waiting holds the newest 200."`
}

// ListedItem is one item in the needs list.
type ListedItem struct {
	ID       string `json:"id" doc:"The item's id: its kind, a colon, and the thing's own id."`
	Blocks   bool   `json:"blocks" doc:"Whether an agent or a plan waits on the owner for it. The count counts these."`
	Sealed   Bytes  `json:"sealed,omitempty" doc:"The item: exactly the bytes its content hash is over (RFC 8785). Hash them, parse them strictly, and draw the item from that parse alone."`
	Unsealed bool   `json:"unsealed,omitempty" doc:"True in place of sealed for an item the server could not put in canonical form (it holds invalid UTF-8). It waits and counts; a phone cannot draw or decide it."`
}

// Needs answers GET needs.
type Needs struct {
	Count    int          `json:"count" doc:"How many items of the whole list block, on every page: the number the console's Home shows for the same reach, from the same call."`
	State    Hash         `json:"state" doc:"One digest of the whole list as this phone may read it: every id and content hash, in order. The same on every page while nothing moved; when it moves between two pages, start again."`
	Items    []ListedItem `json:"items" doc:"This page's items, in the console's order."`
	Next     Cursor       `json:"next,omitempty" doc:"The cursor of the next page. Absent on the last one."`
	Locked   []string     `json:"locked" doc:"The locked projects this phone has not opened, by name. Nothing of them is in the list or the count, but for an access request, a lock's declaration and a device pairing, which no lock hides."`
	Unlocked []string     `json:"unlocked" doc:"The locked projects this phone has open now. An answer that names one may hold their content: keep it in memory only, and drop it when the unlock ends."`
	Wake     *Wake        `json:"wake,omitempty" doc:"The wake rows as they stand. On the first page only, and absent when the server could not read them."`
}

// Entry is one entry of a review (the gardener's proposals).
type Entry struct {
	ID     string `json:"id" doc:"The entry's id: what a decision's entries parameter names."`
	Sealed Bytes  `json:"sealed" doc:"The entry: exactly the bytes its sum is over (RFC 8785, {v, id, kind, created, payload}). Hash them for the sum the decision binds."`
}

// Detail is one line of an item's detail: what the one-item read adds.
type Detail struct {
	Name     string   `json:"name" doc:"The line's name within its kind."`
	Value    string   `json:"value,omitempty" doc:"The line as text, as stored: lines kept, nothing made visible. Draw control and format characters so that they are seen."`
	Values   []string `json:"values,omitempty" doc:"A list line's values, in order."`
	At       Time     `json:"at,omitempty" doc:"A time line."`
	File     Bytes    `json:"bytes,omitempty" doc:"A line that is bytes (a plan's note file)."`
	Cut      bool     `json:"cut,omitempty" doc:"There is more than the line holds."`
	Altered  bool     `json:"altered,omitempty" doc:"Invalid UTF-8 was replaced: the line is not the stored bytes."`
	Blanked  bool     `json:"blanked,omitempty" doc:"What looks like a secret was blanked, as on the console."`
	Check    string   `json:"check,omitempty" doc:"The rule by which a phone holds this line to the sealed item (the table below). A line with a rule a client does not know is unsigned."`
	Unsigned bool     `json:"unsigned,omitempty" doc:"No signature covers this line: mark it so. Every line has check or unsigned, never both."`
}

// Report is one mishap report of the mishaps review. No signature covers it.
type Report struct {
	At      string `json:"at" doc:"When it was reported, in the form the through parameter takes (UTC, nine digits of fraction). The newest one shown is the value of through."`
	Type    string `json:"type,omitempty" doc:"The report's type word."`
	Project string `json:"project,omitempty" doc:"The project it was reported in."`
	Session string `json:"session,omitempty" doc:"The reporting session's name."`
	Text    string `json:"text" doc:"The report, in the agent's words."`
}

// Counterpart is a session a board conversation may be opened with.
type Counterpart struct {
	Session string `json:"session" doc:"The session's id: the value of the counterpart parameter."`
	Name    string `json:"name,omitempty" doc:"Its name."`
	Project string `json:"project,omitempty" doc:"Its project."`
}

// Choices is what the server offers for the parameters the owner chooses. No
// signature covers it: the signed facts and the server's own checks decide.
type Choices struct {
	Durations        []string      `json:"durations,omitempty" doc:"The duration words this decision takes."`
	Cap              string        `json:"cap,omitempty" doc:"The longest time a chosen duration lasts on this server (peer_auth.max_lease), as a Go duration, when one is set."`
	Counterparts     []Counterpart `json:"counterparts,omitempty" doc:"The sessions a board conversation may be opened with."`
	CounterpartsMore int           `json:"counterparts_more,omitempty" doc:"How many further sessions there are: counterparts holds 200."`
}

// Item answers GET item.
type Item struct {
	ID          string   `json:"id" doc:"The item's id."`
	Blocks      bool     `json:"blocks" doc:"Whether it blocks."`
	Sealed      Bytes    `json:"sealed,omitempty" doc:"The item's sealed bytes, as in the list: the same item with the same hash."`
	Unsealed    bool     `json:"unsealed,omitempty" doc:"True in place of sealed for an item that has no canonical form."`
	Facts       Bytes    `json:"facts,omitempty" doc:"An access request: the daemon's canonical facts (RFC 8785). Draw the request from these bytes and bind their hash."`
	Entries     []Entry  `json:"entries,omitempty" doc:"The proposals review: one page of its entries, newest first. Page them with limit and after."`
	Next        Cursor   `json:"next,omitempty" doc:"The cursor of the next page of entries."`
	Detail      []Detail `json:"detail" doc:"What the one-item read adds. No part of the item's hash: each line says how it is held (check) or that it is unsigned."`
	Reports     []Report `json:"reports,omitempty" doc:"The mishaps review: the reports not yet reviewed, newest first, at most 100. Unsigned."`
	ReportsMore int      `json:"reports_more,omitempty" doc:"How many older reports wait to be reviewed too: reports holds the newest 100. Say so before mark-reviewed is signed: it marks them all. The item's page on the console shows them."`
	Choices     *Choices `json:"choices,omitempty" doc:"What the server offers for the parameters the owner chooses. Unsigned."`
	Advisory    bool     `json:"advisory,omitempty" doc:"An access request on a server without peer_auth: the approval is advisory, since any process holding the server's key can make it too. Say so before it is signed. Unsigned."`
	Page        string   `json:"page,omitempty" doc:"The item's page on the console, as a path under the origin this phone paired with: where a decision a phone does not make (a warrant's signature) is made, in the browser."`
	Unlocked    []string `json:"unlocked" doc:"The locked projects this phone has open now."`
}

// Ticket answers POST decide/begin.
type Ticket struct {
	Ticket     string            `json:"ticket" doc:"The ticket: sent back with the signature, and a member of the signed message. Nothing is stored for it."`
	Challenge  Bytes             `json:"challenge" doc:"The ticket's challenge, a member of the signed message."`
	Bind       map[string]string `json:"bind" doc:"What the decision's kind binds beside the item's hash, as the server computed it. A phone computes the members it can from what it showed, and stops when one differs."`
	Credential string            `json:"credential" doc:"This phone's approver credential, a member of the signed message."`
	Device     string            `json:"device" doc:"This phone's device id, a member of the signed message."`
	ExpiresAt  Time              `json:"expires_at" doc:"When the ticket stops being good (5 minutes)."`
}

// Done answers POST decide.
type Done struct {
	Kind     string            `json:"kind" doc:"The kind decided."`
	Decision string            `json:"decision" doc:"The decision made."`
	Items    []string          `json:"items" doc:"The ids decided."`
	At       Time              `json:"at" doc:"When it was recorded."`
	Result   map[string]string `json:"result" doc:"What came of it, in fixed names (a lease's end, how many entries applied). Names may be added."`
}

// UnlockTicket answers POST unlock/{project}/begin.
type UnlockTicket struct {
	Unlock     string `json:"unlock" doc:"The unlock's id, a member of the signed message."`
	Project    string `json:"project" doc:"The project, a member of the signed message."`
	Challenge  Bytes  `json:"challenge" doc:"The unlock's challenge, a member of the signed message."`
	Credential string `json:"credential" doc:"This phone's approver credential, a member of the signed message."`
	Device     string `json:"device" doc:"This phone's device id, a member of the signed message."`
	ExpiresAt  Time   `json:"expires_at" doc:"When the begun unlock stops being good (5 minutes)."`
}

// Unlock is one locked project this phone reads.
type Unlock struct {
	Unlock    string `json:"unlock" doc:"The unlock's id."`
	Project   string `json:"project" doc:"The locked project it opens, for this phone alone."`
	ExpiresAt Time   `json:"expires_at" doc:"When it ends by itself (3 hours, or peer_auth.max_lease when that is shorter)."`
}

// Unlocks answers GET unlocks.
type Unlocks struct {
	Unlocks []Unlock `json:"unlocks" doc:"What this phone has open, what ends first first."`
	Locked  []string `json:"locked" doc:"The locked projects it has not opened, by name."`
}

// Relocked answers POST unlock/{project}/end.
type Relocked struct {
	Project string `json:"project" doc:"The project locked again for this phone."`
	Locked  bool   `json:"locked" doc:"Always true: the project is not open for this phone, whether or not it was."`
}

// Word is a task's state in the owner's words.
type Word struct {
	Key  string `json:"key" doc:"The stable name: ready, in-progress, claim-lapsed, unclaimed, blocked, waiting, proposed, done, dropped, open."`
	Text string `json:"text" doc:"What the console prints for it (waiting on the owner). Not frozen."`
}

// Gate is what a task waits on outside Seamless.
type Gate struct {
	Who       string `json:"who" doc:"Who must act."`
	What      string `json:"what" doc:"What must happen."`
	Decision  string `json:"decision,omitempty" doc:"The question it asks, when it asks one."`
	ReadyWhen string `json:"ready_when,omitempty" doc:"When it counts as handled."`
	Open      bool   `json:"open" doc:"Whether it still waits."`
	ClearedAt Time   `json:"cleared_at,omitempty" doc:"When it was handled."`
	Note      string `json:"note,omitempty" doc:"The note left on handling it."`
}

// Wait is one open gate a step waits on.
type Wait struct {
	Who      string `json:"who" doc:"Who must act."`
	What     string `json:"what" doc:"What must happen."`
	Decision string `json:"decision,omitempty" doc:"The question the gate asks, when it asks one."`
}

// TaskRef names a task beside another.
type TaskRef struct {
	ID      string `json:"id" doc:"The task's id."`
	Title   string `json:"title" doc:"Its title."`
	Project string `json:"project,omitempty" doc:"Its project, global for the global scope. In a plan's answer it is there for every blocker and every task outside the plan. A task's own answer and the tasks list say it only when it is not the project of the task the line stands with."`
	Plan    string `json:"plan,omitempty" doc:"Its plan, when the line is about a task outside the plan."`
	Status  string `json:"status" doc:"Its stored status: open, in_progress, done, dropped."`
	Word    *Word  `json:"word,omitempty" doc:"Its state in the owner's words, where the read worded it."`
	Gate    bool   `json:"gate,omitempty" doc:"It is a gate: a person's action."`
}

// Session names a session.
type Session struct {
	ID   string `json:"id,omitempty" doc:"The session's id."`
	Name string `json:"name" doc:"Its name."`
}

// Answer is what a plan says of itself.
type Answer struct {
	Lead string `json:"lead" doc:"The plan's sentence: what it says of itself, computed from its graph."`
	Rest string `json:"rest,omitempty" doc:"The sentences after it."`
}

// Steps counts a plan's steps.
type Steps struct {
	Total      int `json:"total" doc:"Every step."`
	Done       int `json:"done" doc:"Closed steps, dropped ones included."`
	Dropped    int `json:"dropped" doc:"How many of the closed steps were dropped."`
	InProgress int `json:"in_progress" doc:"Steps in progress."`
	Open       int `json:"open" doc:"Steps not started."`
	GatesOpen  int `json:"gates_open" doc:"Open gates: gate tasks, and steps whose own gate is open."`
}

// PlanRow is one plan on the board.
type PlanRow struct {
	Project     string `json:"project" doc:"The plan's project, empty for the global scope."`
	Plan        string `json:"plan" doc:"The plan's slug. A slug is a plan per project."`
	Title       string `json:"title" doc:"The narrative note's title; the slug without a note."`
	Source      string `json:"source" doc:"capture (a plan-mode capture) or composed."`
	Status      string `json:"status,omitempty" doc:"A capture's status: draft, presented, approved, abandoned, shipped."`
	State       string `json:"state" doc:"The board's group: needs_you, in_progress, stalled, ready, shipped."`
	StalledDays int    `json:"stalled_days,omitempty" doc:"For how many days a stalled plan has not moved."`
	Answer      Answer `json:"answer" doc:"What the plan says of itself."`
	Steps       Steps  `json:"steps" doc:"Its steps, counted."`
	CanApprove  bool   `json:"can_approve,omitempty" doc:"A captured plan that waits for the owner's approval. The decision is the item plan-approval of the needs list."`
	Note        string `json:"note,omitempty" doc:"The narrative note's id."`
	Updated     Time   `json:"updated" doc:"The composition's last activity: its notes' and its steps'."`
	Item        string `json:"item,omitempty" doc:"The id of the plan's own item in the needs list, when its approval waits there. What waits on its steps is in the steps."`
}

// ProjectCount is one entry of a board's project menu.
type ProjectCount struct {
	Project string `json:"project" doc:"The project's slug, empty for the global scope."`
	Count   int    `json:"count" doc:"How many rows the board lists for it."`
}

// Plans answers GET plans.
type Plans struct {
	Plans    []PlanRow      `json:"plans" doc:"This page's plans, in the board's order: group by group."`
	Next     Cursor         `json:"next,omitempty" doc:"The cursor of the next page."`
	Counts   map[string]int `json:"counts" doc:"How many plans each state holds under the filter, whole list: needs_you, in_progress, stalled, ready, shipped (the shipped ones the lens lists) and shipped_all."`
	Projects []ProjectCount `json:"projects" doc:"The project menu: each project with a plan the board lists, and how many."`
	Locked   []string       `json:"locked" doc:"The locked projects this phone has not opened: their plans are left out."`
	Unlocked []string       `json:"unlocked" doc:"The locked projects this phone has open now."`
}

// Step is one step of a plan, in its column.
type Step struct {
	ID             string    `json:"id" doc:"The task's id."`
	Title          string    `json:"title" doc:"Its title."`
	Kind           string    `json:"kind" doc:"step or gate."`
	Status         string    `json:"status" doc:"Its stored status."`
	Word           Word      `json:"word" doc:"Its state in the owner's words."`
	Claimable      bool      `json:"claimable,omitempty" doc:"An agent could claim it now."`
	Holder         *Session  `json:"holder,omitempty" doc:"The session that holds its claim."`
	ClaimLive      *bool     `json:"claim_live,omitempty" doc:"Whether that claim is live. There whenever holder is."`
	LeaseExpiresAt Time      `json:"lease_expires_at,omitempty" doc:"When the holder's lease ends, or ended."`
	Waits          []Wait    `json:"waits,omitempty" doc:"The open gates it waits on: who, what and the question."`
	BlockedBy      []TaskRef `json:"blocked_by,omitempty" doc:"Its unfinished blockers, nearest first (the first two; blocked_by_more counts the rest)."`
	BlockedByMore  int       `json:"blocked_by_more,omitempty" doc:"How many more blockers it has."`
	Unblocks       int       `json:"unblocks,omitempty" doc:"How many unfinished tasks wait on it through the whole chain."`
	LockedBlockers []string  `json:"locked_blockers,omitempty" doc:"The locked projects, once per blocker, that hold blockers this phone cannot read."`
	Created        Time      `json:"created" doc:"When it was created."`
	Closed         Time      `json:"closed,omitempty" doc:"When it closed."`
	Item           string    `json:"item,omitempty" doc:"The id of its item in the needs list, when one waits on the owner there: what GET item answers. A task has one at most."`
}

// Column is one column of a plan's steps.
type Column struct {
	Key   string `json:"key" doc:"now, next, then or done."`
	Steps []Step `json:"steps" doc:"The column's steps, in its order: at most 200."`
	More  int    `json:"more,omitempty" doc:"How many further steps the column has. The plan's page on the console shows them."`
}

// GraphEdge is one dependency.
type GraphEdge struct {
	Task      string `json:"task" doc:"The task that waits."`
	DependsOn string `json:"depends_on" doc:"The task it waits on."`
}

// GraphFact is what the graph says of one unfinished task.
type GraphFact struct {
	ID       string   `json:"id" doc:"The task's id."`
	Outside  bool     `json:"outside,omitempty" doc:"The task is no step of the plan."`
	Layer    int      `json:"layer" doc:"Its index in layers, -1 for a task in none."`
	Column   string   `json:"column" doc:"now, next or then."`
	Ready    bool     `json:"ready" doc:"An agent could claim it now."`
	Unblocks int      `json:"unblocks" doc:"The unfinished tasks that wait on it through the whole chain."`
	HeldBy   []string `json:"held_by,omitempty" doc:"The gates that hold it, by id."`
}

// GraphGate is one open gate and what it holds.
type GraphGate struct {
	ID    string   `json:"id" doc:"The gate: a task of kind gate, or a step whose own gate is open."`
	Own   bool     `json:"own,omitempty" doc:"A step's own gate."`
	Holds []string `json:"holds" doc:"Every unfinished task that waits for it, nearest first."`
}

// GraphPath is two startable steps with a dependency path between them.
type GraphPath struct {
	First string `json:"first" doc:"The step the path leads back to."`
	Then  string `json:"then" doc:"The step that depends on it."`
}

// Graph is a plan's dependency facts, from the one pass every surface reads.
type Graph struct {
	Edges               []GraphEdge `json:"edges" doc:"Every dependency read, finished steps' included."`
	Layers              [][]string  `json:"layers" doc:"The unfinished work in dependency order."`
	Start               []string    `json:"start" doc:"The steps an agent could claim now."`
	NoDependencyBetween []string    `json:"no_dependency_between" doc:"The steps of start with no dependency path between any two of them. It says nothing about the files they touch."`
	StartPaths          []GraphPath `json:"start_paths" doc:"The pairs of start that do have a dependency path between them."`
	Steps               []GraphFact `json:"steps" doc:"The facts of every unfinished task read."`
	Gates               []GraphGate `json:"gates" doc:"Every open gate that is a step of the plan or holds one."`
	LongestChain        []string    `json:"longest_chain" doc:"The longest run of unfinished tasks that ends at a step of the plan."`
	Cycle               []string    `json:"cycle" doc:"The tasks on or behind a dependency cycle: not empty only when the graph is damaged."`
	Outside             []TaskRef   `json:"outside" doc:"The tasks the graph names that are no step of the plan."`
	Cut                 bool        `json:"cut,omitempty" doc:"The graph is larger than an answer carries (2000 dependencies or tasks): every list is empty, and the plan's page on the console shows it."`
}

// NoteRef names a note attached to a plan.
type NoteRef struct {
	ID      string `json:"id" doc:"The note's id."`
	Title   string `json:"title" doc:"Its title."`
	Agent   bool   `json:"agent,omitempty" doc:"A planning subagent's cached note."`
	Updated Time   `json:"updated" doc:"When it last changed."`
}

// Plan answers GET plan.
type Plan struct {
	Plan         PlanRow   `json:"plan" doc:"The plan, as its row on the board."`
	Pace         string    `json:"pace,omitempty" doc:"What closed and in how long, in the console's words."`
	Lead         string    `json:"lead,omitempty" doc:"A composed plan's narrative description."`
	Body         string    `json:"body,omitempty" doc:"The narrative note's body, markdown as stored. Absent when the plan has no note or its file could not be read."`
	BodyCut      bool      `json:"body_cut,omitempty" doc:"The body was longer than this answer carries."`
	Columns      []Column  `json:"columns" doc:"The plan's steps in columns: now, next, then (by the graph) and done."`
	Graph        *Graph    `json:"graph,omitempty" doc:"The plan's dependency facts. Absent for a plan with no step."`
	Attached     []NoteRef `json:"attached" doc:"The other notes of the composition."`
	AttachedMore int       `json:"attached_more,omitempty" doc:"How many further notes are attached: attached holds 200."`
	Unlocked     []string  `json:"unlocked" doc:"The locked projects this phone has open now."`
}

// TaskRow is one task in the tasks list.
type TaskRow struct {
	ID             string    `json:"id" doc:"The task's id."`
	Title          string    `json:"title" doc:"Its title."`
	Project        string    `json:"project" doc:"Its project, empty for the global scope."`
	Plan           string    `json:"plan,omitempty" doc:"The plan it is a step of."`
	Group          string    `json:"group" doc:"The list's group it stands in, in the list's order: needs, proposed, inprogress, ready, blocked, waiting, closed."`
	Kind           string    `json:"kind" doc:"step or gate."`
	Status         string    `json:"status" doc:"Its stored status."`
	Word           Word      `json:"word" doc:"Its state in the owner's words."`
	Gate           *Gate     `json:"gate,omitempty" doc:"Its own gate."`
	Holder         *Session  `json:"holder,omitempty" doc:"The session its claim names."`
	ClaimLive      bool      `json:"claim_live,omitempty" doc:"Whether that claim is live."`
	LeaseExpiresAt Time      `json:"lease_expires_at,omitempty" doc:"When the lease ends, or ended."`
	BlockedBy      []TaskRef `json:"blocked_by,omitempty" doc:"Its unfinished blockers."`
	LockedBlockers []string  `json:"locked_blockers,omitempty" doc:"The locked projects, once per blocker, that hold blockers this phone cannot read."`
	Created        Time      `json:"created" doc:"When it was created."`
	Updated        Time      `json:"updated" doc:"When it last changed."`
	Closed         Time      `json:"closed,omitempty" doc:"When it closed."`
	Item           string    `json:"item,omitempty" doc:"The id of its item in the needs list, when one waits on the owner there: what GET item answers. A task has one at most."`
}

// Tasks answers GET tasks.
type Tasks struct {
	Tasks    []TaskRow      `json:"tasks" doc:"This page's tasks, in the list's order: group by group."`
	Next     Cursor         `json:"next,omitempty" doc:"The cursor of the next page."`
	Counts   map[string]int `json:"counts" doc:"The list's tally, whole list: open, in_progress, lapsed, unclaimed, ready, blocked, waiting, proposed, closed_recent."`
	Projects []ProjectCount `json:"projects" doc:"The project menu: each project with unfinished tasks, and how many."`
	Locked   []string       `json:"locked" doc:"The locked projects this phone has not opened: their tasks are left out."`
	Unlocked []string       `json:"unlocked" doc:"The locked projects this phone has open now."`
}

// HistoryEntry is one thing that happened to a task.
type HistoryEntry struct {
	Verb  string   `json:"verb" doc:"What happened, in the console's word (created, claimed, released, closed)."`
	At    Time     `json:"at" doc:"When."`
	Who   *Session `json:"who,omitempty" doc:"The session that did it."`
	Owner bool     `json:"owner,omitempty" doc:"The owner did it, on the console or a phone."`
	Times int      `json:"times,omitempty" doc:"How many times in a row, when more than once."`
}

// Task answers GET task.
type Task struct {
	ID             string         `json:"id" doc:"The task's id."`
	Title          string         `json:"title" doc:"Its title."`
	Project        string         `json:"project" doc:"Its project, empty for the global scope."`
	Plan           string         `json:"plan,omitempty" doc:"The plan it is a step of."`
	Kind           string         `json:"kind" doc:"step or gate."`
	Status         string         `json:"status" doc:"Its stored status."`
	Word           Word           `json:"word" doc:"Its state in the owner's words."`
	Body           string         `json:"body" doc:"Its body, markdown as stored."`
	BodyCut        bool           `json:"body_cut,omitempty" doc:"The body was longer than this answer carries."`
	Gate           *Gate          `json:"gate,omitempty" doc:"Its own gate, open or handled."`
	Creator        *Session       `json:"creator,omitempty" doc:"The session that created it."`
	Holder         *Session       `json:"holder,omitempty" doc:"The session its claim names."`
	ClaimLive      bool           `json:"claim_live,omitempty" doc:"Whether that claim is live."`
	LeaseExpiresAt Time           `json:"lease_expires_at,omitempty" doc:"When the lease ends, or ended."`
	DependsOn      []TaskRef      `json:"depends_on" doc:"The tasks it waits on."`
	Blocks         []TaskRef      `json:"blocks" doc:"The tasks that wait on it."`
	DependsOnMore  int            `json:"depends_on_more,omitempty" doc:"How many further tasks it waits on: depends_on holds 200."`
	BlocksMore     int            `json:"blocks_more,omitempty" doc:"How many further tasks wait on it: blocks holds 200."`
	LockedBlockers []string       `json:"locked_blockers,omitempty" doc:"The locked projects, once per blocker, that hold blockers this phone cannot read."`
	Account        string         `json:"account,omitempty" doc:"The restricted account that created it."`
	Filed          string         `json:"filed,omitempty" doc:"The console's line for a task an executor filed for a requester."`
	History        []HistoryEntry `json:"history" doc:"What happened to it, oldest first."`
	HistoryMore    bool           `json:"history_more,omitempty" doc:"Older history was left out."`
	Created        Time           `json:"created" doc:"When it was created."`
	Updated        Time           `json:"updated" doc:"When it last changed."`
	Closed         Time           `json:"closed,omitempty" doc:"When it closed."`
	Item           string         `json:"item,omitempty" doc:"The id of its item in the needs list, when one waits on the owner there: what GET item answers. A task has one at most."`
	Unlocked       []string       `json:"unlocked" doc:"The locked projects this phone has open now."`
}

// DiaryRef is one thing a day names.
type DiaryRef struct {
	Kind     string `json:"kind" doc:"task, session, memory, note, trial, event, plan, project or commit."`
	ID       string `json:"id" doc:"Its id, or a plan's or project's slug."`
	Title    string `json:"title" doc:"Its title."`
	Project  string `json:"project" doc:"The project it is in now."`
	Resolved bool   `json:"resolved" doc:"False when the thing is gone, or hidden from this phone: the title is then what the day recorded."`
	Status   string `json:"status,omitempty" doc:"Its state now."`
}

// DiaryUse is agent time and tokens.
type DiaryUse struct {
	BusySeconds  int `json:"busy_seconds" doc:"Busy time, in seconds: the Diary's leading time figure."`
	AgentMinutes int `json:"agent_minutes" doc:"Agent time, in minutes. Parallel agents add up."`
	Tokens       int `json:"tokens" doc:"Model tokens, cache reads included. Not a billing figure."`
	Sessions     int `json:"sessions,omitempty" doc:"How many sessions."`
}

// DiaryMove is one task that changed on the day.
type DiaryMove struct {
	Task    DiaryRef `json:"task" doc:"The task."`
	From    string   `json:"from,omitempty" doc:"Its status at the day's start, absent when it was created on the day."`
	To      string   `json:"to" doc:"Its status at the day's end."`
	At      Time     `json:"at" doc:"When it last changed on the day."`
	Created bool     `json:"created,omitempty" doc:"Created on the day."`
	Claimed bool     `json:"claimed,omitempty" doc:"Claimed on the day."`
	Closed  bool     `json:"closed,omitempty" doc:"Closed as done on the day."`
}

// DiarySession is one session's part of a day.
type DiarySession struct {
	Session       DiaryRef `json:"session" doc:"The session."`
	Harness       string   `json:"harness,omitempty" doc:"Its client (claude-code, codex)."`
	Model         string   `json:"model,omitempty" doc:"Its model, as the provider names it."`
	Account       string   `json:"account,omitempty" doc:"The restricted account that started it."`
	About         string   `json:"about,omitempty" doc:"What it was about."`
	Flag          string   `json:"flag,omitempty" doc:"The owner's verdict: good, bad, notable."`
	Use           DiaryUse `json:"use" doc:"Its usage on the day."`
	Unreported    bool     `json:"unreported,omitempty" doc:"It has no token record at all: say so, its tokens are not known to be none."`
	BusyFromAgent bool     `json:"busy_from_agent,omitempty" doc:"No busy time was recorded for it: its busy time is its agent time."`
	Shared        bool     `json:"shared,omitempty" doc:"It is in more than one thread, and counts in full in each."`
	Started       bool     `json:"started,omitempty" doc:"It began on the day."`
	Ended         bool     `json:"ended,omitempty" doc:"It ended on the day."`
}

// DiaryCount is a plan's closed steps of all.
type DiaryCount struct {
	Closed int `json:"closed" doc:"Closed steps."`
	Total  int `json:"total" doc:"All steps."`
}

// DiaryThread is the unit a day is written in: what was worked on.
type DiaryThread struct {
	Key        string         `json:"key" doc:"Stable across reads: plan:<project>:<slug>, project:<project> or cwd:<directory>."`
	Kind       string         `json:"kind" doc:"plan or project."`
	Label      string         `json:"label" doc:"The plan's slug, the project's slug, the directory's name, or global."`
	Project    string         `json:"project" doc:"The thread's project."`
	Plan       string         `json:"plan,omitempty" doc:"A plan thread's plan."`
	Shipped    bool           `json:"shipped,omitempty" doc:"The plan's last open step closed as done on the day."`
	Start      *DiaryCount    `json:"start,omitempty" doc:"A plan thread: its steps at the day's start."`
	End        *DiaryCount    `json:"end,omitempty" doc:"A plan thread: its steps at the day's end."`
	Moved      []DiaryMove    `json:"moved" doc:"The tasks that changed on the day, in the order they last changed."`
	Sessions   []DiarySession `json:"sessions" doc:"The thread's sessions."`
	Use        DiaryUse       `json:"use" doc:"Its sessions' usage on the day. A session in two threads counts in both: threads never add up to the day."`
	Shared     int            `json:"shared,omitempty" doc:"How many of its sessions are in another thread too."`
	Unreported int            `json:"unreported,omitempty" doc:"How many of its sessions have no token record: its tokens leave them out."`
	Kept       []DiaryRef     `json:"kept" doc:"What its sessions wrote."`
	Commits    []DiaryRef     `json:"commits" doc:"The commits its tasks and sessions recorded."`
	Reasons    []string       `json:"reasons" doc:"The facts that scored the thread, by name: plan_shipped, tasks_closed, tasks_started, items_kept, commits, findings, agent_minutes, output_tokens, flagged. Names may be added."`
	Pinned     bool           `json:"pinned,omitempty" doc:"A flagged session pins it into the spotlight."`
	More       map[string]int `json:"more,omitempty" doc:"How many entries each of its lists left out, by the list's name: a list holds 50."`
}

// DiaryAgent is one agent's share of a day.
type DiaryAgent struct {
	Harness string   `json:"harness,omitempty" doc:"The client."`
	Model   string   `json:"model,omitempty" doc:"The model."`
	Account string   `json:"account,omitempty" doc:"The restricted account."`
	Use     DiaryUse `json:"use" doc:"Its usage on the day."`
}

// DiaryProject is one project's share of a day.
type DiaryProject struct {
	Project string   `json:"project" doc:"The project's slug, empty for sessions in none."`
	Label   string   `json:"label" doc:"Its name on the screen."`
	Use     DiaryUse `json:"use" doc:"Its usage on the day."`
}

// DiaryHour is one local hour of a day.
type DiaryHour struct {
	Start        Time `json:"start" doc:"The hour's start."`
	BusySeconds  int  `json:"busy_seconds" doc:"Busy time in the hour."`
	AgentMinutes int  `json:"agent_minutes" doc:"Agent time in the hour."`
	Tokens       int  `json:"tokens" doc:"Model tokens in the hour."`
}

// DiaryKept is one item written on a day.
type DiaryKept struct {
	Item DiaryRef `json:"item" doc:"The memory, note or trial."`
	New  bool     `json:"new,omitempty" doc:"Written for the first time on the day."`
	At   Time     `json:"at" doc:"When it was last written on the day."`
}

// DiaryMoment is one event of a day worth a mark of its own.
type DiaryMoment struct {
	Kind    string    `json:"kind" doc:"shipped (a plan), commit, flag (a session's verdict) or mishap. Kinds may be added: draw one a client does not know by its text."`
	At      Time      `json:"at,omitempty" doc:"When."`
	Text    string    `json:"text" doc:"The plan, the commit, the verdict and its reason, or the mishap as reported."`
	Ref     *DiaryRef `json:"ref,omitempty" doc:"What it is about."`
	Session *DiaryRef `json:"session,omitempty" doc:"The session it came from."`
}

// ClockChange is the server's clock moving on a day.
type ClockChange struct {
	At        Time `json:"at" doc:"The instant it moves."`
	UTCOffset int  `json:"utc_offset" doc:"How far it is ahead of UTC from then on, in seconds."`
}

// Diary answers GET diary.
type Diary struct {
	Day           Day            `json:"day" doc:"The local day."`
	Start         Time           `json:"start" doc:"Its first instant."`
	End           Time           `json:"end" doc:"The next midnight."`
	Hours         int            `json:"hours" doc:"How many hours it has: 23, 24 or 25."`
	UTCOffset     int            `json:"utc_offset" doc:"How far the server's clock is ahead of UTC when the day starts, in seconds (negative behind it). Tell the day's times by it, and by clock_change from that instant on."`
	ClockChange   *ClockChange   `json:"clock_change,omitempty" doc:"The day the server's clock changes: when, and to what. Absent on every other day."`
	Today         bool           `json:"today" doc:"The day is still under way: every number is so far."`
	Earlier       Day            `json:"earlier" doc:"The day before."`
	Later         Day            `json:"later,omitempty" doc:"The day after, absent for today."`
	First         Day            `json:"first,omitempty" doc:"The first day anything is recorded of, as this phone reads it: no day before it has anything. Absent when nothing is recorded, or when the server could not tell."`
	Headline      string         `json:"headline" doc:"The day's headline, computed."`
	Character     string         `json:"character" doc:"The day's character: one word."`
	Rule          string         `json:"character_rule,omitempty" doc:"The rule that word met."`
	Use           DiaryUse       `json:"use" doc:"The day's usage, each session counted once."`
	Facts         map[string]int `json:"facts" doc:"The day's counts: sessions, short_sessions, projects, tasks_closed, tasks_created, plans_shipped, plans_drafted, kept, unreported, output_tokens. Names may be added."`
	Spotlight     []DiaryThread  `json:"spotlight" doc:"The day's meaningful work, most significant first."`
	Also          []DiaryThread  `json:"also" doc:"Every other thread."`
	Short         DiaryUse       `json:"short" doc:"The short sessions, folded into one line."`
	ShortSessions []DiarySession `json:"short_sessions" doc:"Those sessions, most busy first. They are in no thread."`
	TasksClosed   []DiaryMove    `json:"tasks_closed" doc:"Every task closed as done on the day, in the order they last changed: the ones facts counts. Each is among its thread's moved tasks too."`
	Kept          []DiaryKept    `json:"kept" doc:"The memories, notes and trials written on the day."`
	Moments       []DiaryMoment  `json:"moments" doc:"The day's moments."`
	Agents        []DiaryAgent   `json:"agents" doc:"The day by agent, most busy first."`
	Projects      []DiaryProject `json:"projects" doc:"The day by project, most busy first."`
	ByHour        []DiaryHour    `json:"by_hour" doc:"The day by local hour."`
	More          map[string]int `json:"more,omitempty" doc:"How many entries each of the day's lists left out, by the list's name: a list holds 100. The Diary's page on the console shows them."`
	Locked        []string       `json:"locked" doc:"The locked projects this phone has not opened: their work is absent from the day."`
	Unlocked      []string       `json:"unlocked" doc:"The locked projects this phone has open now."`
}
