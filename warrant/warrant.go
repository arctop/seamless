package warrant

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/jcs"
)

// The type strings of the version 1 documents. Each is inside the bytes it
// names, so it is hashed and signed with them: a warrant can never pass for
// a batch, and no other Seamless ceremony's challenge (each hashes a
// "seamless ... v1\x00" prefix) can pass for either.
const (
	TypeWarrant = "seamless.warrant/1"
	TypeBatch   = "seamless.warrant-batch/1"
	TypeProof   = "seamless.warrant-proof/1"
	TypeKeys    = "seamless.warrant-keys/1"
	TypeCatalog = "seamless.warrant-catalog/1"
)

// Namespace is the SSHSIG namespace an owner signs warrants and batches in:
// `ssh-keygen -Y sign -n seamless-warrant`. A signature made for any other
// namespace never verifies as a warrant's.
const Namespace = "seamless-warrant"

// Limits of the version 1 object.
const (
	// MaxCanonicalBytes bounds a warrant's or a batch's canonical bytes.
	MaxCanonicalBytes = 64 << 10
	// MaxParamsBytes bounds the canonical form of a warrant's params.
	MaxParamsBytes = 16 << 10
	// MaxJustificationRunes bounds the requester's justification.
	MaxJustificationRunes = 2000
	// MaxMissionRunes bounds the requester's self-reported mission.
	MaxMissionRunes = 128
	// MaxSafeInteger is the largest integer a warrant may carry: 2^53-1,
	// the largest every JSON implementation holds exactly.
	MaxSafeInteger = 1<<53 - 1
	// DefaultSkew is the clock skew Verify allows on issued_at and
	// expires_at when Verifier.Skew is zero.
	DefaultSkew = 120 * time.Second
	// MaxTTL is the longest life any action may declare (max_ttl_s).
	MaxTTL = 7 * 24 * time.Hour
)

// Kinds and tiers.
const (
	KindAction = "action"
	KindScope  = "scope"

	TierAutomatic = "automatic"
	TierSigned    = "signed"

	// The proof kinds, which a catalog action's tiers list beside automatic.
	ProofPasskey = "passkey"
	ProofSSHSIG  = "sshsig"

	// What a proof covers: the warrant's own bytes, or a batch listing its
	// hash.
	CoversWarrant = "warrant"
	CoversBatch   = "batch"
)

// timeLayout is the one timestamp form: RFC 3339, UTC, to the second.
const timeLayout = "2006-01-02T15:04:05Z"

// Warrant is a version 1 warrant: a structured request to run one action
// of an executor's catalog, which the owner approves (tier signed) or the
// owner's configuration lets run unsigned (tier automatic). Its meaning is
// its canonical bytes; this struct is a view of them.
type Warrant struct {
	ID            string
	Kind          string // KindAction or KindScope
	Audience      string // the executor's name
	Catalog       string
	CatalogHash   string // SHA-256 of the catalog's canonical form, lowercase hex
	Action        string
	Params        map[string]any    // validated against the action's schema
	Target        map[string]string // the keys the action declares
	Objects       map[string]string // values "sha1:<hex>" or "sha256:<hex>"
	Preconditions []string          // the action's precondition ids, in catalog order
	Scope         *Scope            // iff Kind is KindScope
	Chain         string            // iff Kind is KindScope
	Renews        string            // optional, scope warrants only
	Attachments   []Attachment      // optional
	Tier          string            // TierAutomatic or TierSigned
	IssuedAt      time.Time
	ExpiresAt     time.Time
	Nonce         string // 32 random bytes, base64url without padding
	Requester     Requester
	Justification string
}

// Scope is a scope warrant's grant, which an outside program enforces.
type Scope struct {
	Accounts       []string
	Projects       []string
	Plans          []string
	SessionBudget  int64
	Urgent         bool
	RenewalPeriodS int64
}

// Attachment binds a note the owner was shown by the SHA-256 of its body.
type Attachment struct {
	Note   string
	SHA256 string
}

// Requester is who asked for the warrant: the principal and session
// Seamless identified, and the mission the requester reported about itself.
type Requester struct {
	Principal string
	Session   string
	Mission   string // optional; self-reported
}

// Batch is a version 1 batch: the hashes of several warrants the owner
// approved with one signature.
type Batch struct {
	ID       string
	IssuedAt time.Time
	Warrants []string // warrant hashes, lowercase hex, no duplicates
}

// Hash is SHA-256 of b: a warrant's or a batch's hash, over its canonical
// bytes.
func Hash(b []byte) [32]byte { return sha256.Sum256(b) }

// HashHex is Hash in lowercase hex, as warrants, batches and the console
// write it.
func HashHex(b []byte) string {
	h := Hash(b)
	return hex.EncodeToString(h[:])
}

// FormatTime writes t as a warrant does: RFC 3339, UTC, to the second.
func FormatTime(t time.Time) string { return t.UTC().Truncate(time.Second).Format(timeLayout) }

// Canonical returns the warrant's canonical bytes: its fields as a
// seamless.warrant/1 object, in RFC 8785 form. It refuses a warrant that
// ParseWarrant would refuse (the error is a *Refusal), so what it returns
// always parses back to the same warrant. Times are written to the second.
func (w *Warrant) Canonical() ([]byte, error) {
	b, err := jcs.Encode(w.object())
	if err != nil {
		return nil, refuse(CodeNoncanonical, "%v", err)
	}
	if _, err := ParseWarrant(b); err != nil {
		return nil, err
	}
	return b, nil
}

// object is the warrant as the generic tree jcs encodes.
func (w *Warrant) object() map[string]any {
	params := w.Params
	if params == nil {
		params = map[string]any{}
	}
	requester := map[string]any{"principal": w.Requester.Principal, "session": w.Requester.Session}
	if w.Requester.Mission != "" {
		requester["mission"] = w.Requester.Mission
	}
	m := map[string]any{
		"type":          TypeWarrant,
		"id":            w.ID,
		"kind":          w.Kind,
		"audience":      w.Audience,
		"catalog":       w.Catalog,
		"catalog_hash":  w.CatalogHash,
		"action":        w.Action,
		"params":        params,
		"target":        orEmpty(w.Target),
		"objects":       orEmpty(w.Objects),
		"preconditions": orNone(w.Preconditions),
		"tier":          w.Tier,
		"issued_at":     FormatTime(w.IssuedAt),
		"expires_at":    FormatTime(w.ExpiresAt),
		"nonce":         w.Nonce,
		"requester":     requester,
		"justification": w.Justification,
	}
	if w.Scope != nil {
		m["scope"] = map[string]any{
			"accounts":         orNone(w.Scope.Accounts),
			"projects":         orNone(w.Scope.Projects),
			"plans":            orNone(w.Scope.Plans),
			"session_budget":   w.Scope.SessionBudget,
			"urgent":           w.Scope.Urgent,
			"renewal_period_s": w.Scope.RenewalPeriodS,
		}
	}
	if w.Chain != "" {
		m["chain"] = w.Chain
	}
	if w.Renews != "" {
		m["renews"] = w.Renews
	}
	if len(w.Attachments) > 0 {
		list := make([]any, len(w.Attachments))
		for i, a := range w.Attachments {
			list[i] = map[string]any{"note": a.Note, "sha256": a.SHA256}
		}
		m["attachments"] = list
	}
	return m
}

// Canonical returns the batch's canonical bytes, refusing a batch
// ParseBatch would refuse.
func (b *Batch) Canonical() ([]byte, error) {
	out, err := jcs.Encode(map[string]any{
		"type":      TypeBatch,
		"id":        b.ID,
		"issued_at": FormatTime(b.IssuedAt),
		"warrants":  orNone(b.Warrants),
	})
	if err != nil {
		return nil, refuse(CodeNoncanonical, "%v", err)
	}
	if _, err := ParseBatch(out); err != nil {
		return nil, err
	}
	return out, nil
}

// Contains reports whether the batch lists the warrant hash hashHex.
func (b *Batch) Contains(hashHex string) bool { return slices.Contains(b.Warrants, hashHex) }

func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func orNone(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// KeepNonceUntil is how long an executor keeps the warrant's nonce in its
// spent store: until expires_at plus the skew, after which the warrant can
// no longer verify anyway.
func (w *Warrant) KeepNonceUntil(skew time.Duration) time.Time {
	if skew <= 0 {
		skew = DefaultSkew
	}
	return w.ExpiresAt.Add(skew)
}

// String names the warrant for a log line: id, catalog/action and audience.
func (w *Warrant) String() string {
	return fmt.Sprintf("warrant %s (%s/%s for %s)", w.ID, w.Catalog, w.Action, w.Audience)
}
