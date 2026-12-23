package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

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
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: tree, Projects: []string{ffVault}}, crNow))
	require.Equal(t, 3, marks())
	left, err := Unmarked(ctx, db, rcAgent, tree, []string{ffVault, ffCoA, ffVault})
	require.NoError(t, err)
	require.Equal(t, []string{ffCoA}, left)
	later := access.ProcessToken{PID: 83, Version: 830, Boot: rcBoot}
	require.Equal(t, []string{ffVault, fam}, label(later, agent), "the shell is gone: the agent still holds what it read")
	judged, _ := rcJudged(t, db, rcRequest(t, db, p, rcAgent, later, agent))
	require.False(t, rcCanWrite(t, judged, db, ffVault, ffCoA), "read the compartment, then write a plain member: refused")
	other := access.ProcessToken{PID: 91, Version: 910, Boot: rcBoot}
	require.Empty(t, label(other, sibling), "another tree read nothing")

	// The same mark again, and a mark for another project: rows are added,
	// none is replaced.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: tree, Projects: []string{ffVault}}, crNow))
	require.Equal(t, 3, marks())
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{agent.Key()}, Projects: []string{ffCoA}}, crNow))
	require.Equal(t, 4, marks())
	require.Equal(t, []string{ffVault, fam}, label(later, agent), "a later mark elsewhere takes nothing away")
	left, err = Unmarked(ctx, db, rcAgent, tree, []string{ffCoA, ffVault})
	require.NoError(t, err)
	require.Equal(t, []string{ffCoA}, left, "only one of the three holds the plain member")

	// The key is the whole process: another boot's process with the same pid
	// and start time is not marked, and another account's mark is not read.
	reborn := access.ProcessToken{PID: agent.PID, Version: agent.Version, Boot: rcBoot + "-2"}
	require.Empty(t, label(access.ProcessToken{PID: 83, Version: 830, Boot: reborn.Boot}, reborn))
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcBare, Processes: []string{sibling.Key()}, Projects: []string{ffVault}}, crNow))
	require.Empty(t, label(other, sibling), "the account scopes the rows")

	// Nothing to mark is an error, never a silent success.
	require.Error(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{" "}, Projects: []string{ffVault}}, crNow))
	require.Error(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: tree}, crNow))
	require.Error(t, MarkTree(ctx, db, TreeMark{Processes: tree, Projects: []string{ffVault}}, crNow))
	left, err = Unmarked(ctx, db, rcAgent, nil, []string{ffVault})
	require.NoError(t, err)
	require.Equal(t, []string{ffVault}, left)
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
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{first.Key()}, Projects: []string{ffVault},
		Client: crClient, Conversation: conv1}, crNow))
	// It links a session in the sealed compartment too (session_start).
	rcLink(t, db, rcAgent, "conv-1", ffSafe)

	// Resumed in a second process, from a plain member's directory: that
	// process is marked with the plain member and with what the conversation
	// held, by its marks and by its sessions.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{hook.Key(), second.Key()}, Projects: []string{ffCoA},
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
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{third.Key()}, Projects: []string{ffCoA},
		Client: crClient, Conversation: "conv-2"}, crNow))
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{third.Key()}, Projects: []string{ffCoA}}, crNow))
	require.Equal(t, []string{fam}, label(old, third))
	// Another account's conversation of the same id carries nothing either.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcBare, Processes: []string{third.Key()}, Projects: []string{ffCoA},
		Client: crClient, Conversation: conv1}, crNow))
	require.Equal(t, []string{fam}, label(old, third))
}

// A conversation carries more than what its processes were answered: the
// targets of the grants a process that spoke as it was given, and the label
// entries it, or such a process, heard on the board (held_labels).
func TestMarkTree_AConversationCarriesItsGrantsAndWhatItHeard(t *testing.T) {
	first := access.ProcessToken{PID: 80, Version: 800, Boot: rcBoot}
	second := access.ProcessToken{PID: 85, Version: 850, Boot: rcBoot}
	third := access.ProcessToken{PID: 87, Version: 870, Boot: rcBoot}
	conv1 := access.QualifiedSessionName(rcAgent, "conv-1")
	granted := func(t *testing.T, db *sql.DB) {
		insertKeptApproval(t, db, "01APPCARRY", ffVault, "grant", crNow)
		_, err := db.Exec(`INSERT INTO access_grants (id, project_slug, from_project, process_key, approval_id, decided_by, granted_at, expires_at,
			revoked_at) VALUES ('01GRANTCARRY', ?, ?, ?, '01APPCARRY', 'bearer-key', ?, ?, ?)`, ffVault, ffCoA, first.Key(),
			keptTS(crNow), keptTS(crNow.Add(time.Hour)), keptTS(crNow.Add(time.Minute)))
		require.NoError(t, err)
	}
	heard := func(holder Holder, err error) func(*testing.T, *sql.DB) {
		require.NoError(t, err)
		return func(t *testing.T, db *sql.DB) {
			_, err := db.Exec(`INSERT INTO held_labels (holder, entry, via, ref, session_id, created_at) VALUES (?, ?, 'conversation', '01CONVERSE', '', ?)`,
				holder.Key(), ffVault, keptTS(crNow))
			require.NoError(t, err)
		}
	}
	for name, holds := range map[string]func(*testing.T, *sql.DB){
		"a grant one of its processes was given, ended since": granted,
		"what one of its processes heard":                     heard(HolderOfProcess(first.Key())),
		"what it heard itself":                                heard(HolderOfConversation(crClient, conv1)),
	} {
		t.Run(name, func(t *testing.T) {
			db := ffDB(t)
			p := rcPolicy(t)
			ctx := context.Background()
			label := func(agent access.ProcessToken) []string {
				_, g := rcJudged(t, db, rcRequest(t, db, p, rcAgent, access.ProcessToken{PID: 99, Version: 990, Boot: rcBoot}, agent))
				return g.Label()
			}
			require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{first.Key()}, Client: crClient,
				Conversation: conv1, Started: first.Key()}, crNow))
			require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{first.Key()}, Projects: []string{ffCoA},
				Client: crClient, Conversation: conv1}, crNow))
			holds(t, db)
			require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{second.Key()}, Client: crClient,
				Conversation: conv1, Started: second.Key()}, crNow))
			require.Contains(t, label(second), ffVault, "the process it is resumed in holds it")
			require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{third.Key()}, Projects: []string{ffCoA},
				Client: crClient, Conversation: access.QualifiedSessionName(rcAgent, "conv-2")}, crNow))
			require.NotContains(t, label(third), ffVault, "another conversation does not")
		})
	}
}

// What a mark says of where a conversation and a process come from, and what
// an unknown one carries.
func TestMarkTree_AnUnknownConversationCarriesTheAccountsRecord(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	key := func(pid int32) string {
		return access.ProcessToken{PID: pid, Version: uint64(pid) * 10, Boot: rcBoot}.Key()
	}
	held := func(proc string) []string {
		var out []string
		require.NoError(t, eachRow(ctx, db, `SELECT DISTINCT project FROM tree_marks WHERE process = ? AND project <> '' ORDER BY project`, []any{proc},
			func(rows *sql.Rows) error {
				var slug string
				if err := rows.Scan(&slug); err != nil {
					return err
				}
				out = append(out, slug)
				return nil
			}))
		return out
	}
	origin := func(conversation string, pid int32) Origin {
		o, err := TreeOrigin(ctx, db, rcAgent, crClient, conversation, key(pid), access.ProcessToken{PID: pid, Version: uint64(pid) * 10}.AgentID())
		require.NoError(t, err)
		return o
	}
	require.Equal(t, Origin{}, origin("conv-1", 80))

	// A start with nothing to carry is on record, and labels nothing.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{key(80)}, Client: crClient, Conversation: "conv-1",
		Started: key(80)}, crNow))
	require.Empty(t, held(key(80)))
	require.Equal(t, Origin{Known: true, Started: true, Speaks: true}, origin("conv-1", 80))
	require.Equal(t, Origin{Started: true}, origin("conv-2", 80))
	require.Equal(t, Origin{Known: true}, origin("conv-1", 81))
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{key(80)}, Projects: []string{ffVault}, Client: crClient,
		Conversation: "conv-1"}, crNow))
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcBare, Processes: []string{key(70)}, Projects: []string{ffSafe}}, crNow))

	// Unknown: every project the account's own record names, no other's.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{key(90)}, Unknown: true}, crNow))
	require.Equal(t, []string{ffVault}, held(key(90)))
	require.Equal(t, Origin{}, origin("conv-3", 90), "no start named a conversation from it")

	// A conversation holds what every process that spoke as it holds, whatever
	// that process read under.
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{key(80)}, Projects: []string{ffCoA}}, crNow))
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{key(95)}, Client: crClient, Conversation: "conv-1"}, crNow))
	require.Equal(t, []string{ffCoA, ffVault}, held(key(95)))
}

// What an account's record names is every project of its marks, its sessions
// and what they heard, once each and no other account's.
func TestAccountRecordProjects(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	record := func(account string) []string {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		out, err := accountRecordProjectsTx(ctx, tx, account)
		require.NoError(t, err)
		return out
	}
	require.Empty(t, record(rcAgent))
	for i, project := range []string{ffVault, "", ffCoA, ffVault} { // "" is a start with nothing to carry
		require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{fmt.Sprintf("boot:%d:1", 100+i)},
			Projects: []string{project}, Client: crClient, Conversation: "conv-1", Started: fmt.Sprintf("boot:%d:1", 100+i)}, crNow))
	}
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcBare, Processes: []string{"boot:200:1"}, Projects: []string{ffCoB}}, crNow))
	require.Equal(t, []string{ffCoA, ffVault}, record(rcAgent))
	rcLink(t, db, rcAgent, "conv-1", ffSafe)
	rcLink(t, db, rcAgent, "conv-2", ffCoA)
	rcLink(t, db, rcAgent, "conv-3", "")
	rcLink(t, db, "", "conv-4", ffOpen)
	require.Equal(t, []string{ffCoA, ffSafe, ffVault}, record(rcAgent))
	_, err := db.Exec(`INSERT INTO held_labels (holder, entry, via, ref, session_id, created_at)
		SELECT 'session:' || id, 'family:example-other', 'conversation', '01CONVERSE', id, ? FROM sessions WHERE project_slug = ?`, keptTS(crNow), ffSafe)
	require.NoError(t, err)
	require.Equal(t, []string{ffCoA, ffSafe, ffVault, "family:example-other"}, record(rcAgent))
	require.Equal(t, []string{ffCoB}, record(rcBare))
}

// How each query over the marks finds them. A start waits for the account's
// record and every call for its own label, and the table has a row for every
// process that was ever answered: the record is walked by migration 081's
// indexes, a step a project, and the label reads its own processes and never
// those indexes, which hold the account's every mark.
func TestTreeMarksIndexes(t *testing.T) {
	db := ffDB(t)
	plan := func(query string, args ...any) (steps []string) {
		require.NoError(t, eachRow(context.Background(), db, "EXPLAIN QUERY PLAN "+query, args, func(rows *sql.Rows) error {
			var id, parent, unused int
			var step string
			if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
				return err
			}
			if strings.HasPrefix(step, "SEARCH ") || strings.HasPrefix(step, "SCAN ") {
				steps = append(steps, step)
			}
			return nil
		}))
		return steps
	}
	record := plan(accountRecordQuery, rcAgent)
	require.Contains(t, record, "SEARCH t USING COVERING INDEX idx_tree_marks_account_project (account=? AND project>?)")
	require.Contains(t, record, "SEARCH s USING COVERING INDEX idx_sessions_account_project (account=? AND project_slug>?)")

	label := plan(restrictedTreeQuery(1, 2), rcAgent, "1.1", rcAgent, "a:1:1", "b:1:1", rcAgent, "a:1:1", "b:1:1")
	require.Contains(t, label, "SEARCH m USING PRIMARY KEY (account=? AND process=?)")
	for _, step := range label {
		require.NotContains(t, step, "_account_project", "%q", label)
	}
}

// The marks are counted in one pass over the table as it lies, with nothing
// sorted or kept aside: a process's marks lie together.
func TestCountTreeMarks(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	count := func(wantMarks, wantProcesses int) {
		t.Helper()
		marks, processes, err := CountTreeMarks(ctx, db)
		require.NoError(t, err)
		require.Equal(t, [2]int{wantMarks, wantProcesses}, [2]int{marks, processes})
	}
	count(0, 0)
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcAgent, Processes: []string{"boot:1:1", "boot:2:1"}, Projects: []string{ffVault, ffCoA}}, crNow))
	require.NoError(t, MarkTree(ctx, db, TreeMark{Account: rcBare, Processes: []string{"boot:1:1"}, Projects: []string{ffVault}}, crNow))
	count(5, 3)
	require.NoError(t, eachRow(ctx, db, "EXPLAIN QUERY PLAN "+treeMarksCountQuery, nil, func(rows *sql.Rows) error {
		var id, parent, unused int
		var step string
		err := rows.Scan(&id, &parent, &unused, &step)
		require.NotContains(t, step, "TEMP B-TREE")
		return err
	}))
}

// The account's record is read by its projects, not by its rows: all of it
// takes less than counting them once. The plan alone does not show that a step
// starts where the last one ended.
func TestAccountRecordProjects_ReadsAStepAProject(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	_, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 30000)
		INSERT INTO tree_marks (account, process, project, client, conversation, created_at)
		SELECT ?, 'boot:' || i || ':1', 'example-project-' || (10 + i % 12), '', '', 'now' FROM n`, rcAgent)
	require.NoError(t, err)
	fastest := func(query string) (best time.Duration, rows int) {
		for i := range 15 {
			at, n := time.Now(), 0
			require.NoError(t, eachRow(ctx, db, query, []any{rcAgent}, func(*sql.Rows) error { n++; return nil }))
			if d := time.Since(at); i == 0 || d < best {
				best = d
			}
			rows = n
		}
		return best, rows
	}
	counted, _ := fastest(`SELECT COUNT(*) FROM tree_marks WHERE account = ? AND created_at = 'now'`)
	walked, projects := fastest(accountRecordQuery)
	require.Equal(t, 12, projects)
	require.Less(t, walked, counted)
}

// Of two processes that each take over an ended one's session, the first
// does.
func TestMoveSessionAgentProcess(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	rcLink(t, db, rcAgent, "conv-1", ffVault)
	var id string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT id FROM sessions WHERE project_slug = ?`, ffVault).Scan(&id))
	for _, c := range []struct {
		from, to string
		want     bool
	}{{"", "80.800", true}, {"", "81.810", false}, {"80.800", "81.810", true}, {"80.800", "82.820", false}} {
		moved, err := MoveSessionAgentProcess(ctx, db, id, c.from, c.to)
		require.NoError(t, err)
		require.Equal(t, c.want, moved, "%q to %q", c.from, c.to)
	}
	procs, err := SessionAgentProcesses(ctx, db, []string{id})
	require.NoError(t, err)
	require.Equal(t, "81.810", procs[id].AgentProcess)
	moved, err := MoveSessionAgentProcess(ctx, db, "01KX0000000000000000000Z99", "", "1.1")
	require.NoError(t, err)
	require.False(t, moved)
}

func TestFenced(t *testing.T) {
	db := ffDB(t)
	for project, want := range map[string]bool{ffVault: true, ffCoA: true, ffOpen: false, "": false, "example-nobody": false} {
		got, err := Fenced(context.Background(), db, project)
		require.NoError(t, err)
		require.Equal(t, want, got, project)
	}
}
