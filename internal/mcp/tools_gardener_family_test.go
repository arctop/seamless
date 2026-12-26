package mcp_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// A fenced family's plain member files moves within its family -- into a
// sibling, and into a confidential compartment, which is how knowledge gets
// behind that fence -- and nowhere else: not into the sealed compartment, and
// not out of the family. A compartment's memory is no memory it may name.
func TestGardenerPropose_AFamilyMemberMovesInsideItsFamily(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	clients := ffClients(t, ctx, db, url)
	app := clients[ffApp]
	ids := gpSeed(t, ctx, app, gpMem{name: "app-thing", project: ffApp}, gpMem{name: "app-other", project: ffApp})
	vaultIDs := gpSeed(t, ctx, clients[ffVault], gpMem{name: "vault-secret-thing", project: ffVault})

	move := func(ref, to string) map[string]any {
		return map[string]any{"ops": []any{map[string]any{"op": "reproject", "target": ref, "to": to}}}
	}
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{move(ids["app-thing"], ffSafe), "ops[0] (reproject): to: project " + ffSafe + " is a sealed compartment of family " + ffCo},
		{move(ids["app-thing"], ffOut), "ops[0] (reproject): to: this session is bound to project " + ffApp + ", a member of " +
			"confidential family " + ffCo + ": writes outside the family are disabled"},
		{move(vaultIDs["vault-secret-thing"], ffWeb), "ops[0] (reproject): target: project " + ffVault +
			" is a confidential compartment of family " + ffCo},
	} {
		isErr, text := callErr(t, ctx, app, "gardener_propose", tc.args)
		require.True(t, isErr, "%v: %s", tc.args, text)
		require.Contains(t, text, tc.want)
		require.NotContains(t, text, "secret", "no name of a memory the caller did not send")
		require.Empty(t, mustPendingProposals(t, ctx, db))
	}
	for name, to := range map[string]string{"app-thing": ffWeb, "app-other": ffVault} {
		require.EqualValues(t, 1, callJSON(t, ctx, app, "gardener_propose", move(ids[name], to))["total"], to)
	}
}
