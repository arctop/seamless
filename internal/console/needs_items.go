package console

// The needs model on the console (plan:console-next I1). internal/needs is
// the one model of what waits on the owner, and it names things and
// decisions, never an address. This file is where the console reads it
// (needsModel, through the request's handle), maps an item to its screen
// (needScreen) and a decision to the route that settles it (needPost), draws
// the kinds that had no card as cards, and answers the list and one item as
// JSON (GET /console/needs, GET /console/needs/{id}).

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

// The kinds the strip draws that are requests with a decision and are not
// counted: no sidebar badge counts them (the Board keeps none), so they are
// lines under To tend and never in the head.
const (
	needConversations = needs.Conversation
	needDevices       = needs.Device
)

// needsPath is where the list is read as JSON; one item is at
// needsPath + "/" + its id.
const needsPath = "/console/needs"

// needsReader is the model's reader for this request: the request's handle,
// so a locked project's work is absent from the reads themselves, and the
// proofs this daemon's routes take.
func (s *Service) needsReader(ctx context.Context, now time.Time) needs.Reader {
	return needs.Reader{
		DB: s.db(ctx), Now: now,
		Tier: needs.Tier{PeerAuth: s.passkeyRequired(), Advisory: s.advisory()},
		Failed: func(what string, err error) {
			s.logger.Warn("console: needs model: "+what, "error", err)
		},
	}
}

// needsSources says which queues the model reads for this request: the
// owner's queues the badges count (ownerQueues), board conversations while
// the message board is on and they can be decided (peer_auth), and device
// pairings while they wait for a passkey. reviews adds the two review items.
func (s *Service) needsSources(ctx context.Context, reviews bool) needs.Sources {
	feats := s.effectiveFeatures(ctx)
	src := needs.Sources{Sources: s.ownerQueues(feats), Mishaps: reviews && s.cfg.Events != nil, Gardener: reviews}
	if _, ok := s.conversations(); ok && features.Enabled(feats, features.MessageBoard) {
		src.Conversations = true
	}
	if s.cfg.Devices != nil && s.cfg.Devices.Approvals() != nil {
		src.Devices, src.InPlace = true, s.cfg.Devices.InPlace
	}
	return src
}

// needsModel reads the model for this request. The Overview leaves the
// reviews to its own lines (reviews false); the JSON list asks for them.
func (s *Service) needsModel(ctx context.Context, now time.Time, reviews bool) needs.Result {
	return s.needsReaderFor(ctx, now, reviews).List(ctx, s.needsSources(ctx, reviews))
}

// needsReaderFor is needsReader with what the review items' decisions take
// (the gardener's switch), read only where the reviews are asked for.
func (s *Service) needsReaderFor(ctx context.Context, now time.Time, reviews bool) needs.Reader {
	r := s.needsReader(ctx, now)
	if reviews {
		r.Tier.AgentsBarred = true
		if sw, err := s.readSwitches(ctx); err == nil {
			r.Tier.AgentsBarred = !sw.AgentsMayApply
		}
	}
	return r
}

// needsOutside is what the one-item read takes from this console's
// services: the access request as the daemon judges it now, a held write
// against the file it would replace, a plan's note as it is on disk.
func (s *Service) needsOutside() needs.Outside {
	out := needs.Outside{
		Access: func(ctx context.Context, id string) ([]needs.Fact, error) {
			f, err := s.core().Facts(ctx, id)
			if err != nil {
				return nil, err
			}
			return needAccessFacts(f), nil
		},
	}
	if s.cfg.Files != nil {
		out.HeldDiff = s.needHeldDiff
		out.Note = func(_ context.Context, n core.Note) (core.Note, error) {
			return s.cfg.Files.Store().ReadNote(n.FilePath)
		}
	}
	return out
}

// needAccessFacts is the daemon's account of an access request
// (approval.Facts) as detail facts: what the access page shows.
func needAccessFacts(f approval.Facts) []needs.Fact {
	val := func(name, value string) needs.Fact { return needs.Fact{Name: name, Value: value} }
	flag := func(name string, on bool) needs.Fact {
		if on {
			return val(name, "yes")
		}
		return needs.Fact{Name: name}
	}
	warnings := make([]string, 0, len(f.Warnings))
	for _, w := range f.Warnings {
		warnings = append(warnings, w.Code+": "+w.Text)
	}
	out := []needs.Fact{
		val("digest", f.Digest), val("short", f.Short), val("isolation", f.Isolation), val("access", f.Access),
		val("program", f.Program), val("agent", f.Agent), val("pid", strconv.Itoa(int(f.PID))),
		val("uid", strconv.FormatUint(uint64(f.UID), 10)), val("session", f.Session), val("cwd", f.CWD),
		val("from", f.From), val("read_write", f.ReadWrite), flag("locked", f.Locked),
		{Name: "access_choices", Values: f.AccessChoices}, {Name: "warnings", Values: warnings},
	}
	if c := f.Carry; c != nil {
		out = append(out, val("carry_home", c.Home), needs.Fact{Name: "carry_holds", Values: c.Holds},
			needs.Fact{Name: "carry_write_to", Values: c.WriteTo})
	}
	return out
}

// needHeldDiff is a held write against the file it would replace, as the
// held page's diff reads it (heldDiff): the same lines, the same folding and
// the same bound (heldDiffMaxRows), as text. A fold is "@@ N unchanged".
func (s *Service) needHeldDiff(_ context.Context, h store.HeldWrite) ([]string, bool, error) {
	if h.Op != store.HeldOpWrite || h.BaseHash == "" || h.Content == "" {
		return nil, false, nil
	}
	base := h.DetailValue("path")
	if from := h.DetailValue("from_path"); from != "" {
		base = from
	}
	current, err := s.cfg.Files.Store().ReadFile(base)
	if err != nil {
		return nil, false, nil // the file is gone: there is nothing to set it against
	}
	before, after := splitLines(heldText(current)), splitLines(heldText(h.Content))
	rows := lineDiff(before, after)
	if !diffChanged(rows) {
		return nil, false, nil
	}
	var out []string
	for _, d := range foldUnchanged(rows, diffContext) {
		if len(out) == heldDiffMaxRows {
			return out, true, nil
		}
		switch d.Op {
		case diffFold:
			out = append(out, "@@ "+strconv.Itoa(d.Folded)+" unchanged")
		case diffDel:
			out = append(out, "-"+before[d.Old])
		case diffAdd:
			out = append(out, "+"+after[d.New])
		default:
			out = append(out, " "+after[d.New])
		}
	}
	return out, false, nil
}

// needScreen is the screen that answers an item.
func needScreen(it needs.Item) string {
	id := url.PathEscape(it.Thing)
	switch it.Kind {
	case needs.Access:
		return "/console/access/" + id
	case needs.Held:
		return "/console/held/" + id
	case needs.Locks:
		return "/console/locks/" + id
	case needs.Gates, needs.Proposed, needs.Lapsed, needs.Unclaimed:
		return "/console/tasks/" + id
	case needs.Warrants:
		return warrantsPath + "/" + id
	case needs.Plans:
		return planHref(it.Project, it.Value("plan"))
	case needs.Conversation:
		return boardConversationsPath + id
	case needs.Device:
		return devicesScreen.Href
	case needs.Mishaps:
		return mishapsPath
	case needs.Proposals:
		return "/console/gardener"
	}
	return "/console/"
}

// needPost is the route one POST settles a decision on, "" for a decision
// that is a ceremony on the item's screen (a passkey) or is made thing by
// thing there (a review).
func needPost(it needs.Item, decision string) string {
	id := url.PathEscape(it.Thing)
	switch it.Kind + " " + decision {
	case needs.Access + " " + needs.Approve:
		return "/console/access/" + id + "/approve"
	case needs.Access + " " + needs.Deny:
		return "/console/access/" + id + "/deny"
	case needs.Held + " " + needs.Release:
		return "/console/held/" + id + "/release"
	case needs.Held + " " + needs.Discard:
		return "/console/held/" + id + "/discard"
	case needs.Locks + " " + needs.Approve:
		return "/console/locks/" + id + "/approve"
	case needs.Locks + " " + needs.Discard:
		return "/console/locks/" + id + "/discard"
	case needs.Gates + " " + needs.Clear:
		return "/console/tasks/" + id + "/gate/clear"
	case needs.Proposed + " " + needs.Approve:
		for _, d := range it.Decisions {
			if d.Name == decision && d.Proof == needs.ProofPasskey {
				return ""
			}
		}
		return approveAction
	case needs.Warrants + " " + needs.Decline:
		return warrantsPath + "/" + id + "/decline"
	case needs.Plans + " " + needs.Approve:
		return planApproveHref(it.Project, it.Value("plan"))
	case needs.Lapsed + " " + needs.Release, needs.Unclaimed + " " + needs.Release:
		return "/console/tasks/" + id + "/release"
	case needs.Conversation + " " + needs.Deny:
		return boardConversationsPath + id + "/deny"
	case needs.Device + " " + needs.Deny:
		return "/console/devices/" + id + "/revoke"
	case needs.Mishaps + " " + needs.MarkReviewed:
		return "/console/mishaps/reviewed"
	}
	return ""
}

// needProposedCards is the Overview's card for the proposed tasks waiting
// for the owner's approval, while family fences are on: the Tasks badge
// counts the same rows (navCounts). Approving one is read first, so the card
// links to the one plan they sit in (its proposals panel), or else to the
// Tasks list's Waiting for your approval.
func needProposedCards(items []needs.Item) []attnCard {
	if len(items) == 0 {
		return nil
	}
	type planAt struct{ project, plan string }
	var (
		plansIn []planAt
		names   []string
	)
	for _, it := range items {
		pa := planAt{it.Project, it.Value("plan")}
		if !slices.Contains(plansIn, pa) {
			plansIn = append(plansIn, pa)
		}
		name := "a task outside a plan"
		if pa.plan != "" {
			name = "plan:" + pa.plan
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	card := attnCard{
		Kind: needStepApproval, Sev: "warn", Icon: "list-checks", Count: len(items), Blocking: true,
		Title: plural(len(items), "proposed task waits for your approval", "proposed tasks wait for your approval"),
		Sub:   "in " + approval.JoinAnd(names),
		Href:  "/console/tasks#" + taskGroupID(taskGroupProposed),
	}
	if len(plansIn) == 1 && plansIn[0].plan != "" {
		card.Href = planHref(plansIn[0].project, plansIn[0].plan) + "#proposals"
	}
	return []attnCard{card}
}

// needWarrantCards is the Overview's card for the n warrants waiting for the
// owner's signature, while the Warrants screen is offered: the sidebar's
// Warrants badge counts the same read through the same handle. Signing is a
// ceremony on a warrant's (or a batch's) own page, so the card links to the
// queue's waiting group and acts on nothing.
func needWarrantCards(n int) []attnCard {
	if n == 0 {
		return nil
	}
	return []attnCard{{
		Kind: needWarrantSignature, Sev: "warn", Icon: "shield-check", Count: n, Blocking: true,
		Title: plural(n, "warrant waits for your signature", "warrants wait for your signature"),
		Sub:   "an executor acts only once you sign · or decline it",
		Href:  warrantsPath + "#awaiting",
	}}
}

// needConversationCards is the board conversations requested across a fence:
// each is a request the owner opens or denies on its own page, with a
// passkey over the choices made. It is a line of its own and no count of
// board messages: the Board keeps no badge.
func needConversationCards(items []needs.Item) []attnCard {
	if len(items) == 0 {
		return nil
	}
	card := attnCard{
		Kind: needConversations, Sev: "warn", Icon: "message-square", Count: len(items),
		Title: plural(len(items), "board conversation requested", "board conversations requested"),
		Sub:   "an agent asks to talk across a fence · open or deny each on its page",
		Href:  "/console/board",
	}
	if len(items) == 1 {
		card.ID, card.Href = items[0].Thing, needScreen(items[0])
		card.Sub = "into " + cmp.Or(items[0].Project, "the global scope") + " · asked " + agoPhrase(items[0].Since) + " · open or deny it on its page"
	}
	return []attnCard{card}
}

// needDeviceCards is the device pairings waiting for the owner's passkey: a
// pairing inside its window, or a relay approved in place.
func needDeviceCards(items []needs.Item) []attnCard {
	if len(items) == 0 {
		return nil
	}
	var names []string
	for _, it := range items {
		names = append(names, it.Title)
	}
	return []attnCard{{
		Kind: needDevices, Sev: "warn", Icon: devicesScreen.Icon, Count: len(items),
		Title: plural(len(items), "device waits for your approval", "devices wait for your approval"),
		Sub:   approval.JoinAnd(names) + " · approve with your passkey, or deny, on Devices",
		Href:  devicesScreen.Href,
	}}
}

// needItemJSON is an item as this console answers it: the model's item, the
// screen that answers it here, and for each decision one POST settles, its
// route.
type needItemJSON struct {
	needs.Item
	Screen string            `json:"screen"`
	Posts  map[string]string `json:"posts,omitempty"`
}

// needsListJSON is the list route's answer: the items, and how many of them
// block, which is the number the sidebar's queues add up to.
type needsListJSON struct {
	Count int            `json:"count"`
	Items []needItemJSON `json:"items"`
}

func needItemOf(it needs.Item) needItemJSON {
	out := needItemJSON{Item: it, Screen: needScreen(it)}
	for _, d := range it.Decisions {
		if post := needPost(it, d.Name); post != "" {
			if out.Posts == nil {
				out.Posts = map[string]string{}
			}
			out.Posts[d.Name] = post
		}
	}
	return out
}

// needsFromOwner reports whether the request may read what only the owner's
// hands read: not a process an agent started, and not a paired device. It
// writes nothing (refusedFromAgent's rule, as a question).
func needsFromOwner(r *http.Request) bool {
	if _, device := devices.CredentialOf(r.Context()); device {
		return relayOwnerHands(r)
	}
	return !access.FromAgent(r.Context())
}

// needsItems is the model's items as this request may read them: every
// Warrants route refuses an agent's process and a paired device, reads
// included (warrantRoute), so for such a request the warrants are absent
// from the list, not blanked.
func (s *Service) needsItems(r *http.Request) []needs.Item {
	items := s.needsModel(r.Context(), time.Now().UTC(), true).Items
	if needsFromOwner(r) {
		return items
	}
	return slices.DeleteFunc(items, func(it needs.Item) bool { return it.Kind == needs.Warrants })
}

// needsList is GET /console/needs: everything that waits on the owner, as
// items, in JSON. A browser that asks for a page is sent to the Overview's
// strip, which draws the same model.
func (s *Service) needsList(w http.ResponseWriter, r *http.Request) {
	if !wantsJSON(r) {
		http.Redirect(w, r, "/console/#"+needsAnchor, http.StatusSeeOther)
		return
	}
	out := needsListJSON{Items: []needItemJSON{}}
	for _, it := range s.needsItems(r) {
		if it.Blocks {
			out.Count++
		}
		out.Items = append(out.Items, needItemOf(it))
	}
	writeJSON(w, http.StatusOK, out)
}

// needsOne is GET /console/needs/{id}: one item, in JSON; a 404 for an id
// that names nothing waiting, or nothing this request may read. A browser
// that asks for a page is sent to the item's screen.
//
// The item is the list's, with the list's hash, and its detail
// (needs.Reader.One): what is read for one item alone.
func (s *Service) needsOne(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	reader := s.needsReaderFor(ctx, time.Now().UTC(), true)
	reader.Outside = s.needsOutside()
	it, ok := reader.One(ctx, s.needsSources(ctx, true), r.PathValue("id"))
	if !ok || (it.Kind == needs.Warrants && !needsFromOwner(r)) {
		s.notFound(w, r, "nothing waits on you under that id")
		return
	}
	if !wantsJSON(r) {
		http.Redirect(w, r, needScreen(it), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, needItemOf(it))
}
