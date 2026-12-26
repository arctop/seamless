package gardener

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// passesRun reads the passes propose runs, by name, in run order, off its own
// source: propose is the canonical list.
func passesRun(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("gardener.go")
	require.NoError(t, err)
	names := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\s+(Pass\w+)\s+= "([a-z-]+)"`).FindAllStringSubmatch(string(src), -1) {
		names[m[1]] = m[2]
	}
	var out []string
	for _, m := range regexp.MustCompile(`\brun\((Pass\w+),`).FindAllStringSubmatch(string(src), -1) {
		name, ok := names[m[1]]
		require.True(t, ok, "%s has no name", m[1])
		out = append(out, name)
	}
	require.Len(t, names, len(out), "every pass name is run once")
	return out
}

// Propose runs eleven passes, and the gardener's page in the docs lists the
// same eleven.
func TestPasses_ElevenAndTheDocsListThem(t *testing.T) {
	got := passesRun(t)
	require.Equal(t, []string{
		PassDedup, PassStaleness, PassStaleStage, PassDeadWeight, PassStaleCopy, PassStalePlan,
		PassStalledPlan, PassStaleTask, PassMemoryWanted, PassToolError, PassCopyRelocate,
	}, got)
	require.Len(t, got, 11)

	page, err := os.ReadFile(filepath.Join("..", "..", "docs-src", "concepts", "gardener.md"))
	require.NoError(t, err)
	_, table, found := strings.Cut(string(page), "\n## What it looks for\n")
	require.True(t, found)
	table, _, _ = strings.Cut(table, "\n## ")
	var listed []string
	for _, m := range regexp.MustCompile(`(?m)^\| \*\*([a-z-]+)\*\* \|`).FindAllStringSubmatch(table, -1) {
		listed = append(listed, m[1])
	}
	require.ElementsMatch(t, got, listed)
}

// Session findings and mishap reports, which the two passes that asked a chat
// model read, raise nothing: a month of findings makes no digest, and a memory
// reports keep naming gets no drafted rule, with tool-time rules on.
func TestPasses_FindingsAndReportsRaiseNothing(t *testing.T) {
	e := newMtEnv(t)
	for range 4 {
		require.NoError(t, store.CreateSession(e.ctx, e.db, core.Session{
			ID: mustID(t), Name: "cc/" + mustID(t), ProjectSlug: mtOps, Status: core.SessionCompleted,
			Findings: "a finding", CreatedAt: e.days(1), UpdatedAt: e.days(1),
		}))
	}
	e.reports(t, mtOps, 5, e.memory(t, mtOps, "no-make-install"))

	res, err := e.g.Propose(e.ctx)
	require.NoError(t, err)
	require.True(t, res.OK())
	require.Zero(t, res.Total())
	for _, sk := range append(res.Skipped, e.g.Skips()...) {
		require.NotContains(t, sk.Reason, "chat", sk.Pass)
	}
	ps, err := store.PendingProposals(e.ctx, e.db, "")
	require.NoError(t, err)
	require.Empty(t, ps)
}

// Only what Request and Split need names a chat model in this package: no pass
// does. The two files, and the field and parameter they read, go together.
func TestPasses_NoneNamesAChatModel(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "request.go" || name == "split.go" {
			continue
		}
		src, err := os.ReadFile(name)
		require.NoError(t, err)
		require.NotContains(t, string(src), ".Complete(", name)
		require.NotContains(t, string(src), "s.chat", name)
		if name != "gardener.go" {
			require.NotContains(t, string(src), "llm.Chat", name)
		}
	}
}
