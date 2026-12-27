package console

// The owner's decisions from a paired phone (plan:phone-app, step A7; design
// sections 5, 6 and 13; the phones feature, off by default).
//
// A phone decides nothing through a console route: it holds no credential
// there, and no console guard knows it. The owner API (internal/ownerapi)
// calls the five methods here, in a session of the phone (devices.PhoneOf)
// and with the context WithPhone returned, so every read is the phone's
// reach.
//
// Reading. PhoneItems is the model Home draws (needsModel), through the
// phone's handle. So an item of a locked project the phone has not opened
// appears as it does for a browser without an unlock: an access request, a
// lock declaration and a device pairing in full, the owner's own queues that
// no handle hides (internal/needs/reader.go), and anything else not at all:
// not listed, not counted, and a decision on it answers as one on nothing
// (approval.ErrPhoneGone). The count of blocking items is Home's for the
// same reach.
//
// Deciding is two calls and one signature. Nothing is stored between them.
//
//	begin   the pause; the session's count of begins; the row of the table
//	        (needs.PhoneRows: only a decision a phone signs); exactly the
//	        row's params, each in its form; how many items the row takes;
//	        every item read now and its hash compared; a locked project on
//	        a server that keeps phones out. Then what the kind binds,
//	        computed from the server's own state, and the ticket.
//	finish  the pause; the ticket's form and deadline; the items still wait
//	        and each hash is the item's now; the row and its params; what
//	        the kind binds, the challenge and the whole message built again
//	        from the server's state; the signature, with the key of this
//	        session's own phone (approval.VerifyPhone); the ticket's nonce,
//	        claimed once; the decision, applied by the body its console
//	        route runs (phone_apply.go); both events.
//
// What the checks answer: a decision that is not a phone's is
// approval.ErrPhoneRow; items or params that are not the row's
// approval.ErrPhoneParams; an item that no longer waits, or that the phone
// does not read, approval.ErrPhoneGone; one that is not what the phone
// showed a *approval.PhoneChangedError, before any proof is looked at and
// with nothing written; a ticket of another process, phone or ask, a used
// or expired one approval.ErrPhoneTicket; a signature that does not verify
// approval.ErrPhoneSignature, which counts towards the pause.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// The reasons access.phone_refused records for a decision, beside
// devices.RefusedSignature, RefusedTicket and RefusedLimit and the pause
// (phone_reach.go).
const (
	// phoneRefusedChanged is a decision on something that is not what the
	// phone showed.
	phoneRefusedChanged = "changed"
	// phoneRefusedRow is a decision a phone does not make, or one whose
	// items or params are not the row's.
	phoneRefusedRow = "row"
)

// phoneNoteMax bounds the owner's words on clearing a gate, in bytes.
const phoneNoteMax = 4 << 10

// PhoneItems lists what waits on the owner as the phone reads it: ctx is
// WithPhone's. Its order and its count of blocking items are Home's for the
// same reach, and the two reviews are among them, as in the console's list.
// A read that fails costs its kind, never the list.
func (s *Service) PhoneItems(ctx context.Context) ([]needs.Item, error) {
	items := homeOrder(s.needsModel(ctx, time.Now().UTC(), true).Items)
	if items == nil {
		items = []needs.Item{}
	}
	return items, nil
}

// PhoneItem is one item with its detail; approval.ErrPhoneGone when it no
// longer waits or the phone cannot see it.
func (s *Service) PhoneItem(ctx context.Context, id string) (needs.Item, error) {
	reader := s.needsReaderFor(ctx, time.Now().UTC(), true)
	reader.Outside = s.needsOutside()
	it, ok := reader.One(ctx, s.needsSources(ctx, true), id)
	if !ok {
		return needs.Item{}, approval.ErrPhoneGone
	}
	return it, nil
}

// PhoneFacts is approval.CanonicalFacts of the access request an item stands
// for (needs.Item.Thing): the bytes a phone draws the request from and binds
// the hash of. A request that does not wait any more is approval.ErrPhoneGone.
func (s *Service) PhoneFacts(ctx context.Context, requestID string) ([]byte, error) {
	_, f, err := s.phoneRequest(ctx, requestID)
	if err != nil {
		return nil, err
	}
	b, err := approval.CanonicalFacts(f)
	if err != nil {
		return nil, fmt.Errorf("console.PhoneFacts: %w", err)
	}
	return b, nil
}

// phoneRequest reads the access request id while it waits, with the daemon's
// facts of it as they stand now.
func (s *Service) phoneRequest(ctx context.Context, id string) (store.AccessApproval, approval.Facts, error) {
	if s.cfg.Approvals == nil && s.cfg.Grants == nil {
		return store.AccessApproval{}, approval.Facts{}, approval.ErrPhoneGone
	}
	a, err := s.core().Resolve(ctx, id)
	if err != nil || a.ID != id || a.Status != store.ApprovalPending || !time.Now().Before(a.ExpiresAt) {
		return store.AccessApproval{}, approval.Facts{}, approval.ErrPhoneGone
	}
	f, err := s.core().Facts(ctx, a.ID)
	if err != nil {
		return store.AccessApproval{}, approval.Facts{}, approval.ErrPhoneGone
	}
	return a, f, nil
}

// phoneDecision is one decision as the server reads it now: the ask, checked,
// with what its kind binds and what the reads behind that found.
type phoneDecision struct {
	phone devices.Phone
	// credential is the id of the phone's approver credential.
	credential string
	kind       string
	row        needs.PhoneRow
	ask        approval.PhoneAsk
	// items are the ask's items as they stand now, in its order.
	items []needs.Item
	bind  phonemsg.Values
	// proof is the rebuilt message and the phone's signature over it, once
	// that verified (PhoneDecide).
	proof *approval.PhoneProof

	// What binding read, for the apply: an access request and its facts, a
	// batch of proposed tasks, a device and whether it is approved in place,
	// a conversation's open hash.
	request  store.AccessApproval
	facts    approval.Facts
	batch    approvalBatch
	device   store.Device
	inPlace  bool
	openHash string
}

// key names the decision's row, as phoneApply has it.
func (d *phoneDecision) key() string { return d.kind + " " + d.ask.Decision }

// thing is the id of the one thing a decision on one item decides.
func (d *phoneDecision) thing() string { return d.items[0].Thing }

// param is the text param name, "" without it.
func (d *phoneDecision) param(name string) string {
	v, _ := d.ask.Params[name].(string)
	return v
}

// ids are the items' ids, in the ask's order.
func (d *phoneDecision) ids() []string {
	out := make([]string, 0, len(d.ask.Items))
	for _, it := range d.ask.Items {
		out = append(out, it.ID)
	}
	return out
}

// things are the ids of the things decided, in the ask's order.
func (d *phoneDecision) things() []string {
	out := make([]string, 0, len(d.items))
	for _, it := range d.items {
		out = append(out, it.Thing)
	}
	return out
}

// phoneTableRow is the row of the allowlist for a decision on kind, and
// whether any thing of the kind has a decision a phone signs under that name.
// It only ever refuses, before anything is read: the table names a kind, not
// the thing an item is, so it says "signs" for a device's pairing whatever
// the device. What admits a decision is the item's own row (phoneItemRow).
func phoneTableRow(kind, decision string) (needs.PhoneRow, bool) {
	for _, row := range needs.PhoneRows() {
		if row.Kind == kind && row.Decision == decision && row.Phone == needs.PhoneSigns {
			return row, true
		}
	}
	return needs.PhoneRow{}, false
}

// phoneItemRow is the row of decision on the item it, from the decisions the
// reader built for the thing the item is (a phone's own pairing offers none a
// phone signs, whatever its kind's row says), and whether a phone signs it.
func phoneItemRow(it needs.Item, decision string) (needs.PhoneRow, bool) {
	for _, offered := range it.Decisions {
		if offered.Name == decision && offered.Phone == needs.PhoneSigns {
			return needs.PhoneRow{Kind: it.Kind, Decision: decision, Phone: needs.PhoneSigns,
				Params: slices.Clone(offered.Params), Bind: slices.Clone(offered.Bind)}, true
		}
	}
	return needs.PhoneRow{}, false
}

// phoneHashForm reports whether h has a content hash's form: "sha256:" and 64
// lowercase hex digits. An empty hash has not, which matters: an item that
// could not be sealed has the hash "", and an empty hash from a phone would
// equal it.
func phoneHashForm(h string) bool {
	digest, ok := strings.CutPrefix(h, "sha256:")
	if !ok || len(digest) != 64 {
		return false
	}
	for _, c := range digest {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// phoneShape checks what an ask must be before anything is looked up: at
// least one item, each with an id of one kind and a hash in its form, and no
// more than the largest decision names. It answers the kind.
func phoneShape(ask approval.PhoneAsk) (string, error) {
	if len(ask.Items) == 0 || len(ask.Items) > needs.PhoneApprovalsMax || ask.Decision == "" {
		return "", approval.ErrPhoneParams
	}
	kind := ""
	for i, it := range ask.Items {
		k, thing, ok := strings.Cut(it.ID, ":")
		if !ok || k == "" || thing == "" || !phoneHashForm(it.Hash) {
			return "", approval.ErrPhoneParams
		}
		if i > 0 && k != kind {
			return "", approval.ErrPhoneParams
		}
		kind = k
	}
	return kind, nil
}

// phoneParams holds an ask to its row: exactly the row's params, each in its
// form, and as many items as the row takes, in order and none twice.
func phoneParams(row needs.PhoneRow, ask approval.PhoneAsk) error {
	if len(ask.Params) != len(row.Params) {
		return approval.ErrPhoneParams
	}
	for _, name := range row.Params {
		value, ok := ask.Params[name]
		if !ok {
			return approval.ErrPhoneParams
		}
		if name == needs.ParamEntries {
			entries, ok := value.([]string)
			if !ok || len(entries) == 0 || len(entries) > needs.PhoneEntriesMax {
				return approval.ErrPhoneParams
			}
			for i, e := range entries {
				if e == "" || !utf8.ValidString(e) || (i > 0 && entries[i-1] >= e) {
					return approval.ErrPhoneParams
				}
			}
			continue
		}
		text, ok := value.(string)
		if !ok || !utf8.ValidString(text) {
			return approval.ErrPhoneParams
		}
		switch name {
		case needs.ParamAccess, needs.ParamDuration, needs.ParamCounterpart:
			if text == "" || text != strings.TrimSpace(text) {
				return approval.ErrPhoneParams
			}
		case needs.ParamRelease:
			if text != approval.PhoneFlag(true) && text != approval.PhoneFlag(false) {
				return approval.ErrPhoneParams
			}
		case needs.ParamThrough:
			// One spelling of one instant, and never one that has not been.
			t, err := core.ParseTime(text)
			if err != nil || approval.PhoneTime(t) != text || t.After(time.Now()) {
				return approval.ErrPhoneParams
			}
		case needs.ParamNote:
			// One line, as the console's form stores it: what is signed is
			// what is stored.
			if len(text) > phoneNoteMax || text != strings.Join(strings.Fields(text), " ") {
				return approval.ErrPhoneParams
			}
		}
	}
	if row.Kind == needs.Proposed {
		for i := 1; i < len(ask.Items); i++ {
			if ask.Items[i-1].ID >= ask.Items[i].ID {
				return approval.ErrPhoneParams
			}
		}
		return nil
	}
	if len(ask.Items) != 1 {
		return approval.ErrPhoneParams
	}
	return nil
}

// phoneRead reads every item of the ask as it stands now, through the
// request's handle, in the ask's order. One that does not wait, or that the
// handle hides, is approval.ErrPhoneGone; hashes that are not the items' now
// are a *approval.PhoneChangedError naming each.
func (s *Service) phoneRead(ctx context.Context, ask approval.PhoneAsk) ([]needs.Item, error) {
	res := s.needsReaderFor(ctx, time.Now().UTC(), true).List(ctx, s.needsSources(ctx, true))
	waiting := make(map[string]needs.Item, len(res.Items))
	for _, it := range res.Items {
		waiting[it.ID] = it
	}
	items := make([]needs.Item, 0, len(ask.Items))
	var changed []string
	for _, asked := range ask.Items {
		it, ok := waiting[asked.ID]
		if !ok {
			return nil, approval.ErrPhoneGone
		}
		if it.Hash == "" || it.Hash != asked.Hash {
			changed = append(changed, it.ID)
		}
		items = append(items, it)
	}
	if len(changed) > 0 {
		return nil, &approval.PhoneChangedError{Items: changed}
	}
	return items, nil
}

// phoneKeptOut reports whether this server keeps paired phones away from its
// locked projects (approval.Config.PhonesKeptOut).
func (s *Service) phoneKeptOut() bool {
	a, ok := s.phoneApprovalsOf()
	return ok && a.PhoneUnlocksKeptOut()
}

// phoneAsked checks ask against the table and the server's state as p reads
// it now, and computes what its kind binds. A begin checks the row before it
// reads anything; a finish reads first, so a changed item answers before the
// row, the params or any proof is looked at.
func (s *Service) phoneAsked(ctx context.Context, p devices.Phone, ask approval.PhoneAsk, finish bool) (*phoneDecision, error) {
	if ask.Params == nil {
		ask.Params = phonemsg.Values{}
	}
	kind, err := phoneShape(ask)
	if err != nil {
		return nil, err
	}
	d := &phoneDecision{phone: p, kind: kind, ask: ask}
	if !finish {
		// Before anything is read: a decision the table has no signed row for,
		// or an ask that is not that row's. This refuses and admits nothing.
		row, ok := phoneTableRow(kind, ask.Decision)
		if !ok {
			return nil, approval.ErrPhoneRow
		}
		if err := phoneParams(row, ask); err != nil {
			return nil, err
		}
	}
	if d.items, err = s.phoneRead(ctx, ask); err != nil {
		return nil, err
	}
	// The row is the item's own: the decisions the reader built for the thing
	// it is, and every item of the ask has the same one.
	for i, it := range d.items {
		row, ok := phoneItemRow(it, ask.Decision)
		if !ok {
			return nil, approval.ErrPhoneRow
		}
		if i == 0 {
			d.row = row
		} else if !slices.Equal(row.Params, d.row.Params) || !slices.Equal(row.Bind, d.row.Bind) {
			return nil, approval.ErrPhoneRow
		}
	}
	if err := phoneParams(d.row, ask); err != nil {
		return nil, err
	}
	if s.phoneKeptOut() && s.cfg.Views != nil {
		locked := s.cfg.Views.Lockable()
		for _, it := range d.items {
			if it.Project != "" && slices.Contains(locked, it.Project) {
				return nil, approval.ErrPhoneKeptOut
			}
		}
	}
	if err := s.phoneBind(ctx, d); err != nil {
		return nil, err
	}
	// The bind has exactly the row's members: a row whose members nothing
	// here computes signs nothing.
	names := make([]string, 0, len(d.bind))
	for name := range d.bind {
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, slices.Sorted(slices.Values(d.row.Bind))) {
		return nil, fmt.Errorf("console: the bind of %s is not its row's: %w", d.key(), approval.ErrPhoneRow)
	}
	cred, err := store.PhoneApprover(ctx, s.writeDB(), p.DeviceID)
	if errors.Is(err, store.ErrApproverNotFound) {
		// A phone without a key signs nothing: the answer a signature by a
		// key that is not there would get.
		return nil, approval.ErrPhoneSignature
	}
	if err != nil {
		return nil, fmt.Errorf("console: read the phone's credential: %w", err)
	}
	d.credential = cred.ID
	return d, nil
}

// phoneBind computes what the decision's kind binds beside its items, from
// the server's own state, and holds the params to that state where they name
// a choice (an access the request offers, a duration, a session, an entry
// that still waits). What it reads it keeps for the apply.
func (s *Service) phoneBind(ctx context.Context, d *phoneDecision) error {
	d.bind = phonemsg.Values{}
	switch d.key() {
	case needs.Access + " " + needs.Approve:
		a, f, err := s.phoneRequest(ctx, d.thing())
		if err != nil {
			return err
		}
		if !phoneAccessKind(a.Kind) {
			return approval.ErrPhoneRow
		}
		// Always named, and one the facts offer: never the default by leaving
		// it out.
		if word := d.param(needs.ParamAccess); word == "" || (word != f.Access && !slices.Contains(f.AccessChoices, word)) {
			return approval.ErrPhoneParams
		}
		if _, err := s.core().LeaseLength(d.param(needs.ParamDuration)); err != nil {
			return approval.ErrPhoneParams
		}
		// A move into a project no lock covers is for good: the approve core
		// takes any duration there and applies none (Grants.ApproveMove). So a
		// phone signs the one word the console's page signs for it, and never
		// a length the server would not keep to.
		if a.Kind == store.AccessKindMove && !f.Locked && d.param(needs.ParamDuration) != approval.ForSession {
			return approval.ErrPhoneParams
		}
		canonical, err := approval.CanonicalFacts(f)
		if err != nil {
			// A request that has no canonical form is one no phone drew.
			return fmt.Errorf("%w: %w", approval.ErrPhoneRow, err)
		}
		d.request, d.facts = a, f
		d.bind[needs.BindChallenge], d.bind[needs.BindFacts] = phonemsg.Bytes(a.Challenge), phonemsg.Hash(canonical)
	case needs.Access + " " + needs.Deny:
		a, f, err := s.phoneRequest(ctx, d.thing())
		if err != nil {
			return err
		}
		if !phoneAccessKind(a.Kind) {
			return approval.ErrPhoneRow
		}
		d.request, d.facts = a, f
		d.bind[needs.BindChallenge] = phonemsg.Bytes(a.Challenge)
	case needs.Gates + " " + needs.Clear:
		if d.items[0].Mark == "" {
			return approval.ErrPhoneRow
		}
		d.bind[needs.BindMark] = d.items[0].Mark
	case needs.Proposed + " " + needs.Approve:
		b := approvalBatch{IDs: d.things(), Hashes: map[string]string{}}
		previews, err := store.PreviewTaskApprovals(ctx, s.db(ctx), b.IDs)
		if errors.Is(err, store.ErrTaskNotFound) {
			return approval.ErrPhoneGone
		}
		if err != nil {
			return err
		}
		for _, p := range previews {
			if !p.Task.Approval.Proposed() || p.Task.Status.Closed() {
				return approval.ErrPhoneGone
			}
			b.Hashes[p.Task.ID] = p.Hash
		}
		b.Previews = previews
		if b.BatchHash, err = store.TaskApprovalBatchHash(previews); err != nil {
			return err
		}
		d.batch = b
		d.bind[needs.BindBatch] = b.BatchHash
	case needs.Conversation + " " + needs.Open:
		conv, ok := s.conversations()
		if !ok {
			return approval.ErrPhoneGone
		}
		hash, err := conv.ConversationOpenHash(ctx, d.thing(), d.param(needs.ParamCounterpart), d.param(needs.ParamDuration),
			d.param(needs.ParamRelease) == approval.PhoneFlag(true))
		if err != nil {
			return phoneApplyError(err, d.ids())
		}
		d.openHash = hash
		d.bind[needs.BindOpen] = hash
	case needs.Device + " " + needs.Approve:
		if s.cfg.Devices == nil {
			return approval.ErrPhoneGone
		}
		dev, err := phoneDevice(ctx, s.db(ctx), d.thing())
		if err != nil {
			return err
		}
		d.device, d.inPlace = dev, s.cfg.Devices.InPlace(dev)
		for name, value := range approval.PhoneDeviceBind(dev, d.inPlace) {
			d.bind[name] = value
		}
	case needs.Device + " " + needs.Deny:
		if s.cfg.Devices == nil {
			return approval.ErrPhoneGone
		}
		dev, err := s.phoneDeniable(ctx, s.db(ctx), d.thing())
		if err != nil {
			return err
		}
		d.device = dev
	case needs.Mishaps + " " + needs.MarkReviewed:
		// Through a report the server holds, and past the stamp: a time later
		// than the newest report would mark reviewed what the owner never
		// saw, and one at or before the stamp marks nothing.
		through, err := core.ParseTime(d.param(needs.ParamThrough))
		if err != nil {
			return approval.ErrPhoneParams
		}
		db := s.db(ctx)
		newest, err := store.ListMishaps(ctx, db, store.MishapFilter{Limit: 1})
		if err != nil {
			return err
		}
		if len(newest) == 0 {
			return approval.ErrPhoneGone
		}
		_, stamp, _, err := s.unreviewedMishaps(ctx, db)
		if err != nil {
			return err
		}
		if through.After(newest[0].At) || !through.After(stamp) {
			return approval.ErrPhoneParams
		}
	case needs.Proposals + " " + needs.Apply, needs.Proposals + " " + needs.Dismiss:
		ids, _ := d.ask.Params[needs.ParamEntries].([]string)
		entries := make([]needs.Entry, 0, len(ids))
		for _, id := range ids {
			p, ok, err := store.ProposalByID(ctx, s.db(ctx), id)
			if err != nil {
				return err
			}
			if !ok || p.Status != store.ProposalPending {
				return approval.ErrPhoneGone
			}
			sum, err := needs.ProposalSum(p)
			if err != nil {
				return fmt.Errorf("%w: %w", approval.ErrPhoneRow, err)
			}
			entries = append(entries, needs.Entry{ID: p.ID, Sum: sum})
		}
		d.bind[needs.BindEntries] = needs.EntriesSum(entries)
	}
	return nil
}

// PhoneDecideBegin checks ask against the items as p reads them now and
// answers the ticket p signs: the ticket, its challenge, what the kind binds,
// and the phone and credential the message names. Nothing is stored. A
// session begins at most approval.PhoneBeginsMax decisions
// (approval.ErrPhoneLimit past it), counted whether or not a begin is
// answered a ticket.
func (s *Service) PhoneDecideBegin(ctx context.Context, p devices.Phone, ask approval.PhoneAsk) (approval.PhoneTicket, error) {
	ticket, err := s.phoneBegin(ctx, p, ask)
	if err != nil {
		s.phoneRefusal(ctx, p, err)
	}
	return ticket, err
}

func (s *Service) phoneBegin(ctx context.Context, p devices.Phone, ask approval.PhoneAsk) (approval.PhoneTicket, error) {
	if _, err := phoneToken(ctx, p); err != nil {
		return approval.PhoneTicket{}, err
	}
	if err := s.phonePaused(ctx, p); err != nil {
		return approval.PhoneTicket{}, err
	}
	if err := s.phoneTickets.Count(p.Session, p.ExpiresAt); err != nil {
		return approval.PhoneTicket{}, err
	}
	d, err := s.phoneAsked(ctx, p, ask, false)
	if err != nil {
		return approval.PhoneTicket{}, err
	}
	return s.phoneTickets.Issue(p.DeviceID, d.credential, d.ask, d.bind)
}

// PhoneDecide verifies p's signature over the decision answer names, makes
// the decision and records it: the decision's own event, which names the
// phone's proof, and access.phone_decision beside it. Every check comes
// before the first write, and a refusal writes nothing but its own event
// (access.phone_refused, coalesced).
func (s *Service) PhoneDecide(ctx context.Context, p devices.Phone, answer approval.PhoneAnswer) (approval.PhoneDone, error) {
	done, err := s.phoneFinish(ctx, p, answer)
	if err != nil {
		s.phoneRefusal(ctx, p, err)
	}
	return done, err
}

func (s *Service) phoneFinish(ctx context.Context, p devices.Phone, answer approval.PhoneAnswer) (approval.PhoneDone, error) {
	if _, err := phoneToken(ctx, p); err != nil {
		return approval.PhoneDone{}, err
	}
	if err := s.phonePaused(ctx, p); err != nil {
		return approval.PhoneDone{}, err
	}
	opened, err := s.phoneTickets.Open(answer.Ticket)
	if err != nil {
		return approval.PhoneDone{}, err
	}
	d, err := s.phoneAsked(ctx, p, answer.PhoneAsk, true)
	if err != nil {
		return approval.PhoneDone{}, err
	}
	apply, ok := phoneApply[d.key()]
	if !ok {
		return approval.PhoneDone{}, approval.ErrPhoneRow
	}
	// The message is the server's: the ask as it was sent, on the ticket this
	// process issued for it, with what the kind binds as the server computes
	// it now.
	decision, err := s.phoneTickets.Rebuild(opened, p.DeviceID, d.credential, d.ask, d.bind)
	if err != nil {
		return approval.PhoneDone{}, err
	}
	message, err := decision.Message()
	if err != nil {
		return approval.PhoneDone{}, fmt.Errorf("%w: %w", approval.ErrPhoneParams, err)
	}
	now := time.Now().UTC()
	cred, err := approval.VerifyPhone(ctx, s.writeDB(), p.DeviceID, message, answer.Signature, now)
	if err != nil {
		if errors.Is(err, approval.ErrPhoneSignature) {
			s.phonePause.Failed(p.DeviceID)
		}
		return approval.PhoneDone{}, err
	}
	if cred.ID != d.credential {
		// The phone's key changed between the two reads: the message names
		// the other one.
		return approval.PhoneDone{}, approval.ErrPhoneTicket
	}
	if err := s.phoneTickets.Claim(opened); err != nil {
		return approval.PhoneDone{}, err
	}
	d.proof = &approval.PhoneProof{Device: p.DeviceID, Decision: decision, Signature: answer.Signature}
	result, err := apply(s, withPhoneDecider(ctx, p.DeviceID, cred.ID), d)
	if err != nil {
		return approval.PhoneDone{}, phoneApplyError(err, d.ids())
	}
	s.recordPhoneDecision(ctx, d, message, answer.Signature)
	return approval.PhoneDone{Kind: d.kind, Decision: d.ask.Decision, Items: d.ids(), At: now, Result: result}, nil
}

// phoneRefusal records a refused decision as access.phone_refused, by its
// reason: a fixed word, coalesced by the devices service. A pause is
// recorded where it is asked (phonePaused); an item that no longer waits is
// no refusal.
func (s *Service) phoneRefusal(ctx context.Context, p devices.Phone, err error) {
	var changed *approval.PhoneChangedError
	var reason string
	switch {
	case errors.Is(err, approval.ErrPhoneSignature):
		reason = devices.RefusedSignature
	case errors.Is(err, approval.ErrPhoneTicket):
		reason = devices.RefusedTicket
	case errors.As(err, &changed):
		reason = phoneRefusedChanged
	case errors.Is(err, approval.ErrPhoneRow), errors.Is(err, approval.ErrPhoneParams), errors.Is(err, approval.ErrPhoneKeptOut):
		reason = phoneRefusedRow
	case errors.Is(err, approval.ErrPhoneLimit):
		reason = devices.RefusedLimit
	default:
		return
	}
	s.notePhoneRefusal(ctx, p, reason)
}

// recordPhoneDecision records access.phone_decision for a decision that was
// made: the phone, its credential, the kind and the decision, each item's id
// and hash, the SHA-256 of the signed message and the signature. Ids, hashes
// and fixed words, never content. The items of one project are one event in
// that project, so an event about a locked project's items stays with them.
func (s *Service) recordPhoneDecision(ctx context.Context, d *phoneDecision, message, signature []byte) {
	if s.cfg.Events == nil {
		return
	}
	var projects []string
	byProject := map[string][]any{}
	for i, it := range d.items {
		if _, seen := byProject[it.Project]; !seen {
			projects = append(projects, it.Project)
		}
		byProject[it.Project] = append(byProject[it.Project], map[string]any{"id": it.ID, "hash": d.ask.Items[i].Hash})
	}
	ctx = context.WithoutCancel(ctx)
	for _, project := range projects {
		if _, err := s.cfg.Events.Record(ctx, core.Event{Kind: core.EventPhoneDecision, ItemID: d.phone.DeviceID, ProjectSlug: project,
			Payload: map[string]any{"name": d.phone.Name, "credential": d.credential, "kind": d.kind, "decision": d.ask.Decision,
				"items": byProject[project], "message": phonemsg.Hash(message), "signature": phonemsg.Bytes(signature)}}); err != nil {
			s.logger.Warn("console: record a decision made on a phone", "phone", d.phone.DeviceID, "error", err)
		}
	}
}
