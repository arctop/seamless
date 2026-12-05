package core

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
)

// MemoryDigest fingerprints what a memory tells an agent: its kind, scope,
// name, description and body. An owner confirmation is stamped with it, and
// the confirmation holds only while the memory still digests the same -- so
// any later change to what it says (an agent's edit, an append, a rekind, a
// move to another scope, or a hand edit of the file) lapses the confirmation,
// while a change that tells an agent nothing new (a star, a tag) does not.
//
// Every field is length-prefixed, so no choice of field contents can make two
// different memories digest alike by shifting text across a boundary.
func MemoryDigest(m Memory) string {
	var b strings.Builder
	for _, field := range []string{string(m.Kind), m.Project, m.Name, m.Description, m.Body} {
		b.WriteString(strconv.Itoa(len(field)))
		b.WriteByte(':')
		b.WriteString(field)
		b.WriteByte('|')
	}
	// Tool-time rules (trigger.go): a memory's triggers tell agents what to
	// do with their commands, so they are part of what the owner confirmed. A
	// memory without any digests exactly as it did before triggers existed.
	if len(m.Triggers) > 0 {
		b.WriteString(triggersDigest(m.Triggers))
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))
}

// MemoryDigestMatches reports whether full, a memory as its file holds it,
// still says what digest fingerprints. A body that does not end in a newline
// is written with one (the files layer's wrapDocument), while a confirmation
// stamped at the write digests the body as it was given: the same text one
// final newline short still matches. Nothing else does.
func MemoryDigestMatches(full Memory, digest string) bool {
	if MemoryDigest(full) == digest {
		return true
	}
	if body, ok := strings.CutSuffix(full.Body, "\n"); ok {
		full.Body = body
		return MemoryDigest(full) == digest
	}
	return false
}
