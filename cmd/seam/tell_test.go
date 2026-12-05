package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	tlNote    = "01KNOTENOTENOTENOTENOTENOT"
	tlSession = "01KSESSSESSSESSSESSSESSSES"
)

// seam tell calls session_tell with the session, the note and the acting
// session, and says who was told about which note.
func TestTell_TellsTheSessionAboutTheNote(t *testing.T) {
	fx := newDaemonFixture(t, map[string]toolFunc{
		"session_tell": fixedReply(`{"status":"told","to":"cc/example-peer","to_session_id":"` + tlSession +
			`","note":"` + tlNote + `","told_at":"2026-11-20T10:00:00.000000000Z",` +
			`"delivery":"once, at its next prompt or Seamless tool call; its answer goes in the note"}`),
	}, nil, "")
	stdout, stderr, code := fx.run(t, "tell", "cc/example-peer", "--note", tlNote, "--session", "cc/example-agent")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "told cc/example-peer about note "+tlNote+": it is told once, at its next prompt or Seamless tool call\n", stdout)
	call := fx.lastCall(t)
	require.Equal(t, "session_tell", call.name)
	require.Equal(t, map[string]any{"to": "cc/example-peer", "note": tlNote, "session": "cc/example-agent"}, call.args)
}

// A server with tells switched off lists no session_tell: the command says
// so, names both switches, and exits 1.
func TestTell_OffSaysSo(t *testing.T) {
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": fixedReply(`{}`)}, nil, "")
	stdout, stderr, code := fx.run(t, "tell", "cc/example-peer", "--note", tlNote)
	require.Equal(t, 1, code)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "error: this server does not offer session_tell: tells are switched off there")
	require.Contains(t, stderr, "Settings -> Features")
	require.Contains(t, stderr, "features.tell: true")
}

// A refusal from a server that serves the tool is the server's own words.
func TestTell_ARefusalIsTheServersOwn(t *testing.T) {
	fx := newDaemonFixture(t, map[string]toolFunc{
		"session_tell": func(map[string]any) toolReply {
			return toolReply{text: `session_tell: session cc/example-peer is completed, not active: a tell reaches only a live session`, isError: true}
		},
	}, nil, "")
	stdout, stderr, code := fx.run(t, "tell", "cc/example-peer", "--note", tlNote)
	require.Equal(t, 1, code)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "is completed, not active")
	require.NotContains(t, stderr, "switched off")
}

// The note is required, and asked for before anything is dialed (the stub
// env has no dial: reaching it would panic); the session is the positional.
func TestTell_CommandLine(t *testing.T) {
	e, _, errb := stubEnv()
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"tell", "cc/example-peer"}))
	require.Contains(t, errb.String(), "--note is required")

	e, _, errb = stubEnv()
	require.Equal(t, 2, dispatch(context.Background(), e, []string{"tell", "--note", tlNote}))
	require.Contains(t, errb.String(), "missing argument: seam tell requires <session>")
	require.Contains(t, errb.String(), "seam tell <session> --note <note id>")

	e, _, errb = stubEnv()
	require.Equal(t, 2, dispatch(context.Background(), e, []string{"tell", "cc/a", "cc/b", "--note", tlNote}))
	require.Contains(t, errb.String(), `unexpected argument "cc/b"`)
}
