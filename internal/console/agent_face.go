package console

// One agent, one face.
//
// An agent session is drawn with one avatar on every screen that shows it: a
// pixel portrait (internal/face) on a tile in one of the five identity
// colors (bdFace; the blocks "agent-face", "agent-face-sm" and
// "agent-face-in" of templates/kit_shared.html, whose look is the core's
// .bd-avatar). The Board's bubbles, the cards of Now, Home's lines, the rows
// of Sessions and of a project's Sessions tab, a session's page and its panel
// all take it from bdFaceOf, so the agent the Board draws as a red-capped
// face on teal is that face wherever else it is named. A line that names a
// session without drawing its row (who holds a claim, who wrote a memory,
// whose event a feed's row is) draws it before the name, from faceIn; a test
// holds every template that links a session's page to one or the other.
//
// The face is the session's own: a number stored when the session starts
// (store.CreateSession, migration 085), chosen there to look unlike the
// sessions open at that moment, and never changed. A session from before
// faces were stored, and one this request cannot read, wears the face its id
// picks. No screen computes an identity of its own.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"sync"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/face"
)

// faceOf is the number a session's face is drawn from: the one stored when it
// started, else the one its id picks.
func faceOf(sess core.Session) uint32 {
	if sess.Face != 0 {
		return sess.Face
	}
	return face.FromString(sess.ID)
}

// faceIn is the face beside a session's name in a line of text (the block
// "agent-face-in"): nil for a session this request reads none of, which has a
// name or an id and no face.
func faceIn(sess core.Session) *bdFace {
	if sess.ID == "" {
		return nil
	}
	f := bdFaceOf(sess)
	return &f
}

// facePrefix is the path a face's image is served under: with the static
// files, so the service worker leaves the request to the browser as it leaves
// theirs.
const facePrefix = staticPrefix + "f/"

// faceArt is the version of the drawing: a digest of what a sample of faces
// looks like in this build. A link names it, so an image is kept for good
// under it and a build that changes the art changes every link (static.go's
// rule for a file, for an image that is made on request).
var faceArt = sync.OnceValue(func() string {
	h := sha256.New()
	for n := uint32(1); n <= 64; n++ {
		_, _ = h.Write(face.SVG(n * 2654435761))
	}
	return hex.EncodeToString(h.Sum(nil))[:8]
})

// faceSrc is where a face's image is asked for.
func faceSrc(id uint32) string {
	return facePrefix + face.Hex(id) + "?v=" + faceArt()
}

// faceIdent is the class of a face's tile: its identity color (bd-i1..5).
func faceIdent(id uint32) string {
	return fmt.Sprintf("bd-i%d", face.TraitsOf(id).Hue+1)
}

// serveFace answers a face's image: the SVG of the number the path names,
// which is the same for good, so a request that names this build's drawing
// is kept for a year and any other is checked before each use. It reads
// nothing: a number is not a session's, and says nothing of one.
func serveFace(w http.ResponseWriter, r *http.Request) {
	id, ok := face.ParseHex(r.PathValue("face"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	cacheControl := staticRevalidate
	if r.URL.Query().Get("v") == faceArt() {
		cacheControl = staticImmutable
	}
	newStaticFile(svgType, face.SVG(id)).write(w, r, cacheControl)
}
