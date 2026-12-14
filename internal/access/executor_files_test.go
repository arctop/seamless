package access

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// A filing executor (warrants.executors file_tasks, plan dispatcher-hub S2)
// files into the projects its into lists, sorted, and nothing else; a locked
// project is never one while it stays locked, though the tool it is offered
// does not change with the lock. It reads nothing more through the block:
// never Visible, never Writable, never controlled. An executor without the
// block, a restricted account and the owner file nowhere.
func TestExecutor_FileTasks(t *testing.T) {
	p, err := exPolicy(t).WithExecutors([]config.WarrantExecutor{
		{Account: "_example_executor", Name: "guard", Catalogs: []string{"outward"},
			FileTasks: &config.WarrantFileTasks{Actions: []string{"outward/file_task"},
				Into: []string{"example-tracker", "example-ledger"}, Label: "example-co guard"}},
		{Account: "_example_executor2", Name: "example-code-host", Catalogs: []string{"example-code-host"}},
	}, exResolver)
	require.NoError(t, err)
	require.True(t, p.Executors()[0].FileTasks)
	require.Equal(t, []string{"example-ledger", "example-tracker"}, p.Executors()[0].FileInto)

	v, ok := p.PeerView(503)
	require.True(t, ok)
	require.True(t, v.ExecutorFiles())
	for _, project := range []string{"example-ledger", "example-tracker"} {
		require.True(t, v.ExecutorFilesInto(project), project)
		require.False(t, v.Visible(project), project)
		require.False(t, v.Writable(project), project)
		require.False(t, v.Controls(project), project)
	}
	for _, project := range []string{"", "example-co-app", "example-nowhere"} {
		require.False(t, v.ExecutorFilesInto(project), project)
	}
	ctx := WithView(context.Background(), v)
	require.True(t, ExecutorFiles(ctx))
	require.True(t, ExecutorFilesInto(ctx, "example-tracker"))
	require.False(t, ExecutorFilesInto(ctx, "example-co-app"))

	locked, ok := p.WithConsoleLocks([]string{"example-ledger"}).PeerView(503)
	require.True(t, ok)
	require.False(t, locked.ExecutorFilesInto("example-ledger"), "a locked project takes no filing")
	require.True(t, locked.ExecutorFilesInto("example-tracker"))
	require.True(t, locked.ExecutorFiles(), "the tools it is offered do not change with a lock")

	plain, ok := p.PeerView(504)
	require.True(t, ok)
	require.False(t, plain.ExecutorFiles())
	require.False(t, plain.ExecutorFilesInto("example-tracker"))

	bare, ok := p.PeerView(502)
	require.True(t, ok)
	require.False(t, bare.ExecutorFiles())
	require.False(t, bare.ExecutorFilesInto("example-tracker"))
	require.False(t, p.OwnerView().ExecutorFiles())
	require.False(t, p.OwnerView().ExecutorFilesInto("example-tracker"))
	require.False(t, ExecutorFiles(context.Background()))
}
