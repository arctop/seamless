package warrant

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/jcs"
)

var (
	ulidRE         = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
	hashRE         = regexp.MustCompile(`^[0-9a-f]{64}$`)
	objectHashRE   = regexp.MustCompile(`^(sha1:[0-9a-f]{40}|sha256:[0-9a-f]{64})$`)
	executorNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	actionNameRE   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

// maxPrincipalRunes bounds the requester's principal and session strings.
const maxPrincipalRunes = 256

// ParseWarrant parses a warrant's canonical bytes strictly: Verify's
// checks 1 and 3. The bytes must be at most MaxCanonicalBytes and exactly
// their own RFC 8785 form, with every number an integer within
// +-MaxSafeInteger (else CodeNoncanonical); the object must be a
// seamless.warrant/1 with no unknown field, every field of its type, and
// every value within its rules (else CodeBadType). The error is a *Refusal.
func ParseWarrant(b []byte) (*Warrant, error) {
	v, err := canonicalValue(b, "warrant")
	if err != nil {
		return nil, err
	}
	return warrantFrom(v)
}

// ParseBatch parses a batch's canonical bytes strictly, as ParseWarrant does
// a warrant's: CodeNoncanonical, then CodeBadType.
func ParseBatch(b []byte) (*Batch, error) {
	v, err := canonicalValue(b, "batch")
	if err != nil {
		return nil, err
	}
	return batchFrom(v)
}

// canonicalValue is check 1: b parses strictly, is its own canonical form,
// and holds integers only.
func canonicalValue(b []byte, what string) (any, error) {
	if len(b) > MaxCanonicalBytes {
		return nil, refuse(CodeNoncanonical, "the %s is %d bytes, over %d", what, len(b), MaxCanonicalBytes)
	}
	v, err := jcs.Parse(b)
	if err != nil {
		return nil, refuse(CodeNoncanonical, "the %s does not parse strictly: %v", what, err)
	}
	c, err := jcs.Encode(v)
	if err != nil {
		return nil, refuse(CodeNoncanonical, "the %s does not encode: %v", what, err)
	}
	if !bytes.Equal(b, c) {
		at := 0
		for at < len(b) && at < len(c) && b[at] == c[at] {
			at++
		}
		return nil, refuse(CodeNoncanonical, "the %s's bytes are not its RFC 8785 form (they differ from byte %d)", what, at)
	}
	if err := integersOnly(v, ""); err != nil {
		return nil, refuse(CodeNoncanonical, "the %s %v", what, err)
	}
	return v, nil
}

// integersOnly reports the first number in v that is not an integer within
// +-MaxSafeInteger.
func integersOnly(v any, path string) error {
	switch x := v.(type) {
	case float64:
		if x != math.Trunc(x) || math.Abs(x) > MaxSafeInteger {
			s, err := jcs.FormatNumber(x)
			if err != nil { // jcs.Parse never yields NaN or an infinity
				return err
			}
			return fmt.Errorf("carries the number %s at %s: only integers within +-(2^53-1) are allowed", s, pathOr(path))
		}
	case []any:
		for i, e := range x {
			if err := integersOnly(e, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, k := range sortedKeys(x) {
			if err := integersOnly(x[k], path+"/"+k); err != nil {
				return err
			}
		}
	}
	return nil
}

func pathOr(path string) string {
	if path == "" {
		return "the top"
	}
	return path
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// The fields of each object, by name: true when required.
var (
	warrantFields = map[string]bool{
		"type": true, "id": true, "kind": true, "audience": true, "catalog": true, "catalog_hash": true,
		"action": true, "params": true, "target": true, "objects": true, "preconditions": true,
		"scope": false, "chain": false, "renews": false, "attachments": false, "tier": true,
		"issued_at": true, "expires_at": true, "nonce": true, "requester": true, "justification": true,
	}
	requesterFields = map[string]bool{"principal": true, "session": true, "mission": false}
	scopeFields     = map[string]bool{
		"accounts": true, "projects": true, "plans": true, "session_budget": true, "urgent": true, "renewal_period_s": true,
	}
	attachmentFields = map[string]bool{"note": true, "sha256": true}
	batchFields      = map[string]bool{"type": true, "id": true, "issued_at": true, "warrants": true}
)

// obj is one JSON object being read: a field accessor that remembers the
// first problem, so a reader states each field once and checks the error
// at the end.
type obj struct {
	m    map[string]any
	path string // for messages: "", "requester", "scope", "attachments[0]"
	code Code
	err  *Refusal
}

// openObj starts reading v as an object with exactly the fields spec names
// (true: required).
func openObj(v any, path string, code Code, spec map[string]bool) *obj {
	o := &obj{path: path, code: code}
	m, ok := v.(map[string]any)
	if !ok {
		o.fail("%s is %s, not an object", o.where(""), jsonKind(v))
		return o
	}
	o.m = m
	for _, k := range sortedKeys(m) {
		if _, known := spec[k]; !known {
			o.fail("unknown field %q%s", k, o.in())
			return o
		}
	}
	for _, k := range sortedKeys(spec) {
		if _, present := m[k]; spec[k] && !present {
			o.fail("missing field %q%s", k, o.in())
			return o
		}
	}
	return o
}

func (o *obj) fail(format string, args ...any) {
	if o.err == nil {
		o.err = refuse(o.code, format, args...)
	}
}

func (o *obj) in() string {
	if o.path == "" {
		return ""
	}
	return " in " + o.path
}

func (o *obj) where(field string) string {
	switch {
	case o.path == "" && field == "":
		return "the value"
	case o.path == "":
		return field
	case field == "":
		return o.path
	default:
		return o.path + "." + field
	}
}

func (o *obj) has(field string) bool {
	if o.err != nil {
		return false
	}
	_, ok := o.m[field]
	return ok
}

func (o *obj) str(field string) string {
	if o.err != nil {
		return ""
	}
	s, ok := o.m[field].(string)
	if !ok {
		o.fail("%s is %s, not a string", o.where(field), jsonKind(o.m[field]))
	}
	return s
}

func (o *obj) matching(field string, re *regexp.Regexp, rule string) string {
	s := o.str(field)
	if o.err == nil && !re.MatchString(s) {
		o.fail("%s %q is not %s", o.where(field), s, rule)
	}
	return s
}

func (o *obj) oneOf(field string, allowed ...string) string {
	s := o.str(field)
	if o.err == nil && !slices.Contains(allowed, s) {
		o.fail("%s %q is not one of %s", o.where(field), s, strings.Join(allowed, ", "))
	}
	return s
}

func (o *obj) runes(field string, lo, hi int) string {
	s := o.str(field)
	if n := utf8.RuneCountInString(s); o.err == nil && (n < lo || n > hi) {
		o.fail("%s is %d characters, want %d to %d", o.where(field), n, lo, hi)
	}
	return s
}

func (o *obj) integer(field string, lo, hi int64) int64 {
	if o.err != nil {
		return 0
	}
	f, ok := o.m[field].(float64)
	if !ok {
		o.fail("%s is %s, not an integer", o.where(field), jsonKind(o.m[field]))
		return 0
	}
	n := int64(f) // integersOnly has already held f to an exact integer
	if n < lo || n > hi {
		o.fail("%s is %d, want %d to %d", o.where(field), n, lo, hi)
	}
	return n
}

func (o *obj) boolean(field string) bool {
	if o.err != nil {
		return false
	}
	b, ok := o.m[field].(bool)
	if !ok {
		o.fail("%s is %s, not true or false", o.where(field), jsonKind(o.m[field]))
	}
	return b
}

func (o *obj) object(field string) map[string]any {
	if o.err != nil {
		return nil
	}
	m, ok := o.m[field].(map[string]any)
	if !ok {
		o.fail("%s is %s, not an object", o.where(field), jsonKind(o.m[field]))
	}
	return m
}

func (o *obj) strings(field string) []string {
	if o.err != nil {
		return nil
	}
	arr, ok := o.m[field].([]any)
	if !ok {
		o.fail("%s is %s, not an array", o.where(field), jsonKind(o.m[field]))
		return nil
	}
	out := make([]string, 0, len(arr))
	for i, e := range arr {
		s, ok := e.(string)
		if !ok {
			o.fail("%s[%d] is %s, not a string", o.where(field), i, jsonKind(e))
			return nil
		}
		out = append(out, s)
	}
	return out
}

func (o *obj) stringMap(field string) map[string]string {
	m := o.object(field)
	if o.err != nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for _, k := range sortedKeys(m) {
		s, ok := m[k].(string)
		if !ok {
			o.fail("%s.%s is %s, not a string", o.where(field), k, jsonKind(m[k]))
			return nil
		}
		out[k] = s
	}
	return out
}

func (o *obj) time(field string) time.Time {
	s := o.str(field)
	if o.err != nil {
		return time.Time{}
	}
	t, err := time.Parse(timeLayout, s)
	if err != nil || t.Format(timeLayout) != s {
		o.fail("%s %q is not a UTC time to the second (2006-01-02T15:04:05Z)", o.where(field), s)
	}
	return t
}

// jsonKind names a parsed value's JSON type for a message.
func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case float64:
		return "a number"
	case string:
		return "a string"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("a %T", v)
}

// warrantFrom is check 3 over a canonical value.
func warrantFrom(v any) (*Warrant, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse(CodeBadType, "the warrant is %s, not an object", jsonKind(v))
	}
	if t, _ := m["type"].(string); t != TypeWarrant {
		return nil, refuse(CodeBadType, "type is %s, not %q", describe(m["type"]), TypeWarrant)
	}
	if err := valueRules(m, "", true); err != nil {
		return nil, err
	}
	o := openObj(m, "", CodeBadType, warrantFields)
	w := &Warrant{
		ID:          o.matching("id", ulidRE, "a ULID"),
		Kind:        o.oneOf("kind", KindAction, KindScope),
		Audience:    o.matching("audience", executorNameRE, "an executor name ([a-z][a-z0-9-]{0,63})"),
		Catalog:     o.matching("catalog", executorNameRE, "a catalog name ([a-z][a-z0-9-]{0,63})"),
		CatalogHash: o.matching("catalog_hash", hashRE, "64 lowercase hex digits"),
		Action:      o.matching("action", actionNameRE, "an action name ([a-z][a-z0-9_]{0,63})"),
		Params:      o.object("params"),
		Target:      o.stringMap("target"),
		Objects:     o.stringMap("objects"),
	}
	w.Preconditions = o.strings("preconditions")
	w.Tier = o.oneOf("tier", TierAutomatic, TierSigned)
	w.IssuedAt = o.time("issued_at")
	w.ExpiresAt = o.time("expires_at")
	w.Nonce = o.str("nonce")
	w.Justification = o.runes("justification", 0, MaxJustificationRunes)
	if o.err != nil {
		return nil, o.err
	}
	for _, k := range sortedKeys(w.Objects) {
		if !objectHashRE.MatchString(w.Objects[k]) {
			return nil, refuse(CodeBadType, "objects.%s %q is not sha1:<40 hex> or sha256:<64 hex>", k, w.Objects[k])
		}
	}
	if nonce, err := base64.RawURLEncoding.Strict().DecodeString(w.Nonce); err != nil || len(nonce) != 32 {
		return nil, refuse(CodeBadType, "nonce %q is not 32 bytes in base64url without padding", w.Nonce)
	}
	if !w.ExpiresAt.After(w.IssuedAt) {
		return nil, refuse(CodeBadType, "expires_at %s is not after issued_at %s", FormatTime(w.ExpiresAt), FormatTime(w.IssuedAt))
	}
	if p, err := jcs.Encode(w.Params); err != nil || len(p) > MaxParamsBytes {
		return nil, refuse(CodeBadType, "params are %d bytes in canonical form, over %d", len(p), MaxParamsBytes)
	}
	if err := w.readRequester(m["requester"]); err != nil {
		return nil, err
	}
	if err := w.readScope(o, m); err != nil {
		return nil, err
	}
	if o.has("attachments") {
		if err := w.readAttachments(m["attachments"]); err != nil {
			return nil, err
		}
	}
	return w, nil
}

func (w *Warrant) readRequester(v any) error {
	r := openObj(v, "requester", CodeBadType, requesterFields)
	w.Requester.Principal = r.runes("principal", 1, maxPrincipalRunes)
	w.Requester.Session = r.runes("session", 1, maxPrincipalRunes)
	if r.has("mission") {
		w.Requester.Mission = r.runes("mission", 1, MaxMissionRunes)
	}
	if r.err != nil {
		return r.err
	}
	return nil
}

// readScope reads the fields that exist only on a scope warrant (scope and
// chain, both required there, and the optional renews) and refuses them on
// an action warrant.
func (w *Warrant) readScope(o *obj, m map[string]any) error {
	if w.Kind == KindAction {
		for _, f := range []string{"scope", "chain", "renews"} {
			if o.has(f) {
				return refuse(CodeBadType, "%s is only for a scope warrant, and this one's kind is action", f)
			}
		}
		return nil
	}
	for _, f := range []string{"scope", "chain"} {
		if !o.has(f) {
			return refuse(CodeBadType, "a scope warrant needs %s", f)
		}
	}
	w.Chain = o.matching("chain", ulidRE, "a ULID")
	if o.has("renews") {
		w.Renews = o.matching("renews", ulidRE, "a ULID")
	}
	if o.err != nil {
		return o.err
	}
	s := openObj(m["scope"], "scope", CodeBadType, scopeFields)
	w.Scope = &Scope{
		Accounts:       s.strings("accounts"),
		Projects:       s.strings("projects"),
		Plans:          s.strings("plans"),
		SessionBudget:  s.integer("session_budget", 0, MaxSafeInteger),
		Urgent:         s.boolean("urgent"),
		RenewalPeriodS: s.integer("renewal_period_s", 0, MaxSafeInteger),
	}
	if s.err != nil {
		return s.err
	}
	return nil
}

func (w *Warrant) readAttachments(v any) error {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return refuse(CodeBadType, "attachments is %s; when present it is a non-empty array", describe(v))
	}
	for i, e := range arr {
		a := openObj(e, fmt.Sprintf("attachments[%d]", i), CodeBadType, attachmentFields)
		att := Attachment{Note: a.matching("note", ulidRE, "a ULID"), SHA256: a.matching("sha256", hashRE, "64 lowercase hex digits")}
		if a.err != nil {
			return a.err
		}
		w.Attachments = append(w.Attachments, att)
	}
	return nil
}

// batchFrom is check 3 for a batch.
func batchFrom(v any) (*Batch, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse(CodeBadType, "the batch is %s, not an object", jsonKind(v))
	}
	if t, _ := m["type"].(string); t != TypeBatch {
		return nil, refuse(CodeBadType, "the batch's type is %s, not %q", describe(m["type"]), TypeBatch)
	}
	if err := valueRules(m, "", false); err != nil {
		return nil, err
	}
	o := openObj(m, "batch", CodeBadType, batchFields)
	b := &Batch{ID: o.matching("id", ulidRE, "a ULID"), IssuedAt: o.time("issued_at"), Warrants: o.strings("warrants")}
	if o.err != nil {
		return nil, o.err
	}
	if len(b.Warrants) == 0 {
		return nil, refuse(CodeBadType, "the batch lists no warrant")
	}
	seen := make(map[string]bool, len(b.Warrants))
	for _, h := range b.Warrants {
		if !hashRE.MatchString(h) {
			return nil, refuse(CodeBadType, "the batch lists %q, not a warrant hash (64 lowercase hex digits)", h)
		}
		if seen[h] {
			return nil, refuse(CodeBadType, "the batch lists %s twice", h)
		}
		seen[h] = true
	}
	return b, nil
}

// describe names a value for a message: a string quoted, anything else by
// its JSON type.
func describe(v any) string {
	if s, ok := v.(string); ok {
		return fmt.Sprintf("%q", s)
	}
	if v == nil {
		return "absent"
	}
	return jsonKind(v)
}

// valueRules holds every string and member name in a document to the
// version 1 rules: names are non-empty printable ASCII; strings carry no
// control character (U+0000 to U+001F, U+007F to U+009F) and no bidi
// override or isolate (U+202A to U+202E, U+2066 to U+2069). A warrant's
// top-level justification alone may hold "\n" (newlineInJustification).
func valueRules(v any, path string, newlineInJustification bool) error {
	switch x := v.(type) {
	case string:
		allowNewline := newlineInJustification && path == "/justification"
		for i, r := range x {
			if r == '\n' && allowNewline {
				continue
			}
			if forbiddenRune(r) {
				return refuse(CodeBadType, "the string at %s holds %U at byte %d: controls and bidi overrides are not allowed", pathOr(path), r, i)
			}
		}
	case []any:
		for i, e := range x {
			if err := valueRules(e, fmt.Sprintf("%s[%d]", path, i), newlineInJustification); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, k := range sortedKeys(x) {
			if !printableASCII(k) {
				return refuse(CodeBadType, "the member name %q at %s is not printable ASCII", k, pathOr(path))
			}
			if err := valueRules(x[k], path+"/"+k, newlineInJustification); err != nil {
				return err
			}
		}
	}
	return nil
}

// forbiddenRune is a character no version 1 string may carry.
func forbiddenRune(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func printableASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
