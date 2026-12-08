package jcs

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// RFC 8785 section 3.2.2's example: every kind of value, numbers that change
// form, and a string with escapes to undo and to keep.
func TestCanonicalize_RFC8785Values(t *testing.T) {
	in := `{
  "numbers": [333333333.33333329, 1E30, 4.50,
              2e-3, 0.000000000000000000000000001],
  "string": "\u20ac$\u000F\u000aA'\u0042\u0022\u005c\\\"\/",
  "literals": [null, true, false]
}`
	want := `{"literals":[null,true,false],"numbers":[333333333.3333333,1e+30,4.5,0.002,1e-27],` +
		`"string":"€$\u000f\nA'B\"\\\\\"/"}`
	got, err := Canonicalize([]byte(in))
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

// RFC 8785 section 3.2.3's example: members sort by UTF-16 code units, so
// U+1F600 (a surrogate pair, D83D DE00) sorts before U+FB33, the reverse of
// their UTF-8 byte order.
func TestCanonicalize_RFC8785Sorting(t *testing.T) {
	in := `{
  "€": "Euro Sign",
  "\r": "Carriage Return",
  "דּ": "Hebrew Letter Dalet With Dagesh",
  "1": "One",
  "😀": "Emoji: Grinning Face",
  "\u0080": "Control",
  "ö": "Latin Small Letter O With Diaeresis"
}`
	want := `{"\r":"Carriage Return","1":"One","` + "\u0080" + `":"Control",` +
		`"ö":"Latin Small Letter O With Diaeresis","€":"Euro Sign",` +
		`"😀":"Emoji: Grinning Face","דּ":"Hebrew Letter Dalet With Dagesh"}`
	got, err := Canonicalize([]byte(in))
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

// RFC 8785 Appendix B: ECMAScript number serialization, by IEEE 754 bit
// pattern.
func TestFormatNumber_RFC8785AppendixB(t *testing.T) {
	cases := []struct{ bits, want string }{
		{"0000000000000000", "0"},
		{"8000000000000000", "0"},
		{"0000000000000001", "5e-324"},
		{"8000000000000001", "-5e-324"},
		{"7fefffffffffffff", "1.7976931348623157e+308"},
		{"ffefffffffffffff", "-1.7976931348623157e+308"},
		{"4340000000000000", "9007199254740992"},
		{"c340000000000000", "-9007199254740992"},
		{"4430000000000000", "295147905179352830000"},
		{"44b52d02c7e14af5", "9.999999999999997e+22"},
		{"44b52d02c7e14af6", "1e+23"},
		{"44b52d02c7e14af7", "1.0000000000000001e+23"},
		{"444b1ae4d6e2ef4e", "999999999999999700000"},
		{"444b1ae4d6e2ef4f", "999999999999999900000"},
		{"444b1ae4d6e2ef50", "1e+21"},
		{"3eb0c6f7a0b5ed8c", "9.999999999999997e-7"},
		{"3eb0c6f7a0b5ed8d", "0.000001"},
		{"41b3de4355555553", "333333333.3333332"},
		{"41b3de4355555554", "333333333.33333325"},
		{"41b3de4355555555", "333333333.3333333"},
		{"41b3de4355555556", "333333333.3333334"},
		{"41b3de4355555557", "333333333.33333343"},
		{"becbf647612f3696", "-0.0000033333333333333333"},
		{"43143ff3c1cb0959", "1424953923781206.2"},
	}
	for _, tc := range cases {
		got, err := FormatNumber(bitsFloat(t, tc.bits))
		require.NoError(t, err, tc.bits)
		require.Equal(t, tc.want, got, tc.bits)
	}
	for _, bits := range []string{"7fffffffffffffff", "7ff0000000000000", "fff0000000000000"} {
		_, err := FormatNumber(bitsFloat(t, bits))
		require.ErrorIs(t, err, ErrNumber, "NaN and the infinities have no JSON form: %s", bits)
	}
}

func bitsFloat(t *testing.T, bits string) float64 {
	t.Helper()
	raw, err := hex.DecodeString(bits)
	require.NoError(t, err)
	return math.Float64frombits(binary.BigEndian.Uint64(raw))
}

// The plain/exponent boundaries of ECMAScript's algorithm, both sides.
func TestFormatNumber_Boundaries(t *testing.T) {
	for f, want := range map[float64]string{
		1:         "1",
		-1:        "-1",
		1.5:       "1.5",
		100:       "100",
		1e20:      "100000000000000000000",
		1e21:      "1e+21",
		1.5e21:    "1.5e+21",
		1e-6:      "0.000001",
		1.5e-6:    "0.0000015",
		1e-7:      "1e-7",
		1.5e-7:    "1.5e-7",
		123456789: "123456789",
		0.1:       "0.1",
		-0.5:      "-0.5",
		1 << 53:   "9007199254740992",
	} {
		got, err := FormatNumber(f)
		require.NoError(t, err)
		require.Equal(t, want, got, "%v", f)
	}
}

// Further documents in the shape of the RFC's: nesting, empty containers,
// names that sort by code unit rather than by locale, a character left
// unnormalized, and characters JSON never needs to escape kept as
// themselves (DEL, "</script>", U+2028).
func TestCanonicalize_Documents(t *testing.T) {
	cases := []struct{ in, want string }{
		{`[56, {"d": true, "10": null, "1": [ ]}]`, `[56,{"1":[],"10":null,"d":true}]`},
		{`{"peach": "a", "péché": "b", "pêche": "c", "sin": "d"}`, `{"peach":"a","péché":"b","pêche":"c","sin":"d"}`},
		{`{"1": {"f": {"f": "hi", "F": 5}, "\n": 56.0}, "10": { }, "": "empty", "a": { }, "111": [{"e": "yes", "E": "no"}], "A": { }}`,
			`{"":"empty","1":{"\n":56,"f":{"F":5,"f":"hi"}},"10":{},"111":[{"E":"no","e":"yes"}],"A":{},"a":{}}`},
		{`{"Unnormalized Unicode": "Å"}`, "{\"Unnormalized Unicode\":\"Å\"}"},
		{`{"\u0080": "Control\u007f", "</script>": "x", "s": "  "}`,
			"{\"</script>\":\"x\",\"s\":\"  \",\"\u0080\":\"Control\u007f\"}"},
		{`"\u0000\u0001\u001f\b\t\n\f\r"`, `"\u0000\u0001\u001f\b\t\n\f\r"`},
		{`"\/"`, `"/"`},
		{` 7 `, `7`},
		{`-0`, `0`},
		{`1E2`, `100`},
		{`[]`, `[]`},
		{`{}`, `{}`},
		{`null`, `null`},
		{`"😀"`, `"😀"`},
	}
	for _, tc := range cases {
		got, err := Canonicalize([]byte(tc.in))
		require.NoError(t, err, tc.in)
		require.Equal(t, tc.want, string(got), tc.in)
		again, err := Canonicalize(got)
		require.NoError(t, err)
		require.Equal(t, got, again, "the canonical form is a fixed point: %s", tc.in)
	}
}

// What strictness refuses, each with its own error.
func TestParse_Refuses(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want error
	}{
		{"duplicate name", `{"a":1,"a":2}`, ErrDuplicateKey},
		{"duplicate after unescaping", `{"a":1,"a":2}`, ErrDuplicateKey},
		{"duplicate in a nested object", `{"x":{"b":1,"b":1}}`, ErrDuplicateKey},
		{"invalid byte", "\"\xff\"", ErrInvalidUTF8},
		{"overlong encoding", "\"\xc0\x80\"", ErrInvalidUTF8},
		{"surrogate encoded in UTF-8", "\"\xed\xa0\x80\"", ErrInvalidUTF8},
		{"truncated sequence", "\"\xe2\x82\"", ErrInvalidUTF8},
		{"invalid UTF-8 in a name", "{\"\xff\":1}", ErrInvalidUTF8},
		{"lone high surrogate", `"\ud800"`, ErrLoneSurrogate},
		{"lone low surrogate", `"\udc00"`, ErrLoneSurrogate},
		{"high surrogate then a letter", `"\ud800A"`, ErrLoneSurrogate},
		{"high surrogate then text", `"\ud800x"`, ErrLoneSurrogate},
		{"two high surrogates", `"\ud800\ud800"`, ErrLoneSurrogate},
		{"number too large", `1e400`, ErrNumber},
		{"negative number too large", `-1e400`, ErrNumber},
		{"raw control character", "\"a\tb\"", ErrSyntax},
		{"raw newline", "\"a\nb\"", ErrSyntax},
		{"byte order mark", "\xef\xbb\xbf{}", ErrSyntax},
		{"trailing value", `{} {}`, ErrSyntax},
		{"trailing comma in an array", `[1,]`, ErrSyntax},
		{"trailing comma in an object", `{"a":1,}`, ErrSyntax},
		{"leading zero", `01`, ErrSyntax},
		{"plus sign", `+1`, ErrSyntax},
		{"bare point", `.5`, ErrSyntax},
		{"point without digits", `1.`, ErrSyntax},
		{"exponent without digits", `1e`, ErrSyntax},
		{"NaN", `NaN`, ErrSyntax},
		{"Infinity", `Infinity`, ErrSyntax},
		{"hex number", `0x10`, ErrSyntax},
		{"single quotes", `'a'`, ErrSyntax},
		{"unquoted name", `{a:1}`, ErrSyntax},
		{"invalid escape", `"\x41"`, ErrSyntax},
		{"bad hex digit", `"\u00g0"`, ErrSyntax},
		{"truncated escape", `"\u00`, ErrSyntax},
		{"unterminated string", `"abc`, ErrSyntax},
		{"unterminated array", `[1`, ErrSyntax},
		{"empty input", ``, ErrSyntax},
		{"only whitespace", "  \n", ErrSyntax},
		{"bad literal", `nul`, ErrSyntax},
		{"form feed is not whitespace", "\f1", ErrSyntax},
		{"too deep", strings.Repeat("[", MaxDepth+1) + strings.Repeat("]", MaxDepth+1), ErrDepth},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.in))
			require.ErrorIs(t, err, tc.want)
			for _, other := range []error{ErrSyntax, ErrInvalidUTF8, ErrLoneSurrogate, ErrDuplicateKey, ErrNumber, ErrDepth} {
				if !errors.Is(other, tc.want) {
					require.False(t, errors.Is(err, other), "wraps exactly one sentinel: %v", err)
				}
			}
			_, err = Canonicalize([]byte(tc.in))
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestParse_DepthLimitIsInclusive(t *testing.T) {
	deep := strings.Repeat("[", MaxDepth) + strings.Repeat("]", MaxDepth)
	got, err := Canonicalize([]byte(deep))
	require.NoError(t, err)
	require.Equal(t, deep, string(got))
}

func TestParse_Types(t *testing.T) {
	v, err := Parse([]byte(`{"a":[1,"x",true,null,{"b":-2.5}]}`))
	require.NoError(t, err)
	require.Equal(t, map[string]any{"a": []any{1.0, "x", true, nil, map[string]any{"b": -2.5}}}, v)
}

func TestEncode_GoValues(t *testing.T) {
	got, err := Encode(map[string]any{
		"z": []string{"b", "a"},
		"m": map[string]string{"y": "1", "x": "2"},
		"i": 42,
		"j": int64(-7),
		"f": 0.5,
		"n": nil,
		"t": true,
		"e": []any{},
	})
	require.NoError(t, err)
	require.Equal(t, `{"e":[],"f":0.5,"i":42,"j":-7,"m":{"x":"2","y":"1"},"n":null,"t":true,"z":["b","a"]}`, string(got))

	got, err = Encode(int64(1 << 53))
	require.NoError(t, err)
	require.Equal(t, "9007199254740992", string(got))
}

func TestEncode_Refuses(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want error
	}{
		{"invalid UTF-8 string", "\xff", ErrInvalidUTF8},
		{"invalid UTF-8 name", map[string]any{"\xff": 1}, ErrInvalidUTF8},
		{"invalid UTF-8 in a string map", map[string]string{"a": "\xc0\x80"}, ErrInvalidUTF8},
		{"NaN", math.NaN(), ErrNumber},
		{"infinity", math.Inf(1), ErrNumber},
		{"integer past 2^53", int64(1<<53 + 1), ErrNumber},
		{"unsupported type", struct{}{}, ErrUnsupported},
		{"unsupported nested type", []any{uint8(1)}, ErrUnsupported},
		{"float32", float32(1), ErrUnsupported},
	}
	for _, tc := range cases {
		_, err := Encode(tc.v)
		require.ErrorIs(t, err, tc.want, tc.name)
	}
}

// The error names where the input went wrong.
func TestParse_ErrorNamesTheOffset(t *testing.T) {
	_, err := Parse([]byte(`{"a":1,"a":2}`))
	require.ErrorContains(t, err, "at byte 7")
	require.ErrorContains(t, err, `"a" appears twice`)
}

// jcs is public, and FF2, FF5 and the warrant package build on it: it must
// stay standard library only, so an executor can vendor it alone.
func TestImports_StandardLibraryOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		require.NoError(t, err)
		f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
		require.NoError(t, err)
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			require.NoError(t, err)
			first, _, _ := strings.Cut(path, "/")
			require.NotContains(t, first, ".", "%s imports %s: jcs uses the standard library only", name, path)
		}
		checked++
	}
	require.Positive(t, checked)
}
