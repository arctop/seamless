package console

// The warrant page's fields (design note WR1 section 5, "How the console
// renders a catalog"): every one read from the canonical bytes the owner
// signs, or from the catalog version those bytes name by hash, and rendered as
// structured data -- nothing on the page is a template an executor or a
// requester wrote. Strings are shown monospace with their controls, bidi
// overrides and invisible format characters drawn as marked escapes, so text
// that would reorder or hide itself on screen reads as what it is; the
// justification is a quote headed "The requester's words"; the hash is hex in
// groups.

import (
	"fmt"
	"html/template"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/jcs"
	"github.com/arctop/seamless/warrant"
)

// wrEscaped reports whether r is drawn as an escape rather than as itself:
// a control (C0, DEL, C1), a bidi embedding, override, isolate or mark, a
// line or paragraph separator, or another invisible format character (zero
// width spaces and joiners, the byte-order mark, the word joiner).
func wrEscaped(r rune) bool {
	switch {
	case unicode.IsControl(r):
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
		return true
	case r == 0x2028 || r == 0x2029:
		return true
	case unicode.Is(unicode.Cf, r):
		return true
	}
	return false
}

// wrEscape is the escape r is drawn as: JSON's short forms for tab, line feed
// and carriage return, \uXXXX (lowercase hex) for every other.
func wrEscape(r rune) string {
	switch r {
	case '\t':
		return `\t`
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	}
	if r > 0xffff {
		return fmt.Sprintf(`\U%08x`, r)
	}
	return fmt.Sprintf(`\u%04x`, r)
}

// wrShown renders s for the page: HTML-escaped, with every rune wrEscaped
// names (and every byte that is not UTF-8) drawn as a marked escape, a
// <span class="wr-esc"> whose title says what it stands for. keepNewlines
// leaves line feeds as they are, for the justification's quote, whose lines
// are the requester's own.
func wrShown(s string, keepNewlines bool) template.HTML {
	var b strings.Builder
	esc := func(text, title string) {
		b.WriteString(`<span class="wr-esc" title="`)
		b.WriteString(template.HTMLEscapeString(title))
		b.WriteString(`">`)
		b.WriteString(template.HTMLEscapeString(text))
		b.WriteString(`</span>`)
	}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			esc(fmt.Sprintf(`\x%02x`, s[i]), "a byte that is not UTF-8")
		case r == '\n' && keepNewlines:
			b.WriteByte('\n')
		case wrEscaped(r):
			esc(wrEscape(r), fmt.Sprintf("U+%04X, an invisible or reordering character, drawn as an escape", r))
		default:
			b.WriteString(template.HTMLEscapeString(s[i : i+size]))
		}
		i += size
	}
	return template.HTML(b.String())
}

// wrPlain is wrShown as plain text, for the JSON a script reads and for
// the CLI: the same escapes, unmarked.
func wrPlain(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case wrEscaped(r):
			b.WriteString(wrEscape(r))
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// wrGroups splits a hex string into groups of n, the way the page shows a
// hash.
func wrGroups(hex string, n int) []string {
	var out []string
	for len(hex) > n {
		out = append(out, hex[:n])
		hex = hex[n:]
	}
	if hex != "" {
		out = append(out, hex)
	}
	return out
}

// wrField is one key and value of a warrant's params or target, or one of
// the scope's fields.
type wrField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// String says the value is a JSON string, shown without quotes; any
	// other value is shown as its canonical JSON.
	String bool `json:"string"`
	// Description is the parameter's description in the catalog, when it
	// declares one (none of the version 1 schema does: kept for a field
	// that names itself).
	Description string `json:"description,omitempty"`
}

// NameHTML and ValueHTML are the field drawn for the page.
func (f wrField) NameHTML() template.HTML  { return wrShown(f.Name, false) }
func (f wrField) ValueHTML() template.HTML { return wrShown(f.Value, false) }

// wrObject is one of a warrant's objects: an exact hash of something the
// executor re-checks before it acts.
type wrObject struct {
	Name   string   `json:"name"`
	Alg    string   `json:"alg"`
	Hex    string   `json:"hex"`
	Groups []string `json:"-"`
}

// NameHTML is the object's key drawn for the page.
func (o wrObject) NameHTML() template.HTML { return wrShown(o.Name, false) }

// wrPrecondition is one precondition the executor checks immediately before
// acting, with the catalog's description of it.
type wrPrecondition struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

func (p wrPrecondition) IDHTML() template.HTML          { return wrShown(p.ID, false) }
func (p wrPrecondition) DescriptionHTML() template.HTML { return wrShown(p.Description, false) }

// wrFieldsOf lists an object's members in key order, each value shown as a
// string when it is one and as canonical JSON otherwise.
func wrFieldsOf(m map[string]any) []wrField {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]wrField, 0, len(keys))
	for _, k := range keys {
		f := wrField{Name: k}
		switch v := m[k].(type) {
		case string:
			f.Value, f.String = v, true
		default:
			b, err := jcs.Encode(v)
			if err != nil {
				f.Value = fmt.Sprintf("(a value no canonical form carries: %v)", err)
			} else {
				f.Value = string(b)
			}
		}
		out = append(out, f)
	}
	return out
}

// wrStringFields is wrFieldsOf for an object of strings.
func wrStringFields(m map[string]string) []wrField {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]wrField, 0, len(keys))
	for _, k := range keys {
		out = append(out, wrField{Name: k, Value: m[k], String: true})
	}
	return out
}

// wrObjectsOf lists a warrant's objects in key order, each hash split at its
// algorithm and grouped.
func wrObjectsOf(m map[string]string) []wrObject {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]wrObject, 0, len(keys))
	for _, k := range keys {
		alg, hex, ok := strings.Cut(m[k], ":")
		if !ok {
			alg, hex = "", m[k]
		}
		out = append(out, wrObject{Name: k, Alg: alg, Hex: hex, Groups: wrGroups(hex, 8)})
	}
	return out
}

// wrScope is a scope warrant's grant, as the page lists it.
type wrScope struct {
	Accounts       []string `json:"accounts"`
	Projects       []string `json:"projects"`
	Plans          []string `json:"plans"`
	SessionBudget  int64    `json:"session_budget"`
	Urgent         bool     `json:"urgent"`
	RenewalPeriodS int64    `json:"renewal_period_s"`
}

// wrScopeOf is s for the page, nil for an action warrant.
func wrScopeOf(s *warrant.Scope) *wrScope {
	if s == nil {
		return nil
	}
	return &wrScope{Accounts: s.Accounts, Projects: s.Projects, Plans: s.Plans, SessionBudget: s.SessionBudget,
		Urgent: s.Urgent, RenewalPeriodS: s.RenewalPeriodS}
}

// wrPreconditionsOf pairs the warrant's precondition ids with the
// descriptions its catalog version gives them (a is nil when that version is
// not recorded: the ids alone).
func wrPreconditionsOf(ids []string, a *warrant.Action) []wrPrecondition {
	out := make([]wrPrecondition, 0, len(ids))
	for _, id := range ids {
		p := wrPrecondition{ID: id}
		if a != nil {
			for _, d := range a.Preconditions {
				if d.ID == id {
					p.Description = d.Description
				}
			}
		}
		out = append(out, p)
	}
	return out
}
