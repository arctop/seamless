package main

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The terminal path for a board conversation (plan dispatcher-hub, DA-T4):
// seam approve runs seamlessd approve C-XXXX --session --for --digest
// [--release] as the daemon's account; it opens the conversation with the
// session picked, once, on the facts the owner saw, and --deny closes a
// waiting one. Generic names only.
func TestApprove_BoardConversation(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	session := func(name, home string) core.Session {
		_, err := store.EnsureProject(ctx, db, home, home)
		require.NoError(t, err)
		id, err := core.NewID()
		require.NoError(t, err)
		s := core.Session{ID: id, Name: name, ProjectSlug: home, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, store.CreateSession(ctx, db, s))
		return s
	}
	hub := session("cc/hub-a", "example-co-app")
	vault := session("cc/vault-a", "example-co-vault")
	request := func() store.BoardConversation {
		c, _, err := store.RequestBoardConversation(ctx, db, store.BoardConversationRequest{Project: "example-co-vault",
			Reason: "compare notes", Duration: approval.ForSession,
			Requester: store.BoardConversationParty{Session: hub.ID, Home: "example-co-app"}, TTL: approval.RequestTTL}, now)
		require.NoError(t, err)
		return c
	}
	svc := approval.New(approval.Config{DB: db, LeaseCap: 8 * time.Hour,
		BoardConversationLimits: store.BoardConversationLimits{MaxMessages: 200, MaxBytes: 262144, MaxTextBytes: 4096}})
	c := request()
	digest, err := approval.ConversationDigest(c)
	require.NoError(t, err)
	var out bytes.Buffer

	require.ErrorContains(t, approve(ctx, svc, &out, []string{c.Short(), "--for", "1h", "--digest", digest}),
		"needs --session, --for and --digest")
	require.ErrorContains(t, approve(ctx, svc, &out, []string{c.Short(), "--session", vault.ID, "--for", "1h",
		"--digest", "sha256:" + string(bytes.Repeat([]byte("0"), 64))}), "changed since they were shown")
	require.ErrorContains(t, approve(ctx, svc, &out, []string{c.Short(), "--session", hub.ID, "--for", "1h",
		"--digest", digest}), "not a live session working in example-co-vault")
	require.ErrorContains(t, approve(ctx, svc, &out, []string{c.Short(), "--session", vault.ID, "--for", "1h",
		"--digest", digest, "--access", "read-write"}), "--access is a grant's")

	args := []string{c.Short(), "--session", vault.ID, "--for", "1h", "--digest", digest, "--release"}
	require.NoError(t, approve(ctx, svc, &out, args))
	require.Contains(t, out.String(), "Opened "+c.Short()+": the session in example-co-app and the session in "+
		"example-co-vault may send each other free text until ")
	require.Contains(t, out.String(), "stamped with "+c.Short())
	open, err := store.BoardConversationByID(ctx, db, c.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationOpen, open.State)
	require.Equal(t, "daemon-account", open.ApprovedBy)
	require.True(t, open.Release)

	require.ErrorContains(t, approve(ctx, svc, &out, args), "is not waiting for a decision",
		"a second approval of the same id: no extension")

	denied := request()
	out.Reset()
	require.ErrorContains(t, approve(ctx, svc, &out, []string{denied.ID, "--deny", "--release"}), "--deny takes no")
	require.NoError(t, approve(ctx, svc, &out, []string{denied.ID, "--deny"}))
	require.Equal(t, "Denied "+denied.Short()+": nothing crosses between example-co-app and example-co-vault.\n", out.String())
	got, err := store.BoardConversationByID(ctx, db, denied.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationDenied, got.State)
}
