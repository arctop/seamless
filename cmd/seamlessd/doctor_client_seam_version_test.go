package main

// The client.version row (plan:client-updates): this computer's seamlessd and
// the seam its hooks run, against the release the server names at /healthz.

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// devBuildClientEnv is a client computer running seamlessd version (a
// release build from commit "bbbbbbb" unless the test says otherwise),
// talking to a server that runs serverVersion from commit "aaaaaaa", with the
// hooks' seams and their commits as given ("" for none).
func devBuildClientEnv(version, serverVersion string, seams map[string]string) clientVersionEnv {
	env := clientVersionEnv{distribution: update.DistributionRelease, version: version, commit: "bbbbbbb",
		revision: func(path string) (string, bool) {
			rev := seams[path]
			return rev, rev != ""
		},
		server: func() (healthzFacts, bool) {
			return healthzFacts{version: serverVersion, commit: "aaaaaaa", distribution: update.DistributionRelease}, true
		},
	}
	for path := range seams {
		env.seams = append(env.seams, path)
	}
	return env
}

func TestDevBuildClientVersionRow(t *testing.T) {
	const serverRev = "aaaaaaa0123456789abcdef0123456789abcdef0"
	const ownRev = "bbbbbbb0123456789abcdef0123456789abcdef0"
	const otherRev = "ccccccc0123456789abcdef0123456789abcdef0"
	for _, tc := range []struct {
		name    string
		env     clientVersionEnv
		status  checkStatus
		has     []string
		hasNone []string
	}{
		{
			name: "the server's release, seam built from its commit", status: statusOK,
			env:     devBuildClientEnv("0.12.3", "0.12.3", map[string]string{"/opt/seamless/client/seam": serverRev}),
			has:     []string{"seamlessd here is the server's release, v0.12.3", "seam /opt/seamless/client/seam is built from the server's commit"},
			hasNone: []string{"update Seamless"},
		},
		{
			name: "behind", status: statusWarn,
			env: devBuildClientEnv("0.12.1", "0.12.3", map[string]string{"/usr/local/bin/seam": ownRev}),
			has: []string{"seamlessd v0.12.1 here is behind the server's v0.12.3", "seam /usr/local/bin/seam is built from this seamlessd's commit",
				": update Seamless on this computer to the server's release, v0.12.3"},
		},
		{
			name: "newer than the server", status: statusInfo,
			env: devBuildClientEnv("0.13.0", "0.12.3", nil),
			has: []string{"seamlessd v0.13.0 here is newer than the server's v0.12.3, which client computers follow"},
		},
		{
			name: "a seam from neither commit", status: statusWarn,
			env: devBuildClientEnv("0.12.3", "0.12.3", map[string]string{"/home/owner/.local/bin/seam": otherRev}),
			has: []string{"seam /home/owner/.local/bin/seam is built from commit ccccccc, neither this seamlessd's nor the server's, so it may be behind",
				": update Seamless on this computer to the server's release, v0.12.3"},
		},
		{
			name: "a seam that names no commit", status: statusInfo,
			env: devBuildClientEnv("0.12.3", "0.12.3", map[string]string{"/opt/seam": ""}),
			has: []string{"seam /opt/seam names no commit, so its release cannot be told"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := clientVersionRow(tc.env)
			require.Equal(t, "client.version", got.name)
			require.Equal(t, tc.status, got.status, got.detail)
			for _, s := range tc.has {
				require.Contains(t, got.detail, s)
			}
			for _, s := range tc.hasNone {
				require.NotContains(t, got.detail, s)
			}
		})
	}

	t.Run("nothing to compare", func(t *testing.T) {
		env := devBuildClientEnv("0.12.3", "0.12.3", nil)
		env.server = func() (healthzFacts, bool) { return healthzFacts{}, false }
		got := clientVersionRow(env)
		require.Equal(t, statusInfo, got.status)
		require.Equal(t, "the server's /healthz did not answer, so seamlessd v0.12.3 here was not compared with its release", got.detail)

		env = devBuildClientEnv("0.12.3", "0.12.3", nil)
		env.server = func() (healthzFacts, bool) {
			return healthzFacts{version: "0.12.3", commit: "aaaaaaa", distribution: update.DistributionSource}, true
		}
		got = clientVersionRow(env)
		require.Equal(t, statusInfo, got.status)
		require.Equal(t, "the server runs a build that names no release, so seamlessd v0.12.3 here was not compared with it", got.detail)

		env = devBuildClientEnv("0.12.3", "0.12.3", nil)
		env.distribution = update.DistributionSource
		got = clientVersionRow(env)
		require.Equal(t, statusInfo, got.status)
		require.Equal(t, "this seamlessd, a build that names no release, is not compared with the server's v0.12.3", got.detail)
	})

	t.Run("only parsed versions are shown", func(t *testing.T) {
		env := devBuildClientEnv("0.12.3", "<b>9</b>", nil)
		got := clientVersionRow(env)
		require.Equal(t, statusInfo, got.status, "a server version that does not parse names no release")
		require.NotContains(t, got.detail, "<b>")
	})
}

// The row is on every client computer, and reads the server's /healthz
// through the client config's server_url: the version without its commit,
// and the distribution, so only a release's build is compared. A server
// computer's report has no such row.
func TestDevBuildClientVersionRow_ReadsTheServersHealthz(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/healthz", r.URL.Path)
		require.Empty(t, r.Header.Get("Authorization"), "/healthz needs no key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"0.12.3+aaaaaaa","commit":"aaaaaaa","distribution":"release"}`))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	writeClientConfig(t, dir, srv.URL, filepath.Join(dir, "seamless-data"))
	t.Setenv("USERPROFILE", dir)
	cfg, err := config.Load()
	require.NoError(t, err)

	h, ok := readHealthz(cfg)
	require.True(t, ok)
	require.Equal(t, healthzFacts{version: "0.12.3", commit: "aaaaaaa", distribution: update.DistributionRelease}, h)
	v, release := h.release()
	require.True(t, release)
	require.Equal(t, "0.12.3", v.String())

	var row *check
	for _, c := range clientSeamChecks(cfg) {
		if c.name == "client.version" {
			row = &c
		}
	}
	require.NotNil(t, row, "a client computer's report carries the row")
	// The test binary is no release build: it says so, and names the server's.
	require.True(t, strings.HasPrefix(row.detail, "this seamlessd, a build that names no release, is not compared with the server's v0.12.3"),
		row.detail)

	server := config.Defaults()
	for _, c := range clientSeamChecks(server) {
		require.NotEqual(t, "client.version", c.name, "a server's report has no client.version row")
	}
}
