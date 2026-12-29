package console

// One agent, one face: the portrait a session was given when it started is
// the one Home, Now, Sessions, a project's Sessions tab, the session's page,
// its panel and the Board draw it with.

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/face"
	"github.com/arctop/seamless/internal/store"
)

// afFaceRe is an avatar: its tile's color and where its portrait is asked for.
var afFaceRe = regexp.MustCompile(`<span class="bd-avatar(?: is-sm)? (bd-i[1-5])" aria-hidden="true"(?: title="[^"]*")?><img src="(/console/static/f/[0-9a-f]{8}\?v=[0-9a-f]{8})" alt="" loading="lazy"></span>`)

// afIdent is the first avatar in html: its tile and its portrait, as one.
func afIdent(t *testing.T, html, where string) string {
	t.Helper()
	m := afFaceRe.FindStringSubmatch(html)
	require.NotNil(t, m, "%s draws no avatar", where)
	return m[1] + " " + m[2]
}

// afWant is the avatar a session is to be drawn with.
func afWant(sess core.Session) string {
	id := faceOf(sess)
	return faceIdent(id) + " " + faceSrc(id)
}

// afSession creates a live session and reads it back, with the face it got.
func afSession(t *testing.T, db *sql.DB, name, project string) core.Session {
	t.Helper()
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, project, project)
	require.NoError(t, err)
	now := time.Now().UTC()
	id := mustID(t)
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: id, Name: name, ProjectSlug: project,
		Status: core.SessionActive, CreatedAt: now.Add(-10 * time.Minute), UpdatedAt: now.Add(-time.Minute)}))
	sess, found, err := store.SessionByID(ctx, db, id)
	require.NoError(t, err)
	require.True(t, found)
	return sess
}

// afScreens is every screen that draws a session's face, with the part of the
// page that is the session's own.
func afScreens(t *testing.T, mux http.Handler, sess core.Session) map[string]string {
	t.Helper()
	get := func(path string) string {
		code, body := snGet(t, mux, path)
		require.Equal(t, http.StatusOK, code, path)
		return body
	}
	home := get("/console/")
	at := strings.Index(home, `id="hr-`+sess.ID+`"`)
	require.GreaterOrEqual(t, at, 0, "Home lists no line for %s", sess.ID)
	home = home[at:]
	return map[string]string{
		"Home":                     home[:strings.Index(home, "</li>")],
		"Now":                      agRow(t, get("/console/now"), sess.ID),
		"Sessions":                 agRow(t, get("/console/sessions"), sess.ID),
		"a project's Sessions tab": agRow(t, get("/console/projects/"+sess.ProjectSlug+"?tab=sessions"), sess.ID),
		"the session's page":       get("/console/sessions/" + sess.ID),
		"the session's panel":      get("/console/sessions/" + sess.ID + "?peek=1"),
	}
}

// The face a session got when it started is the one every screen draws it
// with, the Board among them, whether or not it ever posted there; two
// sessions at work together have two.
func TestAgentFace_IsTheSameOnEveryScreen(t *testing.T) {
	for name, feats := range map[string]config.Features{"with the message board": bdOn, "without it": {}} {
		t.Run(name, func(t *testing.T) {
			db, mux := newConsoleFeatures(t, feats)
			poster := afSession(t, db, "cc/a1b2c3d4-poster", "example-ops")
			silent := afSession(t, db, "cc/e5f6a7b8-silent", "example-ops")
			require.NotZero(t, poster.Face)
			require.NotEqual(t, afWant(poster), afWant(silent))
			if feats.MessageBoard {
				bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: poster.ID, Project: "example-ops"},
					ToSession: silent.ID, Body: "The key is rotated."}, 4)
				_, board := snGet(t, mux, "/console/board")
				onBoard := afFaceRe.FindAllStringSubmatch(board, -1)
				require.NotEmpty(t, onBoard, "the Board draws its poster")
				for _, m := range onBoard {
					require.Equal(t, afWant(poster), m[1]+" "+m[2], "the Board draws one sender, with its one face")
				}
			}
			for _, sess := range []core.Session{poster, silent} {
				for where, html := range afScreens(t, mux, sess) {
					require.Equal(t, afWant(sess), afIdent(t, html, where), "%s draws %s with its own face", where, sess.Name)
				}
			}
		})
	}
}

// A session from before faces were stored wears the one its id picks, the
// same on every screen and every time.
func TestAgentFace_ASessionWithNoneStoredWearsItsIdsPick(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	sess := afSession(t, db, "cc/0c9d8e7f-before", "example-ops")
	_, err := db.ExecContext(context.Background(), `UPDATE sessions SET face = 0 WHERE id = ?`, sess.ID)
	require.NoError(t, err)
	sess.Face = 0
	want := faceIdent(face.FromString(sess.ID)) + " " + faceSrc(face.FromString(sess.ID))
	require.Equal(t, want, afWant(sess))
	for where, html := range afScreens(t, mux, sess) {
		require.Equal(t, want, afIdent(t, html, where), where)
	}
}

// On a row the avatar says the agent's state, as the mark it replaced did:
// the row carries the state, the avatar its handle for a pointer.
func TestAgentFace_ARowsAvatarStandsWhereItsMarkDid(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	sess := afSession(t, db, "cc/77aa88bb-row", "example-ops")
	_, page := snGet(t, mux, "/console/sessions")
	row := agRow(t, page, sess.ID)
	require.Regexp(t, `data-mark="live" data-state="live"[^>]*>\s*<span class="bd-avatar is-sm bd-i[1-5]" aria-hidden="true" title="cc/77aa88bb"><img `, row)
	require.NotContains(t, row, `class="kit-mark"`, "one mark of the state, on the avatar")
}

// A face's image is asked for by its number and answers the portrait of that
// number: an SVG, kept for good under this build's drawing and checked before
// each use under any other, with no sign-in (a number says nothing of a
// session). Anything that is not a face's number is not found.
func TestAgentFace_TheImageIsServedByItsNumber(t *testing.T) {
	_, mux := newConsoleFeatures(t, bdOn)
	get := func(path string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		return rr
	}
	const id = 0x00c0ffee
	rr := get(faceSrc(id))
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, "image/svg+xml", rr.Header().Get("Content-Type"))
	require.Equal(t, staticImmutable, rr.Header().Get("Cache-Control"))
	require.Equal(t, string(face.SVG(id)), rr.Body.String())
	require.Equal(t, "nosniff", rr.Header().Get("X-Content-Type-Options"))

	for _, path := range []string{facePrefix + face.Hex(id), facePrefix + face.Hex(id) + "?v=00000000"} {
		rr = get(path)
		require.Equal(t, http.StatusOK, rr.Code, path)
		require.Equal(t, staticRevalidate, rr.Header().Get("Cache-Control"), "%s names no drawing of this build", path)
		again := httptest.NewRequest(http.MethodGet, path, nil)
		again.Header.Set("If-None-Match", rr.Header().Get("ETag"))
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, again)
		require.Equal(t, http.StatusNotModified, res.Code, "an unchanged image answers its tag")
	}
	for _, bad := range []string{"00000000", "c0ffee", "00C0FFEE", "00c0ffee.svg", "zzzzzzzz", fmt.Sprintf("%09x", id)} {
		require.Equal(t, http.StatusNotFound, get(facePrefix+bad).Code, bad)
	}
	require.Regexp(t, `^[0-9a-f]{8}$`, faceArt())
}
