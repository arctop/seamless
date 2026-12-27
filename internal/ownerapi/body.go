package ownerapi

// What a request may hold, read strictly: one JSON object with exactly the
// members its address names, query parameters the address names and no
// other, a cursor this package wrote.

import (
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/validate"
	"github.com/arctop/seamless/jcs"
)

const (
	// bodySmall bounds a body that carries an id and a signature.
	bodySmall = 4 << 10
	// bodyDecide bounds a decision: 200 items of an id and a hash, a note,
	// 50 entries, a ticket and a signature fit it several times.
	bodyDecide = 64 << 10
	// maxText bounds one string of a body: the longest is a gate's note.
	maxText = 8 << 10
	// maxID bounds an id, a ticket and a cursor.
	maxID = 512
)

// errInput is a request that is not what its address takes. Its text says
// which part, and names no content.
type errInput struct{ msg string }

func (e errInput) Error() string { return e.msg }

func bad(msg string) error { return errInput{msg} }

// refuseInput answers a request that could not be read.
func refuseInput(w http.ResponseWriter, err error) {
	var in errInput
	if errors.As(err, &in) {
		refuse(w, wordInput, in.msg)
		return
	}
	refuse(w, wordInput, "")
}

// object is a request's body, read: its members, each taken once.
type object struct {
	m     map[string]any
	taken int
}

// readObject reads the body as one JSON object of at most limit bytes.
func readObject(w http.ResponseWriter, r *http.Request, limit int64) (*object, error) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return nil, bad("the request's Content-Type must be application/json")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return nil, bad("the request must be one JSON object of at most " + strconv.FormatInt(limit, 10) + " bytes")
	}
	// jcs.Parse refuses what a lenient parser would repair: a member named
	// twice, invalid UTF-8, a lone surrogate, anything after the value.
	parsed, err := jcs.Parse(raw)
	if err != nil {
		return nil, bad("the request must be one JSON object, strictly: no member twice, valid UTF-8, nothing after it")
	}
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, bad("the request must be one JSON object")
	}
	return &object{m: m}, nil
}

// readNothing reads a body that carries nothing: empty, or {}.
func readNothing(w http.ResponseWriter, r *http.Request) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodySmall))
	if body := strings.TrimSpace(string(raw)); err != nil || (body != "" && body != "{}") {
		return bad("this request carries no body")
	}
	return nil
}

// take returns the member name, counted as read.
func (o *object) take(name string) (any, error) {
	v, ok := o.m[name]
	if !ok {
		return nil, bad(`the request needs the member "` + name + `"`)
	}
	o.taken++
	return v, nil
}

// str is the member name as a string of at most limit bytes.
func (o *object) str(name string, limit int) (string, error) {
	v, err := o.take(name)
	if err != nil {
		return "", err
	}
	s, ok := v.(string)
	if !ok || len(s) > limit {
		return "", bad(`"` + name + `" must be a string of at most ` + strconv.Itoa(limit) + " bytes")
	}
	return s, nil
}

// done refuses a body that held a member no take read.
func (o *object) done(members string) error {
	if o.taken != len(o.m) {
		return bad("the request must be one JSON object of exactly: " + members)
	}
	return nil
}

// stringsOf is v as a list of at most n strings of at most limit bytes each.
func stringsOf(v any, name string, n, limit int) ([]string, error) {
	raw, ok := v.([]any)
	if !ok || len(raw) > n {
		return nil, bad(`"` + name + `" must be a list of at most ` + strconv.Itoa(n) + " strings")
	}
	out := make([]string, 0, len(raw))
	for _, e := range raw {
		s, ok := e.(string)
		if !ok || len(s) > limit {
			return nil, bad(`"` + name + `" must be a list of strings`)
		}
		out = append(out, s)
	}
	return out, nil
}

// binary decodes a member that carries bytes: base64url without padding, in
// its one spelling, between lo and hi bytes.
func binary(s, name string, lo, hi int) ([]byte, error) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(raw) < lo || len(raw) > hi {
		return nil, bad(`"` + name + `" must be base64url without padding`)
	}
	return raw, nil
}

// query reads the request's query: every parameter is one the address names
// (allowed), given once, valid UTF-8 and of at most maxID bytes.
func query(r *http.Request, allowed ...string) (map[string]string, error) {
	out := map[string]string{}
	for name, values := range r.URL.Query() {
		if !slices.Contains(allowed, name) {
			return nil, bad("this address takes no parameter of that name: it takes " + orNone(allowed))
		}
		if len(values) != 1 || len(values[0]) > maxID || !utf8.ValidString(values[0]) {
			return nil, bad(`"` + name + `" must be given once, in at most ` + strconv.Itoa(maxID) + " bytes")
		}
		out[name] = values[0]
	}
	return out, nil
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// page is a list's paging as the query asked for it.
type page struct {
	limit int
	// after is the key of the row the page starts after, "" for the start.
	after string
}

// cursorPrefix starts every cursor this version writes.
const cursorPrefix = "c1."

// cursorOf is the cursor that resumes after the row of key.
func cursorOf(key string) Cursor {
	return Cursor(cursorPrefix + base64.RawURLEncoding.EncodeToString([]byte(key)))
}

// paging reads limit and after: limit between 1 and most (def when absent).
// A cursor of another form is no place in any list.
func paging(q map[string]string, def, most int) (page, error) {
	p := page{limit: def}
	if raw, ok := q["limit"]; ok {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > most || strconv.Itoa(n) != raw {
			return p, bad(`"limit" must be a number from 1 to ` + strconv.Itoa(most))
		}
		p.limit = n
	}
	if raw, ok := q["after"]; ok {
		enc, isCursor := strings.CutPrefix(raw, cursorPrefix)
		key, err := base64.RawURLEncoding.Strict().DecodeString(enc)
		if !isCursor || err != nil || len(key) == 0 {
			return p, bad(`"after" must be a cursor a "next" of this list gave`)
		}
		p.after = string(key)
	}
	return p, nil
}

// errCursor is a cursor whose row is no longer in the list.
var errCursor = errors.New("ownerapi: the cursor's row left the list")

// cut returns the rows of all that p asks for, and the cursor of the page
// after it ("" on the last). key names a row; a cursor whose row is not in
// the list is errCursor.
func cut[T any](all []T, p page, key func(T) string) ([]T, Cursor, error) {
	start := 0
	if p.after != "" {
		i := slices.IndexFunc(all, func(row T) bool { return key(row) == p.after })
		if i < 0 {
			return nil, "", errCursor
		}
		start = i + 1
	}
	end := min(start+p.limit, len(all))
	var next Cursor
	if end < len(all) {
		next = cursorOf(key(all[end-1]))
	}
	return all[start:end], next, nil
}

// The forms a path or query value has.
var (
	// ulidForm is a ULID.
	ulidForm = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	// hashForm is a content hash.
	hashForm = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// decisionForm is a decision's name.
	decisionForm = regexp.MustCompile(`^[a-z][a-z-]{0,31}$`)
	// dayForm is a local day.
	dayForm = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// named reports whether s can be a project's name: what a path or a query
// may hand a read. Whether a project of that name exists is the read's.
func named(s string) bool {
	return s != "" && len(s) <= 128 && validate.Name(s) == nil
}
