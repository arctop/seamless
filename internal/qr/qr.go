// Package qr draws a short text as a QR code, for the page that shows a
// phone's camera what to read (the console's Devices page and its pairing
// text).
//
// It follows ISO/IEC 18004:2015, QR Code, for what it builds: the text's
// bytes in byte mode, error correction level M (which reads through damage to
// about 15% of the symbol), the smallest of versions 1 to 20 that holds them,
// the error correction blocks interleaved, the data mask with the lowest
// penalty, and the format and version information. It leaves the rest of the
// standard out: the numeric, alphanumeric and kanji modes, the character set
// (ECI) header, so a text outside ASCII is its bytes and nothing that names
// their encoding, levels L, Q and H, versions 21 to 40, Micro QR, structured
// append and FNC1. It reads no code: the decoder is the test's.
//
// The package is a leaf: it imports the standard library alone.
package qr

import (
	"errors"
	"fmt"
	"strconv"
)

const (
	// MaxVersion is the largest symbol the package draws, 97 modules on a
	// side: past it a module is too small on a page for a phone to tell apart.
	MaxVersion = 20
	// MaxBytes is the longest text that symbol holds.
	MaxBytes = 666
	// QuietZone is the light margin a reader needs around a symbol, in
	// modules.
	QuietZone = 4
)

// ErrTooLong refuses a text of more than MaxBytes bytes.
var ErrTooLong = errors.New("the text is too long for a QR code")

// Code is a text's symbol: a square of dark and light modules, without its
// quiet zone.
type Code struct {
	size int
	dark []bool // row by row
}

// Encode returns the symbol of text, or ErrTooLong.
func Encode(text string) (*Code, error) {
	for v := 1; v <= MaxVersion; v++ {
		if len(text) <= versions[v].capacity(v) {
			return draw(v, interleave(versions[v], dataCodewords(v, text))), nil
		}
	}
	return nil, fmt.Errorf("qr.Encode: %w: %d bytes, of %d", ErrTooLong, len(text), MaxBytes)
}

// Size is the number of modules on a side.
func (c *Code) Size() int { return c.size }

// Dark reports whether the module in column x of row y is dark. Outside the
// symbol every module is light: that is the quiet zone.
func (c *Code) Dark(x, y int) bool {
	return x >= 0 && y >= 0 && x < c.size && y < c.size && c.dark[y*c.size+x]
}

// Side is the number of modules on a side with the quiet zone, the width and
// height of the square Path is drawn in.
func (c *Code) Side() int { return c.size + 2*QuietZone }

// Path is the symbol as the data of one SVG path, a module to a unit, set in
// from the corner by the quiet zone: each run of dark modules in a row is one
// rectangle. It is filled dark on a light ground of Side by Side.
func (c *Code) Path() string {
	var b []byte
	// The pen is where the last rectangle began: a z returns it there.
	px, py := 0, 0
	for y := range c.size {
		for x := 0; x < c.size; x++ {
			if !c.Dark(x, y) {
				continue
			}
			from := x
			for c.Dark(x+1, y) {
				x++
			}
			run := strconv.Itoa(x + 1 - from)
			b = append(b, 'm')
			b = strconv.AppendInt(b, int64(from+QuietZone-px), 10)
			b = append(b, ' ')
			b = strconv.AppendInt(b, int64(y+QuietZone-py), 10)
			b = append(b, "h"+run+"v1h-"+run+"z"...)
			px, py = from+QuietZone, y+QuietZone
		}
	}
	return string(b)
}

// version is one symbol version at level M: the codewords it holds in all,
// its error correction blocks and the error correction codewords of each
// (table 9 of the standard), and the rows and columns its alignment patterns
// are centered on (table E.1).
type version struct {
	codewords, blocks, ecc int
	align                  []int
}

// versions is indexed by the version's number.
var versions = [MaxVersion + 1]version{
	1:  {26, 1, 10, nil},
	2:  {44, 1, 16, []int{6, 18}},
	3:  {70, 1, 26, []int{6, 22}},
	4:  {100, 2, 18, []int{6, 26}},
	5:  {134, 2, 24, []int{6, 30}},
	6:  {172, 4, 16, []int{6, 34}},
	7:  {196, 4, 18, []int{6, 22, 38}},
	8:  {242, 4, 22, []int{6, 24, 42}},
	9:  {292, 5, 22, []int{6, 26, 46}},
	10: {346, 5, 26, []int{6, 28, 50}},
	11: {404, 5, 30, []int{6, 30, 54}},
	12: {466, 8, 22, []int{6, 32, 58}},
	13: {532, 9, 22, []int{6, 34, 62}},
	14: {581, 9, 24, []int{6, 26, 46, 66}},
	15: {655, 10, 24, []int{6, 26, 48, 70}},
	16: {733, 10, 28, []int{6, 26, 50, 74}},
	17: {815, 11, 28, []int{6, 30, 54, 78}},
	18: {901, 13, 26, []int{6, 30, 56, 82}},
	19: {991, 14, 26, []int{6, 30, 58, 86}},
	20: {1085, 16, 26, []int{6, 34, 62, 90}},
}

// data is the number of data codewords.
func (d version) data() int { return d.codewords - d.blocks*d.ecc }

// capacity is the longest text version v holds, in bytes: its data codewords
// less the mode, the count and the terminator.
func (d version) capacity(v int) int { return d.data() - (4+countBits(v)+4)/8 }

// countBits is the width of byte mode's character count.
func countBits(v int) int {
	if v < 10 {
		return 8
	}
	return 16
}

// dataCodewords is text as version v's data codewords: the mode, the count,
// the bytes, the terminator, then the two pad codewords in turn. The mode and
// the terminator are four bits each and the count whole bytes, so what
// follows the terminator starts on a codeword.
func dataCodewords(v int, text string) []byte {
	var out []byte
	half := byte(0b0100) // the mode, waiting for the next four bits
	put := func(b byte) {
		out = append(out, half<<4|b>>4)
		half = b & 0x0f
	}
	if countBits(v) == 16 {
		put(byte(len(text) >> 8))
	}
	put(byte(len(text)))
	for i := range len(text) {
		put(text[i])
	}
	out = append(out, half<<4)
	for pad := byte(0xec); len(out) < versions[v].data(); pad ^= 0xec ^ 0x11 {
		out = append(out, pad)
	}
	return out
}

// interleave splits data into d's blocks, the shorter ones first, and
// returns the codewords in the order they are placed: the first of each
// block, the second of each, and so on, then the blocks' error correction
// the same way.
func interleave(d version, data []byte) []byte {
	blocks, checks := make([][]byte, d.blocks), make([][]byte, d.blocks)
	short, long := len(data)/d.blocks, len(data)%d.blocks
	for i := range blocks {
		n := short
		if i >= d.blocks-long {
			n++
		}
		blocks[i], data = data[:n], data[n:]
		checks[i] = errorCorrection(blocks[i], d.ecc)
	}
	out := make([]byte, 0, d.codewords)
	for _, set := range [][][]byte{blocks, checks} {
		for i := range set[d.blocks-1] {
			for _, b := range set {
				if i < len(b) {
					out = append(out, b[i])
				}
			}
		}
	}
	return out
}

// errorCorrection is the n Reed-Solomon codewords of data: the remainder of
// data, shifted by n codewords, over the generator polynomial of degree n.
func errorCorrection(data []byte, n int) []byte {
	// The generator is the product of (x - 2^i) for i from 0 to n-1, its
	// highest coefficients first and the leading 1 left out.
	gen := make([]byte, n)
	gen[n-1] = 1
	root := byte(1)
	for range n {
		for i := range gen {
			gen[i] = times(gen[i], root)
			if i+1 < n {
				gen[i] ^= gen[i+1]
			}
		}
		root = times(root, 2)
	}
	rem := make([]byte, n)
	for _, b := range data {
		lead := b ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for i, g := range gen {
			rem[i] ^= times(g, lead)
		}
	}
	return rem
}

// times multiplies in the field of 256 elements the standard names, whose
// modulus is x^8 + x^4 + x^3 + x^2 + 1.
func times(a, b byte) byte {
	var p byte
	for ; b > 0; b >>= 1 {
		if b&1 != 0 {
			p ^= a
		}
		over := a&0x80 != 0
		a <<= 1
		if over {
			a ^= 0x1d
		}
	}
	return p
}

// formatInfo is the 15 bits that say level M and the mask: the level's 00 and
// the mask's three bits, ten check bits of the (15,5) code, and the fixed
// pattern that keeps the whole from being all light.
func formatInfo(mask int) int {
	return (mask<<10 | bchRemainder(mask, 10, 0b10100110111)) ^ 0b101010000010010
}

// versionInfo is the 18 bits that say the version, from version 7 on: its six
// bits and twelve check bits of the (18,6) code.
func versionInfo(v int) int { return v<<12 | bchRemainder(v, 12, 0b1111100100101) }

// bchRemainder is value, shifted by n bits, over the generator gen of degree
// n, both as polynomials over one bit.
func bchRemainder(value, n, gen int) int {
	rem := value << n
	for i := 31; i >= n; i-- {
		if rem>>i&1 != 0 {
			rem ^= gen << (i - n)
		}
	}
	return rem
}
