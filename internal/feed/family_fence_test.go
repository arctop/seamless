package feed

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// TestFamilyFence_FeedFramesCarryNoCompartmentContent is row 12 of FF1's leak
// inventory: frames carry metadata only, and a fenced family's projects --
// its compartments and its plain members alike, judged on the level they
// present to the outside -- leave only as a keyed hash, like any confidential
// or sealed project. An open project outside the family is named in the
// clear.
func TestFamilyFence_FeedFramesCarryNoCompartmentContent(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	_, err = store.EnsureProject(ctx, db, "example-out", "example-out")
	require.NoError(t, err)
	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		"example-co-app": core.IsolationOpen, "example-co-vault": core.IsolationConfidential,
		"example-co-safe": core.IsolationSealed,
	})
	f := New(Config{DB: db, Host: "testhost"})
	f.mapper.key = []byte(strings.Repeat("k", 32))
	for slug, hashed := range map[string]bool{"example-co-app": true, "example-co-vault": true, "example-co-safe": true,
		"example-out": false} {
		require.Equal(t, hashed, f.hashedProject(slug), slug)
	}

	ts := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var all strings.Builder
	for i, slug := range []string{"example-co-app", "example-co-vault", "example-co-safe"} {
		for _, e := range []core.Event{
			{ID: "01KX000000000000000000010" + string(rune('0'+i)), TS: ts, Kind: core.EventNoteWritten, ProjectSlug: slug,
				ItemID: "01KX0000000000000000000099", Payload: map[string]any{"title": "SECRET-TITLE-TEXT"}},
			{ID: "01KX000000000000000000020" + string(rune('0'+i)), TS: ts, Kind: core.EventAccessRefused, ProjectSlug: "example-out",
				Payload: map[string]any{"reason": "fence.read", "surface": "mcp", "tool": "memory_read", "target": slug}},
		} {
			fr := f.mapper.frame(e, session{name: "cc/ab12cd34"})
			require.NoError(t, fr.validate(), "%s", e.Kind)
			raw, err := json.Marshal(fr)
			require.NoError(t, err)
			all.Write(raw)
			all.WriteByte('\n')
		}
	}
	text := all.String()
	for _, slug := range []string{"example-co-app", "example-co-vault", "example-co-safe", "example-co"} {
		require.NotContains(t, text, slug, "a family's slug leaves only as a keyed hash")
	}
	require.NotContains(t, text, "SECRET-TITLE-TEXT")
	require.Contains(t, text, `"h:`)
	require.Contains(t, text, "example-out", "an open project outside the family is named")
}
