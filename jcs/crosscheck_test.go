package jcs

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/cyberphone/json-canonicalization/go/src/webpki.org/jsoncanonicalizer"
	"github.com/stretchr/testify/require"
)

// The cross-test against the RFC 8785 author's own Go implementation
// (github.com/cyberphone/json-canonicalization, test files only): every
// document this package accepts must canonicalize to the same bytes there.
// The other direction is not asserted, because that implementation is
// looser (it passes invalid UTF-8 through, and reads some tokens RFC 8259
// does not allow).

func TestCrossCheck_Documents(t *testing.T) {
	for _, in := range crossSeeds() {
		ours, err := Canonicalize([]byte(in))
		require.NoError(t, err, in)
		theirs, err := transformThere([]byte(in))
		require.NoError(t, err, in)
		require.Equal(t, theirs, string(ours), in)
	}
}

// Numbers across the whole double range: the RFC's bit patterns, the
// plain/exponent boundaries, integers near 2^53, and a fixed pseudo-random
// sweep of bit patterns (seeded, so a failure reproduces).
func TestCrossCheck_Numbers(t *testing.T) {
	var values []float64
	for _, bits := range []uint64{
		0x0000000000000001, 0x8000000000000001, 0x7fefffffffffffff, 0xffefffffffffffff,
		0x4340000000000000, 0xc340000000000000, 0x4430000000000000, 0x44b52d02c7e14af5,
		0x44b52d02c7e14af6, 0x44b52d02c7e14af7, 0x444b1ae4d6e2ef4e, 0x444b1ae4d6e2ef4f,
		0x444b1ae4d6e2ef50, 0x3eb0c6f7a0b5ed8c, 0x3eb0c6f7a0b5ed8d, 0x41b3de4355555553,
		0x41b3de4355555557, 0xbecbf647612f3696, 0x43143ff3c1cb0959, 0x000fffffffffffff,
	} {
		values = append(values, math.Float64frombits(bits))
	}
	for e := -330; e <= 310; e++ {
		for _, m := range []float64{1, 1.5, 9.999999999999999, 2.5, 7} {
			values = append(values, m*math.Pow(10, float64(e)))
		}
	}
	for d := int64(-1000); d <= 1000; d++ {
		values = append(values, float64(1<<53+d), float64(d))
	}
	r := rand.New(rand.NewPCG(8785, 2020))
	for range 200000 {
		values = append(values, math.Float64frombits(r.Uint64()))
	}
	checked := 0
	for _, f := range values {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		ours, err := FormatNumber(f)
		require.NoError(t, err)
		theirs, err := jsoncanonicalizer.NumberToJSON(f)
		require.NoError(t, err)
		require.Equal(t, theirs, ours, "bits %016x", math.Float64bits(f))
		checked++
	}
	require.Greater(t, checked, 200000)
}

// FuzzCanonicalize holds the two implementations together on inputs the
// fuzzer finds (`go test -fuzz FuzzCanonicalize ./jcs`); a plain go test runs
// the seeds.
func FuzzCanonicalize(f *testing.F) {
	for _, s := range crossSeeds() {
		f.Add([]byte(s))
	}
	for _, s := range []string{`{"a":1,"a":2}`, "\"\xff\"", `"\ud800"`, `1e400`, `[1,]`, `-0.0`, `1E+2`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		ours, err := Canonicalize(in)
		if err != nil {
			return
		}
		theirs, err := transformThere(in)
		if err != nil {
			t.Fatalf("accepted here, refused there (%v): %q", err, in)
		}
		if string(ours) != theirs {
			t.Fatalf("%q canonicalizes to\n%q here and\n%q there", in, ours, theirs)
		}
		again, err := Canonicalize(ours)
		if err != nil || string(again) != string(ours) {
			t.Fatalf("not a fixed point: %q -> %q (%v)", ours, again, err)
		}
	})
}

// transformThere canonicalizes in with the other implementation. It reads
// only an object or an array at the top (RFC 4627's rule), so in goes in as
// the one element of an array, and comes back out of it.
func transformThere(in []byte) (string, error) {
	out, err := jsoncanonicalizer.Transform(append(append([]byte("["), in...), ']'))
	if err != nil {
		return "", err
	}
	s := string(out)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return "", fmt.Errorf("unexpected output %q", s)
	}
	return s[1 : len(s)-1], nil
}

// crossSeeds are the documents both tests start from: the RFC's examples,
// the shapes the warrant objects take, and a fixed set of generated
// documents.
func crossSeeds() []string {
	seeds := []string{
		`{"numbers":[333333333.33333329,1E30,4.50,2e-3,0.000000000000000000000000001],"string":"\u20ac$\u000F\u000aA'\u0042\u0022\u005c\\\"\/","literals":[null,true,false]}`,
		`{"€":"Euro Sign","\r":"Carriage Return","דּ":"Hebrew Letter Dalet With Dagesh","1":"One","😀":"Emoji: Grinning Face","\u0080":"Control","ö":"Latin Small Letter O With Diaeresis"}`,
		`[56,{"d":true,"10":null,"1":[]}]`,
		`{"peach":"This sorting order","péché":"is wrong according to French","pêche":"but canonicalization MUST","sin":"ignore locale"}`,
		`{"1":{"f":{"f":"hi","F":5},"\n":56.0},"10":{},"":"empty","a":{},"111":[{"e":"yes","E":"no"}],"A":{}}`,
		`{"Unnormalized Unicode":"Å"}`,
		`{"€":"Euro Sign","\r":"Carriage Return","\u000a":"Newline","1":"One","\u0080":"Control\u007f","😂":"Smiley","ö":"Latin Small Letter O With Diaeresis","דּ":"Hebrew Letter Dalet With Dagesh","</script>":"Browser Challenge"}`,
		`{"type":"seamless.warrant/1","params":{"title":"Fix <b> &  ","draft":false,"n":-9007199254740991},"target":{},"objects":{"head":"sha1:0123456789abcdef0123456789abcdef01234567"}}`,
		`"\u0000\u0001\u001f\u007f"`,
		`[[[[[]]]],{"":{"":{}}}]`,
	}
	r := rand.New(rand.NewPCG(1, 8785))
	for range 300 {
		var b strings.Builder
		genValue(r, &b, 0)
		seeds = append(seeds, b.String())
	}
	return seeds
}

// genValue writes a random JSON value with whitespace, escapes and numbers
// in non-canonical forms.
func genValue(r *rand.Rand, b *strings.Builder, depth int) {
	pick := r.IntN(8)
	if depth > 4 {
		pick = r.IntN(5)
	}
	switch pick {
	case 0:
		b.WriteString([]string{"null", "true", "false"}[r.IntN(3)])
	case 1:
		var raw [8]byte
		binary.LittleEndian.PutUint64(raw[:], r.Uint64())
		f := math.Float64frombits(binary.LittleEndian.Uint64(raw[:]))
		if math.IsNaN(f) || math.IsInf(f, 0) {
			f = 1.25
		}
		b.WriteString(strconv.FormatFloat(f, []byte{'e', 'E', 'f', 'g'}[r.IntN(4)], -1, 64))
	case 2:
		b.WriteString(strconv.Itoa(r.IntN(2000000) - 1000000))
	case 3, 4:
		genString(r, b)
	case 5:
		b.WriteString("[ ")
		for i := range r.IntN(5) {
			if i > 0 {
				b.WriteString(" ,\n")
			}
			genValue(r, b, depth+1)
		}
		b.WriteString("]")
	default:
		b.WriteString("{\t")
		used := map[string]bool{}
		n := 0
		for range r.IntN(6) {
			var name strings.Builder
			genString(r, &name)
			key, err := Parse([]byte(name.String()))
			if err != nil || used[key.(string)] {
				continue
			}
			used[key.(string)] = true
			if n > 0 {
				b.WriteString(",")
			}
			n++
			b.WriteString(name.String())
			b.WriteString(" : ")
			genValue(r, b, depth+1)
		}
		b.WriteString("}")
	}
}

// genString writes a string token mixing ASCII, escapes, BMP characters
// and characters outside the BMP, raw and escaped.
func genString(r *rand.Rand, b *strings.Builder) {
	parts := []string{"a", "Z", "0", " ", `\"`, `\\`, `\/`, `\b`, `\f`, `\n`, `\r`, `\t`, `\u0000`, `\u001F`,
		`\u007f`, "\u007f", `\u0080`, "é", `é`, "€", `€`, " ", `דּ`, "😀", `😀`, "<", "&", "'"}
	b.WriteByte('"')
	for range r.IntN(8) {
		b.WriteString(parts[r.IntN(len(parts))])
	}
	b.WriteByte('"')
}
