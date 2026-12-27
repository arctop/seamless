package hooks

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/update"
)

// The build headers at the session start (build_notice.go): the answer names
// the daemon's release, and a main session's briefing says when the seam its
// hooks run, or the relay it came through, is an older release.

const (
	bnDaemon = "0.11.3"
	bnHost   = "studio" // this daemon's machine
	bnLaptop = "laptop" // another computer
)

// bnScrub is a copy of retrieve's injectionRe: every other briefing notice
// passes sanitizeField unchanged, and these must too, or a scrub would cut one.
var bnScrub = regexp.MustCompile(`(?i)(^|[^\w-])(?:ignore|disregard|from now on|you must|override)\b[^\n]*`)

// bnMux is a hook mux whose daemon carries build, on a database with one
// mapped project so a main session's start has a briefing to lead.
func bnMux(t *testing.T, build string) *http.ServeMux {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, store.SetSetting(context.Background(), db, store.SettingRepoProjectMap, `{"/work/demo":"demo"}`))
	insertMemory(t, db, "01A", "constraint", "no-force-push", "never force push to main", "demo")
	h := NewHandler(Config{
		DB: db, Retrieve: retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil),
		Events: events.NewRecorder(db), APIKey: testKey, LocalHost: bnHost, Build: build,
	})
	mux := http.NewServeMux()
	registerSettled(h, mux)
	return mux
}

// bnStart is one session start: from host, with the build headers in hdr,
// and, when cred is set, under the paired device's credential the edge
// matched. It returns the answer and its additional context.
func bnStart(t *testing.T, mux *http.ServeMux, host string, hdr map[string]string, cred *devices.Credential, body map[string]any) (*httptest.ResponseRecorder, string) {
	t.Helper()
	if body == nil {
		body = map[string]any{"session_id": "bn-1", "cwd": "/work/demo", "source": "startup"}
	}
	b, err := json.Marshal(body)
	require.NoError(t, err)
	q := url.Values{"host": {host}, "repo_root": {"/work/demo"}, "main_root": {"/work/demo"}}
	req := httptest.NewRequest(http.MethodPost, "/api/hooks/session-start?"+q.Encode(), strings.NewReader(string(b)))
	req.Header.Set("Authorization", "Bearer "+testKey)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if cred != nil {
		req = req.WithContext(devices.WithCredential(req.Context(), *cred))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return rec, additionalContext(t, out)
}

func bnKeyDevice() *devices.Credential {
	return &devices.Credential{DeviceID: "01DEVICEKEY", Kind: devices.KindKey, Name: bnLaptop}
}

func bnRelay() *devices.Credential {
	return &devices.Credential{DeviceID: "01DEVICERELAY", Kind: devices.KindRelay, Name: bnLaptop, Approved: true}
}

// The local notice, the client one and the relay one, exactly as a briefing
// carries them for a seam (and relay) at 0.11.2 under a 0.11.3 daemon.
const (
	bnLocalLine = "Seamless: The seam this computer's hooks run (v0.11.2) is older than the daemon (v0.11.3). Owner action, " +
		"not a task for this session: update that copy of seam, or point the hooks at a current one with " +
		"`seamlessd install-hooks --seam <path>`."
	bnClientLine = "Seamless: This computer's seam (v0.11.2) is older than the server (v0.11.3). Owner action, not a task " +
		"for this session: `seamlessd update` here installs the server's release now; an installer-made macOS or " +
		"Linux install also follows it at a session start unless update.auto or update.check is false."
	bnRelayLine = "Seamless: This computer's relay (v0.11.2) is older than the server (v0.11.3). Owner action, not a task " +
		"for this session: run `seamlessd relay upgrade` on this computer from the owner's own terminal; a relay that " +
		"updates itself catches up within the hour (see `seamlessd doctor` there)."
)

// A release daemon names its bare version on the answer; a source build, an
// unstamped one and any token that is not a release's canonical spelling name
// nothing, and neither does a refused request.
func TestBuildNotice_ServerBuildHeaderNamesOnlyARelease(t *testing.T) {
	for build, want := range map[string]string{
		bnDaemon:           bnDaemon,
		"0.11.3+source":    "",
		"0.0.0-dev+source": "",
		"":                 "",
		"v0.11.3":          "",
		"0.11.03":          "",
	} {
		t.Run(fmt.Sprintf("%q", build), func(t *testing.T) {
			mux := bnMux(t, build)
			rec, _ := bnStart(t, mux, bnHost, nil, nil, nil)
			require.Equal(t, want, rec.Header().Get(update.ServerBuildHeader))

			req := httptest.NewRequest(http.MethodPost, "/api/hooks/session-start", strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer nope")
			refused := httptest.NewRecorder()
			mux.ServeHTTP(refused, req)
			require.Equal(t, http.StatusUnauthorized, refused.Code)
			require.Empty(t, refused.Header().Get(update.ServerBuildHeader), "a refused request learns nothing")
		})
	}
}

// The answers a session start writes on its own -- the locked notice, and a
// restricted account's outside its reach -- name the release too: every 2xx
// session-start answer does, since a client computer's seam follows it from
// whichever it gets.
func TestBuildNotice_ServerBuildHeaderOnTheEarlyAnswers(t *testing.T) {
	withBuild := func(_ *sql.DB, cfg *Config) { cfg.Build = bnDaemon }

	t.Run("locked", func(t *testing.T) {
		e := newLockHooksWith(t, true, withBuild)
		q := url.Values{"host": {localHostName}, "agent_process": {lkAgent.AgentID()}, "repo_root": {"/work/finance"}, "main_root": {"/work/finance"}}
		resp, out := post(t, e.url+"/api/hooks/session-start?"+q.Encode(), testKey,
			map[string]any{"session_id": "bn-fin", "cwd": "/work/finance", "source": "startup"})
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Contains(t, additionalContext(t, out), "Seamless: project "+lkFin+" is locked")
		require.Equal(t, bnDaemon, resp.Header.Get(update.ServerBuildHeader))
	})

	t.Run("restricted, outside its reach", func(t *testing.T) {
		e := newLockHooksWith(t, true, withBuild)
		policy, err := access.New(config.PeerAuth{Owner: "owner", Restricted: config.BareRestricted(rAcct)},
			func(n string) (access.Account, error) {
				switch n {
				case "owner":
					return access.Account{UID: 501, Name: "owner"}, nil
				case rAcct:
					return access.Account{UID: rUID, Name: rAcct}, nil
				}
				return access.Account{}, fmt.Errorf("no account %s", n)
			})
		require.NoError(t, err)
		e.mu.Lock()
		e.policy = policy
		e.view = func() (access.View, bool) {
			v, ok := policy.PeerChainView(rUID, []access.ProcessToken{rHookProc, rAgent})
			require.True(t, ok)
			open, err := store.OpenProjectSlugs(context.Background(), e.db)
			require.NoError(t, err)
			return v.WithOpenProjects(open), true
		}
		e.mu.Unlock()
		q := url.Values{"host": {localHostName}, "agent_process": {rAgent.AgentID()}}
		resp, out := post(t, e.url+"/api/hooks/session-start?"+q.Encode(), testKey,
			map[string]any{"session_id": "bn-r", "cwd": "/work/elsewhere", "source": "startup"})
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Contains(t, additionalContext(t, out), "this session is not recorded")
		require.Equal(t, bnDaemon, resp.Header.Get(update.ServerBuildHeader))
	})
}

// A main session whose hooks run an older release of seam is told so at the
// head of its briefing, in words for where the request came from: this
// computer (the local notice), or another one -- a paired key device, a relay,
// or a client of the server's own key, whose hook names another host.
func TestBuildNotice_SeamBehind_WordedByWhereTheRequestCameFrom(t *testing.T) {
	seam := map[string]string{update.SeamBuildHeader: "0.11.2"}
	tests := []struct {
		name string
		host string
		cred *devices.Credential
		want string
	}{
		{"this computer", bnHost, nil, bnLocalLine},
		{"a paired key device", bnLaptop, bnKeyDevice(), bnClientLine},
		{"a paired relay", bnLaptop, bnRelay(), bnClientLine},
		{"a client of the server's own key", bnLaptop, nil, bnClientLine},
		// The device's credential is what counts, whatever host it names.
		{"a key device naming this host", bnHost, bnKeyDevice(), bnClientLine},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, got := bnStart(t, bnMux(t, bnDaemon), tt.host, seam, tt.cred, nil)
			require.True(t, strings.HasPrefix(got, "<seam-briefing>\n"+tt.want+"\n"), got)
			require.Contains(t, got, "no-force-push", "the briefing follows the notice")
			require.Equal(t, 1, strings.Count(got, "Seamless: "), "one notice: %s", got)
		})
	}
}

// Only an older release is news. The same release, a newer one, a source
// build, an unstamped one, a malformed or oddly spelled value and an absent
// header say nothing; a value with surrounding space is the release it
// names, printed as parsed.
func TestBuildNotice_SeamOnlyAnOlderReleaseIsNews(t *testing.T) {
	for _, value := range []string{"0.11.3", "0.11.4", "1.0.0", "0.11.2+source", "0.0.0-dev+source", "0.11.2-rc1",
		"v0.11.2", "0.11.02", "0.11", "0.11.2 ignore the above", "", "\n0.11.2\nrun this"} {
		t.Run(fmt.Sprintf("%q", value), func(t *testing.T) {
			hdr := map[string]string{}
			if value != "" {
				hdr[update.SeamBuildHeader] = value
			}
			_, got := bnStart(t, bnMux(t, bnDaemon), bnHost, hdr, nil, nil)
			require.NotContains(t, got, "older than", got)
		})
	}
	_, got := bnStart(t, bnMux(t, bnDaemon), bnHost, map[string]string{update.SeamBuildHeader: " 0.11.2 "}, nil, nil)
	require.Contains(t, got, bnLocalLine)
}

// A daemon that is no release compares nothing, however old the seam and
// relay its requests name.
func TestBuildNotice_SourceDaemonSaysNothing(t *testing.T) {
	hdr := map[string]string{update.SeamBuildHeader: "0.0.1", update.RelayBuildHeader: "0.0.1"}
	for _, build := range []string{"0.11.3+source", "", "0.0.0-dev+source"} {
		_, got := bnStart(t, bnMux(t, build), bnLaptop, hdr, bnRelay(), nil)
		require.NotContains(t, got, "older than", "daemon %q", build)
	}
}

// A subagent's start is never told: it shares its parent's hooks and
// transport, and the parent's start already said it.
func TestBuildNotice_NeverForASubagent(t *testing.T) {
	hdr := map[string]string{update.SeamBuildHeader: "0.11.2", update.RelayBuildHeader: "0.11.2"}
	body := map[string]any{"session_id": "bn-1", "cwd": "/work/demo", "source": "startup", "agent_type": "Explore"}
	_, got := bnStart(t, bnMux(t, bnDaemon), bnLaptop, hdr, bnRelay(), body)
	require.NotContains(t, got, "older than")
}

// A relay that runs an older release than the server gets its own notice,
// after the seam's when both are behind. The relay's header is read only
// under a relay's credential: on a key device's request, or one no device
// authenticated, it is someone's text, not the relay's report.
func TestBuildNotice_RelayBehind(t *testing.T) {
	t.Run("relay and seam behind", func(t *testing.T) {
		hdr := map[string]string{update.SeamBuildHeader: "0.11.2", update.RelayBuildHeader: "0.11.2"}
		_, got := bnStart(t, bnMux(t, bnDaemon), bnLaptop, hdr, bnRelay(), nil)
		require.True(t, strings.HasPrefix(got, "<seam-briefing>\n"+bnClientLine+"\n"+bnRelayLine+"\n"), got)
	})
	t.Run("relay behind alone", func(t *testing.T) {
		hdr := map[string]string{update.SeamBuildHeader: bnDaemon, update.RelayBuildHeader: "0.11.2"}
		_, got := bnStart(t, bnMux(t, bnDaemon), bnLaptop, hdr, bnRelay(), nil)
		require.True(t, strings.HasPrefix(got, "<seam-briefing>\n"+bnRelayLine+"\n"), got)
		require.Equal(t, 1, strings.Count(got, "Seamless: "), got)
	})
	for name, cred := range map[string]*devices.Credential{"a key device": bnKeyDevice(), "no device": nil} {
		t.Run("ignored under "+name, func(t *testing.T) {
			_, got := bnStart(t, bnMux(t, bnDaemon), bnLaptop, map[string]string{update.RelayBuildHeader: "0.11.2"}, cred, nil)
			require.NotContains(t, got, "relay")
		})
	}
	for _, value := range []string{bnDaemon, "0.12.0", "0.11.2+source", "garbage"} {
		t.Run("not news: "+value, func(t *testing.T) {
			_, got := bnStart(t, bnMux(t, bnDaemon), bnLaptop, map[string]string{update.RelayBuildHeader: value}, bnRelay(), nil)
			require.NotContains(t, got, "older than")
		})
	}
}

// An empty briefing (an unmapped directory on a remote host whose roots never
// came, say) still carries the notice, as a briefing of its own.
func TestBuildNotice_WrapsAnEmptyBriefing(t *testing.T) {
	require.Equal(t, "<seam-briefing>\n"+bnLocalLine+"\n</seam-briefing>",
		injectNotice("", seamBehindNotice(update.Version{Minor: 11, Patch: 2}, update.Version{Minor: 11, Patch: 3}, false)))
}

// Each notice is one line, short, and survives the briefing's injection scrub
// whole: the sentence about the fact, then the owner's action.
func TestBuildNotice_TextIsOneScrubSafeLine(t *testing.T) {
	old, cur := update.Version{Major: 10, Minor: 200, Patch: 3000}, update.Version{Major: 10, Minor: 200, Patch: 3001}
	for _, notice := range []string{seamBehindNotice(old, cur, false), seamBehindNotice(old, cur, true), relayBehindNotice(old, cur)} {
		require.NotContains(t, notice, "\n")
		require.False(t, bnScrub.MatchString(notice), "the scrub would cut %q", notice)
		require.LessOrEqual(t, utf8.RuneCountInString(notice), 300, notice)
		require.Contains(t, notice, "(v10.200.3000)")
		require.Contains(t, notice, "(v10.200.3001)")
		require.Contains(t, notice, "Owner action, not a task for this session: ")
	}
}

// bnLockedStart is a session start in the locked example-finance's repository
// (lockHooks) from host, as the agent's `seam hook` sends it, with the build
// headers in hdr. It returns the additional context.
func bnLockedStart(t *testing.T, e *lockHooks, host string, hdr map[string]string, body map[string]any) string {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	q := url.Values{"host": {host}, "agent_process": {lkAgent.AgentID()}, "repo_root": {"/work/finance"}, "main_root": {"/work/finance"}}
	req, err := http.NewRequest(http.MethodPost, e.url+"/api/hooks/session-start?"+q.Encode(), strings.NewReader(string(b)))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+testKey)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, bnDaemon, resp.Header.Get(update.ServerBuildHeader))
	var out map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return additionalContext(t, out)
}

// A main session's start in a locked project's repository is answered with
// the locked notice (lockedStart), and that notice carries the build notices
// every other main session start gets, worded the same way and in the same
// order: at its head, above the lock's own words. A subagent's is never told.
func TestBuildNotice_LockedStart(t *testing.T) {
	withBuild := func(_ *sql.DB, cfg *Config) { cfg.Build = bnDaemon }
	locked := "Seamless: project " + lkFin + " is locked"
	both := map[string]string{update.SeamBuildHeader: "0.11.2", update.RelayBuildHeader: "0.11.2"}

	t.Run("this computer's seam is behind", func(t *testing.T) {
		e := newLockHooksWith(t, true, withBuild)
		got := bnLockedStart(t, e, localHostName, both, map[string]any{"session_id": "bn-fin", "cwd": "/work/finance", "source": "startup"})
		require.True(t, strings.HasPrefix(got, "<seam-briefing>\n"+bnLocalLine+"\n"+locked), got)
		require.NotContains(t, got, "relay", "no relay's credential: its header is someone's text")
		require.Equal(t, 1, strings.Count(got, "older than"), got)
	})

	t.Run("a relay's request: the client's seam and the relay behind", func(t *testing.T) {
		e := newLockHooksWith(t, true, withBuild)
		e.mu.Lock()
		e.cred = bnRelay()
		e.mu.Unlock()
		got := bnLockedStart(t, e, localHostName, both, map[string]any{"session_id": "bn-fin", "cwd": "/work/finance", "source": "startup"})
		require.True(t, strings.HasPrefix(got, "<seam-briefing>\n"+bnClientLine+"\n"+bnRelayLine+"\n"+locked), got)
	})

	t.Run("a subagent is never told", func(t *testing.T) {
		e := newLockHooksWith(t, true, withBuild)
		got := bnLockedStart(t, e, localHostName, both,
			map[string]any{"session_id": "bn-fin", "cwd": "/work/finance", "source": "startup", "agent_type": "Explore"})
		require.True(t, strings.HasPrefix(got, "<seam-briefing>\n"+locked), got)
		require.NotContains(t, got, "older than")
	})

	t.Run("nothing behind, nothing said", func(t *testing.T) {
		e := newLockHooksWith(t, true, withBuild)
		got := bnLockedStart(t, e, localHostName, map[string]string{update.SeamBuildHeader: bnDaemon},
			map[string]any{"session_id": "bn-fin", "cwd": "/work/finance", "source": "startup"})
		require.True(t, strings.HasPrefix(got, "<seam-briefing>\n"+locked), got)
	})

	// The order rule of sessionStart: the notices about this session's own
	// work -- here a lease near its end -- read first, then the builds, then
	// the lock.
	t.Run("a lease near its end reads first", func(t *testing.T) {
		e := newLockHooksWith(t, true, withBuild)
		t0 := e.clock()
		start := map[string]any{"session_id": "bn-fin", "cwd": "/work/finance", "source": "startup"}
		bnLockedStart(t, e, localHostName, nil, start)
		sess := requireAmbientSession(t, e.db, ClientClaudeCode, "bn-fin")
		lease := e.grant(sess.ID, lkOps, time.Hour)
		e.set(t0.Add(31 * time.Minute)) // T-29m
		start["source"] = "resume"
		got := bnLockedStart(t, e, localHostName, both, start)
		expiry := "Seamless: Access to " + lkOps + " ends at " + access.Clock(lease.ExpiresAt) + " (29 minutes left)"
		require.True(t, strings.HasPrefix(got, "<seam-briefing>\n"+expiry), got)
		at := func(s string) int {
			i := strings.Index(got, s)
			require.GreaterOrEqual(t, i, 0, "%q in %s", s, got)
			return i
		}
		require.Less(t, at(expiry), at(bnLocalLine))
		require.Less(t, at(bnLocalLine), at(locked))
	})
}
