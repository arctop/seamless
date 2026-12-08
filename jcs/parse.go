package jcs

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Parse parses one JSON value strictly and returns it as a tree of the types
// encoding/json decodes into an interface value:
//
//	null    nil
//	true    bool
//	number  float64
//	string  string
//	array   []any
//	object  map[string]any
//
// Whitespace between tokens is allowed, as RFC 8259 allows it; only the
// value is returned, so whitespace is not part of the canonical form. Parse
// refuses invalid UTF-8, lone surrogate escapes, duplicate member names,
// numbers outside the double range, nesting deeper than MaxDepth, and any
// bytes after the value (the package comment lists the errors).
func Parse(data []byte) (any, error) {
	p := decoder{data: data}
	p.space()
	v, err := p.value(0)
	if err != nil {
		return nil, err
	}
	p.space()
	if p.pos != len(p.data) {
		return nil, p.errorf(ErrSyntax, "unexpected %s after the value", p.describe())
	}
	return v, nil
}

type decoder struct {
	data []byte
	pos  int
}

// errorf wraps sentinel with the decoder's offset and a detail.
func (p *decoder) errorf(sentinel error, format string, args ...any) error {
	return fmt.Errorf("%w: at byte %d: %s", sentinel, p.pos, fmt.Sprintf(format, args...))
}

// describe names the byte at the current offset, for an error.
func (p *decoder) describe() string {
	if p.pos >= len(p.data) {
		return "end of input"
	}
	c := p.data[p.pos]
	if c >= 0x20 && c < 0x7f {
		return strconv.QuoteRune(rune(c))
	}
	return fmt.Sprintf("byte 0x%02x", c)
}

// space skips the four whitespace characters RFC 8259 allows.
func (p *decoder) space() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *decoder) value(depth int) (any, error) {
	if p.pos >= len(p.data) {
		return nil, p.errorf(ErrSyntax, "unexpected end of input, want a value")
	}
	switch c := p.data[p.pos]; {
	case c == '{':
		return p.object(depth + 1)
	case c == '[':
		return p.array(depth + 1)
	case c == '"':
		return p.string()
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	case c == 't':
		return true, p.literal("true")
	case c == 'f':
		return false, p.literal("false")
	case c == 'n':
		return nil, p.literal("null")
	default:
		return nil, p.errorf(ErrSyntax, "unexpected %s, want a value", p.describe())
	}
}

func (p *decoder) literal(word string) error {
	if !strings.HasPrefix(string(p.data[p.pos:min(len(p.data), p.pos+len(word))]), word) {
		return p.errorf(ErrSyntax, "invalid literal, want %q", word)
	}
	p.pos += len(word)
	return nil
}

func (p *decoder) object(depth int) (any, error) {
	if depth > MaxDepth {
		return nil, p.errorf(ErrDepth, "more than %d levels", MaxDepth)
	}
	p.pos++ // {
	obj := map[string]any{}
	p.space()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		return obj, nil
	}
	for {
		p.space()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return nil, p.errorf(ErrSyntax, "unexpected %s, want a member name", p.describe())
		}
		at := p.pos
		name, err := p.string()
		if err != nil {
			return nil, err
		}
		if _, dup := obj[name]; dup {
			p.pos = at
			return nil, p.errorf(ErrDuplicateKey, "%q appears twice", name)
		}
		p.space()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return nil, p.errorf(ErrSyntax, "unexpected %s, want ':'", p.describe())
		}
		p.pos++
		p.space()
		v, err := p.value(depth)
		if err != nil {
			return nil, err
		}
		obj[name] = v
		p.space()
		if p.pos >= len(p.data) {
			return nil, p.errorf(ErrSyntax, "unexpected end of input in an object")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return obj, nil
		default:
			return nil, p.errorf(ErrSyntax, "unexpected %s, want ',' or '}'", p.describe())
		}
	}
}

func (p *decoder) array(depth int) (any, error) {
	if depth > MaxDepth {
		return nil, p.errorf(ErrDepth, "more than %d levels", MaxDepth)
	}
	p.pos++ // [
	arr := []any{}
	p.space()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return arr, nil
	}
	for {
		p.space()
		v, err := p.value(depth)
		if err != nil {
			return nil, err
		}
		arr = append(arr, v)
		p.space()
		if p.pos >= len(p.data) {
			return nil, p.errorf(ErrSyntax, "unexpected end of input in an array")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return arr, nil
		default:
			return nil, p.errorf(ErrSyntax, "unexpected %s, want ',' or ']'", p.describe())
		}
	}
}

// string reads a string token, the opening quote at p.pos.
func (p *decoder) string() (string, error) {
	p.pos++ // "
	var b strings.Builder
	for {
		if p.pos >= len(p.data) {
			return "", p.errorf(ErrSyntax, "unterminated string")
		}
		c := p.data[p.pos]
		switch {
		case c == '"':
			p.pos++
			return b.String(), nil
		case c == '\\':
			r, err := p.escape()
			if err != nil {
				return "", err
			}
			b.WriteRune(r)
		case c < 0x20:
			return "", p.errorf(ErrSyntax, "control character 0x%02x in a string must be escaped", c)
		case c < utf8.RuneSelf:
			b.WriteByte(c)
			p.pos++
		default:
			r, size := utf8.DecodeRune(p.data[p.pos:])
			if r == utf8.RuneError && size <= 1 {
				return "", p.errorf(ErrInvalidUTF8, "byte 0x%02x", c)
			}
			b.Write(p.data[p.pos : p.pos+size])
			p.pos += size
		}
	}
}

// escape reads one escape sequence, the backslash at p.pos, and returns the
// character it stands for. A surrogate pair is two \u escapes read as one.
func (p *decoder) escape() (rune, error) {
	if p.pos+1 >= len(p.data) {
		return 0, p.errorf(ErrSyntax, "unterminated escape")
	}
	c := p.data[p.pos+1]
	if r, ok := simpleEscape(c); ok {
		p.pos += 2
		return r, nil
	}
	if c != 'u' {
		return 0, p.errorf(ErrSyntax, "invalid escape \\%c", c)
	}
	r, err := p.hex4()
	if err != nil {
		return 0, err
	}
	switch {
	case utf16.IsSurrogate(r) && r >= 0xdc00:
		p.pos -= 6
		return 0, p.errorf(ErrLoneSurrogate, "\\u%04x is a low surrogate with no high surrogate before it", r)
	case !utf16.IsSurrogate(r):
		return r, nil
	}
	// A high surrogate: a low one must follow at once.
	if p.pos+1 >= len(p.data) || p.data[p.pos] != '\\' || p.data[p.pos+1] != 'u' {
		return 0, p.errorf(ErrLoneSurrogate, "\\u%04x is a high surrogate with no low surrogate after it", r)
	}
	low, err := p.hex4()
	if err != nil {
		return 0, err
	}
	if low < 0xdc00 || low > 0xdfff {
		p.pos -= 6
		return 0, p.errorf(ErrLoneSurrogate, "\\u%04x is a high surrogate followed by \\u%04x", r, low)
	}
	return utf16.DecodeRune(r, low), nil
}

// simpleEscape is the character a one-letter escape (\" \\ \/ \b \f \n \r \t)
// stands for.
func simpleEscape(c byte) (rune, bool) {
	switch c {
	case '"', '\\', '/':
		return rune(c), true
	case 'b':
		return '\b', true
	case 'f':
		return '\f', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	}
	return 0, false
}

// hex4 reads "\uXXXX" at p.pos and returns the code unit.
func (p *decoder) hex4() (rune, error) {
	if p.pos+6 > len(p.data) {
		return 0, p.errorf(ErrSyntax, "truncated \\u escape")
	}
	var r rune
	for _, c := range p.data[p.pos+2 : p.pos+6] {
		var d byte
		switch {
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			d = c - 'A' + 10
		default:
			return 0, p.errorf(ErrSyntax, "invalid hex digit %q in a \\u escape", c)
		}
		r = r<<4 | rune(d)
	}
	p.pos += 6
	return r, nil
}

// number reads a number token: -?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?
func (p *decoder) number() (any, error) {
	start := p.pos
	digits := func() int {
		n := 0
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
			n++
		}
		return n
	}
	if p.data[p.pos] == '-' {
		p.pos++
	}
	switch {
	case p.pos < len(p.data) && p.data[p.pos] == '0':
		p.pos++
	case digits() == 0:
		return nil, p.errorf(ErrSyntax, "invalid number, want a digit")
	}
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		p.pos++
		if digits() == 0 {
			return nil, p.errorf(ErrSyntax, "invalid number, want a digit after '.'")
		}
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		if digits() == 0 {
			return nil, p.errorf(ErrSyntax, "invalid number, want a digit in the exponent")
		}
	}
	text := string(p.data[start:p.pos])
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		p.pos = start
		return nil, p.errorf(ErrNumber, "%s is outside the double range", text)
	}
	return f, nil
}
