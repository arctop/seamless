package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The family fences guide's table says a confidential compartment writes into
// a plain member of its family "only through a write grant you approve". This
// is that path from end to end, in both tiers: over MCP (a refused write, a
// refused session_start and access_request), and as `seam access request`
// asks (POST /console/access/request, from the agent's own shell), decided as
// seam approve decides it.
func TestFamilyRelease_ACompartmentWritesIntoAPlainMemberByGrant(t *testing.T) {
	const (
		co     = "example-co"
		app    = "example-co-app"    // plain member
		web    = "example-co-web"    // plain member
		vault  = "example-co-vault"  // confidential compartment
		ledger = "example-co-ledger" // confidential compartment
	)
	for _, peer := range []bool{true, false} {
		name := "without peer_auth"
		if peer {
			name = "peer_auth socket"
		}
		t.Run(name, func(t *testing.T) {
			r := newGMRig(t, peer, false)
			storetest.FenceFamily(t, r.db, co, core.IsolationConfidential, map[string]core.Isolation{
				app: core.IsolationOpen, web: core.IsolationOpen, vault: core.IsolationConfidential, ledger: core.IsolationConfidential})
			f := r.cfg.Features
			f.FamilyFences = true
			require.NoError(t, store.SetFeaturesConfig(r.ctx, r.db, f))
			r.stamp(vault, "cc/vault-agent", gmAgent)
			base, key := r.tcp.URL, gmKey
			if peer {
				base, key = r.socket(gmBridge, gmAgent).URL, ""
			}
			cli := r.dial(base, key, gmAgent)
			ask := func(project string, write bool) (int, string) {
				form := url.Values{"project": {project}, "reason": {"the spec belongs with the code"}}
				if write {
					form.Set("write", "true")
				}
				return r.consoleDo(base, key, http.MethodPost, "/console/access/request?format=json", form,
					map[string]string{mcp.AgentProcessHeader: gmAgent.AgentID(), mcp.HostHeader: gmHost})
			}
			note := func(project, title string) ([]string, bool) {
				return gmCall(t, cli, "notes_create", map[string]any{"project": project, "title": title, "body": "vault words"})
			}
			landed := func(project string) int {
				return r.count(`SELECT COUNT(*) FROM notes_index WHERE project = ?`, project)
			}

			// It reads the plain member already, so a read is nothing to ask.
			_, isErr := gmCall(t, cli, "tasks_list", map[string]any{"project": app})
			require.False(t, isErr)
			items, isErr := gmCall(t, cli, mcp.AccessRequestTool, map[string]any{"project": app})
			require.True(t, isErr)
			require.Equal(t, []string{mcp.AccessRequestTool + ": this conversation already reads " + app + ", a plain member of its " +
				"own family: nothing to request; to change it, ask with write=true"}, items)
			status, body := ask(app, false)
			require.Equal(t, http.StatusBadRequest, status, body)
			require.Contains(t, body, "to change it, ask with --write")
			require.Zero(t, r.grantRows(""), "nothing filed")

			// A refused write files the request and names it.
			items, isErr = note(app, "refused")
			require.True(t, isErr)
			lines := gmLines(t, items)
			require.Len(t, lines, 2, "the rule, then the remedy: %v", items)
			require.True(t, strings.HasSuffix(lines[0], "a write into project "+app+" is refused"), lines[0])
			short := gmShort.FindString(lines[1])
			require.True(t, strings.HasPrefix(lines[1], "Remedy: read-and-write request "+short+" is waiting -- "), lines[1])
			require.Contains(t, lines[1], "every plain member of the family reads what it writes there")
			require.NotContains(t, lines[1], "read-only", "there is no read-only answer to it")
			require.Zero(t, landed(app))

			// session_start there names the same request, and binds nothing.
			items, isErr = gmCall(t, cli, "session_start", map[string]any{"project": app})
			require.True(t, isErr)
			require.True(t, strings.HasPrefix(items[0], "session_start: nothing was bound: project "+app+" is a plain member of family "+
				co+", and this conversation works in "), items[0])
			require.Contains(t, items[0], "it reads "+app+" already, and writes there only with the owner's grant")
			require.Contains(t, items[0], short)

			// access_request finds it too, and so does the CLI's ask, whose
			// answer names the family the content would go out to.
			got := gmOK(t, cli, mcp.AccessRequestTool, map[string]any{"project": app, "write": true})
			require.Equal(t, short, got["short_id"])
			require.Equal(t, store.AccessKindGrant, got["kind"])
			require.Equal(t, store.GrantAccessWrite, got["access"])
			require.Equal(t, false, got["filed"])
			status, body = ask(app, true)
			require.Equal(t, http.StatusOK, status, body)
			var filed struct {
				Short      string `json:"short_id"`
				Kind       string `json:"kind"`
				Access     string `json:"access"`
				ReleasesIn string `json:"releases_in"`
				Reason     string `json:"reason"`
			}
			require.NoError(t, json.Unmarshal([]byte(body), &filed), body)
			require.Equal(t, short, filed.Short)
			require.Equal(t, store.AccessKindGrant, filed.Kind)
			require.Equal(t, store.GrantAccessWrite, filed.Access)
			require.Equal(t, co, filed.ReleasesIn)
			require.Equal(t, "added", filed.Reason)
			require.Equal(t, 1, r.grantRows(""), "one request, however it is asked for")

			// The owner approves it as seam approve does: no access to choose.
			facts := r.fmApprove(short, "")
			require.Equal(t, "read-write", facts.Access)
			require.Empty(t, facts.AccessChoices)
			require.Equal(t, co, facts.ReleasesIn)

			// The write lands, stamped with the compartment it came out of.
			items, isErr = note(app, "granted")
			require.False(t, isErr, "%v", items)
			require.Contains(t, gmText(items), "Read and write access to "+app+" was approved until ")
			require.Equal(t, 1, landed(app))
			var id string
			require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT id FROM notes_index WHERE project = ?`, app).Scan(&id))
			require.Equal(t, []string{vault + " " + facts.ID}, r.fmStamps("note", id))

			// One member, not the family: the rest stays closed, and an open
			// project outside it files nothing at all.
			for _, other := range []string{web, ledger, gmDocs} {
				items, isErr = note(other, "elsewhere")
				require.True(t, isErr, "%s: %v", other, items)
				require.Zero(t, landed(other), other)
			}
			require.Zero(t, r.grantRows("project_slug = ?", gmDocs))

			// The end of the grant closes it again, and the refusal asks anew.
			r.clock.Advance(2 * time.Hour)
			items, isErr = note(app, "expired")
			require.True(t, isErr, "%v", items)
			require.Equal(t, 1, landed(app))
			require.Contains(t, gmText(items), "Remedy: read-and-write request R-")
			require.Equal(t, 2, r.grantRows("project_slug = ?", app))
		})
	}
}
