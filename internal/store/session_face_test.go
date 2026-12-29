package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/face"
)

// fcSession creates an open session and reads it back.
func fcSession(ctx context.Context, t *testing.T, db *sql.DB, name string, edit func(*core.Session)) core.Session {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	s := core.Session{ID: id, Name: name, ProjectSlug: "example-ops", Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
	if edit != nil {
		edit(&s)
	}
	require.NoError(t, CreateSession(ctx, db, s))
	got, found, err := SessionByID(ctx, db, id)
	require.NoError(t, err)
	require.True(t, found)
	return got
}

// A session gets its face when it starts, unlike the faces of the sessions
// open then: twenty at work together share none, look unlike each other, and
// stand on the five tiles evenly. The face is the session's for good: a later
// write leaves it, and every reader of the session has it.
func TestSessionFace_ChosenAtTheStartUnlikeTheOpenOnes(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	var room []core.Session
	var on [face.Hues]int
	for i := range 20 {
		s := fcSession(ctx, t, db, fmt.Sprintf("cc/face%02d", i), nil)
		require.NotZero(t, s.Face)
		for _, other := range room {
			require.GreaterOrEqual(t, face.Distance(s.Face, other.Face), 6, "%s looks like %s", s.Name, other.Name)
		}
		room = append(room, s)
		on[face.TraitsOf(s.Face).Hue]++
	}
	for _, n := range on {
		require.Equal(t, 4, n, "twenty on five tiles, four each")
	}

	first := room[0]
	first.Findings, first.Status, first.UpdatedAt = "done", core.SessionCompleted, time.Now().UTC()
	require.NoError(t, UpdateSession(ctx, db, first))
	after, _, err := SessionByID(ctx, db, first.ID)
	require.NoError(t, err)
	require.Equal(t, room[0].Face, after.Face, "the face is kept when the session ends")

	live, err := LiveSessions(ctx, db, time.Now().UTC(), time.Hour)
	require.NoError(t, err)
	require.Len(t, live, 19)
	for _, s := range live {
		require.NotZero(t, s.Face, "a list of sessions carries each one's face")
	}
}

// A face a caller names is kept as named (a fixture's, a move's child), and
// only the open sessions count as the room: a face an ended session wore may
// come up again.
func TestSessionFace_ANamedFaceIsKeptAndEndedSessionsLeaveTheRoom(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	named := fcSession(ctx, t, db, "cc/named", func(s *core.Session) { s.Face = 0x00c0ffee })
	require.EqualValues(t, 0x00c0ffee, named.Face)

	ended := fcSession(ctx, t, db, "cc/ended", func(s *core.Session) { s.Status = core.SessionCompleted })
	require.NotZero(t, ended.Face)
	require.Equal(t, []uint32{named.Face}, openFaces(ctx, db), "the room is the open sessions")
}

// A session from before faces were stored reads as having none (0): the
// console draws it the face its id picks.
func TestSessionFace_ARowFromBeforeReadsAsNone(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	s := fcSession(ctx, t, db, "cc/old", nil)
	_, err := db.ExecContext(ctx, `UPDATE sessions SET face = 0 WHERE id = ?`, s.ID)
	require.NoError(t, err)
	old, _, err := SessionByID(ctx, db, s.ID)
	require.NoError(t, err)
	require.Zero(t, old.Face)
	// It is in the room all the same, as the face it is drawn with: a
	// newcomer is chosen unlike it too.
	require.Equal(t, []uint32{face.FromString(old.ID)}, openFaces(ctx, db))
	next := fcSession(ctx, t, db, "cc/new", nil)
	require.GreaterOrEqual(t, face.Distance(next.Face, face.FromString(old.ID)), 6)
}

// The pick draws its random numbers from the session's id: the same ids
// started in the same order, in another database, come out with the same
// faces (a fixture seeded twice is the same fixture), and another id draws
// another face.
func TestSessionFace_TheSameIdsDrawTheSameFaces(t *testing.T) {
	ctx := context.Background()
	seed := func() []uint32 {
		db := newTaskDB(t)
		var faces []uint32
		for i := range 8 {
			at := time.Date(2026, 12, 1, 9, i, 0, 0, time.UTC)
			id := fmt.Sprintf("01FACE%020d", i)
			require.NoError(t, CreateSession(ctx, db, core.Session{
				ID: id, Name: fmt.Sprintf("cc/same%02d", i), ProjectSlug: "example-ops",
				Status: core.SessionActive, CreatedAt: at, UpdatedAt: at,
			}))
			got, found, err := SessionByID(ctx, db, id)
			require.NoError(t, err)
			require.True(t, found)
			faces = append(faces, got.Face)
		}
		return faces
	}
	first := seed()
	require.Equal(t, first, seed())
	seen := map[uint32]bool{}
	for _, f := range first {
		require.NotZero(t, f)
		require.False(t, seen[f], "two ids drew one face")
		seen[f] = true
	}
}
