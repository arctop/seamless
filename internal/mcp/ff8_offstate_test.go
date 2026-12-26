package mcp_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// FF8 off-state (plan family-fences-board-warrants, FF8): with no fenced
// family, family fences change nothing -- with the family_fences switch off,
// and on with nothing fenced (FF1 section 1.5). The proof is a before/after
// of the same calls: one script of tool calls by the owner's agents and by
// restricted accounts of every pre-existing shape (bare, exclude, only) over
// today's world -- an open family, a parent link, standalone confidential
// and sealed projects -- rendered into a transcript with ids, times and
// hashes normalized, and compared with testdata/ff8_offstate.golden, which
// the previous release's code wrote running this same file. The file uses
// only what that release has; ff8_offstate_tree_test.go holds the two lines
// that differ (how a restricted reach is drawn, and the variants). Record
// the golden again only from a tree without family fences, with
// FF8_RECORD_GOLDEN=1.

const ff8OffGolden = "testdata/ff8_offstate.golden"

var ff8OffProjects = []string{"example-app", "example-web", "example-child", "example-docs", "example-conf", "example-seal"}

// ff8OffTargets is ff8OffProjects and the global scope.
var ff8OffTargets = append(append([]string{}, ff8OffProjects...), "")

var ff8OffUIDs = map[string]uint32{"owner": 501, "_example_bare": 571, "_example_excl": 572, "_example_pair": 573,
	"_example_desk": 574, "_example_clean": 575}

type ff8OffItem struct{ mem, note, task string }

type ff8OffRig struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	srv    *mcpserver.Server
	policy *access.Policy
	items  map[string]ff8OffItem
	procs  int
	out    strings.Builder
}

func newFF8OffRig(t *testing.T, feats config.Features) *ff8OffRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for _, p := range ff8OffProjects {
		_, err := store.EnsureProject(ctx, db, p, p)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-conf", core.IsolationConfidential))
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-seal", core.IsolationSealed))
	require.NoError(t, store.SetProjectFamilies(ctx, db, map[string][]string{"example-team": {"example-app", "example-web"}}))
	require.NoError(t, store.SetProjectParent(ctx, db, "example-child", "example-app", time.Now()))

	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_bare"},
		{Account: "_example_excl", Exclude: []string{"example-docs"}},
		{Account: "_example_pair", Only: []string{"example-app", "example-web"}},
		{Account: "_example_desk", Only: []string{"example-conf"}},
		{Account: "_example_clean", Only: []string{"example-seal"}},
	}}, func(name string) (access.Account, error) {
		if uid, ok := ff8OffUIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	ret := retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil)
	rec := events.NewRecorder(db)
	garden := gardener.New(db, mgr, nil, rec, gardener.Config{}, nil)
	srv := mcpserver.New(mcpserver.Config{DB: db, Files: mgr, Retrieve: ret, Events: rec, Gardener: garden, APIKey: testKey,
		LocalHost: "laptop", Features: feats})
	r := &ff8OffRig{t: t, ctx: ctx, db: db, srv: srv, policy: policy, items: map[string]ff8OffItem{}}

	// Briefings print ages: two and a half hours ago reads "2h" however long
	// the run takes, and a second apart keeps the planted order.
	base := time.Now().UTC().Add(-150 * time.Minute)
	for i, p := range ff8OffTargets {
		at := base.Add(time.Duration(i) * time.Second)
		name := "planted-" + ff8OffWord(p)
		memID, err := core.NewID()
		require.NoError(t, err)
		_, err = mgr.WriteMemory(ctx, core.Memory{ID: memID, Kind: core.KindReference, Name: name, Description: "planted in " + ff8OffWord(p),
			Project: p, Body: "OFFMARK " + ff8OffWord(p) + "\n", Created: at, Updated: at, ValidFrom: at})
		require.NoError(t, err)
		noteID, err := core.NewID()
		require.NoError(t, err)
		_, err = mgr.WriteNote(ctx, core.Note{ID: noteID, Title: "Planted " + ff8OffWord(p), Slug: name, Project: p,
			Description: "planted", Body: "OFFMARK " + ff8OffWord(p), Created: at, Updated: at})
		require.NoError(t, err)
		item := ff8OffItem{mem: memID, note: noteID}
		if p != "" {
			item.task, err = core.NewID()
			require.NoError(t, err)
			require.NoError(t, store.CreateTask(ctx, db, core.Task{ID: item.task, ProjectSlug: p, Title: "planted task in " + p,
				Body: "OFFMARK " + p, Status: core.TaskOpen, CreatedAt: at, UpdatedAt: at}))
			sid, err := core.NewID()
			require.NoError(t, err)
			require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: sid, Name: "cc/planted-" + p, ProjectSlug: p,
				Status: core.SessionCompleted, Findings: "OFFMARK findings of " + p, CreatedAt: at, UpdatedAt: at}))
			// The release that wrote the golden gave a session created whole no
			// search row, so recall there never answered with one. The proof is
			// about the fences: the world stays that release's.
			require.NoError(t, store.DeleteWorkFTS(ctx, db, sid))
		}
		r.items[p] = item
	}
	_, err = store.CreateProposal(ctx, db, store.ProposalArchive, map[string]any{"id": r.items["example-conf"].mem,
		"name": "planted-example-conf", "project": "example-conf", "key": "archive:ff8off"})
	require.NoError(t, err)
	_, err = store.CreateProposal(ctx, db, store.ProposalReproject, map[string]any{"id": r.items["example-app"].mem,
		"name": "planted-example-app", "from": "example-app", "to": "example-web", "key": "reproject:ff8off"})
	require.NoError(t, err)
	return r
}

func ff8OffWord(p string) string {
	if p == "" {
		return "global"
	}
	return p
}

// dial connects account's agent: the owner's bound by a named session in
// home, a restricted account's by its ambient row there and its process.
func (r *ff8OffRig) dial(account, home string) *mcpclient.Client {
	r.t.Helper()
	r.procs++
	proc := access.ProcessToken{PID: int32(2000 + r.procs), Version: uint64(20000 + r.procs), Boot: "ff8offboot"}
	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		v := r.policy.OwnerView()
		if account != "owner" {
			var ok bool
			v, ok = r.policy.PeerChainView(ff8OffUIDs[account], []access.ProcessToken{{PID: 9, Version: 90, Boot: "ff8offboot"}, proc})
			require.True(r.t, ok)
			v = ff8OffReach(req.Context(), r.t, r.db, v)
		}
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), v)))
	}))
	r.t.Cleanup(ts.Close)
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC().Add(-time.Minute)
	name := fmt.Sprintf("cc/off-%s-%d", strings.Trim(account, "_"), r.procs)
	acct := account
	if account == "owner" {
		acct = ""
	}
	require.NoError(r.t, store.CreateSession(r.ctx, r.db, core.Session{ID: id, Name: name, ProjectSlug: home,
		Status: core.SessionActive, Ambient: true, Host: "laptop", ExternalSessionID: name + "-ext", ExternalClient: "claude-code",
		Account: acct, CWD: "/work/" + home, CreatedAt: now, UpdatedAt: now}))
	require.NoError(r.t, store.SetSessionAgentProcess(r.ctx, r.db, id, proc.AgentID()))
	return dialAgent(r.t, r.ctx, ts.URL, proc.AgentID())
}

// call runs one tool call and appends it, normalized, to the transcript.
func (r *ff8OffRig) call(label string, cli *mcpclient.Client, tool string, args map[string]any, show ...string) {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, cli, tool, args)
	fmt.Fprintf(&r.out, "## %s %s %s\n%v %s\n", label, tool, strings.Join(show, " "), isErr, text)
}

// ff8OffNormalize replaces what differs run to run -- ids, by first
// appearance, times, hashes, minted session names -- with stable stand-ins.
func ff8OffNormalize(s string) string {
	ids := map[string]string{}
	s = regexp.MustCompile(`\b[0-9A-HJKMNP-TV-Z]{26}\b`).ReplaceAllStringFunc(s, func(id string) string {
		if n, ok := ids[id]; ok {
			return n
		}
		ids[id] = fmt.Sprintf("<id%d>", len(ids)+1)
		return ids[id]
	})
	s = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`).ReplaceAllString(s, "<time>")
	s = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2}`).ReplaceAllString(s, "<stamp>")
	s = regexp.MustCompile(`\b[0-9a-f]{64}\b`).ReplaceAllString(s, "<hash>")
	s = regexp.MustCompile(`sess/[0-9a-z]{8}"`).ReplaceAllString(s, `sess/<name>"`)
	return s
}

// ff8OffTranscript runs the script under feats and returns its transcript.
func ff8OffTranscript(t *testing.T, feats config.Features) string {
	r := newFF8OffRig(t, feats)
	actors := []struct{ account, home string }{
		{"owner", "example-app"}, {"owner", "example-web"}, {"owner", "example-child"}, {"owner", "example-docs"},
		{"owner", "example-conf"}, {"owner", "example-seal"},
		{"_example_bare", "example-app"}, {"_example_excl", "example-app"}, {"_example_pair", "example-web"},
		{"_example_desk", "example-conf"}, {"_example_clean", "example-seal"},
	}
	for _, a := range actors {
		label := a.account + "@" + a.home
		cli := r.dial(a.account, a.home)
		r.call(label, cli, "project_list", nil)
		r.call(label, cli, "recall", map[string]any{"query": "planted"})
		r.call(label, cli, "tasks_ready", nil)
		r.call(label, cli, "gardener_proposals", nil)
		r.call(label, cli, "memory_write", map[string]any{"name": "home-" + strings.Trim(a.account, "_"), "kind": "reference",
			"description": "written at home", "body": "b\n"})
		for _, p := range ff8OffTargets {
			it, word := r.items[p], ff8OffWord(p)
			r.call(label, cli, "memory_read", map[string]any{"id": it.mem}, word)
			r.call(label, cli, "notes_read", map[string]any{"id": it.note}, word)
			r.call(label, cli, "notes_append", map[string]any{"id": it.note, "body": "appended by " + label}, word)
			project := p
			if p == "" {
				project = "global"
			}
			r.call(label, cli, "notes_create", map[string]any{"title": label + " into " + word, "body": "b", "project": project}, word)
			if p == "" {
				continue
			}
			r.call(label, cli, "tasks_list", map[string]any{"project": p}, word)
			r.call(label, cli, "tasks_update", map[string]any{"id": it.task, "body_append": "a line by " + label}, word)
			r.call(label, cli, "tasks_add", map[string]any{"title": label + " task in " + word, "project": p}, word)
		}
		for _, p := range ff8OffProjects {
			fresh := r.dial(a.account, a.home)
			r.call(label, fresh, "session_start", map[string]any{"project": p}, p)
		}
	}
	return ff8OffNormalize(r.out.String())
}

func TestFF8OffState_SameCallsAsThePreviousRelease(t *testing.T) {
	record := os.Getenv("FF8_RECORD_GOLDEN") == "1"
	for _, v := range ff8OffVariants() {
		t.Run(v.name, func(t *testing.T) {
			got := ff8OffTranscript(t, v.features)
			if record {
				require.NoError(t, os.MkdirAll(filepath.Dir(ff8OffGolden), 0o755))
				require.NoError(t, os.WriteFile(ff8OffGolden, []byte(got), 0o644))
				return
			}
			want, err := os.ReadFile(ff8OffGolden)
			require.NoError(t, err)
			if string(want) != got {
				wl, gl := strings.Split(string(want), "\n"), strings.Split(got, "\n")
				for i := 0; i < len(wl) && i < len(gl); i++ {
					if wl[i] != gl[i] {
						start := max(0, i-2)
						t.Fatalf("the transcript differs from the previous release's at line %d:\nwant: %s\n got: %s\ncontext:\n%s",
							i+1, wl[i], gl[i], strings.Join(gl[start:min(len(gl), i+2)], "\n"))
					}
				}
				t.Fatalf("the transcript differs in length: want %d lines, got %d", len(wl), len(gl))
			}
		})
	}
}
