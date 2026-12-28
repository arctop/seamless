package feed

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The owner's choice of how long the text that reached agents is kept reaches a
// frame as its numbers, when it holds and whether it deletes more, which reads
// high: a monitor's rule can tell the owner of a click that was not theirs.
func TestFrame_InjectedTextChoice(t *testing.T) {
	m := &mapper{host: "testhost", key: []byte(strings.Repeat("k", 32))}
	for _, more := range []bool{true, false} {
		fr := m.frame(core.Event{ID: "01KX0000000000000000000011", TS: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC),
			Kind: core.EventInjectedTextDays, Payload: map[string]any{"was_days": 0, "days": 90, "deletes_more": more,
				"holds_from": "2026-12-29T12:00:00.000000000Z", "source": "console", "by": "console"}}, session{})
		require.NoError(t, fr.validate())
		require.Equal(t, "settings_injected_text_changed", fr.Activity)
		require.Equal(t, "config", fr.Class)
		require.Equal(t, map[bool]string{true: "high", false: "low"}[more], fr.Severity)
		require.Equal(t, "user", fr.Actor.Kind)
		holds, err := time.Parse(time.RFC3339, fr.Fields["holds_from"].(string))
		require.NoError(t, err)
		require.True(t, holds.Equal(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)))
		delete(fr.Fields, "holds_from")
		require.Equal(t, map[string]any{"event_id": "01KX0000000000000000000011", "was_days": 0, "days": 90, "deletes_more": more,
			"via": "console", "by": "console"}, fr.Fields)
	}
}

// FF6: the console's family change and task approval events reach a frame
// as fixed words, ids and hashes. A release reads high; a family's name, a
// member's slug and a task's text never reach the frame, even when a payload
// carries them.
func TestFF6Frames_FamilyChangedAndTaskApproved(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	f := New(Config{DB: db, Host: "testhost"})
	f.mapper.key = []byte(strings.Repeat("k", 32))

	const (
		preview = "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		content = "sha256:" + "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
		change  = "01KX0000000000000000000099"
		cred    = "01KX0000000000000000000077"
		batch   = "01KX0000000000000000000055"
	)
	ts := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	frameOf := func(e core.Event) (Frame, string) {
		t.Helper()
		fr := f.mapper.frame(e, session{})
		require.NoError(t, fr.validate(), "%s", e.Kind)
		raw, err := json.Marshal(fr)
		require.NoError(t, err)
		return fr, string(raw)
	}

	for _, tt := range []struct {
		kind     string
		release  bool
		severity string
	}{
		{"flow_add", true, "high"},
		{"role", false, "medium"},
		{"unfence", true, "high"},
	} {
		fr, raw := frameOf(core.Event{ID: "01KX0000000000000000000011", TS: ts, Kind: core.EventFamilyChanged, ItemID: change,
			Payload: map[string]any{"kind": tt.kind, "preview_hash": preview, "release": tt.release, "proof": "passkey",
				"credential": cred, "by": "console", "family": "example-secret-family", "members": []any{"example-secret-member"}}})
		require.Equal(t, "config", fr.Class, tt.kind)
		require.Equal(t, tt.severity, fr.Severity, tt.kind)
		require.Equal(t, "success", fr.Outcome, tt.kind)
		require.Equal(t, tt.kind, fr.Fields["kind"], "a change's kind, snake_case included")
		require.Equal(t, preview, fr.Fields["preview_hash"])
		require.Equal(t, tt.release, fr.Fields["release"])
		require.Equal(t, "passkey", fr.Fields["proof"])
		require.Equal(t, cred, fr.Fields["credential_id"])
		require.Equal(t, change, fr.Fields["item_id"])
		require.NotContains(t, raw, "example-secret", "no family or member name leaves")
	}

	_, raw := frameOf(core.Event{ID: "01KX0000000000000000000012", TS: ts, Kind: core.EventFamilyChanged, ItemID: change,
		Payload: map[string]any{"kind": "Not A Code!", "preview_hash": "sha256:short", "release": "yes"}})
	require.NotContains(t, raw, "Not A Code", "a kind that is no code is dropped")
	require.NotContains(t, raw, "sha256:short", "a hash that is no hash is dropped")
	require.NotContains(t, raw, `"release"`, "a release that is no flag is dropped")

	fr, raw := frameOf(core.Event{ID: "01KX0000000000000000000013", TS: ts, Kind: core.EventTaskApproved,
		ItemID: "01KX0000000000000000000033", ProjectSlug: "example-ops",
		Payload: map[string]any{"hash": content, "batch": batch, "batch_hash": preview, "proof": "confirm", "by": "console",
			"title": "SECRET-TASK-TITLE"}})
	require.Equal(t, "auth", fr.Class)
	require.Equal(t, "medium", fr.Severity)
	require.Equal(t, "success", fr.Outcome)
	require.Equal(t, content, fr.Fields["content_hash"])
	require.Equal(t, batch, fr.Fields["batch_id"])
	require.Equal(t, preview, fr.Fields["batch_hash"])
	require.Equal(t, "confirm", fr.Fields["proof"])
	require.NotContains(t, raw, "SECRET-TASK-TITLE")
	require.Equal(t, "example-ops", fr.Target.Asset)
}
