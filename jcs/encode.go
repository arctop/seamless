package jcs

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// maxExactInt is the largest integer magnitude every double holds exactly
// together with all smaller ones: 2^53.
const maxExactInt = 1 << 53

// Encode returns the canonical form of v, a tree of these Go types:
//
//	nil                                   null
//	bool                                  true or false
//	float64                               a number (FormatNumber)
//	int, int64                            a number; |v| <= 2^53, so the double is exact
//	string                                a string; must be valid UTF-8
//	[]any, []string                       an array
//	map[string]any, map[string]string     an object; names must be valid UTF-8
//
// Parse returns exactly the types in the left column's first entries, so
// Encode(Parse(b)) is the canonical form of b. Any other type, a NaN or an
// infinity, an integer too large to be a double exactly, or invalid UTF-8 is
// an error: Encode never substitutes a character or rounds a value it was
// handed.
func Encode(v any) ([]byte, error) {
	var b strings.Builder
	if err := encode(&b, v, 0); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

func encode(b *strings.Builder, v any, depth int) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case float64:
		s, err := FormatNumber(x)
		if err != nil {
			return err
		}
		b.WriteString(s)
	case int:
		return encode(b, int64(x), depth)
	case int64:
		if x > maxExactInt || x < -maxExactInt {
			return fmt.Errorf("%w: the integer %d is not exactly a double", ErrNumber, x)
		}
		return encode(b, float64(x), depth)
	case string:
		return encodeString(b, x)
	case []any:
		return encodeArray(b, len(x), func(i int) any { return x[i] }, depth)
	case []string:
		return encodeArray(b, len(x), func(i int) any { return x[i] }, depth)
	case map[string]any:
		return encodeObject(b, x, depth)
	case map[string]string:
		m := make(map[string]any, len(x))
		for k, s := range x {
			m[k] = s
		}
		return encodeObject(b, m, depth)
	default:
		return fmt.Errorf("%w: %T", ErrUnsupported, v)
	}
	return nil
}

func encodeArray(b *strings.Builder, n int, at func(int) any, depth int) error {
	if depth+1 > MaxDepth {
		return fmt.Errorf("%w: more than %d levels", ErrDepth, MaxDepth)
	}
	b.WriteByte('[')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := encode(b, at(i), depth+1); err != nil {
			return err
		}
	}
	b.WriteByte(']')
	return nil
}

// encodeObject writes m's members sorted by the UTF-16 code units of their
// names (RFC 8785 section 3.2.3).
func encodeObject(b *strings.Builder, m map[string]any, depth int) error {
	if depth+1 > MaxDepth {
		return fmt.Errorf("%w: more than %d levels", ErrDepth, MaxDepth)
	}
	type member struct {
		name string
		key  []uint16
	}
	members := make([]member, 0, len(m))
	for name := range m {
		if !utf8.ValidString(name) {
			return fmt.Errorf("%w: member name %q", ErrInvalidUTF8, name)
		}
		members = append(members, member{name: name, key: utf16.Encode([]rune(name))})
	}
	slices.SortFunc(members, func(a, c member) int { return slices.Compare(a.key, c.key) })
	b.WriteByte('{')
	for i, mb := range members {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := encodeString(b, mb.name); err != nil {
			return err
		}
		b.WriteByte(':')
		if err := encode(b, m[mb.name], depth+1); err != nil {
			return err
		}
	}
	b.WriteByte('}')
	return nil
}

// encodeString writes s as RFC 8785 section 3.2.2.2 does: '"' and '\'
// escaped, U+0000 to U+001F escaped (the five with a short form use it,
// the rest \u00xx in lowercase hex), and everything else as itself.
func encodeString(b *strings.Builder, s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%w: string %q", ErrInvalidUTF8, s)
	}
	const hexDigits = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\b':
			b.WriteString(`\b`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\f':
			b.WriteString(`\f`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xf])
		default:
			b.WriteByte(c) // valid UTF-8, checked above: copied byte for byte
		}
	}
	b.WriteByte('"')
	return nil
}

// FormatNumber writes f as ECMAScript's Number.prototype.toString does (ECMA-262,
// Number::toString), which RFC 8785 section 3.2.2.3 adopts: the shortest
// decimal digits that read back as f, in plain notation for magnitudes from
// 1e-6 up to but not including 1e21 and in exponent notation ("1e+21",
// "5e-324") outside it; zero, and negative zero, as "0". NaN and the
// infinities are ErrNumber, since JSON cannot carry them.
func FormatNumber(f float64) (string, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", fmt.Errorf("%w: %v", ErrNumber, f)
	}
	if f == 0 {
		return "0", nil
	}
	var b strings.Builder
	if f < 0 {
		b.WriteByte('-')
		f = -f
	}
	// strconv's shortest round-trip digits, the same digits ECMAScript
	// picks: "d.ddde+XX", or "de+XX" for a single digit.
	mantissa, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	e, err := strconv.Atoi(exp)
	if err != nil {
		return "", fmt.Errorf("jcs.FormatNumber: %w", err)
	}
	k := len(digits) // ECMA-262's k: the number of digits
	n := e + 1       // and n: where the decimal point falls among them
	switch {
	case k <= n && n <= 21:
		b.WriteString(digits)
		b.WriteString(strings.Repeat("0", n-k))
	case 0 < n && n <= 21:
		b.WriteString(digits[:n])
		b.WriteByte('.')
		b.WriteString(digits[n:])
	case -6 < n && n <= 0:
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", -n))
		b.WriteString(digits)
	default:
		b.WriteByte(digits[0])
		if k > 1 {
			b.WriteByte('.')
			b.WriteString(digits[1:])
		}
		b.WriteByte('e')
		if n-1 >= 0 {
			b.WriteByte('+')
		}
		b.WriteString(strconv.Itoa(n - 1))
	}
	return b.String(), nil
}
