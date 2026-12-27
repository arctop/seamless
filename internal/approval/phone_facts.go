package approval

// The canonical form of a request's facts (plan:phone-app, design section 5).
//
// A paired phone draws an access request from these bytes and binds their
// hash in the decision it signs, so what the owner read and what the server
// verifies are the same bytes. The digest a passkey, a Touch ID key and the
// terminal bind (digestOf) stays what it was, and is one of the members.
//
// The two differ in one way that matters: digestOf hashes encoding/json's
// output, which writes invalid UTF-8 as U+FFFD, so two requests that differ
// only there have one digest. The canonical form refuses such a request.

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/jcs"
)

// phoneFactsVersion is the version of the canonical form, which its "v"
// member states. Its members and their forms are frozen: another member, or
// another form of one, is a new version, and a phone that does not know it
// decides nothing.
const phoneFactsVersion = "1"

// ErrFactsDigest is a request's facts whose digest is not theirs: facts
// changed after they were read, or built by hand.
var ErrFactsDigest = errors.New("the facts do not carry their own digest")

// CanonicalFacts is the canonical bytes (RFC 8785, the jcs package) of f:
// every member of Facts under its JSON name, and "v", the version. A value is
// a string, a list or an object and nothing else, so a parser has no number,
// boolean or null to read two ways:
//
//   - text is itself, "" where there is none;
//   - a number (pid, uid) is its decimal digits;
//   - a time is PhoneTime, a flag (locked) PhoneFlag;
//   - warnings is a list of {"code","text"} in the order they are shown, and
//     access_choices a list of the words, both [] for none;
//   - carry is {"home","holds","write_to"}, and {} for a request that states
//     none: a home of "" is the global scope, which is not the same.
//
// No member is ever left out. Text that is not valid UTF-8 is an error, never
// repaired, and so are facts that do not carry their own digest.
func CanonicalFacts(f Facts) ([]byte, error) {
	if f.Digest == "" || f.Digest != digestOf(f) {
		return nil, fmt.Errorf("approval.CanonicalFacts: %s: %w", f.ID, ErrFactsDigest)
	}
	warnings := make([]any, 0, len(f.Warnings))
	for _, w := range f.Warnings {
		warnings = append(warnings, map[string]any{"code": w.Code, "text": w.Text})
	}
	carry := map[string]any{}
	if c := f.Carry; c != nil {
		carry = map[string]any{"home": c.Home, "holds": phoneList(c.Holds), "write_to": phoneList(c.WriteTo)}
	}
	b, err := jcs.Encode(map[string]any{
		"v":              phoneFactsVersion,
		"id":             f.ID,
		"short_id":       f.Short,
		"project":        f.Project,
		"isolation":      f.Isolation,
		"access":         f.Access,
		"kind":           f.Kind,
		"program":        f.Program,
		"agent":          f.Agent,
		"pid":            strconv.FormatInt(int64(f.PID), 10),
		"uid":            strconv.FormatUint(uint64(f.UID), 10),
		"session":        f.Session,
		"session_id":     f.SessionID,
		"cwd":            f.CWD,
		"repo":           f.Repo,
		"model":          f.Model,
		"reason":         f.Reason,
		"warnings":       warnings,
		"requested_at":   PhoneTime(f.RequestedAt),
		"expires_at":     PhoneTime(f.ExpiresAt),
		"digest":         f.Digest,
		"from":           f.From,
		"carry":          carry,
		"access_choices": phoneList(f.AccessChoices),
		"asked_access":   f.AskedAccess,
		"read_write":     f.ReadWrite,
		"locked":         PhoneFlag(f.Locked),
		"account":        f.Account,
	})
	if err != nil {
		return nil, fmt.Errorf("approval.CanonicalFacts: %s: %w", f.ID, err)
	}
	return b, nil
}

// PhoneTime is a time as the bytes a phone signs write it: RFC 3339 in UTC
// with nine digits of fraction (core.TimeFormat, the store's own form), so an
// instant has one spelling and none of it is lost; "" for the zero time.
func PhoneTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return core.FormatTime(t)
}

// PhoneFlag is a yes or no as the bytes a phone signs write it: "yes" or
// "no", never left out.
func PhoneFlag(on bool) string {
	if on {
		return "yes"
	}
	return "no"
}

// phoneList is list as the canonical form takes it: never null.
func phoneList(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
