package qr

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"math/rand/v2"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Whole symbols from another encoder: macOS's own, Core Image's
// CIQRCodeGenerator at level M, by testdata/coreimage.swift. Versions 1, 8 (a
// pairing text; from version 7 a symbol says its version), 10 (from there the
// count has 16 bits, and its blocks are of two lengths) and 20, module for
// module, the choice of mask included. The texts have no long run of digits or
// capitals, which Core Image would write in a mode this package leaves out.
func TestEncode_AsAnotherEncoderDrawsIt(t *testing.T) {
	raw, err := os.ReadFile("testdata/coreimage.txt")
	require.NoError(t, err)
	var got []int
	for _, part := range strings.Split("\n"+strings.TrimSpace(string(raw)), "\n# ")[1:] {
		rows := strings.Split(part, "\n")
		c, err := Encode(rows[0])
		require.NoError(t, err)
		require.Equal(t, strings.Join(rows[1:], "\n"), qrRows(c), rows[0])
		got = append(got, (c.Size()-17)/4)
	}
	require.Equal(t, []int{1, 8, 10, 20}, got)
}

// All twenty versions, each full, against that encoder's symbols by the first
// half of their SHA-256: what holds every row of the version table to
// something other than the table. The symbol hashed is qrRows' text.
func TestEncode_EveryVersionAsAnotherEncoderDrawsIt(t *testing.T) {
	for i, want := range []string{
		"acaabac1888e00bf", "0f93d59d87273a41", "772aba44df34b936", "580c2747dd880262", "3db41afdcb0a8792",
		"9dc2eac6ac73d6e8", "f72b05ff4cc485d0", "bc93608dd5126c87", "9274797ce805fddf", "02e1c488e7d4f926",
		"53de22d0a8793aaf", "b5b3b40facf3ad2a", "39ca0471c8262318", "046ea8b79e265bf6", "fc5f592d06dca63f",
		"880ca36e78fe1a61", "1e3f81f2522acb70", "e5b352806a3e4818", "5e6a61c1376be791", "4f7c4bc49fd36fe8",
	} {
		text := strings.Repeat("one text for every version, as long as it holds; ", 14)[:qrTable7[i]]
		c, err := Encode(text)
		require.NoError(t, err)
		require.Equal(t, 21+4*i, c.Size())
		sum := sha256.Sum256([]byte(qrRows(c)))
		require.Equal(t, want, hex.EncodeToString(sum[:8]), "version %d", i+1)
	}
}

// qrTable7 is how many bytes each version holds at level M, from version 1 on:
// the standard's table 7.
var qrTable7 = []int{14, 26, 42, 62, 84, 106, 122, 152, 180, 213, 251, 287, 331, 362, 412, 450, 504, 560, 624, 666}

// Every length the package takes, with random bytes in it, reads back through
// a decoder written for the test: both copies of the format information, the
// version, the codewords out of their blocks with the error correction
// checked, and the bytes.
func TestEncode_EveryLengthReadsBack(t *testing.T) {
	r := rand.New(rand.NewPCG(18004, 1))
	masks := map[int]bool{}
	for n := range MaxBytes + 1 {
		text := make([]byte, n)
		for i := range text {
			text[i] = byte(r.Uint32())
		}
		c, err := Encode(string(text))
		require.NoError(t, err)
		back, mask := qrRead(t, c)
		require.True(t, bytes.Equal(text, back), "%d bytes: read %x, want %x", n, back, text)
		masks[mask] = true
	}
	require.Len(t, masks, 8, "each mask is the best for some text")
}

// A text takes the smallest version that holds it, and one byte more than the
// last holds is refused.
func TestEncode_TheSmallestVersionThatHoldsTheText(t *testing.T) {
	require.Len(t, qrTable7, MaxVersion)
	require.Equal(t, MaxBytes, qrTable7[MaxVersion-1])
	for i, holds := range qrTable7 {
		c, err := Encode(strings.Repeat("a", holds))
		require.NoError(t, err)
		require.Equal(t, 21+4*i, c.Size(), "%d bytes", holds)
		require.Equal(t, c.Size()+8, c.Side())
		if i+1 < MaxVersion {
			c, err = Encode(strings.Repeat("a", holds+1))
			require.NoError(t, err)
			require.Equal(t, 25+4*i, c.Size(), "%d bytes", holds+1)
		}
	}
	c, err := Encode(strings.Repeat("a", MaxBytes+1))
	require.ErrorIs(t, err, ErrTooLong)
	require.Nil(t, c)
}

// Two published blocks at version 1, level M: the worked example of the
// standard's annex I ("01234567" in numeric mode), and "HELLO WORLD" in
// alphanumeric mode, the example of Thonky's QR code tutorial.
func TestErrorCorrection_KnownAnswers(t *testing.T) {
	for _, c := range []struct{ data, check []byte }{
		{[]byte{0x10, 0x20, 0x0c, 0x56, 0x61, 0x80, 0xec, 0x11, 0xec, 0x11, 0xec, 0x11, 0xec, 0x11, 0xec, 0x11},
			[]byte{0xa5, 0x24, 0xd4, 0xc1, 0xed, 0x36, 0xc7, 0x87, 0x2c, 0x55}},
		{[]byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17},
			[]byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}},
	} {
		require.Equal(t, c.check, errorCorrection(c.data, 10))
	}
}

// The standard's own tables: C.1's eight rows of level M, and D.1 from
// version 7 on.
func TestFormatAndVersionInformation_TheStandardsTables(t *testing.T) {
	for mask, bits := range []string{"101010000010010", "101000100100101", "101111001111100", "101101101001011",
		"100010111111001", "100000011001110", "100111110010111", "100101010100000"} {
		want, err := strconv.ParseInt(bits, 2, 32)
		require.NoError(t, err)
		require.Equal(t, int(want), formatInfo(mask), "mask %d", mask)
	}
	for i, want := range []int{0x07c94, 0x085bc, 0x09a99, 0x0a4d3, 0x0bbf6, 0x0c762, 0x0d847, 0x0e60d, 0x0f928, 0x10b78,
		0x1145d, 0x12a17, 0x13532, 0x149a6} {
		require.Equal(t, want, versionInfo(7+i), "version %d", 7+i)
	}
}

// The four features a mask is rated by, each on a symbol small enough to
// count by hand.
func TestPenalty(t *testing.T) {
	for name, c := range map[string]struct {
		rows []string
		want int
	}{
		// Ten lines of five (3 each), 16 blocks of two by two (3 each), and
		// all dark is ten steps of 5% from half.
		"all dark": {[]string{"#####", "#####", "#####", "#####", "#####"}, 10*3 + 16*3 + 100},
		// No run, no block; 13 dark of 25 is 52%, not a whole step.
		"a checkerboard": {[]string{"#.#.#", ".#.#.", "#.#.#", ".#.#.", "#.#.#"}, 0},
		// Six in a row are 3 and 1 more, in two rows and no column; 5 blocks
		// between the two; 24 dark of 36 is 66.7%, three whole steps.
		"a run of six": {[]string{"######", "######", ".#.#.#", "#.#.#.", ".#.#.#", "#.#.#."}, 2*4 + 5*3 + 30},
	} {
		require.Equal(t, c.want, qrSymbol(c.rows).penalty(), name)
	}

	// What looks like a finder pattern counts once, with four light modules
	// of the symbol on either side of it, and not without.
	line := func(row string) int { return linePenalty(qrSymbol([]string{row}).dark) }
	require.Equal(t, 40, line("#.###.#...."))
	require.Equal(t, 40, line("....#.###.#"))
	require.Equal(t, 40, line("....#.###.#...."))
	require.Equal(t, 0, line("#.###.#"), "the quiet zone is not the symbol's")
	require.Equal(t, 0, line("...#.###.#..."))
	require.Equal(t, 0, line("....#.####.#...."))
	require.Equal(t, 3, line("#####.#"))
	require.Equal(t, 5, line("#######"))
}

// The path draws the symbol and nothing else: its rectangles, laid on a
// square of Side by Side modules, are the dark modules, set in by the quiet
// zone, each once.
func TestPath_IsTheSymbolWithItsQuietZone(t *testing.T) {
	c, err := Encode("seamless-pair:1?url=https%3A%2F%2Fexample-server.example.ts.net%3A8081&leaf=" + strings.Repeat("ab", 32))
	require.NoError(t, err)
	path := c.Path()
	run := regexp.MustCompile(`m(-?\d+) (\d+)h(\d+)v1h-(\d+)z`)
	require.Empty(t, run.ReplaceAllString(path, ""), "the path is runs alone")
	drawn := map[[2]int]bool{}
	x, y := 0, 0
	for _, m := range run.FindAllStringSubmatch(path, -1) {
		require.Equal(t, m[3], m[4])
		dx, _ := strconv.Atoi(m[1])
		dy, _ := strconv.Atoi(m[2])
		n, _ := strconv.Atoi(m[3])
		x, y = x+dx, y+dy
		for i := range n {
			require.False(t, drawn[[2]int{x + i, y}], "column %d of row %d is drawn twice", x+i, y)
			drawn[[2]int{x + i, y}] = true
		}
	}
	require.Equal(t, 49+8, c.Side())
	for y := range c.Side() {
		for x := range c.Side() {
			require.Equal(t, c.Dark(x-QuietZone, y-QuietZone), drawn[[2]int{x, y}], "column %d of row %d", x, y)
			if min(x, y) < 4 || max(x, y) >= c.Side()-4 {
				require.False(t, drawn[[2]int{x, y}], "the quiet zone is light")
			}
		}
	}
}

// qrRows is a symbol as text, a row a line.
func qrRows(c *Code) string {
	var b strings.Builder
	for y := range c.Size() {
		if y > 0 {
			b.WriteByte('\n')
		}
		for x := range c.Size() {
			if c.Dark(x, y) {
				b.WriteByte('#')
			} else {
				b.WriteByte('.')
			}
		}
	}
	return b.String()
}

// qrSymbol is a symbol of the modules rows draws.
func qrSymbol(rows []string) *symbol {
	s := &symbol{Code: Code{size: len(rows)}}
	for _, row := range rows {
		for _, m := range row {
			s.dark = append(s.dark, m == '#')
		}
	}
	return s
}

// qrRead reads a symbol back as a reader does, from its modules alone but for
// the block structure of its version, and returns its bytes and its mask.
func qrRead(t *testing.T, c *Code) ([]byte, int) {
	t.Helper()
	size := c.Size()
	v := (size - 17) / 4
	bit := func(x, y int) int {
		if c.Dark(x, y) {
			return 1
		}
		return 0
	}

	// The format information, highest bit first: along row 8 and up column 8
	// at the top left; up column 8 at the bottom left and along row 8 at the
	// top right.
	var one, two int
	for _, x := range []int{0, 1, 2, 3, 4, 5, 7, 8} {
		one = one<<1 | bit(x, 8)
	}
	for _, y := range []int{7, 5, 4, 3, 2, 1, 0} {
		one = one<<1 | bit(8, y)
	}
	for y := size - 1; y > size-8; y-- {
		two = two<<1 | bit(8, y)
	}
	for x := size - 8; x < size; x++ {
		two = two<<1 | bit(x, 8)
	}
	require.Equal(t, one, two, "the two copies of the format information")
	require.Equal(t, 1, bit(8, size-8), "the dark module")
	format := (one ^ 0b101010000010010) >> 10
	require.Zero(t, format>>3, "level M")
	mask := format & 7

	// The version information, highest bit first, in both its places.
	if v >= 7 {
		var right, below int
		for i := 17; i >= 0; i-- {
			right = right<<1 | bit(size-11+i%3, i/3)
			below = below<<1 | bit(i/3, size-11+i%3)
		}
		require.Equal(t, right, below)
		require.Equal(t, v, right>>12, "the version it says it is")
	}

	at := versions[v].align
	pattern := func(x, y int) bool {
		if x == 6 || y == 6 || x < 9 && y < 9 || x >= size-8 && y < 9 || x < 9 && y >= size-8 {
			return true
		}
		if v >= 7 && (x >= size-11 && y < 6 || y >= size-11 && x < 6) {
			return true
		}
		for _, cy := range at {
			for _, cx := range at {
				corner := cx == 6 && cy == 6 || cx == 6 && cy == size-7 || cx == size-7 && cy == 6
				if !corner && max(x-cx, cx-x) <= 2 && max(y-cy, cy-y) <= 2 {
					return true
				}
			}
		}
		return false
	}
	flip := []func(i, j int) bool{
		func(i, j int) bool { return (i+j)%2 == 0 },
		func(i, _ int) bool { return i%2 == 0 },
		func(_, j int) bool { return j%3 == 0 },
		func(i, j int) bool { return (i+j)%3 == 0 },
		func(i, j int) bool { return (i/2+j/3)%2 == 0 },
		func(i, j int) bool { return (i*j)%2+(i*j)%3 == 0 },
		func(i, j int) bool { return ((i*j)%2+(i*j)%3)%2 == 0 },
		func(i, j int) bool { return ((i+j)%2+(i*j)%3)%2 == 0 },
	}[mask]

	// The codewords, from the bottom right in pairs of columns.
	var bits []int
	columns := []int{}
	for x := size - 1; x >= 0; x-- {
		if x != 6 {
			columns = append(columns, x)
		}
	}
	for pair := 0; pair < len(columns); pair += 2 {
		for n := range size {
			y := n
			if pair/2%2 == 0 {
				y = size - 1 - n
			}
			for _, x := range columns[pair : pair+2] {
				if !pattern(x, y) {
					b := bit(x, y)
					if flip(y, x) {
						b ^= 1
					}
					bits = append(bits, b)
				}
			}
		}
	}
	codewords := make([]byte, len(bits)/8)
	for i := range codewords {
		for _, b := range bits[8*i : 8*i+8] {
			codewords[i] = codewords[i]<<1 | byte(b)
		}
	}
	d := versions[v]
	require.Len(t, codewords, d.codewords, "version %d", v)
	require.Less(t, len(bits)-8*len(codewords), 8)

	// Out of the blocks: the last ones are one data codeword longer.
	blocks := make([][]byte, d.blocks)
	each, longer := d.data()/d.blocks, d.data()%d.blocks
	next := 0
	for i := range each + 1 {
		for b := range blocks {
			if i < each || b >= d.blocks-longer {
				blocks[b] = append(blocks[b], codewords[next])
				next++
			}
		}
	}
	var data []byte
	for _, b := range blocks {
		data = append(data, b...)
	}
	for range d.ecc {
		for b := range blocks {
			blocks[b] = append(blocks[b], codewords[next])
			next++
		}
	}
	require.Equal(t, d.codewords, next)
	for _, b := range blocks {
		require.True(t, qrIntact(b, d.ecc), "version %d: a block does not check", v)
	}

	// The mode, the count and the bytes.
	pos := 0
	take := func(n int) int {
		out := 0
		for range n {
			out = out<<1 | int(data[pos/8]>>(7-pos%8)&1)
			pos++
		}
		return out
	}
	require.Equal(t, 4, take(4), "byte mode")
	width := 8
	if v >= 10 {
		width = 16
	}
	text := make([]byte, take(width))
	for i := range text {
		text[i] = byte(take(8))
	}
	require.Zero(t, take(4), "the terminator")
	for i := 0; pos < 8*len(data); i++ {
		require.Equal(t, []int{0xec, 0x11}[i%2], take(8), "pad codeword %d", i)
	}
	return text, mask
}

// qrIntact reports whether a block is a codeword of the Reed-Solomon code
// with n check codewords: as a polynomial it is zero at 2^0 to 2^(n-1). It
// multiplies by logarithms, which the encoder does not.
func qrIntact(block []byte, n int) bool {
	var exp [510]byte
	var log [256]int
	x := 1
	for i := range 255 {
		exp[i], exp[i+255], log[x] = byte(x), byte(x), i
		if x <<= 1; x > 255 {
			x ^= 0x11d
		}
	}
	for root := range n {
		var sum byte
		for _, b := range block {
			if sum != 0 {
				sum = exp[log[sum]+root]
			}
			sum ^= b
		}
		if sum != 0 {
			return false
		}
	}
	return true
}
