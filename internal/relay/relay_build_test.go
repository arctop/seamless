//go:build darwin || linux

package relay

// The relay names the build of the seamlessd it runs on every request it
// forwards (plan:client-updates), and nothing a local caller sent about it.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/update"
)

// devBuildRelayHeaders are the build headers of every spelling in h.
func devBuildRelayHeaders(h http.Header) []string {
	var out []string
	for name, v := range h {
		if strings.EqualFold(name, update.RelayBuildHeader) {
			out = append(out, v...)
		}
	}
	return out
}

// Every forwarded request carries the relay's own build token, once, after
// every copy the caller sent is removed, in any spelling; a source build's
// token is the version with "+source"; a forwarder told no build sends none.
func TestDevBuildRelayForward_NamesItsOwnBuildAndNoCallersCopy(t *testing.T) {
	planted := http.Header{update.RelayBuildHeader: {"9.9.9"}, "x-seamless-build-relay": {"8.8.8"}}
	for _, tc := range []struct {
		name, distribution, version string
		want                        []string
	}{
		{"a release", update.DistributionRelease, "0.12.3", []string{"0.12.3"}},
		{"a source build", update.DistributionSource, "0.12.3", []string{"0.12.3+source"}},
		{"a snapshot", update.DistributionRelease, "0.12.3-SNAPSHOT-abc", []string{"0.12.3-SNAPSHOT-abc+source"}},
		{"told none", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := v2Recorder{got: make(chan *http.Request, 1)}
			f := v2Forwarder(t, rec, nil)
			if tc.version != "" {
				require.Same(t, f, f.ReportingBuild(tc.distribution, tc.version))
			}
			status, _, got := v2Serve(t, f, rec, v2Caller(501, 4210), planted)
			require.Equal(t, http.StatusOK, status)
			require.NotNil(t, got)
			require.Equal(t, tc.want, devBuildRelayHeaders(got.Header), "the relay's own build, and no caller's copy")
			_, ok := update.ParseBuild(got.Header.Get(update.RelayBuildHeader))
			require.Equal(t, tc.distribution == update.DistributionRelease && tc.version == "0.12.3", ok,
				"only a release's token reads as a release")
		})
	}
}

// Through a real relay and the server's real edge: the server records the
// relay's build and the seam build its caller named, never the build a local
// caller planted.
func TestDevBuildRelayForward_TheServerRecordsTheRelaysBuild(t *testing.T) {
	s := relayNewPairServer(t, false)
	l := relayLayoutAt(t)
	st, err := Pair(context.Background(), l.DataDir, PairOptions{OwnerUID: relayTestOwner, Server: s.ts.URL, Code: s.relayCode(t),
		Name: "example-laptop", ServerFingerprint: s.cert.fp, CA: s.cert.pem})
	require.NoError(t, err)
	fwd, err := st.Forwarder(l.DataDir, relayLogger())
	require.NoError(t, err)
	client := relayRunHandler(t, l, fwd.ReportingBuild(update.DistributionRelease, "0.12.3"))

	status, _, _ := relayDo(t, client, http.MethodPost, "/api/hooks/session-start",
		http.Header{update.RelayBuildHeader: {"0.99.0"}, update.SeamBuildHeader: {"0.12.1"}}, "{}")
	require.Equal(t, http.StatusOK, status)
	d, err := store.DeviceByID(context.Background(), s.db, st.DeviceID)
	require.NoError(t, err)
	require.Equal(t, "0.12.3", d.RelayBuild, "the relay's build, never the one its caller planted")
	require.Equal(t, "0.12.1", d.SeamBuild)
	require.NotNil(t, d.RelayBuildSeenAt)
}
