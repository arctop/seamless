package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
)

// A mark (migration 080) is what a family-shaped restricted account's tree
// may hold, kept apart from the one process a session row names: the label
// reads it for every hop of the request's chain, a mark is only ever added,
// and a conversation carries its projects to the process that resumes it.
// The fixture is FF2's (ffDB), the accounts rcPolicy's.
func TestMarkTree_LabelsEveryHopAndNeverShrinks(t *testing.T) {
	db := ffDB(t)
	p := rcPolicy(t)
	ctx := context.Background()
	fam := access.FamilyLabel(ffCo)
	agent := access.ProcessToken{PID: 80, Version: 800, Boot: rcBoot}
	shell := access.ProcessToken{PID: 81, Version: 810, Boot: rcBoot}
	call := access.ProcessToken{PID: 82, Version: 820, Boot: rcBoot}
	sibling := access.ProcessToken{PID: 90, Version: 900, Boot: rcBoot}
	label := func(chain ...access.ProcessToken) []string {
		_, g := rcJudged(t, db, rcRequest(t, db, p, rcAgent, chain...))
		return g.Label()
	}
	marks := func() int {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tree_marks`).Scan(&n))
		return n
	}
	require.Empty(t, label(call, shell, agent))

	// The agent's short-lived shell reads the compartment: every hop is
	// marked, the agent too.
	tree := []string{call.Key(), shell.Key(), agent.Key()}
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: tree, Project: ffVault}, crNow))
	require.Equal(t, 3, marks())
	done, err := TreeMarked(ctx, db, rcAgent, tree, ffVault)
	require.NoError(t, err)
	require.True(t, done)
	later := access.ProcessToken{PID: 83, Version: 830, Boot: rcBoot}
	require.Equal(t, []string{ffVault, fam}, label(later, agent), "the shell is gone: the agent still holds what it read")
	judged, _ := rcJudged(t, db, rcRequest(t, db, p, rcAgent, later, agent))
	require.False(t, rcCanWrite(t, judged, db, ffVault, ffCoA), "read the compartment, then write a plain member: refused")
	other := access.ProcessToken{PID: 91, Version: 910, Boot: rcBoot}
	require.Empty(t, label(other, sibling), "another tree read nothing")

	// The same mark again, and a mark for another project: rows are added,
	// none is replaced.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: tree, Project: ffVault}, crNow))
	require.Equal(t, 3, marks())
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{agent.Key()}, Project: ffCoA}, crNow))
	require.Equal(t, 4, marks())
	require.Equal(t, []string{ffVault, fam}, label(later, agent), "a later mark elsewhere takes nothing away")
	done, err = TreeMarked(ctx, db, rcAgent, tree, ffCoA)
	require.NoError(t, err)
	require.False(t, done, "only one of the three holds the plain member")

	// The key is the whole process: another boot's process with the same pid
	// and start time is not marked, and another account's mark is not read.
	reborn := access.ProcessToken{PID: agent.PID, Version: agent.Version, Boot: rcBoot + "-2"}
	require.Empty(t, label(access.ProcessToken{PID: 83, Version: 830, Boot: reborn.Boot}, reborn))
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcBare, Processes: []string{sibling.Key()}, Project: ffVault}, crNow))
	require.Empty(t, label(other, sibling), "the account scopes the rows")

	// Nothing to mark is an error, never a silent success.
	require.Error(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{" "}, Project: ffVault}, crNow))
	require.Error(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: tree}, crNow))
	require.Error(t, MarkTree(ctx, db, TreeMark{Processes: tree, Project: ffVault}, crNow))
	done, err = TreeMarked(ctx, db, rcAgent, nil, ffVault)
	require.NoError(t, err)
	require.False(t, done)
}

func TestMarkTree_AConversationCarriesItsProjects(t *testing.T) {
	db := ffDB(t)
	p := rcPolicy(t)
	ctx := context.Background()
	fam := access.FamilyLabel(ffCo)
	first := access.ProcessToken{PID: 80, Version: 800, Boot: rcBoot}
	second := access.ProcessToken{PID: 85, Version: 850, Boot: rcBoot}
	hook := access.ProcessToken{PID: 86, Version: 860, Boot: rcBoot}
	label := func(chain ...access.ProcessToken) []string {
		_, g := rcJudged(t, db, rcRequest(t, db, p, rcAgent, chain...))
		return g.Label()
	}
	// A conversation is named as its session rows name it: inside the
	// account's namespace.
	conv1 := access.QualifiedSessionName(rcAgent, "conv-1")
	// The conversation starts in the compartment, in the first process.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{first.Key()}, Project: ffVault,
		Client: crClient, Conversation: conv1}, crNow))
	// It links a session in the sealed compartment too (session_start).
	rcLink(t, db, rcAgent, "conv-1", ffSafe)

	// Resumed in a second process, from a plain member's directory: that
	// process is marked with the plain member and with what the conversation
	// held, by its marks and by its sessions.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{hook.Key(), second.Key()}, Project: ffCoA,
		Client: crClient, Conversation: conv1}, crNow))
	got := label(hook, second)
	require.Contains(t, got, ffVault)
	require.Contains(t, got, fam)
	var carried []string
	require.NoError(t, eachRow(ctx, db, `SELECT project FROM tree_marks WHERE process = ? ORDER BY project`, []any{second.Key()},
		func(rows *sql.Rows) error {
			var slug string
			if err := rows.Scan(&slug); err != nil {
				return err
			}
			carried = append(carried, slug)
			return nil
		}))
	require.Equal(t, []string{ffCoA, ffSafe, ffVault}, carried, "the cwd's project, the conversation's mark, its session's project")
	old := access.ProcessToken{PID: 88, Version: 880, Boot: rcBoot}
	require.Equal(t, []string{ffVault, fam}, label(old, first), "the first process keeps its own, and gains nothing")

	// Another conversation, and a mark that names none, carry nothing.
	third := access.ProcessToken{PID: 87, Version: 870, Boot: rcBoot}
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{third.Key()}, Project: ffCoA,
		Client: crClient, Conversation: "conv-2"}, crNow))
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{third.Key()}, Project: ffCoA}, crNow))
	require.Equal(t, []string{fam}, label(old, third))
	// Another account's conversation of the same id carries nothing either.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcBare, Processes: []string{third.Key()}, Project: ffCoA,
		Client: crClient, Conversation: conv1}, crNow))
	require.Equal(t, []string{fam}, label(old, third))
}
