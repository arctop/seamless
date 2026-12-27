package console

// The Board as conversations (task 01M9HHFDB3SZ3CFZ4AKGG3K76G): the board
// read as chats, built on the same reads as the list (board.go) and through
// the same handle.
//
//   - A conversation is a channel, or the direct messages between two
//     sessions. The rail lists them, newest activity first, with who speaks in
//     each and the last thing said.
//   - The chat draws the selected one, or every message, oldest at the top as
//     a chat reads: a text message is a bubble, a typed one (control/1,
//     status/1) an action bubble that says what happened in words ("started
//     <task>", "is blocked: a test failure").
//   - Each agent wears one identity on the whole page -- in every
//     conversation, the rail and the chat -- a color and
//     a pattern (bdIdentities): five colors kept clear of the brand and the
//     state colors, times four patterns, twenty in all. A name and initials
//     always go with them.
//   - The glance says what is going on: which live agents say they are
//     working, blocked or waiting, and how busy the board has been. Its
//     agents are the rows every screen draws (agent_row.go). It asks nothing
//     of the owner: a status that asked for the owner says, where it is
//     drawn, what became of it and where the owner acts on it (bdAskOf).

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

const (
	// bdHues and bdPatterns make the agents' identities: a color
	// (--bd-i1..5, a categorical set validated all-pairs in both themes and
	// kept clear of the brand and state colors) and a pattern on the avatar
	// and the bubble's edge (bd-k0..3: solid, striped, ring, split).
	bdHues     = 5
	bdPatterns = 4
	// bdActiveFor is how recently an agent must have posted to be placed
	// first: the agents active this week never share an identity while
	// there are bdHues*bdPatterns or fewer of them.
	bdActiveFor = 7 * 24 * time.Hour
	// bdFacesShown is how many senders' avatars a rail entry draws.
	bdFacesShown = 5
	// bdRosterShown is how many agents the glance's JSON names.
	bdRosterShown = 8
	// bdStatusScan is how many senders' newest statuses the glance reads.
	bdStatusScan = 64
	// bdFresh is how recent a status must be to count as what an agent is
	// doing now.
	bdFresh = 24 * time.Hour
	// bdRun is how long a sender's run of bubbles goes on under one name.
	bdRun = 10 * time.Minute
	// bdSnippet is how many characters of a message the rail shows.
	bdSnippet = 96
	// bdDayScan is how many of the last day's messages the glance reads.
	bdDayScan = 2000
)

// bdFace is a participant as the Board draws one: a short handle, the
// avatar's two characters, and its identity on the page.
type bdFace struct {
	ID       string `json:"id"`
	Handle   string `json:"handle"`
	Account  string `json:"account,omitempty"`
	Posts    int    `json:"posts,omitempty"`
	Initials string `json:"-"`
	// Ident is the identity's classes: its color (bd-i1..5) and its pattern
	// (bd-k0..3), or bd-ix, the neutral, for a sender the page never placed.
	Ident string `json:"-"`
}

// bdConvo is one conversation in the rail.
type bdConvo struct {
	Key   string `json:"key"`
	Kind  string `json:"kind"` // channel or direct
	Title string `json:"title"`
	// Channel's id, home and state, for a channel.
	Channel string `json:"channel,omitempty"`
	Home    string `json:"home,omitempty"`
	Closed  bool   `json:"closed,omitempty"`
	Members int    `json:"members,omitempty"`
	// Pair is a direct conversation's two sessions, in the order they first
	// spoke.
	Pair     []bdFace  `json:"pair,omitempty"`
	Href     string    `json:"href"`
	Messages int       `json:"messages"`
	LastAt   time.Time `json:"last_at,omitzero"`
	// Last is the newest message as one line, by LastBy.
	Last   string  `json:"last,omitempty"`
	LastBy *bdFace `json:"-"`
	// People are its senders, in the order they first posted.
	People   []bdFace `json:"people"`
	Live     bool     `json:"-"` // a message in the last hour
	Selected bool     `json:"-"`
}

// More is how many senders past the faces the rail draws.
func (c bdConvo) More() int { return max(len(c.People)-bdFacesShown, 0) }

// Faces is the senders the rail draws, the first bdFacesShown.
func (c bdConvo) Faces() []bdFace { return c.People[:min(len(c.People), bdFacesShown)] }

// bdAct is a typed message in words: what happened, to what, and why.
type bdAct struct {
	Icon string `json:"-"`
	// Tone is the state's: ok, warn, danger, brand, flow or quiet.
	Tone string `json:"tone"`
	// Verb is the phrase after the sender's name: "started", "is blocked".
	Verb string `json:"verb"`
	// To is a control message's addressee ("asked cc/x to pause").
	To string `json:"to,omitempty"`
	// Target is what it is about: a task's title, a warrant, a pool.
	Target     string `json:"target,omitempty"`
	TargetHref string `json:"target_href,omitempty"`
	// Reason is the reason code in words; Extra a time or a revision.
	Reason string `json:"reason,omitempty"`
	Extra  string `json:"extra,omitempty"`
	// Ask is what became of a status that asked for the owner, where the
	// page draws one (the chat); nil otherwise.
	Ask *bdAsk `json:"ask,omitempty"`
}

// bdAsk is what became of a status that asked for the owner (needs_owner).
// The board is the agents' channel and keeps no inbox: what waits on the
// owner waits as a gate on a task, which the owner clears on the task's page
// or on Home, and the agent says so in its own session. So an ask is
// drawn as what it is -- something an agent told the others -- with where it
// stands now and where to act, not as a call for attention.
type bdAsk struct {
	// State is open (a gate on its task still waits), answered (the gate
	// was cleared after the ask), settled (its task is done or dropped),
	// moved (the agent has posted a newer status since) or loose (nothing in
	// Seamless holds it: no task, or no gate on the task).
	State string `json:"state"`
	// Who is an open gate's who and What what it waits for (the gate's own
	// words, which say more than the status's reason), or a settled task's
	// status. Note is an answered gate's note, At when it was cleared.
	Who  string     `json:"who,omitempty"`
	What string     `json:"what,omitempty"`
	Note string     `json:"note,omitempty"`
	At   *time.Time `json:"at,omitempty"`
	// Href and Link are where the owner goes from it, "" for nowhere.
	Href string `json:"href,omitempty"`
	Link string `json:"link,omitempty"`
}

// ForYou says an open gate waits on the owner, rather than on someone else.
func (a bdAsk) ForYou() bool { return core.GateWhoMatches(a.Who, gateClearedByOwner) }

// bdAskOf is what became of r, a status that asked for the owner: by its
// task's state, then its gate, then whether its sender has posted a newer
// status (newest, that sender's newest status's seq; 0 when unknown). Nil
// for any other message.
func bdAskOf(r bdRow, tasks map[string]core.Task, newest int64) *bdAsk {
	if !r.NeedsOwner {
		return nil
	}
	loose := &bdAsk{State: "loose", Href: "/console/sessions/" + r.FromID, Link: "Open its session"}
	moved := newest > r.Seq
	id := bdFieldMap(r.Fields)["task"]
	t, ok := tasks[id]
	if id == "" || !ok {
		if moved {
			return &bdAsk{State: "moved"}
		}
		return loose
	}
	href := "/console/tasks/" + id
	switch {
	case t.Status == core.TaskDone || t.Status == core.TaskDropped:
		return &bdAsk{State: "settled", What: string(t.Status), Href: href, Link: "Open the task"}
	case t.Gate.Open():
		a := &bdAsk{State: "open", Who: t.Gate.Who, What: bdOneLine(t.Gate.What, 160), Href: href, Link: "Open the task"}
		if a.ForYou() {
			a.Link = "Answer on the task"
		}
		return a
	case t.Gate.ClearedAt != nil && !t.Gate.ClearedAt.Before(r.SentAt):
		return &bdAsk{State: "answered", Note: bdOneLine(t.Gate.Note, 160), At: t.Gate.ClearedAt, Href: href, Link: "Open the task"}
	case moved:
		return &bdAsk{State: "moved", Href: href, Link: "Open the task"}
	}
	return loose
}

// Plain is the act as one line of text: the rail's snippet.
func (a bdAct) Plain() string {
	parts := []string{a.Verb}
	if a.To != "" {
		parts = []string{strings.Replace(a.Verb, "{to}", a.To, 1)}
	}
	if a.Target != "" {
		parts = append(parts, a.Target)
	}
	s := strings.Join(parts, " ")
	if a.Reason != "" {
		s += ": " + a.Reason
	}
	return s
}

// VerbHead and VerbTail are the verb around its addressee, for a control
// message whose verb names one ("asked {to} to pause").
func (a bdAct) VerbHead() string { h, _, _ := strings.Cut(a.Verb, "{to}"); return h }
func (a bdAct) VerbTail() string { _, t, _ := strings.Cut(a.Verb, "{to}"); return t }

// bdRef is one id a message points at, resolved where it can be.
type bdRef struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // task, note, memory, message or id
	Label string `json:"label"`
	Href  string `json:"href,omitempty"`
}

// bdReply is the earlier message a reply answers.
type bdReply struct {
	ID    string `json:"id"`
	Who   string `json:"who,omitempty"`
	Text  string `json:"text,omitempty"`
	Ident string `json:"-"`
	// Here says it is on this page, so the link scrolls to it.
	Here bool `json:"-"`
}

// bdItem is one message in the chat.
type bdItem struct {
	Row bdRow
	// Day is the day divider drawn before it, "" for none.
	Day string
	// Say is a text message; otherwise Act says what the typed one did.
	Say  bool
	Act  *bdAct
	Face bdFace
	// Lead starts a run of one sender's bubbles: the avatar and the name.
	Lead bool
	// Where is its conversation, in the all-messages view.
	Where, WhereHref string
	WhereDirect      bool
	Reply            *bdReply
	Refs             []bdRef
}

// bdChat is the conversation the page draws.
type bdChat struct {
	Kind  string // all, channel or direct
	Title string
	Sub   string
	Convo *bdConvo
	Items []bdItem
	// Newest is the newest page's link when this is an older one.
	Newest string
}

// bdAgent is one live agent's newest status, in the JSON. The page does not
// list them: who is live and what each is doing is Now's.
type bdAgent struct {
	Face  bdFace    `json:"face"`
	Act   bdAct     `json:"act"`
	State string    `json:"state"`
	At    time.Time `json:"at"`
	Fresh bool      `json:"fresh"`
	Where string    `json:"where,omitempty"`
	Href  string    `json:"href,omitempty"`
}

// bdGlance is what is going on: the page's head says it in a line (Story),
// and the JSON carries the figures. Agents are the live
// agents that post here (store.LiveSessions: a status outlives its agent, so
// one that is not live is in the chat and never here), and Working, Waiting
// and Blocked count those of them whose newest status (in the last bdFresh)
// says so; DoneDay the done statuses of the last day; LastHour and Day the
// messages of the last hour and day, and LiveConvos the conversations the
// last hour's were in.
type bdGlance struct {
	// Live is every live agent, whether or not it posts here: the figure the
	// sidebar's Agents row shows, so the head counts the ones that posted a
	// status out of it.
	Live     int `json:"live"`
	Working  int `json:"working"`
	Waiting  int `json:"waiting"`
	Blocked  int `json:"blocked"`
	DoneDay  int `json:"done_day"`
	LastHour int `json:"last_hour"`
	Day      int `json:"day"`
	// DayMore says the day held more messages than the glance read.
	DayMore    bool      `json:"day_more,omitempty"`
	LiveConvos int       `json:"live_conversations"`
	LastAt     time.Time `json:"last_at,omitzero"`
	Agents     []bdAgent `json:"agents"`
	AgentsMore int       `json:"agents_more,omitempty"`
	// Newest is the newest message's seq: the "new since your last look"
	// mark the page keeps in this browser (board.js).
	Newest int64 `json:"newest,omitempty"`
	// Story is the glance in a sentence or three, its figures in bold.
	Story []bdBit `json:"-"`
}

// bdBit is a piece of the glance's sentences: bold figures, plain words.
type bdBit struct{ Strong, Text string }

// bdStory says the glance in words: how busy the board is, and what the
// agents say they are doing.
func bdStory(g bdGlance, now time.Time) []bdBit {
	if g.LastAt.IsZero() {
		return []bdBit{{Text: "No agent has posted yet. Agents post here with board_post, and you read along."}}
	}
	var out []bdBit
	switch {
	case g.LastHour > 0:
		out = append(out, bdBit{Strong: plural(g.LastHour, "message", "messages")},
			bdBit{Text: " in the last hour, across " + plural(max(g.LiveConvos, 1), "conversation", "conversations") + ". "})
	case g.Day > 0:
		out = append(out, bdBit{Text: "Quiet this hour, with "}, bdBit{Strong: plural(g.Day, "message", "messages")},
			bdBit{Text: " in the last day. "})
	default:
		out = append(out, bdBit{Text: "Quiet: the last message was " + agoAt(g.LastAt, now) + ". "})
	}
	// The first figure says of how many: "4 of 16 live agents working". The
	// sidebar counts every live agent, and most post no status here.
	var clauses [][]bdBit
	clause := func(n int, words string) {
		if n == 0 {
			return
		}
		figure := fmt.Sprint(n)
		if len(clauses) == 0 {
			figure = plural(n, "live agent", "live agents")
			if g.Live >= n {
				figure = fmt.Sprintf("%d of %s", n, plural(g.Live, "live agent", "live agents"))
			}
		}
		clauses = append(clauses, []bdBit{{Strong: figure}, {Text: words}})
	}
	clause(g.Working, " working")
	clause(g.Waiting, " waiting")
	clause(g.Blocked, " blocked or failed")
	if len(clauses) == 0 {
		out = append(out, bdBit{Text: "No live agent has said what it is doing in the last day. "})
	} else {
		for i, c := range clauses {
			switch {
			case i == 0:
			case i == len(clauses)-1:
				out = append(out, bdBit{Text: " and "})
			default:
				out = append(out, bdBit{Text: ", "})
			}
			out = append(out, c...)
		}
		out = append(out, bdBit{Text: ", by their last statuses."})
	}
	return out
}

// bdHandleRe is a Claude Code or Codex session name: the harness and the
// id's first eight hex digits are enough to tell it apart.
var bdHandleRe = regexp.MustCompile(`^(c[cx])/([0-9a-f]{8})`)

// bdFaceOf makes a session's face: its handle without the account prefix the
// name carries (the account is shown on its own), and two characters for
// the avatar.
func bdFaceOf(sess core.Session) bdFace {
	name := sessionLabel(sess)
	if sess.Account != "" {
		name = strings.TrimPrefix(name, sess.Account+":")
	}
	handle := name
	if m := bdHandleRe.FindStringSubmatch(name); m != nil {
		handle = m[1] + "/" + m[2]
	} else if utf8.RuneCountInString(handle) > 24 {
		handle = string([]rune(handle)[:23]) + "…"
	}
	return bdFace{ID: sess.ID, Handle: handle, Account: sess.Account, Initials: bdInitials(handle)}
}

// bdInitials is the avatar's text: the first two letters or digits after a
// harness prefix ("cc/083abd3a" is "08"), upper case.
func bdInitials(handle string) string {
	if _, rest, ok := strings.Cut(handle, "/"); ok && rest != "" {
		handle = rest
	}
	var b []rune
	for _, r := range handle {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b = append(b, unicode.ToUpper(r))
			if len(b) == 2 {
				break
			}
		}
	}
	if len(b) == 0 {
		return "?"
	}
	return string(b)
}

// bdIdentities gives every sender on the board one identity for the whole
// page (bdFace.Ident): the same color and pattern in every conversation and
// the rail. The agents that posted at or after activeFrom
// (a seq: the first message of the last bdActiveFor; 0 for none) are placed
// first, then the rest, each group in the order of its first post anywhere.
// Each takes the first identity no one placed before it wears, trying every
// color at one pattern before the next pattern, starting from its home color
// (a hash of its session id). So the first five agents differ in color and
// twenty never share an identity; past twenty, an agent shares the identity
// its hash picks. An agent placed later never moves one placed before it, so
// an active agent keeps its identity until an earlier one goes quiet for a
// week.
func bdIdentities(convos []store.BoardConvo, activeFrom int64) map[string]string {
	type sender struct {
		id          string
		first, last int64
	}
	byID := map[string]*sender{}
	for _, c := range convos {
		for _, s := range c.Senders {
			x, ok := byID[s.Session]
			if !ok {
				byID[s.Session] = &sender{id: s.Session, first: s.FirstSeq, last: s.LastSeq}
				continue
			}
			x.first, x.last = min(x.first, s.FirstSeq), max(x.last, s.LastSeq)
		}
	}
	list := make([]*sender, 0, len(byID))
	for _, s := range byID {
		list = append(list, s)
	}
	active := func(s *sender) bool { return activeFrom > 0 && s.last >= activeFrom }
	slices.SortFunc(list, func(a, b *sender) int {
		if x, y := active(a), active(b); x != y {
			if x {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.first, b.first), strings.Compare(a.id, b.id))
	})
	var worn [bdPatterns][bdHues]bool
	out := make(map[string]string, len(list))
	for _, s := range list {
		h := fnv.New32a()
		_, _ = h.Write([]byte(s.id))
		sum := h.Sum32()
		home := int(sum % bdHues)
		out[s.id] = bdIdent(home, int(sum/bdHues%bdPatterns))
	place:
		for p := range bdPatterns {
			for k := range bdHues {
				if hue := (home + k) % bdHues; !worn[p][hue] {
					worn[p][hue] = true
					out[s.id] = bdIdent(hue, p)
					break place
				}
			}
		}
	}
	return out
}

// bdIdent is an identity's classes: its color (hue, 0-based) and pattern p.
func bdIdent(hue, p int) string { return fmt.Sprintf("bd-i%d bd-k%d", hue+1, p) }

// bdConvoKey is a message's conversation key, as store.BoardConvo.Key spells
// it.
func bdConvoKey(r bdRow) string {
	if r.ToKind == string(store.BoardToChannel) {
		return "c:" + r.ToID
	}
	a, b := store.BoardDirectPair(r.FromID, r.ToID)
	return "d:" + a + "." + b
}

// bdOneLine is s on one line, at most n characters.
func bdOneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
	}
	return s
}

// bdWords turns a reason or state code into words.
var bdWords = map[string]string{
	"gate_open": "a gate waits on someone", "dependency": "a dependency", "conflict": "a conflict",
	"test_failure": "a test failure", "build_failure": "a build failure", "budget": "the budget",
	"rate_limited": "rate limited", "needs_review": "needs a review", "needs_decision": "needs a decision",
	"control_received": "a control message", "error": "an error", "owner_request": "your request",
	"warrant_expiring": "a warrant expiring", "maintenance": "maintenance", "other": "another reason",
}

// bdStates is each status state as an act: icon, tone and verb.
var bdStates = map[string]bdAct{
	"started":    {Icon: "play", Tone: "brand", Verb: "started"},
	"working":    {Icon: "loader", Tone: "flow", Verb: "is working on"},
	"waiting":    {Icon: "hourglass", Tone: "warn", Verb: "is waiting"},
	"blocked":    {Icon: "ban", Tone: "danger", Verb: "is blocked"},
	"paused":     {Icon: "pause", Tone: "quiet", Verb: "paused"},
	"wrapped_up": {Icon: "log-out", Tone: "quiet", Verb: "wrapped up"},
	"done":       {Icon: "circle-check", Tone: "ok", Verb: "finished"},
	"failed":     {Icon: "circle-x", Tone: "danger", Verb: "failed"},
	"idle":       {Icon: "moon", Tone: "quiet", Verb: "is idle"},
	"ack":        {Icon: "check", Tone: "quiet", Verb: "acknowledged"},
}

// bdVerbs is each control verb as an act; {to} is the addressee.
var bdVerbs = map[string]bdAct{
	"pause":            {Icon: "pause", Tone: "warn", Verb: "asked {to} to pause"},
	"resume":           {Icon: "play", Tone: "brand", Verb: "asked {to} to resume"},
	"wrap_up":          {Icon: "log-out", Tone: "warn", Verb: "asked {to} to wrap up"},
	"reread_task":      {Icon: "refresh-cw", Tone: "flow", Verb: "asked {to} to reread"},
	"warrant_expiring": {Icon: "timer", Tone: "warn", Verb: "warned {to} that a warrant expires"},
	"pool_switch":      {Icon: "repeat", Tone: "flow", Verb: "moved {to} to pool"},
}

// bdFieldMap is a typed message's fields by name.
func bdFieldMap(fields []bdField) map[string]string {
	out := make(map[string]string, len(fields))
	for _, f := range fields {
		out[f.Key] = f.Value
	}
	return out
}

// bdActOf puts a typed message in words. tasks resolves a task id to its
// title; to is the addressee's handle (a channel's name with its #).
func bdActOf(r bdRow, tasks map[string]core.Task, to string) *bdAct {
	f := bdFieldMap(r.Fields)
	var a bdAct
	switch r.Type {
	case string(store.BoardStatus):
		a = bdStates[f["state"]]
		if a.Verb == "" {
			a = bdAct{Icon: "flag", Tone: "quiet", Verb: "said " + bdOneLine(f["state"], 24)}
		}
		if f["reason"] != "" && f["reason"] != "none" {
			a.Reason = bdReason(f["reason"])
		}
	case string(store.BoardControl):
		a = bdVerbs[f["verb"]]
		if a.Verb == "" {
			a = bdAct{Icon: "sliders", Tone: "quiet", Verb: "sent {to} " + bdOneLine(f["verb"], 24)}
		}
		a.To = to
		if f["reason"] != "" {
			a.Reason = bdReason(f["reason"])
		}
		switch f["verb"] {
		case "pause":
			if f["until"] != "" {
				a.Extra = "until " + bdWhen(f["until"])
			}
		case "wrap_up":
			a.Extra = "by " + bdWhen(f["by"])
		case "reread_task":
			if f["revision"] != "" {
				a.Extra = "revision " + f["revision"]
			}
		case "warrant_expiring":
			a.Target, a.TargetHref = shortID(f["warrant"]), "/console/warrants/"+f["warrant"]
			a.Extra = "at " + bdWhen(f["expires_at"])
		case "pool_switch":
			a.Target = f["pool"]
			if f["from"] != "" {
				a.Extra = "from " + f["from"]
			}
		}
	default:
		return nil
	}
	if id := f["task"]; id != "" && a.Target == "" {
		a.Target, a.TargetHref = shortID(id), "/console/tasks/"+id
		if t, ok := tasks[id]; ok && t.Title != "" {
			a.Target = bdOneLine(t.Title, 80)
		}
	}
	return &a
}

// bdReason is a reason code in words.
func bdReason(code string) string {
	if w, ok := bdWords[code]; ok {
		return w
	}
	return strings.ReplaceAll(code, "_", " ")
}

// bdWhen is a typed message's time as the page says it: "Dec 11 14:00 UTC".
func bdWhen(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.UTC().Format("Jan 2 15:04 MST")
}

// bdDayLabel names the day of t at now, in the daemon's local time.
func bdDayLabel(t, now time.Time) string {
	today := dyMidnight(now)
	day := dyMidnight(t)
	switch {
	case !day.Before(today):
		return "Today"
	case day.Equal(today.AddDate(0, 0, -1)):
		return "Yesterday"
	case day.Year() == today.Year():
		return day.Format("Monday, January 2")
	}
	return day.Format("Monday, January 2, 2006")
}

// bdIDRe is a ULID, as a text message names a task or a note.
var bdIDRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// bdConvoSet is the board's conversations, keyed, with every sender's
// identity (idents) and each sender's newest status's seq (newest, which the
// glance fills: what tells an ask whose agent has moved on).
type bdConvoSet struct {
	list   []bdConvo
	byKey  map[string]int
	idents map[string]string
	newest map[string]int64
}

func (cs bdConvoSet) get(key string) (*bdConvo, bool) {
	i, ok := cs.byKey[key]
	if !ok {
		return nil, false
	}
	return &cs.list[i], true
}

// ident is a sender's identity on the page; the neutral for one the board's
// conversations do not name.
func (cs bdConvoSet) ident(session string) string {
	if id, ok := cs.idents[session]; ok {
		return id
	}
	return "bd-ix bd-k0"
}

// face is a session's face, wearing its identity.
func (cs bdConvoSet) face(names *bdNames, session string) bdFace {
	f := bdFaceOf(names.session(session))
	f.Ident = cs.ident(session)
	return f
}

// bdConversations reads the rail: every conversation, the channels that hold
// no message yet included, with its senders' faces and the last
// thing said.
func (s *Service) bdConversations(ctx context.Context, db *sql.DB, names *bdNames, d *bdPageData, tasks map[string]core.Task, now time.Time) (bdConvoSet, error) {
	convos, err := store.BoardConversations(ctx, db)
	if err != nil {
		return bdConvoSet{}, err
	}
	activeFrom, err := store.BoardSeqSince(ctx, db, now.Add(-bdActiveFor))
	if err != nil {
		return bdConvoSet{}, err
	}
	seqs := make([]int64, 0, len(convos))
	for _, c := range convos {
		seqs = append(seqs, c.LastSeq)
	}
	lasts, err := store.BoardMessagesBySeq(ctx, db, seqs)
	if err != nil {
		return bdConvoSet{}, err
	}
	// The last message of a conversation off this page names its task too.
	lastRows := make([]bdRow, 0, len(lasts))
	for _, m := range lasts {
		lastRows = append(lastRows, names.row(m))
	}
	more, err := bdTasksOf(ctx, db, lastRows)
	if err != nil {
		return bdConvoSet{}, err
	}
	for id, t := range more {
		tasks[id] = t
	}
	chans := map[string]bdChannel{}
	for _, ch := range d.Channels {
		chans[ch.ID] = ch
	}
	set := bdConvoSet{byKey: map[string]int{}, idents: bdIdentities(convos, activeFrom), newest: map[string]int64{}}
	for _, c := range convos {
		cv := bdConvo{Key: c.Key(), Messages: c.Messages, LastAt: c.LastAt, People: []bdFace{},
			Live: now.Sub(c.LastAt) < time.Hour}
		for _, snd := range c.Senders {
			face := set.face(names, snd.Session)
			face.Posts = snd.Posts
			cv.People = append(cv.People, face)
		}
		if c.Channel != "" {
			ch := chans[c.Channel]
			cv.Kind, cv.Channel, cv.Title = "channel", c.Channel, ch.Name
			if cv.Title == "" {
				cv.Title = names.channel(c.Channel).Name
			}
			cv.Home, cv.Closed, cv.Members = ch.Home, ch.Closed, len(ch.Members)
			cv.Href = bdFilter{Channel: c.Channel}.query(0)
		} else {
			cv.Kind = "direct"
			// The pair reads in the order they first spoke.
			pair := []string{c.A, c.B}
			if len(c.Senders) > 0 && c.Senders[0].Session == c.B {
				pair[0], pair[1] = c.B, c.A
			}
			for _, id := range pair {
				cv.Pair = append(cv.Pair, set.face(names, id))
			}
			cv.Title = cv.Pair[0].Handle + " and " + cv.Pair[1].Handle
			cv.Href = bdFilter{DM: c.A + "." + c.B}.query(0)
		}
		if m, ok := lasts[c.LastSeq]; ok {
			row := names.row(m)
			face := set.face(names, m.Sender.Session)
			cv.LastBy = &face
			if row.Type == string(store.BoardText) {
				cv.Last = bdOneLine(row.Text, bdSnippet)
			} else if act := bdActOf(row, tasks, bdAddressee(row)); act != nil {
				cv.Last = bdOneLine(act.Plain(), bdSnippet)
			}
		}
		set.byKey[cv.Key] = len(set.list)
		set.list = append(set.list, cv)
	}
	// A channel no one has posted in yet is a conversation too, quiet, at the
	// end.
	for _, ch := range d.Channels {
		key := "c:" + ch.ID
		if _, ok := set.byKey[key]; ok {
			continue
		}
		set.byKey[key] = len(set.list)
		set.list = append(set.list, bdConvo{Key: key, Kind: "channel", Channel: ch.ID, Title: ch.Name, Home: ch.Home,
			Closed: ch.Closed, Members: len(ch.Members), Href: ch.Href, People: []bdFace{}})
	}
	return set, nil
}

// bdAddressee names a message's recipient as an act says it: a channel's
// #name, or a session's handle.
func bdAddressee(r bdRow) string {
	if r.ToKind == string(store.BoardToChannel) {
		return "#" + r.To
	}
	return bdFaceOf(core.Session{ID: r.ToID, Name: r.To}).Handle
}

// bdTasksOf reads the titles of every task the rows name: a typed message's
// task, and the refs and ids that are tasks.
func bdTasksOf(ctx context.Context, db *sql.DB, rows ...[]bdRow) (map[string]core.Task, error) {
	var ids []string
	for _, list := range rows {
		for _, r := range list {
			for _, f := range r.Fields {
				switch f.Key {
				case "task":
					ids = append(ids, f.Value)
				case "ids":
					for _, id := range strings.Split(f.Value, ", ") {
						if bdIDRe.MatchString(id) {
							ids = append(ids, id)
						}
					}
				}
			}
			ids = append(ids, r.Refs...)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 {
		return map[string]core.Task{}, nil
	}
	return store.TasksByIDs(ctx, db, ids)
}

// bdRefsOf resolves a row's refs (and a status's ids): a task by its title,
// a note or a memory by its name, a message on the board by who sent it.
func (s *Service) bdRefsOf(ctx context.Context, db *sql.DB, r bdRow, tasks map[string]core.Task, onPage map[string]bool) []bdRef {
	ids := slices.Clone(r.Refs)
	for _, f := range r.Fields {
		if f.Key == "ids" {
			for _, id := range strings.Split(f.Value, ", ") {
				if bdIDRe.MatchString(id) {
					ids = append(ids, id)
				}
			}
		}
	}
	task := bdFieldMap(r.Fields)["task"]
	var out []bdRef
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || id == task {
			continue
		}
		seen[id] = true
		if t, ok := tasks[id]; ok {
			out = append(out, bdRef{ID: id, Kind: "task", Label: bdOneLine(t.Title, 60), Href: "/console/tasks/" + id})
			continue
		}
		if onPage[id] {
			out = append(out, bdRef{ID: id, Kind: "message", Label: "a message above", Href: "#board-" + id})
			continue
		}
		if n, found, err := store.NoteByID(ctx, db, id); err == nil && found {
			out = append(out, bdRef{ID: id, Kind: "note", Label: bdOneLine(cmpOr(n.Title, n.Slug), 60), Href: "/console/notes/" + id})
			continue
		}
		if m, found, err := store.MemoryByID(ctx, db, id); err == nil && found {
			out = append(out, bdRef{ID: id, Kind: "memory", Label: m.Name, Href: "/console/memories/" + id})
			continue
		}
		out = append(out, bdRef{ID: id, Kind: "id", Label: shortID(id)})
	}
	return out
}

// cmpOr is the first non-empty string.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// bdChatOf draws the selected conversation, or every message: the page's
// rows, oldest first, each as a bubble or an action, with day dividers and
// runs of one sender under one name.
func (s *Service) bdChatOf(ctx context.Context, db *sql.DB, names *bdNames, d *bdPageData, set bdConvoSet, tasks map[string]core.Task, now time.Time) (bdChat, error) {
	chat := bdChat{Kind: "all", Title: "Every conversation", Sub: "Every message on the board, oldest at the top."}
	switch {
	case d.Filter.Channel != "" && d.Filter.Channel != store.BoardDirectFilter:
		if c, ok := set.get("c:" + d.Filter.Channel); ok {
			c.Selected = true
			chat.Kind, chat.Convo, chat.Title = "channel", c, c.Title
		}
	case d.Filter.DM != "":
		if c, ok := set.get("d:" + d.Filter.DM); ok {
			c.Selected = true
			chat.Kind, chat.Convo, chat.Title = "direct", c, c.Title
		}
	case d.Filter.Channel == store.BoardDirectFilter:
		chat.Title, chat.Sub = "Direct messages", "Every message to one session, oldest at the top."
	}
	if d.Filter.Before > 0 {
		f := d.Filter
		f.Before = 0
		chat.Newest = f.query(0)
	}
	onPage := make(map[string]bool, len(d.Messages))
	for _, r := range d.Messages {
		onPage[r.ID] = true
	}
	// Replies to messages off this page: their sender and words.
	var away []string
	for _, r := range d.Messages {
		if r.ReplyTo != "" && !onPage[r.ReplyTo] {
			away = append(away, r.ReplyTo)
		}
	}
	earlier, err := store.BoardMessagesByID(ctx, db, away)
	if err != nil {
		return bdChat{}, err
	}
	byID := make(map[string]bdRow, len(d.Messages))
	for _, r := range d.Messages {
		byID[r.ID] = r
	}
	var prev *bdItem
	lastDay := ""
	for i := len(d.Messages) - 1; i >= 0; i-- {
		r := d.Messages[i]
		key := bdConvoKey(r)
		it := bdItem{Row: r, Say: r.Type == string(store.BoardText), Face: set.face(names, r.FromID)}
		if day := bdDayLabel(r.SentAt, now); day != lastDay {
			it.Day, lastDay = day, day
		}
		if !it.Say {
			if it.Act = bdActOf(r, tasks, bdAddressee(r)); it.Act != nil {
				it.Act.Ask = bdAskOf(r, tasks, set.newest[r.FromID])
			}
		}
		if chat.Kind == "all" || d.Filter.Channel == store.BoardDirectFilter {
			if c, ok := set.get(key); ok {
				it.WhereHref, it.WhereDirect = c.Href, c.Kind == "direct"
				it.Where = c.Title
				if c.Kind == "direct" {
					it.Where = "to " + bdAddressee(r)
				}
			}
		}
		it.Lead = prev == nil || it.Day != "" || prev.Row.FromID != r.FromID || !prev.Say || !it.Say ||
			r.SentAt.Sub(prev.Row.SentAt) > bdRun || prev.Where != it.Where
		if r.ReplyTo != "" {
			rep := &bdReply{ID: r.ReplyTo}
			if p, ok := byID[r.ReplyTo]; ok {
				face := set.face(names, p.FromID)
				rep.Who, rep.Here, rep.Ident = face.Handle, true, face.Ident
				rep.Text = bdReplyText(p, tasks)
			} else if m, ok := earlier[r.ReplyTo]; ok {
				p := names.row(m)
				face := set.face(names, p.FromID)
				rep.Who, rep.Ident = face.Handle, face.Ident
				rep.Text = bdReplyText(p, tasks)
			}
			it.Reply = rep
		}
		it.Refs = s.bdRefsOf(ctx, db, r, tasks, onPage)
		chat.Items = append(chat.Items, it)
		prev = &chat.Items[len(chat.Items)-1]
	}
	if c := chat.Convo; c != nil {
		switch c.Kind {
		case "channel":
			chat.Sub = fmt.Sprintf("Homed in %s · %s · %s", c.Home, plural(c.Members, "member", "members"),
				plural(c.Messages, "message", "messages"))
			if c.Members == 1 {
				chat.Sub = fmt.Sprintf("Homed in %s · 1 member · %s", c.Home, plural(c.Messages, "message", "messages"))
			}
		case "direct":
			chat.Sub = "Direct messages between two sessions · " + plural(c.Messages, "message", "messages")
		}
	}
	return chat, nil
}

// bdReplyText is the line a reply quotes from the message it answers.
func bdReplyText(r bdRow, tasks map[string]core.Task) string {
	if r.Type == string(store.BoardText) {
		return bdOneLine(r.Text, 120)
	}
	if a := bdActOf(r, tasks, bdAddressee(r)); a != nil {
		return bdOneLine(a.Plain(), 120)
	}
	return ""
}

// bdGlanceOf reads the top of the page: each live agent's newest status, the
// last day's activity, and, into set.newest, the seq of every sender's newest
// status.
func (s *Service) bdGlanceOf(ctx context.Context, db *sql.DB, names *bdNames, d *bdPageData, set bdConvoSet, tasks map[string]core.Task, now time.Time) (bdGlance, error) {
	g := bdGlance{Agents: []bdAgent{}}
	latest, err := store.BoardLatestStatuses(ctx, db, bdStatusScan)
	if err != nil {
		return bdGlance{}, err
	}
	sessions, err := store.LiveSessions(ctx, db, now, s.idleTTL())
	if err != nil {
		return bdGlance{}, err
	}
	live := make(map[string]core.Session, len(sessions))
	for _, sess := range sessions {
		live[sess.ID] = sess
	}
	g.Live = len(sessions)
	var rows []bdRow
	for _, m := range latest {
		set.newest[m.Sender.Session] = m.Seq
		if _, ok := live[m.Sender.Session]; ok {
			rows = append(rows, names.row(m))
		}
	}
	more, err := bdTasksOf(ctx, db, rows)
	if err != nil {
		return bdGlance{}, err
	}
	for id, t := range more {
		tasks[id] = t
	}
	g.AgentsMore = max(len(rows)-bdRosterShown, 0)
	for i, r := range rows {
		state := bdFieldMap(r.Fields)["state"]
		fresh := now.Sub(r.SentAt) < bdFresh
		if fresh {
			switch state {
			case "started", "working":
				g.Working++
			case "waiting", "paused":
				g.Waiting++
			case "blocked", "failed":
				g.Blocked++
			}
		}
		if i >= len(rows)-g.AgentsMore {
			continue
		}
		a := bdAgent{Face: set.face(names, r.FromID), State: state, At: r.SentAt, Fresh: fresh}
		if act := bdActOf(r, tasks, bdAddressee(r)); act != nil {
			a.Act = *act
			a.Act.Ask = bdAskOf(r, tasks, r.Seq)
		}
		if c, ok := set.get(bdConvoKey(r)); ok {
			a.Where, a.Href = c.Title, c.Href
		}
		g.Agents = append(g.Agents, a)
	}
	day, dayMore, err := store.BoardSince(ctx, db, now.Add(-24*time.Hour), bdDayScan)
	if err != nil {
		return bdGlance{}, err
	}
	g.Day, g.DayMore = len(day), dayMore
	busy := map[string]bool{}
	for _, m := range day {
		r := names.row(m)
		if now.Sub(m.CreatedAt) < time.Hour {
			g.LastHour++
			busy[bdConvoKey(r)] = true
		}
		if r.Type == string(store.BoardStatus) && bdFieldMap(r.Fields)["state"] == "done" {
			g.DoneDay++
		}
	}
	g.LiveConvos = len(busy)
	if len(set.list) > 0 {
		g.LastAt = set.list[0].LastAt
	}
	newest, _, err := store.ListBoardMessages(ctx, db, store.BoardListQuery{Limit: 1})
	if err != nil {
		return bdGlance{}, err
	}
	if len(newest) > 0 {
		g.Newest = newest[0].Seq
	}
	g.Story = bdStory(g, now)
	return g, nil
}
