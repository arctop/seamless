package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// seam warrant list --chain is the validity read: warrant_list chain=<id>,
// and nothing else unless --pending asks for the chain's unsigned request;
// --json prints the daemon's answer byte for byte.
func TestWarrantList_ChainPending(t *testing.T) {
	const chain = "01M9CHAINCHAINCHAINCHAINCH"
	plain := `{"chain":"` + chain + `","status":"valid","valid_until":"2026-12-12T13:00:00Z",` +
		`"warrant":{"id":"01M9WARRANTWARRANTWARRANTW","state":"signed"}}`
	pending := `{"chain":"` + chain + `","request":"declined","request_id":"01M9REQUESTREQUESTREQUESTR",` +
		`"status":"valid","valid_until":"2026-12-12T13:00:00Z","warrant":{"id":"01M9WARRANTWARRANTWARRANTW","state":"signed"}}`
	fx := newDaemonFixture(t, map[string]toolFunc{"warrant_list": func(args map[string]any) toolReply {
		if args["pending"] == true {
			return toolReply{text: pending}
		}
		return toolReply{text: plain}
	}}, nil, "")

	stdout, stderr, code := fx.run(t, "warrant", "list", "--chain", chain, "--json")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, plain+"\n", stdout)
	require.Equal(t, map[string]any{"chain": chain}, fx.lastCall(t).args, "the plain read sends no pending")

	stdout, stderr, code = fx.run(t, "warrant", "list", "--chain", chain, "--pending", "--json")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, pending+"\n", stdout)
	require.Equal(t, map[string]any{"chain": chain, "pending": true}, fx.lastCall(t).args)

	stdout, stderr, code = fx.run(t, "warrant", "list", "--chain", chain, "--pending")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "chain "+chain+": valid, valid until 2026-12-12T13:00:00Z (warrant 01M9WARRANTWARRANTWARRANTW)\n"+
		"  newest unsigned request: declined (warrant 01M9REQUESTREQUESTREQUESTR)\n", stdout)
	stdout, stderr, code = fx.run(t, "warrant", "list", "--chain", chain)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "chain "+chain+": valid, valid until 2026-12-12T13:00:00Z (warrant 01M9WARRANTWARRANTWARRANTW)\n", stdout)

	// --pending without --chain is refused before anything is dialed.
	calls := fx.callCount()
	_, stderr, code = fx.run(t, "warrant", "list", "--pending")
	require.Equal(t, 1, code)
	require.Contains(t, stderr, "--pending goes with --chain")
	require.Equal(t, calls, fx.callCount())
}

// A warrant whose sign page asked for fresh prechecks says so in an
// executor's list, and --json hands the mark over as the daemon wrote it.
func TestWarrantList_RecheckAsked(t *testing.T) {
	const answer = `{"count":2,"warrants":[` +
		`{"action":"merge_change","catalog":"example-code-host","expires_at":"2026-12-12T13:00:00Z","id":"01M9ASKEDASKEDASKEDASKEDAS",` +
		`"recheck_asked_at":"2026-12-12T12:00:00Z","state":"requested","tier":"signed"},` +
		`{"action":"merge_change","catalog":"example-code-host","expires_at":"2026-12-12T13:00:00Z","id":"01M9PLAINPLAINPLAINPLAINPL",` +
		`"state":"requested","tier":"signed"}]}`
	fx := newDaemonFixture(t, map[string]toolFunc{"warrant_list": func(map[string]any) toolReply { return toolReply{text: answer} }}, nil, "")
	stdout, stderr, code := fx.run(t, "warrant", "list")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "01M9ASKEDASKEDASKEDASKEDAS  requested  signed    example-code-host/merge_change  expires 2026-12-12T13:00:00Z"+
		"  re-check asked 2026-12-12T12:00:00Z\n"+
		"01M9PLAINPLAINPLAINPLAINPL  requested  signed    example-code-host/merge_change  expires 2026-12-12T13:00:00Z\n", stdout)
	stdout, stderr, code = fx.run(t, "warrant", "list", "--json")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, answer+"\n", stdout)
}
