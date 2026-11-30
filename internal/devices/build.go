package devices

// The builds a paired computer reports (plan:client-updates): a relay names
// the build of the seamlessd it runs on every request it forwards
// (update.RelayBuildHeader), and seam names its own on every hook request
// (update.SeamBuildHeader). The edge records both per device
// (store.RecordDeviceBuilds), so the Devices page can say which computer has
// fallen behind this server.
//
// RelayBuildHeader is a relay's own report, and reaches a route only as one:
// the edge keeps it on a request an active relay's certificate authenticated
// and removes every other copy (Edge), and RelayBuildGuard removes it from
// every request that carries no relay's Credential, on the listeners the edge
// does not front (the peer_auth socket, and TCP while pairing is off). A route
// may therefore read it as the relay's report, never as a caller's claim.

import (
	"net/http"
	"strings"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/update"
)

// StripRelayBuild removes every update.RelayBuildHeader from h, in any case,
// and reports how many it removed.
func StripRelayBuild(h http.Header) int {
	n := 0
	for name := range h {
		if strings.EqualFold(name, update.RelayBuildHeader) {
			delete(h, name)
			n++
		}
	}
	return n
}

// RelayBuildGuard serves next with update.RelayBuildHeader removed from every
// request whose context carries no relay's Credential (WithCredential, which
// only the edge sets, for an active relay it matched). It wraps the routes
// every listener serves, so the header is the relay's own report wherever a
// route reads it: on the peer_auth socket and on a TCP listener without the
// edge it is always removed, and behind the edge it survives on a relay's
// request alone.
func RelayBuildGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := CredentialOf(r.Context()); !ok || c.Kind != KindRelay {
			StripRelayBuild(r.Header)
		}
		next.ServeHTTP(w, r)
	})
}

// relayBuildOf reads a relay's request's build header, under its Credential,
// for the edge: the one value it carries, or "" when it carries none. A
// header set more than once is no report: it is removed, and the relay reads
// as one that named none.
func relayBuildOf(h http.Header) string {
	var vals []string
	for name, v := range h {
		if strings.EqualFold(name, update.RelayBuildHeader) {
			vals = append(vals, v...)
		}
	}
	if len(vals) != 1 {
		StripRelayBuild(h)
		return ""
	}
	if name := http.CanonicalHeaderKey(update.RelayBuildHeader); h[name] == nil {
		// One value under another spelling: the routes read the canonical one.
		StripRelayBuild(h)
		h[name] = vals
	}
	return vals[0]
}

// recordedBuild is the form the devices table records a build token in
// (store.ValidDeviceBuild): a published release's version as update.ParseBuild
// reads it, "" for none, and store.DeviceBuildSource for anything else -- a
// source build, or a value that names no release. The token's own text is
// never kept.
func recordedBuild(token string) string {
	if strings.TrimSpace(token) == "" {
		return ""
	}
	if v, ok := update.ParseBuild(token); ok {
		return v.String()
	}
	return store.DeviceBuildSource
}

// requestBuilds is what r, a request the edge matched to an active device,
// reported of its builds. A relay's request reports the relay's when it names
// one (relayBuild), or when it forwards a local caller (forwarded): a relay
// names its build on every request it forwards, so one that forwards a caller
// and names none is a relay of an earlier release (recorded as ""). A
// relay's own request that forwards no one and names nothing -- its startup
// probe of /healthz, doctor's -- reports nothing, so it never reads as an
// earlier release's. A request carrying update.SeamBuildHeader reports
// seam's.
func requestBuilds(r *http.Request, cred Credential, relayBuild string, forwarded bool) store.DeviceBuilds {
	var b store.DeviceBuilds
	if cred.Kind == KindRelay && (forwarded || relayBuild != "") {
		b.HasRelay, b.Relay = true, recordedBuild(relayBuild)
	}
	if seam := r.Header.Get(update.SeamBuildHeader); strings.TrimSpace(seam) != "" {
		b.HasSeam, b.Seam = true, recordedBuild(seam)
	}
	return b
}
