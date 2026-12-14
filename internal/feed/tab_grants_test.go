package feed

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

// access.expired (plan dispatcher-hub, DA-T3) is framed as metadata: the
// grant's id and when it ended, the project hashed when it must not leave in
// the clear, and the tab's account on the actor, never in the fields.
func TestFrames_AccessExpired(t *testing.T) {
	m := testMapper()
	ended := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := store.TabExpiredEvent(store.AccessGrant{ID: "01KX0000000000000000000G01", ApprovalID: "01KX0000000000000000000A01",
		SessionID: "S3", Project: "vault-project", Account: "_example_dispatch", ExpiresAt: ended})
	e.ID, e.TS = "01KX0000000000000000000E01", ended.Add(time.Minute)
	f := m.frame(e, session{name: "_example_dispatch:cc/0a1b2c3d", agentProcess: "4343.1730000001", account: "_example_dispatch"})
	require.NoError(t, f.validate())
	raw, err := json.Marshal(f)
	require.NoError(t, err)
	require.Equal(t, `{"time":"2026-12-14T10:01:00.000Z","host":"testhost","class":"auth","activity":"access_expired",`+
		`"severity":"low","outcome":"success","actor":{"kind":"agent","id":"4343.1730000001",`+
		`"session":"_example_dispatch:cc/0a1b2c3d","account":"_example_dispatch"},`+
		`"target":{"system":"seamless","asset":"h:`+m.projectRef("vault-project")[2:]+`"},`+
		`"fields":{"ended_at":"2026-12-14T10:00:00.000Z","event_id":"01KX0000000000000000000E01",`+
		`"grant_id":"01KX0000000000000000000G01","item_id":"01KX0000000000000000000A01"}}`, string(raw))

	// A value that fails its pattern is dropped, never carried.
	e.Payload = map[string]any{"grant": "not a ULID", "ended_at": "yesterday", "account": "_example_dispatch"}
	f = m.frame(e, session{})
	require.NotContains(t, f.Fields, "grant_id")
	require.NotContains(t, f.Fields, "ended_at")
	require.NotContains(t, f.Fields, "account")
	require.Equal(t, &Actor{Kind: "agent", Account: "_example_dispatch"}, f.Actor)
}
