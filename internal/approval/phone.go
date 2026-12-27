package approval

// What the steps of a paired phone's server half share (plan:phone-app; the
// phones feature, off by default). A phone signs with its approver key: one
// decision (phonemsg.Decision) or one unlock (phonemsg.Unlock) at a time. The
// server rebuilds the message from its own state and verifies the signature
// over that, never over bytes the phone sent.

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/phonemsg"
)

// ProofPhone is the approver key of a paired phone: a signature over
// phonemsg.Decision, made for a decision in a session of that same phone.
const ProofPhone = "phone"

// PhoneProof is a phone's proof of one decision (Proof.Phone).
type PhoneProof struct {
	// Device is the phone whose session made the decision (devices.PhoneOf).
	// The credential is that phone's, whatever the message names.
	Device string
	// Decision is the message as the server rebuilt it from its own state.
	Decision phonemsg.Decision
	// Signature is ASN.1 ECDSA over SHA-256 of Decision.Message.
	Signature []byte
}

// PhoneReach is what one phone reads now: a handle that hides every locked
// project the phone holds no live unlock of.
type PhoneReach struct {
	DB *sql.DB
	// Open are the locked projects this phone opened, Locked the ones it did
	// not: it may name those and shows nothing of them. Both are sorted.
	Open, Locked []string
	// Until is when the first of the unlocks ends, zero without one: a stream
	// ends there.
	Until time.Time
}

// PhoneAsk is a decision a phone asks to make: what it posts to begin one,
// and again with the signature.
type PhoneAsk struct {
	// Items are the items decided, each with the hash the phone computed over
	// the bytes it drew.
	Items []phonemsg.Item
	// Decision is the decision's name (needs.Approve, ...).
	Decision string
	// Params has exactly the members the decision's row names (needs.PhoneRows).
	Params phonemsg.Values
}

// PhoneTicket is the answer to a decision begun: what the phone signs beside
// what it asked for. Nothing is stored for it.
type PhoneTicket struct {
	Ticket     string
	Challenge  []byte
	Bind       phonemsg.Values
	Credential string
	Device     string
	ExpiresAt  time.Time
}

// PhoneAnswer is a signed decision: the ask again, its ticket and the
// signature.
type PhoneAnswer struct {
	PhoneAsk
	Ticket    string
	Signature []byte
}

// PhoneDone is a decision that was made and recorded.
type PhoneDone struct {
	Kind     string
	Decision string
	// Items are the ids decided.
	Items []string
	At    time.Time
	// Result says what came of it in fixed names (a lease's end, how many
	// entries applied), for the phone to show.
	Result map[string]string
}

// PhoneUnlockTicket is an unlock a phone began: what it signs.
type PhoneUnlockTicket struct {
	Unlock     string
	Project    string
	Challenge  []byte
	Credential string
	Device     string
	ExpiresAt  time.Time
}

// PhoneUnlocked is a locked project this phone reads until ExpiresAt.
type PhoneUnlocked struct {
	Unlock    string
	Project   string
	ExpiresAt time.Time
}

// The refusals of a phone's decision and unlock. The owner API answers each
// with a status and a fixed word; the texts say no content.
var (
	// ErrPhoneGone is an item that no longer waits, or one the phone cannot
	// see: the two are not told apart.
	ErrPhoneGone = errors.New("that no longer waits for a decision here")
	// ErrPhoneRow is a decision a phone does not make (needs.PhoneRows).
	ErrPhoneRow = errors.New("a phone does not make that decision: it is made on the console's page")
	// ErrPhoneParams is an ask whose items or params are not exactly what the
	// decision takes.
	ErrPhoneParams = errors.New("the decision's items or parameters are not the ones it takes")
	// ErrPhoneTicket is a ticket that is malformed, past its deadline, used
	// already, or of another process.
	ErrPhoneTicket = errors.New("the ticket is not valid: it is expired or used. Begin again")
	// ErrPhoneSignature is a signature that does not verify over the message
	// the server rebuilt, with the key of the session's own phone.
	ErrPhoneSignature = errors.New("the signature does not verify")
	// ErrPhoneKeptOut is a locked project on a server whose file keeps phones
	// away from locked projects.
	ErrPhoneKeptOut = errors.New("this server keeps phones away from its locked projects: use the console or a terminal")
)

// PhoneChangedError is a decision on items that are not what the phone
// showed: nothing was written, and the phone reads them again.
type PhoneChangedError struct{ Items []string }

func (e *PhoneChangedError) Error() string {
	return "changed since the phone showed it: " + strings.Join(e.Items, ", ")
}

// PhonePausedError is a phone whose signatures failed too often: it decides
// and unlocks nothing until Until, and reads on.
type PhonePausedError struct{ Until time.Time }

func (e *PhonePausedError) Error() string {
	return fmt.Sprintf("this phone's signatures failed too often: it decides nothing until %s", e.Until.UTC().Format(time.RFC3339))
}
