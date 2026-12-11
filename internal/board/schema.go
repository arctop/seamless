// Package board holds the message board's typed messages (plan
// family-fences-board-warrants, MB3; design note MB1 section 3): the versioned
// control/1 and status/1 schemas, their strict validation, and their canonical
// form.
//
// A typed message carries no free text. Its fields are enums, codes, validated
// ids, times rounded to the minute and short tokens, so it belongs to the one
// metadata class (R3, store.CanReadMeta): it may cross a compartment's edge
// where text may not, a control message into a compartment and a status out of
// one (store.BoardEdge). Validation is strict: an unknown field, an unknown
// enum value, a wrong type and an unknown schema version are refused, each in
// words that say what the schema takes.
//
// The canonical form is RFC 8785 (package jcs) over the validated fields, the
// schema version included: it is what the store keeps as the message's body,
// so one meaning has one body. That ids name items that exist and that the
// sender may see is the caller's to check (Message.Task, Warrant, IDs): this
// package reads no database.
//
// It is a leaf: it imports the standard library, the public jcs package and
// the ULID parser, so the store's callers, the MCP tools and the seam CLI can
// all use it.
package board

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/arctop/seamless/jcs"
)

// Kind is a typed message's kind.
type Kind string

// Kinds.
const (
	// KindControl is a control message: an instruction about work, sent into
	// a compartment (or along any edge free text may take).
	KindControl Kind = "control"
	// KindStatus is a status message: where a piece of work stands, sent out
	// of a compartment (or along any edge free text may take).
	KindStatus Kind = "status"
)

// The schema versions this server takes, one per kind. A new version is a code
// change that takes the old and the new for one release.
const (
	SchemaControl = "control/1"
	SchemaStatus  = "status/1"
)

const (
	// MaxBytes is the most bytes a typed message's canonical form holds. The
	// board's limits (plan family-fences-board-warrants, MB5) move it into the
	// board: config block as max_typed_bytes.
	MaxBytes = 1024
	// MaxIDs is the most ids a status names in ids.
	MaxIDs = 16
)

// The enums.
var (
	// ControlVerbs are control/1's verbs, in schema order.
	ControlVerbs = []string{"pause", "resume", "wrap_up", "reread_task", "warrant_expiring", "pool_switch"}
	// PauseReasons are the reasons a pause gives.
	PauseReasons = []string{"owner_request", "budget", "warrant_expiring", "conflict", "maintenance", "other"}
	// StatusStates are status/1's states.
	StatusStates = []string{"started", "working", "waiting", "blocked", "paused", "wrapped_up", "done", "failed", "idle", "ack"}
	// StatusReasons are status/1's reason codes.
	StatusReasons = []string{"none", "gate_open", "dependency", "conflict", "test_failure", "build_failure", "budget",
		"rate_limited", "needs_review", "needs_decision", "control_received", "error"}
)

// ErrInvalid is a typed message its schema refuses. Every error Parse returns
// wraps it; its words say what the schema takes.
var ErrInvalid = errors.New("board: invalid typed message")

// tokenRe is a token field's shape: a short lower-case code (a pool's name).
var tokenRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// fieldType is how one field's value is checked and written.
type fieldType int

const (
	fULID  fieldType = iota // one ULID, written in upper case
	fULIDs                  // a list of distinct ULIDs, at most MaxIDs
	fTime                   // an RFC 3339 time, written in UTC rounded to the minute
	fInt                    // a non-negative integer
	fToken                  // a token (tokenRe)
	fBool                   // true or false
	fEnum                   // one of the field's values
)

// field is one schema field.
type field struct {
	name     string
	typ      fieldType
	required bool
	values   []string // fEnum's values
	what     string   // how a refusal names its type: "a task id"
}

func (f field) describe() string {
	if f.typ == fEnum {
		return f.name + " (one of " + strings.Join(f.values, ", ") + ")"
	}
	return f.name + " (" + f.what + ")"
}

// The fields every kind shares.
var (
	fieldTask     = field{name: "task", typ: fULID, what: "a task id"}
	fieldTaskReq  = field{name: "task", typ: fULID, required: true, what: "a task id"}
	fieldRevision = field{name: "revision", typ: fInt, what: "a revision number"}
)

// controlFields are each control/1 verb's fields after verb, in schema order.
var controlFields = map[string][]field{
	"pause": {fieldTask, {name: "until", typ: fTime, what: "a time"},
		{name: "reason", typ: fEnum, required: true, values: PauseReasons}},
	"resume":           {fieldTask},
	"wrap_up":          {fieldTask, {name: "by", typ: fTime, required: true, what: "a time"}},
	"reread_task":      {fieldTaskReq, fieldRevision},
	"warrant_expiring": {{name: "warrant", typ: fULID, required: true, what: "a warrant id"}, {name: "expires_at", typ: fTime, required: true, what: "a time"}},
	"pool_switch":      {{name: "pool", typ: fToken, required: true, what: "a pool's token"}, {name: "from", typ: fToken, what: "a pool's token"}},
}

// statusFields are status/1's fields, in schema order.
var statusFields = []field{
	{name: "state", typ: fEnum, required: true, values: StatusStates},
	{name: "reason", typ: fEnum, required: true, values: StatusReasons},
	fieldTask,
	{name: "ids", typ: fULIDs, what: fmt.Sprintf("a list of at most %d ids of tasks, notes, memories or messages", MaxIDs)},
	{name: "needs_owner", typ: fBool, what: "true or false"},
}

// Message is a typed message as Parse validated it.
type Message struct {
	Kind Kind
	// Schema is its schema version (SchemaControl, SchemaStatus).
	Schema string
	// Body is its canonical form (RFC 8785), schema included: what the store
	// keeps as the message's body.
	Body string
	// Verb is a control message's verb; State and Reason a status's.
	Verb, State, Reason string
	// Task is the task the message names, "" for none; Warrant the warrant a
	// warrant_expiring names; IDs the ids a status names. The caller checks
	// that each names an item the sender may see: this package reads no
	// database.
	Task, Warrant string
	IDs           []string
	// NeedsOwner is a status whose work waits on the owner. The owner
	// answers on the task's gate; the console draws the status with what
	// became of it.
	NeedsOwner bool
}

// SchemaFor returns kind's schema version, "" for a kind this server does not
// take.
func SchemaFor(kind Kind) string {
	switch kind {
	case KindControl:
		return SchemaControl
	case KindStatus:
		return SchemaStatus
	}
	return ""
}

// FieldOrder returns the field names of a message of kind (and, for control,
// verb) in schema order, the way a renderer lists them: verb first for a
// control message. A verb this schema does not have gives verb alone.
func FieldOrder(kind Kind, verb string) []string {
	var fields []field
	var out []string
	switch kind {
	case KindControl:
		out = append(out, "verb")
		fields = controlFields[verb]
	case KindStatus:
		fields = statusFields
	}
	for _, f := range fields {
		out = append(out, f.name)
	}
	return out
}

// Parse validates fields as a typed message of kind and returns it with its
// canonical body. fields holds the decoded JSON object's members (strings,
// float64 or integer numbers, bools, lists); "schema" may be absent, which
// means the version this server takes, or name that version. Anything else is
// ErrInvalid in words that say what the schema takes.
func Parse(kind Kind, fields map[string]any) (Message, error) {
	schema := SchemaFor(kind)
	if schema == "" {
		return Message{}, fmt.Errorf("%w: type %q is not a typed message's: control or status", ErrInvalid, kind)
	}
	if raw, ok := fields["schema"]; ok {
		s, isString := raw.(string)
		if !isString || s != schema {
			return Message{}, fmt.Errorf("%w: schema %s is not one this server takes: a %s message is %s", ErrInvalid,
				quoteValue(raw), kind, schema)
		}
	}
	m := Message{Kind: kind, Schema: schema}
	out := map[string]any{"schema": schema}
	var spec []field
	name := schema // how refusals name the schema (and, for control, the verb)
	if kind == KindControl {
		verb, err := enumValue(fields["verb"], ControlVerbs)
		if err != nil {
			if _, present := fields["verb"]; !present {
				return Message{}, fmt.Errorf("%w: %s takes verb, one of %s", ErrInvalid, schema, strings.Join(ControlVerbs, ", "))
			}
			return Message{}, fmt.Errorf("%w: %s is not a %s verb: one of %s", ErrInvalid, quoteValue(fields["verb"]), schema,
				strings.Join(ControlVerbs, ", "))
		}
		m.Verb, out["verb"] = verb, verb
		spec, name = controlFields[verb], schema+" "+verb
	} else {
		spec = statusFields
	}
	for _, key := range sortedKeys(fields) {
		if key == "schema" || (kind == KindControl && key == "verb") {
			continue
		}
		if !slices.ContainsFunc(spec, func(f field) bool { return f.name == key }) {
			return Message{}, fmt.Errorf("%w: %s takes %s; %q is not one of its fields", ErrInvalid, name, describeAll(spec), key)
		}
	}
	for _, f := range spec {
		raw, present := fields[f.name]
		if !present {
			if f.required {
				return Message{}, fmt.Errorf("%w: %s needs %s", ErrInvalid, name, f.describe())
			}
			continue
		}
		v, err := checkValue(f, raw)
		if err != nil {
			return Message{}, fmt.Errorf("%w: %s's %s must be %s", ErrInvalid, name, f.name, err.Error())
		}
		switch x := v.(type) {
		case bool:
			if !x {
				continue // false is the default: one meaning, one body
			}
		case []string:
			if len(x) == 0 {
				continue
			}
		}
		out[f.name] = v
	}
	m.fill(out)
	body, err := jcs.Encode(out)
	if err != nil {
		return Message{}, fmt.Errorf("%w: canonical form: %w", ErrInvalid, err)
	}
	if len(body) > MaxBytes {
		return Message{}, fmt.Errorf("%w: the message is %d bytes, more than the %d a typed message holds: name fewer ids",
			ErrInvalid, len(body), MaxBytes)
	}
	m.Body = string(body)
	return m, nil
}

// fill copies the validated fields the caller acts on into m.
func (m *Message) fill(out map[string]any) {
	m.Task, _ = out["task"].(string)
	m.Warrant, _ = out["warrant"].(string)
	m.IDs, _ = out["ids"].([]string)
	m.NeedsOwner, _ = out["needs_owner"].(bool)
	if m.Kind == KindStatus {
		m.State, _ = out["state"].(string)
		m.Reason, _ = out["reason"].(string)
	}
}

// checkValue checks raw against f and returns it as written into the
// canonical form, or an error that completes "<field> must be ...".
func checkValue(f field, raw any) (any, error) {
	switch f.typ {
	case fEnum:
		v, err := enumValue(raw, f.values)
		if err != nil {
			return nil, fmt.Errorf("one of %s: %s", strings.Join(f.values, ", "), quoteValue(raw))
		}
		return v, nil
	case fULID:
		v, ok := ulidValue(raw)
		if !ok {
			return nil, fmt.Errorf("%s (a ULID): %s", f.what, quoteValue(raw))
		}
		return v, nil
	case fULIDs:
		list, ok := listValue(raw)
		if !ok {
			return nil, fmt.Errorf("%s: %s", f.what, quoteValue(raw))
		}
		if len(list) > MaxIDs {
			return nil, fmt.Errorf("%s, not %d", f.what, len(list))
		}
		out := make([]string, 0, len(list))
		for i, item := range list {
			v, ok := ulidValue(item)
			if !ok {
				return nil, fmt.Errorf("%s: ids[%d] is not an id: %s", f.what, i, quoteValue(item))
			}
			if j := slices.Index(out, v); j >= 0 {
				return nil, fmt.Errorf("%s: ids[%d] repeats ids[%d]", f.what, i, j)
			}
			out = append(out, v)
		}
		return out, nil
	case fTime:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("a time (RFC 3339, as 2026-12-08T06:00:00Z): %s", quoteValue(raw))
		}
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("a time (RFC 3339, as 2026-12-08T06:00:00Z): %s", quoteValue(raw))
		}
		return t.UTC().Round(time.Minute).Format(time.RFC3339), nil
	case fInt:
		n, ok := intValue(raw)
		if !ok {
			return nil, fmt.Errorf("%s (a whole number, 0 or more): %s", f.what, quoteValue(raw))
		}
		return n, nil
	case fToken:
		s, ok := raw.(string)
		if !ok || !tokenRe.MatchString(s) {
			return nil, fmt.Errorf("%s (lower-case letters, digits, _ and -, at most 32, starting with a letter or digit): %s",
				f.what, quoteValue(raw))
		}
		return s, nil
	case fBool:
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("true or false: %s", quoteValue(raw))
		}
		return b, nil
	}
	return nil, fmt.Errorf("a value this server knows: %s", quoteValue(raw))
}

func enumValue(raw any, values []string) (string, error) {
	s, ok := raw.(string)
	if !ok || !slices.Contains(values, s) {
		return "", ErrInvalid
	}
	return s, nil
}

// ulidValue is raw as a ULID in upper case, the form every id is stored in.
func ulidValue(raw any) (string, bool) {
	s, ok := raw.(string)
	if !ok {
		return "", false
	}
	s = strings.ToUpper(strings.TrimSpace(s))
	if _, err := ulid.ParseStrict(s); err != nil {
		return "", false
	}
	return s, true
}

// listValue is raw as a list, from a decoded JSON array or a []string.
func listValue(raw any) ([]any, bool) {
	switch x := raw.(type) {
	case []any:
		return x, true
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out, true
	}
	return nil, false
}

// maxInt is the largest whole number a field takes: every double holds it
// exactly, and the canonical form writes it as itself.
const maxInt = 1 << 31

// intValue is raw as a whole number from 0 to maxInt: a decoded JSON number
// (float64) with no fraction, or a Go integer.
func intValue(raw any) (int64, bool) {
	switch x := raw.(type) {
	case float64:
		if x < 0 || x > maxInt || x != math.Trunc(x) {
			return 0, false
		}
		return int64(x), true
	case int:
		return int64(x), x >= 0 && x <= maxInt
	case int64:
		return x, x >= 0 && x <= maxInt
	}
	return 0, false
}

// quoteValue renders a refused value for a refusal: a string quoted and cut
// short, anything else by its JSON type.
func quoteValue(raw any) string {
	switch x := raw.(type) {
	case nil:
		return "nothing"
	case string:
		if len(x) > 40 {
			x = x[:40] + "..."
		}
		return strconv.Quote(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case int, int64:
		return fmt.Sprint(x)
	case []any, []string:
		return "a list"
	case map[string]any:
		return "an object"
	}
	return "a value of another type"
}

func describeAll(spec []field) string {
	parts := make([]string, 0, len(spec))
	for _, f := range spec {
		parts = append(parts, f.describe())
	}
	switch len(parts) {
	case 0:
		return "no other fields"
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// FieldValue converts a command-line value for a field of kind into the JSON
// type the schema takes, for the seam CLI's --field key=value: a revision a
// number, needs_owner a bool, ids a comma-separated list; every other field
// stays a string, and the server says what is wrong with it.
func FieldValue(kind Kind, key, raw string) (any, error) {
	raw = strings.TrimSpace(raw)
	switch {
	case kind == KindControl && key == "revision":
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("revision takes a whole number: %q", raw)
		}
		return n, nil
	case kind == KindStatus && key == "needs_owner":
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("needs_owner takes true or false: %q", raw)
		}
		return b, nil
	case kind == KindStatus && key == "ids":
		var out []string
		for id := range strings.SplitSeq(raw, ",") {
			if id = strings.TrimSpace(id); id != "" {
				out = append(out, id)
			}
		}
		return out, nil
	}
	return raw, nil
}
