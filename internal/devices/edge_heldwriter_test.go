package devices

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/update"
)

// heldBound is the edge's bound in the held-writer tests: long enough that a
// loaded race run never spends it on a read through the pool, so a request
// refused at it waited for the writer.
const heldBound = 2 * time.Second

// heldFixture is pairNewFixture's fixture over db, its clock at at and its
// edge bounded at bound (zero: unbounded).
func heldFixture(t *testing.T, db *sql.DB, at time.Time, bound time.Duration) *pairFixture {
	t.Helper()
	f := &pairFixture{db: db, at: at}
	f.svc = New(Config{DB: db, Events: events.NewRecorder(db), LocalHost: "example-server",
		Server: ServerFacts{URL: "https://example-server.example.ts.net:8081", TLS: true},
		Now:    f.pairNow, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ReadBound: bound})
	return f
}

// A paired device's request is judged beside a held writer: the edge's reads
// go through the read pool, and the bookkeeping writes, asked of the row
// first, are not due. Once one is due it waits no longer than the bound, and
// the request is still served.
func TestEdge_AHeldWriterDoesNotHoldAPairedDevice(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	f := heldFixture(t, db, time.Now().UTC(), heldBound)
	seen := make(chan deviceProbe, 8)
	ts, pool, _ := f.deviceServer(t, seen, nil)
	keyDev, key := f.pairKeyDevice(t, "example-ci")
	id := pairIdentity(t, "example-laptop")
	relay := f.pairRelayDevice(t, "example-laptop", id)
	byKey := http.Header{"Authorization": {"Bearer " + key}, update.SeamBuildHeader: {"0.12.3"}}
	byRelay := http.Header{update.RelayBuildHeader: {"0.12.3"}}

	// The writer free: each records its use and its builds.
	for _, c := range []struct {
		client *http.Client
		header http.Header
		id     string
	}{{deviceClient(pool, nil), byKey, keyDev.ID}, {deviceClient(pool, id), byRelay, relay.ID}} {
		status, _, p, reached := deviceGet(t, c.client, ts.URL+"/api/mcp", c.header, seen)
		require.Equal(t, http.StatusOK, status)
		require.True(t, reached)
		require.Equal(t, c.id, p.cred.DeviceID)
		d, err := store.DeviceByID(ctx, db, c.id)
		require.NoError(t, err)
		require.NotNil(t, d.LastUsedAt)
		require.False(t, d.TouchDue(f.pairNow()))
	}

	storetest.HoldWriter(t, db)
	for _, c := range []struct {
		client *http.Client
		header http.Header
		id     string
	}{{deviceClient(pool, nil), byKey, keyDev.ID}, {deviceClient(pool, id), byRelay, relay.ID}} {
		start := time.Now()
		status, body, p, reached := deviceGet(t, c.client, ts.URL+"/api/mcp", c.header, seen)
		require.Equal(t, http.StatusOK, status, "the edge's reads must not wait for the held writer: %s %s", c.id, body)
		require.True(t, reached)
		require.Equal(t, c.id, p.cred.DeviceID)
		require.Less(t, time.Since(start), heldBound, "nothing waited for the writer: nothing was due")
	}

	// A minute on, the use is due again: its write waits for the held writer
	// until the bound, is logged, and the request is served all the same.
	f.pairAdvance(2 * time.Minute)
	start := time.Now()
	status, _, p, reached := deviceGet(t, deviceClient(pool, nil), ts.URL+"/api/mcp", byKey, seen)
	took := time.Since(start)
	require.Equal(t, http.StatusOK, status)
	require.True(t, reached)
	require.Equal(t, keyDev.ID, p.cred.DeviceID)
	require.GreaterOrEqual(t, took, heldBound, "the due write waited for the writer")
	require.Less(t, took, 4*heldBound, "until the bound, not until the writer let go")
}

// On a handle with no read pool (OpenExisting's) whose one connection is
// held -- a pool that cannot serve -- the device's row cannot be read: the
// request runs out of the edge's bound and is refused (503), a key device's
// and a relay's alike, and never reaches a route.
func TestEdge_ADeviceReadThatRunsOutIsRefused(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := store.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	at := time.Now().UTC()
	paired := heldFixture(t, db, at, 0)
	_, key := paired.pairKeyDevice(t, "example-ci")
	id := pairIdentity(t, "example-laptop")
	paired.pairRelayDevice(t, "example-laptop", id)

	existing, err := store.OpenExisting(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = existing.Close() })
	const bound = 300 * time.Millisecond
	f := heldFixture(t, existing, at, bound)
	seen := make(chan deviceProbe, 4)
	ts, pool, _ := f.deviceServer(t, seen, nil)
	conn, err := existing.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	for name, c := range map[string]struct {
		client *http.Client
		header http.Header
	}{
		"key device": {deviceClient(pool, nil), http.Header{"Authorization": {"Bearer " + key}}},
		"relay":      {deviceClient(pool, id), nil},
	} {
		start := time.Now()
		status, body, _, reached := deviceGet(t, c.client, ts.URL+"/api/mcp", c.header, seen)
		took := time.Since(start)
		require.Equal(t, http.StatusServiceUnavailable, status, "%s: %s", name, body)
		require.False(t, reached, "%s: a device the edge could not check never reaches a route", name)
		require.GreaterOrEqual(t, took, bound, "%s: it waited for the held connection", name)
		require.Less(t, took, 10*bound, "%s: until the bound, not until the connection was free", name)
	}
}
