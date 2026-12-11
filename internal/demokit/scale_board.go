package demokit

// The scale layer's message board: the two weeks of board traffic before the
// review layer's own conversations, at the owner's volume (about 600 messages
// at volume 100). The busiest active projects each have a channel their
// sessions talk in -- each session joins as it starts, says what it took, asks
// and answers, sends a status as its work moves, and leaves as it ends -- and
// sessions working at the same time in two projects write to each other
// directly. A few statuses asked for the owner; the owner read the inbox past
// them, so the inbox counts only the review layer's. Every message predates
// the review layer's oldest, which goes in after this one, so the board's
// order of posting is its order in time. It draws from an RNG of its own.

import (
	"cmp"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/arctop/seamless/internal/board"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// scaleBoardSeed seeds the board's RNG.
const scaleBoardSeed = scaleSeed + 73

const (
	// scaleBoardPerVolume is how many messages the layer posts per point of
	// volume, at most.
	scaleBoardPerVolume = 6
	// scaleBoardChannels is how many projects get a channel.
	scaleBoardChannels = 8
	// scaleBoardFrom and scaleBoardUntil bound the layer's messages, back
	// from the anchor: the review layer's conversations come after.
	scaleBoardFrom  = 14 * 24 * time.Hour
	scaleBoardUntil = 30 * time.Hour
)

// ScaleBoard counts what the layer's board step wrote.
type ScaleBoard struct {
	Channels, Pairs, Messages, Senders, Asks int
}

// The words the layer's agents say. {a} and {b} are things of the project,
// {n} a number, {task} the title of the task a session took.
var (
	scaleBoardOpeners = []string{
		"Picking up {task}.", "Taking {task} next; shout if you are already on it.",
		"On {task} now. I'll keep the {a} untouched until it lands.",
		"Starting on {task}. The {a} is where the last session left it.",
	}
	scaleBoardSays = []string{
		"The {a} change is merged; the {b} still needs a look.",
		"Has anyone touched the {a} since yesterday? The {b} reads it on start.",
		"I'm holding off on the {a} until the {b} settles.",
		"Measured the {a}: {n} ms at p95, inside the budget.",
		"Heads up: the {a} test is flaky under load. I filed it instead of retrying.",
		"Which {b} should the {a} use, the old one or the new one?",
		"The {a} needs a restart after the {b} change. I'll do it at the end.",
		"Found the cause: the {b} caches the {a} for {n} minutes.",
		"Does the {a} still need the {b} flag, or can it go?",
		"Rebased on main; the {a} conflict was only in the generated file.",
	}
	scaleBoardReplies = []string{
		"The new one. The old {b} is going away.", "Not since yesterday, as far as I can see.",
		"Good catch: fixed.", "Agreed. I'll take the {b} next.", "It can go. Nothing reads it now.",
		"Yes, keep it until the {b} migration is done.", "Thanks, that explains the timeouts.",
	}
	scaleBoardClosers = []string{
		"Done with {task}. Notes are in the plan.", "{task} is in; the follow-up is filed.",
		"Wrapping up here: {task} is merged and verified.", "Stopping here. The {a} part of {task} is left for the next session.",
	}
	scaleBoardChannelWords = []string{"", "-rollout", "-review", "-sync", "-cleanup"}
	scaleBoardWaits        = []string{"dependency", "gate_open", "needs_review"}
	scaleBoardBlocks       = []string{"test_failure", "build_failure", "conflict"}
)

// scaleBoardOp is one thing that happens on the board, at its time: a join,
// a post, or a session's end.
type scaleBoardOp struct {
	at      time.Time
	join    string // a channel key the session joins
	end     bool
	sess    *core.Session
	project string
	post    *rBoardPost
	channel string // the post's channel key
	reply   int    // 1 + the index of the post this answers, 0 for none
	idx     int    // the post's index, for replies
}

// board writes the layer's channels, direct messages and the owner's read
// mark.
func (sc *scaleSeeder) board() error {
	rng := rand.New(rand.NewSource(scaleBoardSeed))
	from, until := sc.now.Add(-scaleBoardFrom), sc.now.Add(-scaleBoardUntil)
	type pSess struct {
		p    *scaleProject
		sess *core.Session
	}
	byProject := map[*scaleProject][]*core.Session{}
	var all []pSess
	for _, p := range sc.projects {
		if !p.active || p.spec.slug == "" || p.spec.confidential {
			continue
		}
		seen := map[string]bool{}
		for _, m := range p.moments {
			s := m.sess
			if s == nil || seen[s.ID] || s.CreatedAt.Before(from) || !s.UpdatedAt.Before(until) {
				continue
			}
			seen[s.ID] = true
			byProject[p] = append(byProject[p], s)
			all = append(all, pSess{p, s})
		}
	}
	busy := make([]*scaleProject, 0, len(byProject))
	for p, ss := range byProject {
		if len(ss) >= 3 {
			busy = append(busy, p)
		}
	}
	slices.SortFunc(busy, func(a, b *scaleProject) int {
		return cmp.Or(cmp.Compare(len(byProject[b]), len(byProject[a])), cmp.Compare(a.spec.slug, b.spec.slug))
	})
	busy = busy[:min(len(busy), scaleBoardChannels)]
	budget := scaleBoardPerVolume * sc.volume

	thing := func(p *scaleProject) string {
		if len(p.spec.things) > 0 && rng.Intn(4) > 0 {
			return p.spec.things[rng.Intn(len(p.spec.things))]
		}
		return scaleGeneric[rng.Intn(len(scaleGeneric))]
	}
	fill := func(p *scaleProject, tmpl, task string) string {
		a := thing(p)
		b := thing(p)
		for i := 0; b == a && i < 6; i++ {
			b = thing(p)
		}
		return strings.NewReplacer("{a}", a, "{b}", b, "{n}", fmt.Sprint(20+rng.Intn(380)), "{task}", task).Replace(tmpl)
	}
	taskOf := func(p *scaleProject) (id, title string) {
		if len(p.tasks) == 0 {
			return "", "the " + thing(p)
		}
		t := p.tasks[rng.Intn(len(p.tasks))].task
		return t.ID, `"` + t.Title + `"`
	}
	at := func(s *core.Session, frac float64) time.Time {
		span := s.UpdatedAt.Sub(s.CreatedAt) - 2*time.Minute
		return s.CreatedAt.Add(time.Minute + time.Duration(frac*float64(max(span, time.Minute))))
	}

	var ops []scaleBoardOp
	var posts []*rBoardPost
	add := func(o scaleBoardOp) {
		if o.post != nil {
			o.idx = len(posts) + 1
			posts = append(posts, o.post)
		}
		ops = append(ops, o)
	}
	status := func(state, reason, task string, asks bool) map[string]any {
		f := map[string]any{"state": state, "reason": reason}
		if task != "" {
			f["task"] = task
		}
		if asks {
			f["needs_owner"] = true
		}
		return f
	}
	homes := map[string]*scaleProject{}
	ended := map[string]bool{}

	// The channels: each session of a busy project in the window joins its
	// project's channel and works out loud.
	perSession := max(3, budget*4/5/max(1, sumLens(byProject, busy)))
	for _, p := range busy {
		key := p.spec.slug
		homes[key] = p
		var lastText int // the newest text post here, for replies
		var lastBy string
		for _, s := range byProject[p] {
			add(scaleBoardOp{at: s.CreatedAt.Add(30 * time.Second), join: key, sess: s, project: p.spec.slug})
			taskID, title := taskOf(p)
			n := 2 + rng.Intn(perSession)
			for i := range n {
				frac := float64(i) / float64(n)
				post := &rBoardPost{from: *s, at: at(s, frac)}
				o := scaleBoardOp{at: post.at, sess: s, project: p.spec.slug, post: post, channel: key}
				switch i {
				case 0:
					post.kind, post.fields = board.KindStatus, status("started", "none", taskID, false)
				case 1:
					post.text = fill(p, scaleBoardOpeners[rng.Intn(len(scaleBoardOpeners))], title)
					if taskID != "" {
						post.refs = []string{taskID}
					}
				case n - 1:
					switch r := rng.Intn(10); {
					case r < 6:
						post.kind, post.fields = board.KindStatus, status("done", "none", taskID, false)
					case r < 8:
						post.kind, post.fields = board.KindStatus, status("wrapped_up", "none", taskID, false)
					default:
						post.text = fill(p, scaleBoardClosers[rng.Intn(len(scaleBoardClosers))], title)
					}
				default:
					switch r := rng.Intn(100); {
					case r < 12:
						asks := rng.Intn(5) == 0
						reason := scaleBoardWaits[rng.Intn(len(scaleBoardWaits))]
						if asks {
							reason = "needs_decision"
						}
						post.kind, post.fields = board.KindStatus, status("waiting", reason, taskID, asks)
					case r < 20:
						post.kind, post.fields = board.KindStatus, status("blocked", scaleBoardBlocks[rng.Intn(len(scaleBoardBlocks))], taskID, false)
					case r < 30:
						post.kind, post.fields = board.KindStatus, status("working", "none", taskID, false)
					case r < 34 && taskID != "":
						post.kind, post.fields = board.KindControl, map[string]any{"verb": "reread_task", "task": taskID}
					case r < 55 && lastText > 0 && lastBy != s.ID:
						post.text = fill(p, scaleBoardReplies[rng.Intn(len(scaleBoardReplies))], title)
						o.reply = lastText
					default:
						post.text = fill(p, scaleBoardSays[rng.Intn(len(scaleBoardSays))], title)
					}
				}
				add(o)
				if post.kind == "" {
					lastText, lastBy = o.idx, s.ID
				}
			}
			add(scaleBoardOp{at: s.UpdatedAt, end: true, sess: s})
			ended[s.ID] = true
		}
	}

	// The direct pairs: two sessions of different projects at work at the
	// same time.
	slices.SortFunc(all, func(a, b pSess) int {
		return cmp.Or(a.sess.CreatedAt.Compare(b.sess.CreatedAt), cmp.Compare(a.sess.ID, b.sess.ID))
	})
	pairs := 0
	for i := 0; i+1 < len(all) && pairs < max(1, sc.volume/16); i++ {
		a, b := all[i], all[i+1]
		if a.p == b.p || !a.sess.UpdatedAt.After(b.sess.CreatedAt.Add(4*time.Minute)) || rng.Intn(3) > 0 {
			continue
		}
		end := a.sess.UpdatedAt
		if b.sess.UpdatedAt.Before(end) {
			end = b.sess.UpdatedAt
		}
		lo, hi := b.sess.CreatedAt.Add(time.Minute), end.Add(-time.Minute)
		if !hi.After(lo) {
			continue
		}
		pairs++
		step := hi.Sub(lo) / 4
		ask := &rBoardPost{from: *b.sess, to: *a.sess, at: lo, text: fill(b.p, scaleBoardSays[rng.Intn(len(scaleBoardSays))], "")}
		add(scaleBoardOp{at: ask.at, sess: b.sess, project: b.p.spec.slug, post: ask})
		askIdx := len(posts)
		answer := &rBoardPost{from: *a.sess, to: *b.sess, at: lo.Add(step), text: fill(a.p, scaleBoardReplies[rng.Intn(len(scaleBoardReplies))], "")}
		add(scaleBoardOp{at: answer.at, sess: a.sess, project: a.p.spec.slug, post: answer, reply: askIdx})
		if rng.Intn(2) == 0 {
			ack := &rBoardPost{from: *b.sess, to: *a.sess, at: lo.Add(2 * step), kind: board.KindStatus, fields: status("ack", "none", "", false)}
			add(scaleBoardOp{at: ack.at, sess: b.sess, project: b.p.spec.slug, post: ack})
		}
		for _, s := range []*core.Session{a.sess, b.sess} {
			if !ended[s.ID] {
				ended[s.ID] = true
				add(scaleBoardOp{at: s.UpdatedAt, end: true, sess: s})
			}
		}
	}

	// Everything in time order; a channel opens as its first member joins.
	slices.SortStableFunc(ops, func(a, b scaleBoardOp) int { return a.at.Compare(b.at) })
	chans := map[string]string{}
	members := map[string]int{}
	joined := map[string]string{} // session -> the channel key it joined
	posted := make([]store.BoardMessage, len(posts)+1)
	senders := map[string]bool{}
	var lastAsk int64
	for _, o := range ops {
		switch {
		case o.join != "":
			id, ok := chans[o.join]
			if !ok {
				ch, err := sc.boardChannel(rng, homes[o.join], o.sess, o.at)
				if err != nil {
					return err
				}
				chans[o.join], members[o.join], joined[o.sess.ID] = ch.ID, 1, o.join
				sc.fx.Board.Channels++
				continue
			}
			if _, err := store.JoinBoardChannel(sc.ctx, sc.s.db, id, o.sess.ID, store.BoardAddedSelf, o.at); err != nil {
				return fmt.Errorf("join: %w", err)
			}
			members[o.join]++
			joined[o.sess.ID] = o.join
		case o.end:
			if _, _, err := store.EndBoardSession(sc.ctx, sc.s.db, o.sess.ID, o.at); err != nil {
				return err
			}
			if key, ok := joined[o.sess.ID]; ok {
				members[key]--
				delete(joined, o.sess.ID)
			}
		default:
			if sc.fx.Board.Messages >= budget {
				continue
			}
			p := o.post
			id, err := boardID(rng, p.at)
			if err != nil {
				return err
			}
			msg := store.BoardMessage{ID: id, CreatedAt: p.at, Sender: store.BoardSender{Session: p.from.ID, Account: p.from.Account,
				Project: o.project}, Type: store.BoardText, Body: p.text, Refs: p.refs}
			recipients := 1
			if o.channel != "" {
				msg.ToKind, msg.ToChannel = store.BoardToChannel, chans[o.channel]
				recipients = max(0, members[o.channel]-1)
			} else {
				msg.ToKind, msg.ToSession = store.BoardToSession, p.to.ID
			}
			if p.kind != "" {
				typed, err := board.Parse(p.kind, p.fields)
				if err != nil {
					return fmt.Errorf("board: %w", err)
				}
				msg.Type, msg.Schema, msg.Body, msg.NeedsOwner = store.BoardMessageType(p.kind), typed.Schema, typed.Body, typed.NeedsOwner
			}
			if o.reply > 0 {
				msg.ReplyTo = posted[o.reply].ID
			}
			out, err := store.PostBoardMessage(sc.ctx, sc.s.db, msg)
			if err != nil {
				return fmt.Errorf("board: %w", err)
			}
			posted[o.idx] = out
			senders[out.Sender.Session] = true
			sc.fx.Board.Messages++
			if out.NeedsOwner {
				sc.fx.Board.Asks++
				lastAsk = out.Seq
			}
			if err := sc.event(out.CreatedAt, core.EventBoardPosted, out.Sender.Session, out.Sender.Project, out.ID,
				boardPostedPayload(out, recipients)); err != nil {
				return err
			}
		}
	}
	sc.fx.Board.Pairs, sc.fx.Board.Senders = pairs, len(senders)
	// The owner read the inbox the morning after its last ask.
	if lastAsk > 0 {
		if _, err := store.MarkBoardInboxRead(sc.ctx, sc.s.db, lastAsk, until); err != nil {
			return err
		}
	}
	return nil
}

// boardChannel opens p's channel, named for one of its things.
func (sc *scaleSeeder) boardChannel(rng *rand.Rand, p *scaleProject, by *core.Session, at time.Time) (store.BoardChannel, error) {
	name := p.spec.slug
	if len(p.spec.things) > 0 {
		name = core.Slugify(p.spec.things[rng.Intn(len(p.spec.things))]) + scaleBoardChannelWords[rng.Intn(len(scaleBoardChannelWords))]
	}
	if !store.ValidBoardChannelName(name) {
		name = "general"
	}
	id, err := boardID(rng, at)
	if err != nil {
		return store.BoardChannel{}, err
	}
	ch, err := store.OpenBoardChannel(sc.ctx, sc.s.db, store.BoardChannel{ID: id, Name: name, HomeProject: p.spec.slug,
		CreatedSession: by.ID, CreatedAccount: by.Account, CreatedAt: at})
	if err != nil {
		return store.BoardChannel{}, fmt.Errorf("channel %s: %w", name, err)
	}
	return ch, nil
}

// boardID mints a ULID at t from the board's own RNG.
func boardID(rng *rand.Rand, t time.Time) (string, error) {
	id, err := ulid.New(ulid.Timestamp(t.UTC()), rng)
	if err != nil {
		return "", fmt.Errorf("mint ulid: %w", err)
	}
	return id.String(), nil
}

// sumLens is how many sessions the projects have between them.
func sumLens(by map[*scaleProject][]*core.Session, ps []*scaleProject) int {
	n := 0
	for _, p := range ps {
		n += len(by[p])
	}
	return n
}
