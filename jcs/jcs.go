// Package jcs implements the JSON Canonicalization Scheme of RFC 8785: one
// byte sequence for every JSON value, so that a hash or a signature over it
// means the same thing to every implementation, in any language.
//
// The canonical form has no whitespace; object members are sorted by the
// UTF-16 code units of their names; strings escape only '"', '\' and the
// controls U+0000 to U+001F (as \b \t \n \f \r, or \u00xx in lowercase hex),
// and every other character is written as itself in UTF-8; numbers are IEEE
// 754 doubles written the way ECMAScript's Number.prototype.toString writes
// them (FormatNumber); and true, false and null are written as such.
//
// Parsing is strict, because a canonical form is only as good as the parse
// in front of it. Parse refuses what encoding/json lets through or quietly
// repairs:
//
//   - invalid UTF-8 anywhere (ErrInvalidUTF8), where encoding/json would
//     substitute U+FFFD;
//   - a \u escape of a lone surrogate (ErrLoneSurrogate);
//   - two members of one object with the same name after unescaping
//     (ErrDuplicateKey), where encoding/json keeps the last;
//   - a number outside the double range (ErrNumber);
//   - nesting deeper than MaxDepth (ErrDepth);
//   - anything else RFC 8259 does not allow, a byte order mark and trailing
//     bytes among them (ErrSyntax).
//
// The usual entry point is Canonicalize, which parses and encodes in one
// call. To check that bytes someone else produced are already canonical,
// compare them with Canonicalize's output. To build a canonical form from Go
// values, give Encode a tree of the types Parse returns (see Encode).
//
// Do not canonicalize the output of encoding/json.Marshal and believe it
// faithful: Marshal has already replaced invalid UTF-8 in Go strings with
// U+FFFD, so two different inputs can reach the same canonical bytes. Encode
// refuses such a string instead.
//
// The package uses the standard library only.
package jcs

import "errors"

// MaxDepth is the deepest nesting of arrays and objects Parse accepts. The
// documents this package is meant for nest a handful of levels; the bound
// keeps a hostile input from exhausting the stack.
const MaxDepth = 1000

// Errors. Every error this package returns wraps exactly one of them, so a
// caller can tell why with errors.Is while the message names where.
var (
	// ErrSyntax: the input is not JSON (RFC 8259), or has bytes after the
	// value.
	ErrSyntax = errors.New("jcs: invalid JSON")
	// ErrInvalidUTF8: the input, or a string given to Encode, is not valid
	// UTF-8.
	ErrInvalidUTF8 = errors.New("jcs: invalid UTF-8")
	// ErrLoneSurrogate: a \u escape names a UTF-16 surrogate that is not
	// half of a pair.
	ErrLoneSurrogate = errors.New("jcs: lone surrogate")
	// ErrDuplicateKey: an object has two members with the same name.
	ErrDuplicateKey = errors.New("jcs: duplicate member name")
	// ErrNumber: a number is outside the IEEE 754 double range, or is NaN or
	// an infinity, which JSON cannot carry.
	ErrNumber = errors.New("jcs: number not representable")
	// ErrDepth: arrays and objects nest deeper than MaxDepth.
	ErrDepth = errors.New("jcs: nested too deeply")
	// ErrUnsupported: Encode was given a Go value of a type it does not
	// encode.
	ErrUnsupported = errors.New("jcs: unsupported value")
)

// Canonicalize parses data strictly (see Parse) and returns its canonical
// form.
func Canonicalize(data []byte) ([]byte, error) {
	v, err := Parse(data)
	if err != nil {
		return nil, err
	}
	return Encode(v)
}
