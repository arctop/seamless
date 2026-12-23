package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Doctor's row on the process trees' marks: two numbers and no name, and no row
// where there is nothing to count.
func TestTreeMarksChecks(t *testing.T) {
	ctx := context.Background()
	require.Empty(t, treeMarksChecks(ctx, doctorDB{why: "no database yet"}))
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	d := doctorDB{handle: db, current: db}
	require.Empty(t, treeMarksChecks(ctx, d), "nothing was ever marked")

	// The same process in two accounts' records is two.
	for _, m := range []store.TreeMark{
		{Account: "_example_agent", Processes: []string{"boot-1:10:1", "boot-1:20:2"}, Projects: []string{"example-one", "example-two"}},
		{Account: "_example_agent", Processes: []string{"boot-1:10:1"}, Projects: []string{"example-one"}, Client: "claude-code", Conversation: "conv-1"},
		{Account: "_example_other", Processes: []string{"boot-1:10:1"}, Projects: []string{"example-one"}},
	} {
		require.NoError(t, store.MarkTree(ctx, db, m, time.Now()))
	}
	require.Equal(t, []check{{statusInfo, "tree_marks", "rows=6 processes=3"}}, treeMarksChecks(ctx, d))
	require.Empty(t, treeMarksChecks(ctx, doctorDB{handle: db, why: "the database is behind"}))

	ended, cancel := context.WithCancel(ctx)
	cancel()
	got := treeMarksChecks(ended, d)
	require.Len(t, got, 1)
	require.Equal(t, statusWarn, got[0].status, "a count that failed fails no doctor")
}

// The whole report has the row once there are marks, and only then.
func TestDoctor_TreeMarksRow(t *testing.T) {
	dir := t.TempDir()
	writeDoctorConfig(t, dir)
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	out, _ := doctorReport(t)
	require.Contains(t, out, "database: ")
	require.NotContains(t, out, "tree_marks")
	require.NoError(t, store.MarkTree(t.Context(), db, store.TreeMark{Account: "_example_agent", Processes: []string{"boot-1:10:1"},
		Projects: []string{"example-one"}}, time.Now()))
	out, _ = doctorReport(t)
	require.Contains(t, out, "[info] tree_marks: rows=1 processes=1\n")
	require.Equal(t, 1, strings.Count(out, "tree_marks"))
}
