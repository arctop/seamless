package approval

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// TestMarks_WithNoTreeNothingIsAnswered: a family-shaped request whose
// connection gives no process to mark gets ErrNoTree from every method that
// comes before an answer, and nothing is recorded; every other request gets
// nil from each, whatever its chain.
func TestMarks_WithNoTreeNothingIsAnswered(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, slug := range []string{"example-fenced", "example-open"} {
		_, err := store.EnsureProject(t.Context(), db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(t.Context(), db, "example-fenced", core.IsolationConfidential))
	const shaped, bare = 550, 551
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_agent", Family: "example-fenced"}, {Account: "_example_bare"}}},
		func(name string) (access.Account, error) {
			return access.Account{UID: map[string]uint32{"owner": 501, "_example_agent": shaped, "_example_bare": bare}[name], Name: name}, nil
		})
	require.NoError(t, err)

	terminal := access.ProcessToken{PID: 50, Version: 500, Boot: "boot-1"}
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: "boot-1"}
	m := Marks{DB: db, Programs: func(tok access.ProcessToken) string {
		return map[int32]string{50: "tmux", 20: "claude"}[tok.PID]
	}}
	conv := Conversation{Client: "claude-code", ID: "c-1"}
	asked := map[string]func(context.Context) error{
		"a read":  func(ctx context.Context) error { _, err := m.Read(ctx, "example-fenced", conv); return err },
		"a call":  func(ctx context.Context) error { _, _, err := m.Hold(ctx, []string{"example-fenced"}); return err },
		"a start": func(ctx context.Context) error { return m.Start(ctx, conv, "startup") },
		"a hook":  func(ctx context.Context) error { return m.Speak(ctx, conv) },
	}
	marks := func() (n int) {
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM tree_marks`).Scan(&n))
		return n
	}
	for name, ask := range asked {
		for _, chain := range [][]access.ProcessToken{nil, {terminal}} {
			v, ok := policy.PeerChainView(shaped, chain)
			require.True(t, ok)
			require.ErrorIs(t, ask(access.WithView(t.Context(), v)), ErrNoTree, "%s, %d processes", name, len(chain))
			v, ok = policy.PeerChainView(bare, chain)
			require.True(t, ok)
			require.NoError(t, ask(access.WithView(t.Context(), v)), name)
		}
		require.NoError(t, ask(t.Context()), name)
		require.Zero(t, marks(), name)
	}

	v, ok := policy.PeerChainView(shaped, []access.ProcessToken{agent, terminal})
	require.True(t, ok)
	ctx := access.WithView(t.Context(), v)
	_, err = m.Read(ctx, "example-open", conv)
	require.NoError(t, err)
	require.Zero(t, marks(), "a project that is not fenced needs no mark")
	unanchored, err := m.Read(ctx, "example-fenced", conv)
	require.NoError(t, err)
	require.False(t, unanchored)
	require.Equal(t, 1, marks(), "the agent's process, and not the terminal above it")
}
