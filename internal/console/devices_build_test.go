package console

// The Devices page's builds (plan:client-updates): each paired device's
// relay and seam build, marked when behind this server's release, in words
// made from parsed versions alone.

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/update"
)

// devBuildUpdates is an update check that only reports the running build.
// The interface is embedded so the stub keeps compiling as it grows; the page
// reads Status alone.
type devBuildUpdates struct {
	UpdatesView
	st update.Status
}

func (u devBuildUpdates) Status() update.Status { return u.st }

// devBuildConsole is a console that pairs devices, whose daemon runs
// distribution and version (no update check when version is "").
func devBuildConsole(t *testing.T, distribution, version string) (*sql.DB, *devices.Service, *http.ServeMux) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)
	pairing := devices.New(devices.Config{DB: db, Events: rec, LocalHost: "example-server",
		Server: devices.ServerFacts{URL: "https://example-server.example.ts.net:8081", TLS: true, CertFingerprint: "AB:CD"}})
	cfg := Config{DB: db, Events: rec, APIKey: testKey, Retrieve: retrieve.New(db, nil, config.Defaults().Budgets, nil),
		Devices: pairing}
	if version != "" {
		cfg.Updates = devBuildUpdates{st: update.Status{Version: version, Distribution: distribution}}
	}
	svc, err := New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return db, pairing, mux
}

// devBuildPair pairs a relay or a key device named name and records the
// builds b for it.
func devBuildPair(t *testing.T, db *sql.DB, pairing *devices.Service, kind, name string, b store.DeviceBuilds) store.Device {
	t.Helper()
	ctx := context.Background()
	code, err := pairing.MintCode(ctx, store.DeviceByConsole)
	require.NoError(t, err)
	secret, err := devices.NewSecret()
	require.NoError(t, err)
	in := devices.PairInput{Code: code.Code, Kind: kind, Name: name, Secret: secret}
	if kind == devices.KindRelay {
		id, err := devices.NewRelayIdentity(name)
		require.NoError(t, err)
		in.RelayKey = id.PublicKey()
	}
	answer, err := pairing.Pair(ctx, in)
	require.NoError(t, err)
	require.NoError(t, store.RecordDeviceBuilds(ctx, db, answer.Device.ID, b, time.Now()))
	return answer.Device
}

// devBuildItem is the page's list item of the device id.
func devBuildItem(t *testing.T, body, id string) string {
	t.Helper()
	start := strings.Index(body, `data-device="`+id+`"`)
	require.GreaterOrEqual(t, start, 0, "device %s is listed", id)
	end := strings.Index(body[start:], "</li>")
	require.Positive(t, end)
	return body[start : start+end]
}

// Each paired device shows the builds it reported, from parsed versions: a
// release behind this server's is marked, with what to do; one at it or past
// it is not; a source build is named as one; a relay of an earlier release,
// which names no build, is behind. A device that reported nothing shows
// none. The JSON says the same.
func TestDevBuildDevicesPage_MarksWhatIsBehind(t *testing.T) {
	db, pairing, mux := devBuildConsole(t, update.DistributionRelease, "0.12.3")
	behind := devBuildPair(t, db, pairing, devices.KindRelay, "example-laptop",
		store.DeviceBuilds{HasRelay: true, Relay: "0.12.1", HasSeam: true, Seam: "0.12.3"})
	current := devBuildPair(t, db, pairing, devices.KindRelay, "example-studio",
		store.DeviceBuilds{HasRelay: true, Relay: "0.12.3", HasSeam: true, Seam: "0.13.0"})
	older := devBuildPair(t, db, pairing, devices.KindRelay, "example-old", store.DeviceBuilds{HasRelay: true})
	keyed := devBuildPair(t, db, pairing, devices.KindKey, "example-ci", store.DeviceBuilds{HasSeam: true, Seam: store.DeviceBuildSource})
	quiet := devBuildPair(t, db, pairing, devices.KindKey, "example-quiet", store.DeviceBuilds{})

	page := getPeek(t, mux, "/console/settings?s=devices")
	require.Equal(t, http.StatusOK, page.Code)
	body := page.Body.String()

	item := devBuildItem(t, body, behind.ID)
	require.Contains(t, item, `relay v0.12.1 <span class="badge warn compact">behind</span> &middot; seam v0.12.3</small>`)
	require.Contains(t, item, "Behind this server's v0.12.3: update Seamless on example-laptop to v0.12.3, its relay included.")

	item = devBuildItem(t, body, current.ID)
	require.Contains(t, item, "relay v0.12.3 &middot; seam v0.13.0</small>", "at the server's release, and past it, nothing is marked")
	require.NotContains(t, item, "behind")
	require.NotContains(t, item, "data-device-behind")

	item = devBuildItem(t, body, older.ID)
	require.Contains(t, item, `relay of an earlier release, which names no build <span class="badge warn compact">behind</span></small>`)
	require.Contains(t, item, "data-device-behind")

	item = devBuildItem(t, body, keyed.ID)
	require.Contains(t, item, "seam a source build</small>")
	require.NotContains(t, item, "relay ", "a key device has no relay")
	require.NotContains(t, item, "behind")

	item = devBuildItem(t, body, quiet.ID)
	require.NotContains(t, item, "data-device-builds", "nothing reported, nothing shown")

	var data struct {
		ServerBuild string `json:"server_build"`
		Paired      []struct {
			ID     string `json:"id"`
			Builds struct {
				Relay *struct {
					Version string `json:"version"`
					None    bool   `json:"none"`
					Behind  bool   `json:"behind"`
				} `json:"relay"`
				Seam *struct {
					Version string `json:"version"`
					Source  bool   `json:"source"`
					Behind  bool   `json:"behind"`
				} `json:"seam"`
			} `json:"builds"`
		} `json:"paired"`
	}
	getJSON(t, mux, "/console/devices", &data)
	require.Equal(t, "v0.12.3", data.ServerBuild)
	seen := 0
	for _, d := range data.Paired {
		switch d.ID {
		case behind.ID:
			require.Equal(t, "v0.12.1", d.Builds.Relay.Version)
			require.True(t, d.Builds.Relay.Behind)
			require.False(t, d.Builds.Seam.Behind)
		case older.ID:
			require.True(t, d.Builds.Relay.None)
			require.True(t, d.Builds.Relay.Behind)
			require.Nil(t, d.Builds.Seam)
		case keyed.ID:
			require.Nil(t, d.Builds.Relay)
			require.True(t, d.Builds.Seam.Source)
		case quiet.ID:
			require.Nil(t, d.Builds.Relay)
			require.Nil(t, d.Builds.Seam)
		default:
			continue
		}
		seen++
	}
	require.Equal(t, 4, seen)
}

// A daemon whose build names no release, or a console that runs no update
// check, compares nothing: the builds are shown, none is marked.
func TestDevBuildDevicesPage_NothingToCompareWithMarksNothing(t *testing.T) {
	for name, version := range map[string]string{"a source build": "0.12.3", "no update check": ""} {
		t.Run(name, func(t *testing.T) {
			db, pairing, mux := devBuildConsole(t, update.DistributionSource, version)
			d := devBuildPair(t, db, pairing, devices.KindRelay, "example-laptop", store.DeviceBuilds{HasRelay: true, Relay: "0.12.1"})
			old := devBuildPair(t, db, pairing, devices.KindRelay, "example-old", store.DeviceBuilds{HasRelay: true})
			body := getPeek(t, mux, "/console/settings?s=devices").Body.String()
			require.Contains(t, devBuildItem(t, body, d.ID), "relay v0.12.1</small>")
			require.Contains(t, devBuildItem(t, body, old.ID), "relay of an earlier release, which names no build</small>")
			require.NotContains(t, body, "badge warn compact")
			require.NotContains(t, body, "data-device-behind")
		})
	}
}

// Only a parsed version is ever shown: a value in the table that is not one
// (written by hand, or by anything but the edge) reads as a source build, and
// its text never reaches the page.
func TestDevBuildDevicesPage_NeverShowsTheStoredText(t *testing.T) {
	db, pairing, mux := devBuildConsole(t, update.DistributionRelease, "0.12.3")
	d := devBuildPair(t, db, pairing, devices.KindKey, "example-ci", store.DeviceBuilds{HasSeam: true, Seam: "0.12.3"})
	_, err := db.Exec(`UPDATE devices SET seam_build = '0.1<i>x</i>' WHERE id = ?`, d.ID)
	require.NoError(t, err)
	body := getPeek(t, mux, "/console/settings?s=devices").Body.String()
	item := devBuildItem(t, body, d.ID)
	require.Contains(t, item, "seam a source build</small>")
	require.NotContains(t, body, "0.1&lt;i&gt;")
	require.NotContains(t, body, "<i>x</i>")
	js := getPeekJSON(t, mux, "/console/devices")
	require.NotContains(t, js, "0.1\u003ci", "nor the JSON")
	require.NotContains(t, js, "<i>x")
	require.Contains(t, js, `"source": true`)
}

// getPeekJSON is the JSON answer of an authenticated GET of path.
func getPeekJSON(t *testing.T, mux *http.ServeMux, path string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Accept", "application/json")
	rr := do(mux, req)
	require.Equal(t, http.StatusOK, rr.Code)
	return rr.Body.String()
}
