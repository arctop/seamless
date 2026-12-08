package main

// FF8, the socket half (plan family-fences-board-warrants, FF8): family
// fences through the real daemon -- the route table, the peer handler that
// draws a restricted account's reach per request from the projects' states,
// the fence topology and the family_fences switch read live, the MCP server,
// the hooks and the console, as newRADaemonFor wires them -- with each
// family-shaped account's kernel chain on its socket. What internal/mcp's
// TestFF8Matrix cannot reach from inside one package: the SessionStart
// briefing and prompt recall the hooks inject, the switch flipped under live
// connections, and a membership change the owner confirms in the console
// reaching an agent at its next request. Generic names only.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

const (
	f8Co    = "example-co"
	f8App   = "example-co-app"   // plain member
	f8Web   = "example-co-web"   // plain member
	f8Vault = "example-co-vault" // confidential compartment
	f8Safe  = "example-co-safe"  // sealed compartment

	f8Member   = "_example_ffmember"   // family example-co
	f8Agent    = "_example_ffagent"    // family, compartments [vault]
	f8Excl     = "_example_ffexcl"     // family, exclude [web]
	f8Dispatch = "_example_ffdispatch" // family, control [safe]

	f8Boot   = "8f8f8f8f-0b7d-4c55-9a51-3d8f00a1b2c3"
	f8Prompt = "how does the rotation ceremony with two keys work"
)

var f8UIDs = map[string]uint32{f8Member: 581, f8Agent: 582, f8Excl: 583, f8Dispatch: 584}

func init() {
	for name, uid := range f8UIDs {
		if _, ok := raAccounts[name]; !ok {
			raAccounts[name] = access.Account{UID: uid, Name: name, Home: "/Users/" + name}
		}
	}
}

// f8Dirs maps each project the briefings probe to its working directory.
var f8Dirs = map[string]string{f8App: "/work/co-app", f8Web: "/work/co-web", f8Vault: "/work/co-vault",
	f8Safe: "/work/co-safe", raOpen: "/work/open"}

// f8Finding and f8Memory are the markers of each project's planted finding
// and memory: a briefing or prompt recall that may not read the project
// never carries them.
func f8Finding(p string) string { return "F8FINDING-" + strings.TrimPrefix(p, "example-") }
func f8Memory(p string) string  { return strings.TrimPrefix(p, "example-") + "-rotation-ceremony" }

type f8Daemon struct {
	*raDaemon
	procs int32
}

// newF8Daemon is the restricted matrix's daemon with the fenced family, its
// working directories mapped, a finding and a rotation-ceremony memory (plus
// filler) planted in every project, and family_fences on through the
// console's override, which the peer handler, the MCP server and the console
// read live.
func newF8Daemon(t *testing.T) *f8Daemon {
	t.Helper()
	cfg := raPolicy()
	cfg.Restricted = []config.RestrictedAccount{
		{Account: f8Member, Family: f8Co},
		{Account: f8Agent, Family: f8Co, Compartments: []string{f8Vault}},
		{Account: f8Excl, Family: f8Co, Exclude: []string{f8Web}},
		{Account: f8Dispatch, Family: f8Co, Control: []string{f8Safe}},
	}
	d := &f8Daemon{raDaemon: newRADaemonFor(t, cfg)}
	ctx := context.Background()
	storetest.FenceFamily(t, d.db, f8Co, core.IsolationConfidential, map[string]core.Isolation{
		f8App: core.IsolationOpen, f8Web: core.IsolationOpen, f8Vault: core.IsolationConfidential, f8Safe: core.IsolationSealed})
	now := time.Now().UTC()
	for p, dir := range f8Dirs {
		require.NoError(t, store.AddRepoMapping(ctx, d.db, dir, p))
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, store.CreateSession(ctx, d.db, core.Session{ID: id, Name: "cc/planted-" + p, ProjectSlug: p,
			Status: core.SessionCompleted, Findings: f8Finding(p) + " shipped", CreatedAt: now, UpdatedAt: now}))
		mid, err := core.NewID()
		require.NoError(t, err)
		_, err = d.mgr.WriteMemory(ctx, core.Memory{ID: mid, Kind: core.KindGotcha, Name: f8Memory(p),
			Description: "the rotation ceremony needs two keys", Project: p, Body: "Two keys.\n",
			Created: now, Updated: now, ValidFrom: now})
		require.NoError(t, err)
		for i, desc := range []string{"an unrelated local topic", "another unrelated local topic", "a third unrelated local topic"} {
			fid, err := core.NewID()
			require.NoError(t, err)
			_, err = d.mgr.WriteMemory(ctx, core.Memory{ID: fid, Kind: core.KindReference,
				Name: strings.TrimPrefix(p, "example-") + "-filler-" + strconv.Itoa(i), Description: desc, Project: p,
				Body: "x\n", Created: now, Updated: now, ValidFrom: now})
			require.NoError(t, err)
		}
	}
	d.feature(t, true)
	return d
}

// feature sets family_fences through the console's override.
func (d *f8Daemon) feature(t *testing.T, on bool) {
	t.Helper()
	require.NoError(t, store.SetFeaturesConfig(context.Background(), d.db, config.Features{Research: true, FamilyFences: on}))
}

// f8Agent is one agent tree on the socket: its account's uid, the kernel
// chain its hook and bridge processes present (each opens with its own
// process, then the agent), and the agent's process id.
type f8Tree struct {
	account string
	agent   access.ProcessToken
	hook    *httptest.Server // the chain [hook process, agent]
	bridge  *httptest.Server // the chain [bridge process, agent]
}

// tree is a new agent tree of account on the daemon's socket.
func (d *f8Daemon) tree(t *testing.T, account string) *f8Tree {
	t.Helper()
	d.procs++
	agent := access.ProcessToken{PID: 6000 + d.procs, Version: uint64(60000 + d.procs), Boot: f8Boot}
	uid := uint32(raUIDOwner)
	if account != "owner" {
		uid = f8UIDs[account]
	}
	sock := func(first string) *httptest.Server {
		self := access.ProcessToken{PID: 7000 + d.procs, Version: uint64(70000 + d.procs), Boot: f8Boot}
		hops := []access.ChainHop{{Token: self, Name: first}, {Token: agent, Name: "claude"}}
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		h := peerHandler(d.policy, storeLeases(d.db), logger, d.mux)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), peerCredKey{}, peerCred{uid: uid,
				chain: func() ([]access.ChainHop, error) { return hops, nil }})
			h.ServeHTTP(w, r.WithContext(ctx))
		}))
		t.Cleanup(func() { closeServer(srv) })
		return srv
	}
	return &f8Tree{account: account, agent: agent, hook: sock("seam"), bridge: sock("seam")}
}

// start runs the tree's SessionStart hook in project's directory and returns
// what it answered: the briefing, or a notice.
func (tr *f8Tree) start(t *testing.T, sessionID, project string) string {
	t.Helper()
	cwd := f8Dirs[project]
	q := url.Values{"host": {paHost}, "agent_process": {tr.agent.AgentID()}, "repo_root": {cwd}, "main_root": {cwd}}
	return paHook(t, tr.hook.URL+"/api/hooks/session-start?"+q.Encode(), "", "", map[string]any{
		"session_id": sessionID, "cwd": cwd, "source": "startup", "hook_event_name": "SessionStart"})
}

// prompt runs the tree's UserPromptSubmit hook and returns what it injects.
func (tr *f8Tree) prompt(t *testing.T, sessionID, project string) string {
	t.Helper()
	q := url.Values{"host": {paHost}, "agent_process": {tr.agent.AgentID()}}
	out := paHook(t, tr.hook.URL+"/api/hooks/user-prompt-submit?"+q.Encode(), "", "", map[string]any{
		"session_id": sessionID, "cwd": f8Dirs[project], "user_prompt": f8Prompt, "hook_event_name": "UserPromptSubmit"})
	var resp struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if strings.TrimSpace(out) == "" {
		return ""
	}
	require.NoError(t, json.Unmarshal([]byte(out), &resp), out)
	return resp.HookSpecificOutput.AdditionalContext
}

// mcp is the tree's MCP connection, bound to its session by its agent process.
func (tr *f8Tree) mcp(t *testing.T) *mcpclient.Client {
	t.Helper()
	return paClientHeaders(t, tr.bridge.URL, "", map[string]string{mcp.AgentProcessHeader: tr.agent.AgentID(), mcp.HostHeader: paHost})
}

// f8Carries asserts which projects' planted markers text carries: exactly
// the findings of withFindings and the memories of withMemories, of every
// project the probe plants in.
func f8Carries(t *testing.T, what, text string, withFindings, withMemories []string) {
	t.Helper()
	for p := range f8Dirs {
		if containsSlug(withFindings, p) {
			require.Contains(t, text, f8Finding(p), "%s: %s's finding", what, p)
		} else {
			require.NotContains(t, text, f8Finding(p), "%s must not carry %s's finding", what, p)
		}
		if containsSlug(withMemories, p) {
			require.Contains(t, text, f8Memory(p), "%s: %s's memory", what, p)
		} else {
			require.NotContains(t, text, f8Memory(p), "%s must not carry %s's memory", what, p)
		}
	}
}

func containsSlug(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestFF8SocketMatrix(t *testing.T) {
	d := newF8Daemon(t)

	// Briefings (FF1 section 6 row 4, FF4's retrieve test for the store's
	// half): the SessionStart hook over the socket. Sibling findings are
	// pull-only inside the family; a restricted account's reach trims them
	// again (an excluded plain sibling's findings never reach it); a project
	// outside the reach briefs nothing.
	t.Run("briefing/session-start", func(t *testing.T) {
		for i, tc := range []struct {
			name, account, project string
			findings, memories     []string
			refused                bool
		}{
			{"owner@plain-member", "owner", f8App, []string{f8App, f8Web}, []string{f8App}, false},
			{"owner@confidential-compartment", "owner", f8Vault, []string{f8App, f8Web, f8Vault}, []string{f8Vault}, false},
			{"owner@sealed-compartment", "owner", f8Safe, []string{f8Safe}, []string{f8Safe}, false},
			{"owner@outsider-open", "owner", raOpen, []string{raOpen}, []string{raOpen}, false},
			{"restricted/family@plain-member", f8Member, f8App, []string{f8App, f8Web}, []string{f8App}, false},
			{"restricted/family-exclude@plain-member", f8Excl, f8App, []string{f8App}, []string{f8App}, false},
			{"restricted/family+compartment@compartment", f8Agent, f8Vault, []string{f8App, f8Web, f8Vault}, []string{f8Vault}, false},
			{"restricted/family+control@plain-member", f8Dispatch, f8App, []string{f8App, f8Web}, []string{f8App}, false},
			{"restricted/family@compartment-outside-its-reach", f8Member, f8Vault, nil, nil, true},
			{"restricted/family+control@controlled-compartment", f8Dispatch, f8Safe, nil, nil, true},
			{"restricted/family-exclude@excluded-member", f8Excl, f8Web, nil, nil, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sid := "f8-brief-" + strconv.Itoa(i)
				brief := d.tree(t, tc.account).start(t, sid, tc.project)
				f8Carries(t, tc.name, brief, tc.findings, tc.memories)
				var n int
				require.NoError(t, d.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE claude_session_id LIKE ?`, "%"+sid+"%").Scan(&n))
				if tc.refused {
					require.Zero(t, n, "no session is recorded outside the reach")
					require.Contains(t, brief, "this directory maps to no project account "+tc.account+" may reach")
					require.Contains(t, brief, "project_list")
					require.NotContains(t, brief, tc.project, "the notice names no project")
					return
				}
				require.Equal(t, 1, n)
				require.Contains(t, brief, "Seam project: "+tc.project)
			})
		}
	})

	// Prompt recall (row 5): the UserPromptSubmit hook matches the prompt
	// against the briefing's own scope, never a sibling's, a compartment's or
	// a project outside the reach.
	t.Run("briefing/prompt-recall", func(t *testing.T) {
		for i, tc := range []struct {
			name, account, project string
		}{
			{"owner@plain-member", "owner", f8App},
			{"owner@sealed-compartment", "owner", f8Safe},
			{"restricted/family@plain-member", f8Member, f8App},
			{"restricted/family+compartment@plain-member", f8Agent, f8App},
			{"restricted/family+compartment@compartment", f8Agent, f8Vault},
			{"restricted/family+control@plain-member", f8Dispatch, f8App},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sid := "f8-prompt-" + strconv.Itoa(i)
				tr := d.tree(t, tc.account)
				tr.start(t, sid, tc.project)
				got := tr.prompt(t, sid, tc.project)
				f8Carries(t, tc.name, got, nil, []string{tc.project})
			})
		}
	})

	// The switch is read per request: family_fences off, a family-shaped
	// entry reaches nothing at its next call, its SessionStart records
	// nothing; on again, it reaches its family as before. The fence itself
	// holds throughout for the owner's agents.
	t.Run("switch/read-live-under-open-connections", func(t *testing.T) {
		member := d.tree(t, f8Member)
		member.start(t, "f8-switch", f8App)
		cli := member.mcp(t)
		require.ElementsMatch(t, []string{f8App, f8Web}, f8Slugs(paCallOK(t, cli, "project_list", nil)))
		owner := d.tree(t, "owner")
		owner.start(t, "f8-switch-owner", f8App)
		ocli := owner.mcp(t)

		d.feature(t, false)
		require.Empty(t, f8Slugs(paCallOK(t, cli, "project_list", nil)), "off: the entry reaches nothing (fail closed)")
		text, isErr := paCall(t, cli, "notes_create", map[string]any{"title": "x", "body": "b", "project": f8Web})
		require.True(t, isErr, text)
		brief := d.tree(t, f8Member).start(t, "f8-switch-off", f8App)
		require.Contains(t, brief, "this directory maps to no project account "+f8Member+" may reach")
		f8Carries(t, "off", brief, nil, nil)
		text, isErr = paCall(t, ocli, "memory_read", map[string]any{"project": f8Vault, "name": f8Memory(f8Vault)})
		require.True(t, isErr, "off: the fence still holds for the owner's agent: %s", text)
		require.NotContains(t, text, "Two keys")

		d.feature(t, true)
		require.ElementsMatch(t, []string{f8App, f8Web}, f8Slugs(paCallOK(t, cli, "project_list", nil)))
		paCallOK(t, cli, "notes_create", map[string]any{"title": "back", "body": "b", "project": f8Web})
	})

	// A membership change the owner confirms in the console (a pure
	// tightening: plain to compartment) reaches every live connection at its
	// next request (owner answer F2); a release over the console is refused
	// under peer_auth without the passkey, and changes nothing.
	t.Run("membership/console-change-reaches-live-agents", func(t *testing.T) {
		member := d.tree(t, f8Member)
		member.start(t, "f8-console", f8App)
		cli := member.mcp(t)
		require.Contains(t, f8Slugs(paCallOK(t, cli, "project_list", nil)), f8Web)

		change := url.Values{"kind": {"role"}, "project": {f8Web}, "own": {"confidential"}}
		status, body := d.ownerConsole(t, http.MethodGet, "/console/families/"+f8Co+"/change?"+change.Encode(), nil)
		require.Equal(t, http.StatusOK, status, body)
		var preview struct {
			Hash    string `json:"hash"`
			Release bool   `json:"release"`
			Proof   string `json:"proof"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &preview), body)
		require.False(t, preview.Release)
		require.Equal(t, store.FamilyProofConfirm, preview.Proof)

		form := url.Values{"hash": {"sha256:" + strings.Repeat("0", 64)}, "confirm": {"1"}}
		for k, v := range change {
			form[k] = v
		}
		status, body = d.ownerConsole(t, http.MethodPost, "/console/families/"+f8Co+"/change", form)
		require.Equal(t, http.StatusConflict, status, "a hash the world moved past answers a fresh preview: %s", body)
		require.Contains(t, f8Slugs(paCallOK(t, cli, "project_list", nil)), f8Web, "nothing applied")

		form.Set("hash", preview.Hash)
		status, body = d.ownerConsole(t, http.MethodPost, "/console/families/"+f8Co+"/change", form)
		require.Equal(t, http.StatusOK, status, body)
		require.NotContains(t, f8Slugs(paCallOK(t, cli, "project_list", nil)), f8Web, "the next request sees the new topology")
		text, isErr := paCall(t, cli, "notes_create", map[string]any{"title": "x", "body": "b", "project": f8Web})
		require.True(t, isErr, text)

		release := url.Values{"kind": {"role"}, "project": {f8Web}, "own": {"open"}}
		status, body = d.ownerConsole(t, http.MethodGet, "/console/families/"+f8Co+"/change?"+release.Encode(), nil)
		require.Equal(t, http.StatusOK, status, body)
		require.NoError(t, json.Unmarshal([]byte(body), &preview), body)
		require.True(t, preview.Release)
		require.Equal(t, store.FamilyProofPasskey, preview.Proof, "under peer_auth a release takes the passkey")
		form = url.Values{"hash": {preview.Hash}, "confirm": {"1"}}
		for k, v := range release {
			form[k] = v
		}
		status, body = d.ownerConsole(t, http.MethodPost, "/console/families/"+f8Co+"/change", form)
		require.Equal(t, http.StatusConflict, status, body)
		require.Contains(t, body, "passkey")
		require.NotContains(t, f8Slugs(paCallOK(t, cli, "project_list", nil)), f8Web, "the release was not applied")
	})
}

// f8Slugs extracts the slugs from a project_list answer.
func f8Slugs(pl map[string]any) []string {
	ps, _ := pl["projects"].([]any)
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		if m, ok := p.(map[string]any); ok {
			if slug, ok := m["slug"].(string); ok {
				out = append(out, slug)
			}
		}
	}
	return out
}
