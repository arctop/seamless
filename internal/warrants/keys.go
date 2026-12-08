package warrants

// The pinned-keys export (WR1 section 7): the document an executor pins to
// verify passkey proofs, built from the passkeys enrolled under this daemon's
// relying party, and the record of the last export that doctor and the
// console's Approvers page compare against. An executor never fetches keys
// while it verifies, so a passkey added or removed in Seamless reaches it
// only when the owner exports again and re-pins: the record is how Seamless
// says that is due.
//
// Both exports write the record: the console's "Export for executors" and
// `seamlessd approvers export --warrants`, run as the daemon's account.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/warrant"
)

// SettingKeysExport is the settings key of the last export's record.
const SettingKeysExport = "warrant_keys_export"

// Export is one pinned-keys export.
type Export struct {
	// Keys is the document; Doc its bytes as an executor pins them.
	Keys *warrant.Keys
	Doc  []byte
	// Digest names what an executor pins -- the relying party, the origins
	// and each passkey's credential id and key, never a name or the
	// generation time -- so a later export with the same digest pins the
	// same thing (KeysDigest).
	Digest string
	// Elsewhere counts the passkeys enrolled under another relying party,
	// and Unrecorded those enrolled before Seamless recorded one: neither is
	// exported, since neither can sign for this one.
	Elsewhere, Unrecorded int
}

// ExportKeys builds the pinned-keys document for the relying party rpID and
// its origins from the passkeys enrolled in db, generated at now. It records
// nothing (RecordExport does).
func ExportKeys(ctx context.Context, db *sql.DB, rpID string, origins []string, now time.Time) (Export, error) {
	creds, err := store.ApproverCredentials(ctx, db, store.ApproverPasskey)
	if err != nil {
		return Export{}, err
	}
	out := Export{Keys: warrant.NewKeys(rpID, origins, now)}
	for _, c := range creds {
		switch c.RPID {
		case rpID:
			if err := out.Keys.AddPasskey(c.Name, c.CredentialID, c.PublicKey); err != nil {
				return Export{}, fmt.Errorf("passkey %s: %w", c.ID, err)
			}
		case "":
			out.Unrecorded++
		default:
			out.Elsewhere++
		}
	}
	if out.Doc, err = out.Keys.Marshal(); err != nil {
		return Export{}, err
	}
	out.Digest = KeysDigest(out.Keys)
	return out, nil
}

// KeysDigest is what a pinned-keys document pins, in lowercase hex: SHA-256
// over the relying party, its origins (sorted) and each passkey's credential
// id and COSE key (sorted by credential id). Names and the generation time
// are left out: renaming a passkey changes nothing an executor checks.
func KeysDigest(k *warrant.Keys) string {
	h := sha256.New()
	field := func(b []byte) {
		h.Write(b)
		h.Write([]byte{0})
	}
	field([]byte("seamless warrant keys digest v1"))
	field([]byte(k.RPID))
	origins := slices.Clone(k.Origins)
	slices.Sort(origins)
	for _, o := range origins {
		field([]byte(o))
	}
	field(nil)
	passkeys := slices.Clone(k.Passkeys)
	slices.SortFunc(passkeys, func(a, b warrant.Passkey) int { return bytes.Compare(a.CredentialID, b.CredentialID) })
	for _, p := range passkeys {
		field([]byte(base64.RawURLEncoding.EncodeToString(p.CredentialID)))
		field([]byte(base64.RawURLEncoding.EncodeToString(p.COSEKey)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ExportRecord is the last export, as RecordExport stored it.
type ExportRecord struct {
	Digest   string    `json:"digest"`
	At       time.Time `json:"at"`
	Passkeys int       `json:"passkeys"`
}

// RecordExport stores e as the last export, made at at.
func RecordExport(ctx context.Context, db *sql.DB, e Export, at time.Time) error {
	raw, err := json.Marshal(ExportRecord{Digest: e.Digest, At: at.UTC().Truncate(time.Second), Passkeys: len(e.Keys.Passkeys)})
	if err != nil {
		return err
	}
	return store.SetSetting(ctx, db, SettingKeysExport, string(raw))
}

// LastExport is the last export's record; ok is false when none was made.
func LastExport(ctx context.Context, db *sql.DB) (ExportRecord, bool, error) {
	raw, found, err := store.GetSetting(ctx, db, SettingKeysExport)
	if err != nil || !found {
		return ExportRecord{}, false, err
	}
	var rec ExportRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return ExportRecord{}, false, fmt.Errorf("warrants: the last keys export's record: %w", err)
	}
	return rec, true, nil
}

// ExportState is whether the executors' pinned keys are current: what the
// last export pinned against what an export would pin now.
type ExportState struct {
	// Current is what an export would pin now.
	Current Export
	// Last is the last export, Exported false when none was recorded.
	Last     ExportRecord
	Exported bool
	// Changed says the last export pinned something else than an export
	// would now: a passkey was added or removed, or the relying party or
	// its origins changed. Executors pinning it should re-pin.
	Changed bool
}

// KeysExportState compares the last export with what an export would pin
// now.
func KeysExportState(ctx context.Context, db *sql.DB, rpID string, origins []string) (ExportState, error) {
	cur, err := ExportKeys(ctx, db, rpID, origins, time.Now())
	if err != nil {
		return ExportState{}, err
	}
	st := ExportState{Current: cur}
	if st.Last, st.Exported, err = LastExport(ctx, db); err != nil {
		return ExportState{}, err
	}
	st.Changed = st.Exported && st.Last.Digest != cur.Digest
	return st, nil
}
