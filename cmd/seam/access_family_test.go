package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	// Test-only, as in access_test.go and proposals_test.go.
	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/console"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// `seam access request` from a confidential compartment, over the real
// console route: the family fences guide's table (docs-src/guides/
// family-fences.md, "Plain members and compartments") says a compartment's
// write into a plain member of its family is refused and no request opens it,
// and that a write grant opens a confidential project outside the family.
// internal/mcp's TestFamilyFenceGuide tests hold the same rows at the tools.
func TestAccessRequest_ACompartmentAsksForNoPlainMember(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs-src", "guides", "family-fences.md"))
	require.NoError(t, err)
	page := strings.Join(strings.Fields(string(raw)), " ")
	require.Contains(t, page, "| a confidential compartment | a plain member | yes | no, and no request opens it (two ways that "+
		"work are below) |", "the guide's table states it")
	require.Contains(t, page, "its `access_request` or `seam access request --write` for it is answered that there is nothing to request")

	const (
		app, vault, client = "example-app", "example-vault", "example-client"
		host               = "laptop"
	)
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		app: core.IsolationOpen, vault: core.IsolationConfidential})
	_, err = store.EnsureProject(ctx, db, client, client)
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(ctx, db, client, core.IsolationConfidential))

	// The compartment's conversation, stamped with its agent process as the
	// SessionStart hook leaves it.
	proc := access.ProcessToken{PID: 6464, Version: 1, Boot: "familyboot"}.AgentID()
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: id, Name: "cc/vault-agent", ProjectSlug: vault,
		Status: core.SessionActive, Ambient: true, Host: host, CWD: "/work/" + vault, ExternalClient: "claude-code",
		ExternalSessionID: "vault-agent", CreatedAt: now, UpdatedAt: now}))
	require.NoError(t, store.SetSessionAgentProcess(ctx, db, id, proc))

	rec := events.NewRecorder(db)
	cs, err := console.New(console.Config{DB: db, Events: rec, APIKey: "fixture-key", Level: "advanced", IsolationRequests: true,
		Grants: approval.NewGrants(approval.GrantsConfig{DB: db, Events: rec, LeaseCap: 8 * time.Hour})})
	require.NoError(t, err)
	mux := http.NewServeMux()
	cs.Register(mux)
	// The command names the process that launched it, which is the test
	// runner's here: the route is told the conversation's instead.
	ac := newAccessConsole(t, func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(agentProcessHeader, proc)
		r.Header.Set(hostHeader, host)
		mux.ServeHTTP(w, r)
	})
	filed := func() int {
		t.Helper()
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_approvals`).Scan(&n))
		return n
	}

	e, out, errb := ac.env()
	require.Equal(t, 1, dispatch(ctx, e, []string{"access", "request", app, "--write"}))
	require.Equal(t, "error: that project is neither confidential nor sealed: nothing to request\n", errb.String())
	require.Empty(t, out.String())
	require.Zero(t, filed(), "nothing was filed")

	e, out, errb = ac.env()
	require.Equal(t, 0, dispatch(ctx, e, []string{"access", "request", client, "--write"}), errb.String())
	require.Contains(t, out.String(), "Requested read and write access to "+client+" for "+vault+" (R-")
	require.Equal(t, 1, filed(), "a confidential project outside the family takes a write grant")
}
