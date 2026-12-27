package needs

// The phone's half of the model (plan:phone-app, design section 5 and 6): what
// a paired phone may decide, the members its signed message names beside the
// item, and the bytes of a review's entries. The messages themselves are
// internal/phonemsg's, and what computes a member's value from the server's
// state and applies the decision is not here.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
)

// What a paired phone does with a decision (Decision.Phone).
const (
	// PhoneSigns is a decision the owner makes on the phone, signed there by
	// its approver key, whatever proof the desk takes for it.
	PhoneSigns = "signs"
	// PhonePage is a decision a phone only shows: it is made on the console's
	// page, in a browser. A decision the table does not name is one, so a new
	// decision is never a phone's by default.
	PhonePage = "page"
)

// The members of a signed decision's params: what the owner chose or wrote.
// Each is a string, but for ParamEntries, a list of strings.
const (
	ParamAccess      = "access"      // the access approved, always named: approval.Facts.Access, or one of its AccessChoices
	ParamCounterpart = "counterpart" // a board conversation's other session, by id
	ParamDuration    = "duration"    // one of the kind's duration words (approval.Durations, ConversationDurations)
	ParamEntries     = "entries"     // a review's entries by id: 1 to PhoneEntriesMax, sorted, none twice
	ParamNote        = "note"        // the owner's words on clearing a gate, "" for none
	ParamRelease     = "release"     // approval.PhoneFlag
	ParamThrough     = "through"     // the newest report shown, by its time: approval.PhoneTime
)

// The members of a signed decision's bind: what its kind binds beside the
// item's hash. Each is a string.
const (
	BindBatch       = "batch"       // store.TaskApprovalBatchHash over the items
	BindChallenge   = "challenge"   // the request's own challenge: phonemsg.Bytes of its 32 bytes
	BindEntries     = "entries"     // EntriesSum over the entries params names
	BindFacts       = "facts"       // phonemsg.Hash of approval.CanonicalFacts
	BindFingerprint = "fingerprint" // the device's, as both ends show it
	BindInPlace     = "in_place"    // approval.PhoneFlag: a relay approved where it stands
	BindKey         = "key"         // phonemsg.Hash of the device's stored public key, "" when none is stored
	BindMark        = "mark"        // store.GateMark, as the item carries it
	BindOpen        = "open"        // store.BoardConversationOpenHash of the choices in params
)

// What one signed decision covers at most.
const (
	// PhoneApprovalsMax is how many proposed tasks one approval names. Every
	// other decision names one item.
	PhoneApprovalsMax = 200
	// PhoneEntriesMax is how many of a review's entries one decision names.
	PhoneEntriesMax = 50
)

// PhoneRow is one row of the allowlist: a decision, what a phone does with
// it, and the members its message's params and bind have, exactly these, each
// list in the canonical order of the names.
type PhoneRow struct {
	Kind     string
	Decision string
	Phone    string
	Params   []string
	Bind     []string
}

// phoneRows is the allowlist. DecisionsFor puts it on its decisions, what
// applies a phone's decision reads it, and the vectors a phone is tested
// against state it (internal/phonemsg/testdata/vectors/decisions.json).
var phoneRows = []PhoneRow{
	{Access, Approve, PhoneSigns, []string{ParamAccess, ParamDuration}, []string{BindChallenge, BindFacts}},
	{Access, Deny, PhoneSigns, nil, []string{BindChallenge}},
	{Held, Release, PhoneSigns, nil, nil},
	{Held, Discard, PhoneSigns, nil, nil},
	{Locks, Approve, PhoneSigns, nil, nil},
	{Locks, Discard, PhoneSigns, nil, nil},
	{Gates, Clear, PhoneSigns, []string{ParamNote}, []string{BindMark}},
	{Proposed, Approve, PhoneSigns, nil, []string{BindBatch}},
	{Warrants, Sign, PhonePage, nil, nil},
	{Warrants, Decline, PhoneSigns, nil, nil},
	{Plans, Approve, PhoneSigns, nil, nil},
	{Lapsed, Release, PhoneSigns, nil, nil},
	{Unclaimed, Release, PhoneSigns, nil, nil},
	{Conversation, Open, PhoneSigns, []string{ParamCounterpart, ParamDuration, ParamRelease}, []string{BindOpen}},
	{Conversation, Deny, PhoneSigns, nil, nil},
	{Device, Approve, PhoneSigns, nil, []string{BindFingerprint, BindInPlace, BindKey}},
	{Device, Deny, PhoneSigns, nil, nil},
	{Mishaps, MarkReviewed, PhoneSigns, []string{ParamThrough}, nil},
	{Proposals, Apply, PhoneSigns, []string{ParamEntries}, []string{BindEntries}},
	{Proposals, Dismiss, PhoneSigns, []string{ParamEntries}, []string{BindEntries}},
}

// phoneDevices are the kinds of device whose pairing a phone may decide: a
// phone's own pairing enrolls an approver key, which only the server's
// terminal does, so any other kind of device is no phone's to approve.
var phoneDevices = []string{store.DeviceRelayKind, store.DeviceKeyKind}

// phoneAccess are the kinds of access request a phone may decide, as the
// reader names them: a kind added later is the page's until it has a word here.
var phoneAccess = []string{accessLock, store.AccessKindGrant, store.AccessKindMove}

// PhoneRows is the allowlist, in the order of Kinds: a copy. It says nothing of
// a thing's own kind (phoneDevices), so what a phone may do with one item is
// that item's Decisions to say, never this.
func PhoneRows() []PhoneRow {
	out := slices.Clone(phoneRows)
	for i := range out {
		out[i].Params, out[i].Bind = slices.Clone(out[i].Params), slices.Clone(out[i].Bind)
	}
	return out
}

// phoneRow is the row of kind's decision for a thing of kind sub (see
// DecisionsFor), PhonePage and no members for one the allowlist does not name.
// A pairing whose kind of device is not named is no phone's to decide either:
// the caller that does not know it may be looking at a phone's.
func phoneRow(kind, sub, decision string) PhoneRow {
	page := PhoneRow{Kind: kind, Decision: decision, Phone: PhonePage}
	if kind == Device && !slices.Contains(phoneDevices, sub) || kind == Access && !slices.Contains(phoneAccess, sub) {
		return page
	}
	for _, row := range phoneRows {
		if row.Kind == kind && row.Decision == decision {
			row.Params, row.Bind = slices.Clone(row.Params), slices.Clone(row.Bind)
			return row
		}
	}
	return page
}

// proposalVersion is the version of a proposal's canonical form.
const proposalVersion = 1

// SealProposal is the canonical bytes (RFC 8785) of one gardener proposal,
//
//	{"v":1,"id","kind","created","payload":{...}}
//
// with created as an item's times and payload as the store holds it: the
// whole of what applying it reads from its row. It is to an entry of the
// proposals review what Item.Sealed is to an item: a phone draws the entry
// from these bytes. What applying one finds when it acts (the memory, the
// task, the plan as it stands) is outside them, as it is on the desk.
//
// The payload is one the store read back (store.PendingProposals,
// ProposalByID): one built in memory may hold Go types with no canonical
// form, which is an error, as invalid UTF-8 is.
func SealProposal(p store.Proposal) ([]byte, error) {
	payload := p.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	b, err := jcs.Encode(map[string]any{"v": proposalVersion, "id": p.ID, "kind": p.Kind, "created": stamp(&p.CreatedAt),
		"payload": payload})
	if err != nil {
		return nil, fmt.Errorf("needs.SealProposal: %s: %w", p.ID, err)
	}
	return b, nil
}

// ProposalSum is the hash of a proposal's canonical bytes, "sha256:<hex>".
func ProposalSum(p store.Proposal) (string, error) {
	b, err := SealProposal(p)
	if err != nil {
		return "", err
	}
	return hashOf(b), nil
}

// Entry is one entry of a review as a decision names it: its id, and the hash
// of the bytes it was drawn from (ProposalSum).
type Entry struct {
	ID  string
	Sum string
}

// EntriesSum is the digest a decision on a review's entries binds: Sum over
// each entry's id and its sum, in the order of the ids.
func EntriesSum(entries []Entry) string {
	sorted := slices.SortedFunc(slices.Values(entries), func(a, b Entry) int { return strings.Compare(a.ID, b.ID) })
	members := make([]string, 0, 2*len(sorted))
	for _, e := range sorted {
		members = append(members, e.ID, e.Sum)
	}
	return Sum(members...)
}

// onThePage makes the decision name of decisions, one item's own, the page's:
// a phone shows it and signs none of it.
func onThePage(decisions []Decision, name string) {
	for i := range decisions {
		if decisions[i].Name == name {
			decisions[i].Phone, decisions[i].Params, decisions[i].Bind = PhonePage, nil, nil
		}
	}
}
