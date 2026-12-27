// Package needs is the one model of everything that waits on the owner: each
// waiting thing is an Item with a stable id, its kind, who asks, since when,
// whether it blocks, the evidence the decision is made on, the decisions it
// offers with the proof each takes, and a content hash over exactly what is
// shown and decided.
//
// It names things and decisions, never an address: a surface (the console,
// later the owner API a phone reads) maps an item to its own screen and form.
//
// What blocks is not decided here. internal/ownerneeds holds the predicates
// (GateOpen, Reason, LooseClaim, PlanAwaits, ConversationAwaits,
// DeviceAwaits), the rule of which queues exist
// (SourcesFor) and the count by kind, which every page and every briefing
// reads and which therefore never builds evidence. This package reads the
// same rows through the same predicates and builds the items; a test holds
// ownerneeds.Reader.Count equal to the number of blocking items, kind by
// kind. It imports ownerneeds, and ownerneeds does not import it.
//
// A domain package: it imports store, core, plans, screening, ownerneeds and
// the public jcs package, and no API surface.
package needs

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/jcs"
)

// The kinds. All but the last two are the kinds that block
// (ownerneeds.Kinds), by the same keys; the two reviews are items and are
// not counted.
const (
	Access    = ownerneeds.Access
	Held      = ownerneeds.Held
	Locks     = ownerneeds.Locks
	Gates     = ownerneeds.Gates
	Proposed  = ownerneeds.Proposed
	Warrants  = ownerneeds.Warrants
	Plans     = ownerneeds.Plans
	Lapsed    = ownerneeds.Lapsed
	Unclaimed = ownerneeds.Unclaimed

	// Conversation is a board conversation requested across a fence: a
	// request with a decision. It is no count of board messages, and the
	// Board keeps no badge.
	Conversation = ownerneeds.Conversation
	// Device is a device pairing waiting for the owner's passkey: a pairing
	// that waits, or a relay approved in place.
	Device = ownerneeds.Device
	// Mishaps and Proposals are reviews, one item each for the whole queue.
	Mishaps   = "mishaps"
	Proposals = "proposals"
)

// Kinds is every kind an item can have, in the order List returns them.
var Kinds = []string{Access, Held, Locks, Gates, Proposed, Warrants, Plans, Lapsed, Unclaimed,
	Conversation, Device, Mishaps, Proposals}

// Blocks reports whether kind is one an agent or a plan waits on the owner
// for, as the count has it (ownerneeds.Kinds).
func Blocks(kind string) bool {
	for _, k := range ownerneeds.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// The proofs: what a decision's route requires today.
const (
	// ProofNone is any holder of the console's key or cookie.
	ProofNone = "none"
	// ProofHands is the owner's hands: refused from a process an agent
	// started and from a paired device.
	ProofHands = "hands"
	// ProofPasskey is a WebAuthn assertion, in the browser the owner signs
	// in to the console with.
	ProofPasskey = "passkey"
	// ProofApproverKey is an enrolled approver credential: a passkey, or the
	// approver app's key (Touch ID).
	ProofApproverKey = "approver-key"
)

// Proofs is every proof, weakest first.
var Proofs = []string{ProofNone, ProofHands, ProofPasskey, ProofApproverKey}

// The decisions an item can offer.
const (
	Approve      = "approve"
	Deny         = "deny"
	Clear        = "clear"   // a gate: mark as handled, with the owner's note
	Release      = "release" // a held write, or a claim
	Discard      = "discard"
	Sign         = "sign"
	Decline      = "decline"
	Open         = "open" // a board conversation
	MarkReviewed = "mark-reviewed"
	Apply        = "apply"
	Dismiss      = "dismiss"
)

// Tier is what the daemon's configuration says about proofs.
type Tier struct {
	// PeerAuth says an approval that binds a hash takes the owner's passkey
	// (peer_auth is on): proposed tasks. Without it such an approval takes
	// the owner's hands and a confirm.
	PeerAuth bool
	// Advisory says read grants are in the advisory tier: an access request
	// that is no lock's is approved by the console's key alone.
	Advisory bool
	// AgentsBarred says the owner keeps agents from applying gardener
	// proposals: applying and dismissing one then take the owner's hands.
	AgentsBarred bool
}

// Decision is one thing the owner can decide on an item.
type Decision struct {
	// Name is the decision (Approve, Deny, ...).
	Name string `json:"name"`
	// Proof is what its route requires today (the Proof constants).
	Proof string `json:"proof"`
	// Over names what the proof binds, when it binds something: the hash the
	// passkey's challenge covers.
	Over string `json:"over,omitempty"`
	// Also names another proof the route takes in place of Proof.
	Also string `json:"also,omitempty"`
	// Takes names what the owner chooses or writes with the decision.
	Takes []string `json:"takes,omitempty"`

	// Phone says what a paired phone does with the decision: PhoneSigns or
	// PhonePage (phone.go). Params and Bind are the members its signed message
	// names beside the item, in the message's order. The three are no part of
	// the hashed form or of the item's JSON: hash version 1 is what it was, and
	// a phone goes by its own copy of the table, never by an answer's.
	Phone  string   `json:"-"`
	Params []string `json:"-"`
	Bind   []string `json:"-"`
}

// AccessLock is an access request a locked project raised; every other
// access request is a grant or a move, which the advisory tier approves with
// the key alone.
const accessLock = "lock"

// DecisionsFor is the decisions an item of kind offers and the proof each
// takes on a daemon of tier. sub narrows a kind whose decisions depend on the
// thing: an access request's own kind (lock, grant, move), a device's kind
// (its phone column alone).
//
// The table states what each route requires today; the console's tests pin
// each row to its route. The phone column (phone.go) is the same in every
// tier: what a phone decides it signs, whatever proof the desk takes.
func DecisionsFor(kind, sub string, tier Tier) []Decision {
	out := decisionsFor(kind, sub, tier)
	for i := range out {
		row := phoneRow(kind, sub, out[i].Name)
		out[i].Phone, out[i].Params, out[i].Bind = row.Phone, row.Params, row.Bind
	}
	return out
}

func decisionsFor(kind, sub string, tier Tier) []Decision {
	hands := func(names ...string) []Decision {
		out := make([]Decision, 0, len(names))
		for _, n := range names {
			out = append(out, Decision{Name: n, Proof: ProofHands})
		}
		return out
	}
	switch kind {
	case Access:
		approve := Decision{Name: Approve, Proof: ProofApproverKey, Over: "the request's digest", Takes: []string{"duration", "access"}}
		if tier.Advisory && sub != accessLock {
			approve.Proof, approve.Over = ProofNone, ""
		}
		return []Decision{approve, {Name: Deny, Proof: ProofHands}}
	case Held:
		return hands(Release, Discard)
	case Locks:
		return hands(Approve, Discard)
	case Gates:
		return []Decision{{Name: Clear, Proof: ProofHands, Over: "the gate's mark", Takes: []string{"note"}}}
	case Proposed:
		if tier.PeerAuth {
			return []Decision{{Name: Approve, Proof: ProofPasskey, Over: "the batch's hash"}}
		}
		return []Decision{{Name: Approve, Proof: ProofHands, Over: "the task's content hash", Takes: []string{"confirm"}}}
	case Warrants:
		return []Decision{
			{Name: Sign, Proof: ProofPasskey, Over: "the warrant's hash", Also: "an attached SSH signature"},
			{Name: Decline, Proof: ProofHands},
		}
	case Plans:
		return []Decision{{Name: Approve, Proof: ProofNone}}
	case Lapsed, Unclaimed:
		return []Decision{{Name: Release, Proof: ProofNone}}
	case Conversation:
		return []Decision{
			{Name: Open, Proof: ProofPasskey, Over: "the hash of the choices made", Takes: []string{"counterpart", "duration", "release"}},
			{Name: Deny, Proof: ProofHands},
		}
	case Device:
		return []Decision{{Name: Approve, Proof: ProofPasskey}, {Name: Deny, Proof: ProofHands}}
	case Mishaps:
		return hands(MarkReviewed)
	case Proposals:
		if tier.AgentsBarred {
			return hands(Apply, Dismiss)
		}
		return []Decision{{Name: Apply, Proof: ProofNone}, {Name: Dismiss, Proof: ProofNone}}
	}
	return nil
}

// Asker is who asks. A field the reader may not be told is empty: Name is a
// session's name only when the reader's handle shows that session.
type Asker struct {
	// Session is the asking session's id, "" when none is recorded.
	Session string `json:"session,omitempty"`
	// Name is the session as it is named, "" when the reader's handle does
	// not show it or the row names none.
	Name string `json:"name,omitempty"`
	// Account is the restricted account that asks, "" for the owner's.
	Account string `json:"account,omitempty"`
	// Program is the asking program as the daemon read it, where it did.
	Program string `json:"program,omitempty"`
}

// Fact is one line of evidence: a name, and a value, a list or a time.
type Fact struct {
	// Name is the fact's stable key within its kind.
	Name string `json:"name"`
	// Value is the fact as text, "" for a list or a time alone.
	Value string `json:"value,omitempty"`
	// Values is a list fact's values, in order.
	Values []string `json:"values,omitempty"`
	// At is a time fact, UTC to the second.
	At *time.Time `json:"at,omitempty"`
	// Words marks the value as the requester's own words (a reason, a
	// justification, a body): plain text, bounded (WordsMax), to be shown as
	// theirs and never as the daemon's.
	Words bool `json:"words,omitempty"`
	// Cut says there was more than is shown: words longer than WordsMax, a
	// list longer than it names.
	Cut bool `json:"cut,omitempty"`
	// Altered says hidden characters were dropped from the words (control
	// and format characters, invalid UTF-8): what is shown is not what is
	// stored, though it may read the same.
	Altered bool `json:"altered,omitempty"`
	// Sum is the digest of the whole stored value (Sum, the function),
	// present whenever the fact shows anything but the stored value byte
	// for byte: words that were cut, altered or put on one line, a list
	// that names fewer than there are. The hash covers it, so a change the
	// item does not show still moves the hash.
	Sum string `json:"sum,omitempty"`
	// Live marks a detail fact (Item.Detail) as read when the item was
	// asked for and bound by nothing: the hash covers neither it nor a
	// digest of it. A detail fact without it is a function of what the hash
	// covers. Evidence is never live.
	Live bool `json:"live,omitempty"`
}

// Item is one thing that waits on the owner.
type Item struct {
	// ID is stable: the kind and the thing's own id (Kind + ":" + Thing).
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Thing string `json:"thing"`
	// Project is the project the thing is in, "" for the global scope or a
	// thing with none.
	Project string `json:"project,omitempty"`
	// Blocks says an agent or a plan waits on the owner for it, and so the
	// count counts it (Blocks, the function).
	Blocks bool `json:"blocks"`
	// Since is when it began to wait, UTC to the second.
	Since time.Time `json:"since,omitzero"`
	Asker Asker     `json:"asker"`
	// Title names the thing, as its own record names it.
	Title string `json:"title"`
	// Question is what the requester asks the owner, in the requester's
	// words (a gate's decision line); nil when it asks none.
	Question *Fact `json:"question,omitempty"`
	// Evidence is what the decision is made on, in the kind's order.
	Evidence []Fact `json:"evidence"`
	// Decisions is what the owner can decide, with the proof each takes.
	Decisions []Decision `json:"decisions"`
	// Detail is what the one-item read adds (Reader.One): facts read for
	// this item alone, which a list never carries. It is no part of the
	// hash: each detail fact is either a function of something the hash
	// covers (the stored text behind a sum, a warrant's bytes behind its
	// hash) or marked Live.
	Detail []Fact `json:"detail,omitempty"`
	// Mark is a gate's mark (store.GateMark): what a clearing names, which
	// the store compares inside the clearing's transaction. The hash covers
	// the three lines the mark is made of, and carries the mark.
	Mark string `json:"mark,omitempty"`
	// Hash is the content hash (Seal): "sha256:<hex>", "" when the item
	// could not be put in canonical form.
	Hash string `json:"hash"`
}

// Fact returns the evidence line named name, and whether the item has it.
func (it Item) Fact(name string) (Fact, bool) {
	for _, f := range it.Evidence {
		if f.Name == name {
			return f, true
		}
	}
	return Fact{}, false
}

// Value is the text of the evidence line named name, "" without it.
func (it Item) Value(name string) string {
	f, _ := it.Fact(name)
	return f.Value
}

// ItemID is the id of the item of kind that stands for thing.
func ItemID(kind, thing string) string { return kind + ":" + thing }

// WordsMax bounds a requester's words, in runes.
const WordsMax = 600

// Words is text as a requester's words: one line of plain text (every run
// of white space one space, control and format characters dropped, invalid
// UTF-8 dropped), cut to WordsMax runes. Whenever that is not the stored
// text byte for byte, the fact carries the stored text's digest (Sum), and
// says what was done to it: Cut, Altered, or neither when only the white
// space differs.
func Words(name, text string) Fact {
	clean, cut, altered := plain(text, WordsMax)
	f := Fact{Name: name, Value: clean, Words: true, Cut: cut, Altered: altered}
	if clean != text {
		f.Sum = Sum(text)
	}
	return f
}

// Sum is the digest of whole stored members, in a fixed order: SHA-256 over
// each member's length in bytes as a decimal number, a colon, and its bytes,
// written "sha256:<hex>". It takes the bytes as they are stored, invalid
// UTF-8 included, so no two stored values share one.
func Sum(members ...string) string {
	h := sha256.New()
	for _, m := range members {
		h.Write([]byte(strconv.Itoa(len(m))))
		h.Write([]byte{':'})
		h.Write([]byte(m))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// sumMap is a string map as Sum's members: its keys in order, each with its
// value.
func sumMap(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	members := make([]string, 0, 2*len(keys))
	for _, k := range keys {
		members = append(members, k, m[k])
	}
	return Sum(members...)
}

// plain makes text one line of plain text of at most limit runes, and says
// whether it cut any and whether it dropped a hidden character from what it
// kept (past a cut it reads no further).
func plain(text string, limit int) (clean string, cut, altered bool) {
	var b strings.Builder
	n, space := 0, false
	for _, r := range text {
		switch {
		case r == utf8.RuneError, unicode.Is(unicode.Cf, r):
			altered = true
			continue
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r):
			altered = true
			continue
		}
		if n == limit {
			return b.String(), true, altered
		}
		if space {
			if n+1 == limit {
				return b.String(), true, altered
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String(), false, altered
}

// hashVersion is the version of the hashed form.
const hashVersion = 1

// Seal sets the item's content hash: SHA-256 over the RFC 8785 form (the
// jcs package) of everything the item shows and offers,
//
//	{"v":1,"id","kind","thing","project","blocks","since","asker":{...},
//	 "title","question":{...},"evidence":[{...}],"decisions":[{...}],"mark"}
//
// with a fact as {"name","value","values","at","words","cut","altered","sum"}
//
// written "sha256:<hex>". Every member is present, an absent one as "" or an
// empty list, and a time is RFC 3339 in UTC to the second. The tree is built
// member by member, never from encoding/json's output, which would repair
// invalid UTF-8 and let two different items reach one hash: such a string is
// sealed as its repaired text and the digest of its bytes (sealed). Should the
// form fail all the same, Seal returns the error and leaves Hash empty, and a
// decision on an item with no hash is refused.
//
// The hash moves when any shown fact moves, and when what a decision acts on
// moves though the item shows less of it: a fact that shows less than the
// stored value carries that value's digest (Fact.Sum), and a kind whose
// decision writes or grants more than its evidence names carries a "sum"
// fact over the whole stored thing (reader.go says, kind by kind, what that
// is and what stays outside). It moves at no other time: the clock is no
// part of it (an age is drawn from Since), nor is a column no decision acts
// on, nor is Detail. A later step sends it back with a decision, so a decision
// on something that changed since can be refused; nothing enforces it yet.
// A gate's clearing is enforced already, by the mark the item carries.
func (it *Item) Seal() error {
	it.Hash = ""
	b, err := it.Sealed()
	if err != nil {
		// No bytes, so nothing a phone could draw or sign: its decisions are
		// the page's, and a caller that compares hashes has none to compare.
		for i := range it.Decisions {
			it.Decisions[i].Phone, it.Decisions[i].Params, it.Decisions[i].Bind = PhonePage, nil, nil
		}
		return err
	}
	it.Hash = hashOf(b)
	return nil
}

// Sealed is exactly the bytes Seal hashes: the item in canonical form. A
// paired phone is handed them, hashes them itself and draws what it signs
// from them alone, so nothing the item shows beside them (Detail, a
// decision's phone column) is anything a signature vouches for. An item that
// cannot be put in canonical form has no such bytes, as it has no Hash.
func (it Item) Sealed() ([]byte, error) {
	b, err := jcs.Encode(it.canonical())
	if err != nil {
		return nil, fmt.Errorf("needs: seal %s: %w", it.ID, err)
	}
	return b, nil
}

// hashOf is a content hash over canonical bytes, "sha256:<hex>".
func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (it Item) canonical() map[string]any {
	evidence := make([]any, 0, len(it.Evidence))
	for _, f := range it.Evidence {
		evidence = append(evidence, f.canonical())
	}
	decisions := make([]any, 0, len(it.Decisions))
	for _, d := range it.Decisions {
		takes := d.Takes
		if takes == nil {
			takes = []string{}
		}
		decisions = append(decisions, map[string]any{"name": d.Name, "proof": d.Proof, "over": d.Over, "also": d.Also, "takes": takes})
	}
	var question any = map[string]any{}
	if it.Question != nil {
		question = it.Question.canonical()
	}
	return map[string]any{
		"v": hashVersion, "id": sealed(it.ID), "kind": it.Kind, "thing": sealed(it.Thing), "project": sealed(it.Project),
		"blocks": it.Blocks, "since": stamp(&it.Since),
		"asker": map[string]any{"session": sealed(it.Asker.Session), "name": sealed(it.Asker.Name),
			"account": sealed(it.Asker.Account), "program": sealed(it.Asker.Program)},
		"title": sealed(it.Title), "question": question, "evidence": evidence, "decisions": decisions, "mark": sealed(it.Mark),
	}
}

// sealed is s as the hashed form carries it: itself, or, for bytes that are
// no UTF-8 (a file an agent wrote may hold some), its repaired text with the
// digest of the bytes, so that two such strings never reach one hash.
func sealed(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return strings.ToValidUTF8(s, "\uFFFD") + " (bytes sha256:" + hex.EncodeToString(sum[:]) + ")"
}

func (f Fact) canonical() map[string]any {
	values := make([]string, len(f.Values))
	for i, v := range f.Values {
		values[i] = sealed(v)
	}
	return map[string]any{"name": f.Name, "value": sealed(f.Value), "values": values, "at": stamp(f.At), "words": f.Words,
		"cut": f.Cut, "altered": f.Altered, "sum": f.Sum}
}

// stamp is a time in the hashed form, "" for none.
func stamp(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// second is t in UTC to the second: the form an item carries a time in, so
// the JSON and the hash say the same instant.
func second(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// The fact builders.

func text(name, value string) Fact { return Fact{Name: name, Value: value} }

func list(name string, values []string) Fact {
	return Fact{Name: name, Values: append([]string{}, values...)}
}

func at(name string, t time.Time) Fact {
	s := second(t)
	return Fact{Name: name, At: &s}
}

// facts drops the lines that say nothing: no value, no list, no time and no
// digest (words that were nothing but hidden characters stay, as a digest).
func facts(all ...Fact) []Fact {
	out := make([]Fact, 0, len(all))
	for _, f := range all {
		if f.Value == "" && len(f.Values) == 0 && (f.At == nil || f.At.IsZero()) && f.Sum == "" {
			continue
		}
		out = append(out, f)
	}
	return out
}
