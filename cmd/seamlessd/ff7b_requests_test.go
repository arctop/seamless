package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	mcpclient "github.com/mark3labs/mcp-go/client"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// FF7b (plan family-fences-board-warrants; owner decision F10): with
// isolation.requests off in the file, the family_fences switch turns access
// requests on and off at the next request, with no restart, on the read-grant
// matrix's daemon as serve wires it (the read grants always built): on the
// peer_auth socket, and over TCP without peer_auth. Off, every answer is the
// one a daemon without read grants gives (TestPeerAuthMatrix_AdvisoryOff runs
// the same wiring with the switch never on).
func TestPeerAuthMatrix_FamilyFencesTurnOnRequestsLive(t *testing.T) {
	for _, peer := range []bool{true, false} {
		name := "without peer_auth"
		if peer {
			name = "peer_auth socket"
		}
		t.Run(name, func(t *testing.T) {
			r := newGMRig(t, peer, false)
			r.plantAll()
			conf := r.items[gmConf]
			sess := r.stamp(gmHome, "cc/home-agent", gmAgent)
			var cli *mcpclient.Client
			base, key := r.tcp.URL, gmKey
			if peer {
				base, key = r.socket(gmBridge, gmAgent).URL, ""
			}
			cli = r.dial(base, key, gmAgent)
			setFences := func(on bool) {
				t.Helper()
				f := r.cfg.Features
				f.FamilyFences = on
				require.NoError(t, store.SetFeaturesConfig(r.ctx, r.db, f))
			}
			accessWords := func() string {
				t.Helper()
				res, err := cli.ListTools(r.ctx, mcpgo.ListToolsRequest{})
				require.NoError(t, err)
				for _, tool := range res.Tools {
					if tool.Name == mcp.AccessRequestTool {
						return tool.Description
					}
				}
				return ""
			}
			off := func(stage string) {
				t.Helper()
				items, isErr := gmCall(t, cli, "notes_read", map[string]any{"id": conf.noteID})
				require.True(t, isErr, stage)
				require.Equal(t, []string{"notes_read: " + gmOffRefusal(gmConf)}, items, "%s: word for word, one line", stage)
				words := accessWords()
				if peer {
					require.True(t, strings.HasPrefix(words, "Ask the owner for access to a locked project."),
						"%s: a locked project's access_request, in the Catalog's words: %s", stage, words)
				} else {
					require.Empty(t, words, "%s: access_request is not listed", stage)
					status, body := r.consoleDo(r.tcp.URL, gmKey, http.MethodGet, "/console/access?format=json", nil, nil)
					require.Equal(t, http.StatusNotFound, status, "%s: no access pages: %s", stage, body)
				}
			}

			off("off")
			require.Zero(t, r.grantRows(""))
			require.Zero(t, r.count(`SELECT COUNT(*) FROM events WHERE kind = 'access.requested'`))

			setFences(true)
			items, isErr := gmCall(t, cli, "notes_read", map[string]any{"id": conf.noteID})
			require.True(t, isErr)
			ls := gmLines(t, items)
			require.Len(t, ls, 2, "the rule, then the remedy naming the request: %v", items)
			require.Equal(t, "notes_read: "+gmGrantRule(gmConf), ls[0])
			short := gmShort.FindString(ls[1])
			require.True(t, strings.HasPrefix(ls[1], "Remedy: read request "+short+" is waiting"), ls[1])
			gmNoSecretsBut(t, items[0], "the refusal")
			require.Equal(t, 1, r.grantRows(""))
			a, err := r.grants.Resolve(r.ctx, short)
			require.NoError(t, err)
			require.Equal(t, sess, a.SessionID, "filed for the conversation's own row")
			require.Equal(t, gmHome, a.FromProject)
			if peer {
				require.Equal(t, gmAgent.Key(), a.ProcessKey, "anchored to the agent: the socket walked its chain")
				require.True(t, strings.HasPrefix(accessWords(), "Ask the owner for a locked, confidential or sealed project."))
			} else {
				require.True(t, strings.HasPrefix(accessWords(), "Ask the owner for a confidential or sealed project. Present with "+
					"read grants on (isolation.requests, or the family_fences feature) on a server without peer_auth."))
				status, body := r.consoleDo(r.tcp.URL, gmKey, http.MethodGet, "/console/access?format=json", nil, nil)
				require.Equal(t, http.StatusOK, status, body)
				var page struct {
					Requests []struct {
						ID string `json:"id"`
					} `json:"requests"`
				}
				require.NoError(t, json.Unmarshal([]byte(body), &page), body)
				require.Len(t, page.Requests, 1, body)
			}
			// The explicit ask finds the same request waiting.
			got := gmOK(t, cli, mcp.AccessRequestTool, map[string]any{"project": gmConf})
			require.Equal(t, short, got["short_id"])
			require.Equal(t, false, got["filed"])

			setFences(false)
			off("off again")
			require.Equal(t, 1, r.grantRows(""), "the waiting request is kept, and nothing new is filed")
		})
	}
}

// The owner's process chain is walked for read grants only while access
// requests are on (requestsChains): with nothing locked, family_fences turns
// the walk on and off at the next request.
func TestPeerHandler_ChainsFollowRequestsLive(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	policy, err := access.New(config.PeerAuth{Owner: "owner"}, lockOwnerResolve)
	require.NoError(t, err)
	require.False(t, policy.HasLocked())
	cfg := config.Defaults()
	leases := storeLeasesWith(db, cfg.Features)
	leases.chains = requestsChains(cfg, db)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	hops := []access.ChainHop{{Token: access.ProcessToken{PID: 300, Version: 3000, Boot: "ff7b"}, Name: "seam"},
		{Token: access.ProcessToken{PID: 200, Version: 2000, Boot: "ff7b"}, Name: "claude"}}
	walk := func() (walked, process bool) {
		t.Helper()
		var got access.View
		h := peerHandler(policy, leases, discard, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got, _ = access.FromContext(r.Context())
		}))
		cred := peerCred{uid: 501, chain: func() ([]access.ChainHop, error) { walked = true; return hops, nil }}
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req = req.WithContext(context.WithValue(req.Context(), peerCredKey{}, cred))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		return walked, got.Principal().HasProcess
	}

	walked, process := walk()
	require.False(t, walked, "off: no chain is walked")
	require.False(t, process)

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{FamilyFences: true}))
	walked, process = walk()
	require.True(t, walked, "family_fences on: the next request walks the chain")
	require.True(t, process)

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))
	walked, _ = walk()
	require.False(t, walked, "off again, at the next request")

	cfg.Isolation.Requests = true
	leases.chains = requestsChains(cfg, db)
	walked, _ = walk()
	require.True(t, walked, "isolation.requests on in the file: walked whatever the switch says")
}

// requestsOn is the one predicate over the config and the console's stored
// override (features.RequestsOn): the file's isolation.requests, or
// family_fences in the file or the override; a nil database reads the file.
func TestRequestsOn_ConfigOrFamilyFences(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.Defaults()
	require.False(t, requestsOn(ctx, cfg, db), "both off")
	require.False(t, requestsOn(ctx, cfg, nil))
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{FamilyFences: true}))
	require.True(t, requestsOn(ctx, cfg, db), "on in the console")
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))
	require.False(t, requestsOn(ctx, cfg, db), "off in the console wins over nothing")
	fences := cfg
	fences.Features.FamilyFences = true
	require.True(t, requestsOn(ctx, fences, nil), "on in the file")
	require.False(t, requestsOn(ctx, fences, db), "the console's override, off, wins over the file")
	file := cfg
	file.Isolation.Requests = true
	require.True(t, requestsOn(ctx, file, db), "isolation.requests on, whatever the switch says")
}

// The rebind FF8 found, on the peer_auth socket: an owner conversation homed
// in a fenced family's compartment binds to a plain member, then writes
// there. With family_fences on and isolation.requests off in the file, the
// socket walks the agent's chain and the clearance rule holds the
// conversation to everything it holds, word for word as with
// isolation.requests on: session_start binds nothing and the write is
// refused, and nothing lands in the plain member.
func TestPeerAuthMatrix_FamilyFencesHoldTheCompartmentRebind(t *testing.T) {
	const (
		co    = "example-co"
		app   = "example-co-app"   // plain member
		vault = "example-co-vault" // confidential compartment
	)
	ulid := regexp.MustCompile(`[0-9A-HJKMNP-TV-Z]{26}`)
	norm := func(items []string) []string {
		out := make([]string, len(items))
		for i, s := range items {
			out[i] = ulid.ReplaceAllString(gmShort.ReplaceAllString(s, "R-XXXX"), "<id>")
		}
		return out
	}
	type answer struct{ start, write []string }
	run := func(t *testing.T, requests bool) (answer, *gmRig) {
		t.Helper()
		r := newGMRig(t, true, requests)
		storetest.FenceFamily(t, r.db, co, core.IsolationConfidential, map[string]core.Isolation{
			app: core.IsolationOpen, vault: core.IsolationConfidential})
		if !requests {
			f := r.cfg.Features
			f.FamilyFences = true
			require.NoError(t, store.SetFeaturesConfig(r.ctx, r.db, f))
		}
		r.stamp(vault, "cc/vault-agent", gmAgent)
		cli := r.dial(r.socket(gmBridge, gmAgent).URL, "", gmAgent)
		var a answer
		var isErr bool
		a.start, isErr = gmCall(t, cli, "session_start", map[string]any{"project": app})
		require.True(t, isErr, "the rebind binds nothing: %v", a.start)
		a.write, isErr = gmCall(t, cli, "notes_create", map[string]any{"project": app, "title": "ff7b copied", "body": "vault words"})
		require.True(t, isErr, "the write is refused: %v", a.write)
		require.Zero(t, r.count(`SELECT COUNT(*) FROM notes_index WHERE project = ?`, app), "nothing landed in the plain member")
		return a, r
	}

	withRequests, _ := run(t, true)
	withFences, _ := run(t, false)
	require.True(t, strings.HasPrefix(withFences.start[0], "session_start: nothing was bound: project "+app+" is a plain member of "+
		"family "+co+", and this conversation works in confidential project "+vault+", a compartment of family "+co), withFences.start[0])
	require.Equal(t, norm(withRequests.start), norm(withFences.start), "the rebind is answered as with isolation.requests on")
	require.Equal(t, norm(withRequests.write), norm(withFences.write), "the write is refused as with isolation.requests on")
}
