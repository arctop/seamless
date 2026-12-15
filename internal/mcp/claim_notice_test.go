package mcp_test

import (
	"context"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/mcp/mcpversion"
	"github.com/arctop/seamless/internal/store"
)

// cnDial is a connection that sends headers and initializes as client.
func cnDial(t *testing.T, ctx context.Context, url, client string, headers map[string]string) *mcpclient.Client {
	t.Helper()
	all := map[string]string{"Authorization": "Bearer " + testKey}
	for k, v := range headers {
		all[k] = v
	}
	cli, err := mcpclient.NewStreamableHttpClient(url, transport.WithHTTPHeaders(all))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	require.NoError(t, cli.Start(ctx))
	var initReq mcp.InitializeRequest
	initReq.Params.ProtocolVersion = mcpversion.Client
	initReq.Params.ClientInfo = mcp.Implementation{Name: client, Version: "0"}
	_, err = cli.Initialize(ctx, initReq)
	require.NoError(t, err)
	return cli
}

// The seam CLI is known by the header on every request as well as by its
// initialize, which a daemon restart forgets: a call with the header alone is
// answered as the CLI's -- marked, counted, and handed no notice or message --
// and a call with neither is an agent's, unmarked.
func TestSeamCLI_TheHeaderAloneNamesTheCLI(t *testing.T) {
	ctx := context.Background()
	_, url, db := bddServer(t)
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	recipient := seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from := dialAgent(t, ctx, url, "100.1")
	bddPost(t, ctx, from, "cc/recipient", "one")
	require.NoError(t, store.RecordClaimNotice(ctx, db, store.ClaimNotice{SessionID: recipient, Kind: store.ClaimResourceTask,
		ResourceID: "01KTCN0000000000000GATE01", Project: "demo", Reason: store.ClaimGateCleared, LostAt: time.Now().UTC()}))

	byHeader := cnDial(t, ctx, url, "restarted", map[string]string{mcpserver.ClientHeader: mcpserver.SeamCLIClient})
	for range 2 {
		res := bddCall(t, ctx, byHeader, "project_list", map[string]any{"session": "cc/recipient"})
		require.Empty(t, bddExtras(res), "the CLI shows only its first item")
		require.NotNil(t, res.Meta)
		require.Equal(t, true, res.Meta.AdditionalFields[mcpserver.SeamCLIMetaKey])
		require.EqualValues(t, 2, res.Meta.AdditionalFields[mcpserver.PendingNoticesMetaKey])
		require.EqualValues(t, 1, res.Meta.AdditionalFields[mcpserver.PendingMessagesMetaKey])
	}
	// The mark is on a CLI result that has nothing to count, too: an unbound
	// call names no session.
	res := bddCall(t, ctx, byHeader, "project_list", nil)
	require.NotNil(t, res.Meta)
	require.Equal(t, map[string]any{mcpserver.SeamCLIMetaKey: true}, res.Meta.AdditionalFields)

	// Another value is no name at all.
	other := cnDial(t, ctx, url, "restarted", map[string]string{mcpserver.ClientHeader: "seam"})
	res = bddCall(t, ctx, other, "project_list", map[string]any{"session": "cc/recipient"})
	require.Len(t, bddBlocks(res), 1, "an agent's call carries the message")
	require.True(t, res.Meta == nil || res.Meta.AdditionalFields[mcpserver.SeamCLIMetaKey] == nil, "and no mark")
	pending, err := store.PendingClaimNoticeCount(ctx, db, recipient)
	require.NoError(t, err)
	require.Zero(t, pending, "the notice went with it")
}
