package retrieve

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Family fences at the retrieval surfaces (plan family-fences-board-warrants,
// FF4; FF1 section 6). The fixture is one confidential family, example-co,
// with two plain members (app and web), a confidential compartment (vault)
// and a sealed one (safe), plus an open project outside it (out), each
// mapped to a working directory.
const (
	rfApp   = "example-co-app"
	rfWeb   = "example-co-web"
	rfVault = "example-co-vault"
	rfSafe  = "example-co-safe"
	rfOut   = "example-out"
	rfCo    = "example-co"
)

var rfDirs = map[string]string{rfApp: "/w/app", rfWeb: "/w/web", rfVault: "/w/vault", rfSafe: "/w/safe", rfOut: "/w/out"}

func rfFamily(t *testing.T) *sql.DB {
	t.Helper()
	db := setupDB(t)
	ctx := context.Background()
	m := map[string]string{}
	for p, d := range rfDirs {
		m[d] = p
	}
	rfMap(t, db, m)
	_, err := store.EnsureProject(ctx, db, rfOut, rfOut)
	require.NoError(t, err)
	storetest.FenceFamily(t, db, rfCo, core.IsolationConfidential, map[string]core.Isolation{
		rfApp: core.IsolationOpen, rfWeb: core.IsolationOpen, rfVault: core.IsolationConfidential, rfSafe: core.IsolationSealed,
	})
	return db
}

// rfMap maps working directories to projects (the daemon's repo map).
func rfMap(t *testing.T, db *sql.DB, m map[string]string) {
	t.Helper()
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, store.SetSetting(context.Background(), db, store.SettingRepoProjectMap, string(raw)))
}

// TestFamilyFence_BriefingSharesPlainFindingsWithholdsCompartments is row 4:
// inside a fenced family the sibling sections are pull-only. A plain member's
// briefing carries its plain siblings' findings and never a compartment's; a
// confidential compartment's carries its plain siblings' findings, a sealed
// one's none; an outsider's carries nothing of the family. Sibling memories
// stay opt-in, under the same rule.
func TestFamilyFence_BriefingSharesPlainFindingsWithholdsCompartments(t *testing.T) {
	db := rfFamily(t)
	ctx := context.Background()
	finding := map[string]string{rfApp: "APP-SHIPPED-RELEASE", rfWeb: "WEB-SHIPPED-RELEASE",
		rfVault: "VAULT-ROTATED-KEYS", rfSafe: "SAFE-SEALED-LEDGER", rfOut: "OUT-UNRELATED-WORK"}
	i := 0
	for p, f := range finding {
		i++
		insFinding(t, db, "01F"+string(rune('A'+i)), "cc/"+p, p, f)
		insMem(t, db, "01M"+string(rune('A'+i)), "gotcha", p+"-thing", "the memory of "+p, p)
	}
	brief := func(svc *Service, p string) string {
		b, _, err := svc.Briefing(ctx, BriefingInput{CWD: rfDirs[p], Source: "startup"})
		require.NoError(t, err)
		return b
	}
	svc := New(db, nil, budgets(), nil)
	want := map[string][]string{
		rfApp:   {finding[rfWeb]},
		rfWeb:   {finding[rfApp]},
		rfVault: {finding[rfApp], finding[rfWeb]},
		rfSafe:  nil,
		rfOut:   nil,
	}
	for p, shared := range want {
		b := brief(svc, p)
		for _, f := range shared {
			require.Contains(t, b, f, "%s's briefing takes its plain siblings' findings", p)
		}
		for q, f := range finding {
			if q == p || (q != rfOut && containsString(shared, f)) {
				continue
			}
			require.NotContains(t, b, f, "%s's briefing must not carry %s's findings", p, q)
		}
		for _, mem := range []string{rfApp, rfWeb, rfVault, rfSafe} {
			if mem != p {
				require.NotContains(t, b, mem+"-thing", "sibling memories stay opt-in: %s in %s", mem, p)
			}
		}
	}
	require.Contains(t, brief(svc, rfApp), "Isolation: confidential family "+rfCo+" -- writes outside the family are disabled\n")
	require.Contains(t, brief(svc, rfVault), "Isolation: confidential compartment of family "+rfCo+" --")
	require.Contains(t, brief(svc, rfSafe), "Isolation: sealed compartment of family "+rfCo+" --")

	// Opted in, sibling memories follow the findings: a plain sibling's
	// cross, a compartment's never.
	opt := New(db, nil, budgets(), nil)
	opt.SetBriefingConfig(briefingWith(func(b *config.Briefing) { b.IncludeSiblingMemories = true }))
	b := brief(opt, rfApp)
	require.Contains(t, b, rfWeb+"-thing")
	require.NotContains(t, b, rfVault+"-thing")
	require.NotContains(t, b, rfSafe+"-thing")
	b = brief(opt, rfVault)
	require.Contains(t, b, rfApp+"-thing")
	require.NotContains(t, b, rfSafe+"-thing")
	b = brief(opt, rfSafe)
	require.NotContains(t, b, rfApp+"-thing")
	require.NotContains(t, b, rfVault+"-thing")
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestFamilyFence_PromptRecallAndToolRulesScope is row 5: prompt recall, the
// subagent briefing's RELEVANT matcher and tool-time rules read the
// briefing's own scope -- the project, the global scope unless it reads none,
// and nothing of a sibling. A compartment's memory never matches a plain
// member's prompt, nor its rule a plain member's tool call, and the default
// scope inside the family stays the project's own (owner answer F9).
func TestFamilyFence_PromptRecallAndToolRulesScope(t *testing.T) {
	db := rfFamily(t)
	ctx := context.Background()
	f := &toolRulesFixture{db: db, bodies: fakeBodies{}}
	f.svc = New(db, nil, budgets(), slog.New(slog.DiscardHandler))
	f.svc.SetBodyReader(f.bodies)
	f.rule(t, "01VLTR", "gotcha", "vault-rotation-ceremony", "the vault rotation ceremony needs two keys", rfVault,
		bashTrigger(`git push`, ""))
	f.rule(t, "01WEBR", "gotcha", "web-rotation-ceremony", "the web rotation ceremony needs two keys", rfWeb,
		bashTrigger(`git push`, ""))
	f.rule(t, "01APPR", "gotcha", "app-rotation-ceremony", "the app rotation ceremony needs two keys", rfApp,
		bashTrigger(`git push`, ""))
	// Filler, so the matcher's term weights have a corpus to weigh against.
	for _, p := range []string{rfApp, rfWeb, rfVault, ""} {
		for i, d := range []string{"an unrelated local topic", "another unrelated local topic", "a third unrelated local topic"} {
			insMem(t, db, "01FILL"+p+string(rune('A'+i)), "reference", p+"-filler-"+string(rune('a'+i)), d, p)
		}
	}
	const prompt = "how does the rotation ceremony with two keys work"

	text, ids, err := f.svc.PromptRecall(ctx, "", rfDirs[rfApp], prompt)
	require.NoError(t, err)
	require.Contains(t, ids, "01APPR", "the positive control: app's own memory matches")
	require.NotContains(t, ids, "01VLTR", "a compartment's memory never matches a plain member's prompt")
	require.NotContains(t, ids, "01WEBR", "the default scope stays the project's own")
	require.NotContains(t, text, "vault-rotation-ceremony")

	_, ids, err = f.svc.PromptRecall(ctx, "", rfDirs[rfVault], prompt)
	require.NoError(t, err)
	require.Equal(t, []string{"01VLTR"}, ids, "a compartment matches its own memories")

	names := func(a ToolRulesAnswer) []string {
		var out []string
		for _, h := range a.Hits {
			out = append(out, h.Name)
		}
		return out
	}
	got, err := f.svc.ToolRules(ctx, "", rfDirs[rfApp], bashPush)
	require.NoError(t, err)
	require.Equal(t, []string{"app-rotation-ceremony"}, names(got), "only app's own rule fires in app")
	got, err = f.svc.ToolRules(ctx, "", rfDirs[rfWeb], bashPush)
	require.NoError(t, err)
	require.Equal(t, []string{"web-rotation-ceremony"}, names(got))
	got, err = f.svc.ProjectToolRules(ctx, rfApp, nil, bashPush)
	require.NoError(t, err)
	require.NotContains(t, names(got), "vault-rotation-ceremony")

	// The subagent surface: its RELEVANT matcher reads the same scope.
	insMem(t, db, "01CNST", "constraint", "app-constraint", "keep the build green", rfApp)
	b, ids, err := f.svc.Briefing(ctx, BriefingInput{CWD: rfDirs[rfApp], AgentType: "general-purpose", Prompt: prompt})
	require.NoError(t, err)
	require.Contains(t, b, "Isolation: confidential family "+rfCo)
	require.NotContains(t, ids, "01VLTR")
	require.NotContains(t, b, "vault-rotation-ceremony")
}

// TestFamilyFence_RepoLockLinesFenced is row 16: a lock line names its
// holder only where the reader may read the holder's project
// (store.CanRead). A plain sibling's holder is named to a plain member; a
// compartment's holder is counted, never named.
func TestFamilyFence_RepoLockLinesFenced(t *testing.T) {
	db := rfFamily(t)
	ctx := context.Background()
	rfMap(t, db, map[string]string{rlMain.CWD: rfApp})
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{RepoLocks: true}))
	insMem(t, db, "01RLC", "constraint", "app-rule", "keep the build green", rfApp)
	svc := New(db, nil, budgets(), nil)

	l := rlDeclare(t, db, "main", core.RepoLockActive, rfApp)
	sibling := rlSession(t, db, "cc/web-peer", rfWeb, "", rlWorktree, time.Now())
	rlAcquire(t, db, l, sibling, time.Now(), time.Hour)
	lines := rlLines(rlBrief(t, ctx, svc, rlMain, rlInput(rlMain)))
	require.Len(t, lines, 2)
	require.True(t, strings.HasPrefix(lines[0], "LOCK app main: held by cc/web-peer"), lines[0])

	_, err := store.ReleaseRepoLock(ctx, db, l.ID, sibling, time.Now())
	require.NoError(t, err)
	hidden := rlSession(t, db, "cc/vault-peer", rfVault, "", rlWorktree, time.Now())
	rlAcquire(t, db, l, hidden, time.Now(), time.Hour)
	b := rlBrief(t, ctx, svc, rlMain, rlInput(rlMain))
	lines = rlLines(b)
	require.True(t, strings.HasPrefix(lines[0], "LOCK app main: held by another session for "), lines[0])
	require.NotContains(t, b, "cc/vault-peer", "a compartment's session is never named to its sibling")
}

// The briefing half of row 10: a plan's lines in a briefing are counts, and a
// compartment's plans appear in no sibling's briefing at all -- not their
// slugs, step titles or ids, nor their narrative notes. A plain member's step
// that waits on a compartment's step still counts true.
func TestFamilyFence_PlanCompositionBriefingLinesAreCountsOnly(t *testing.T) {
	db := rfFamily(t)
	ctx := context.Background()
	now := time.Now().UTC()
	newTask := func(project, plan, title string, deps ...string) string {
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, store.CreateTask(ctx, db, core.Task{ID: id, ProjectSlug: project, PlanSlug: plan, Title: title,
			Status: core.TaskOpen, DependsOn: deps, CreatedAt: now, UpdatedAt: now}))
		now = now.Add(time.Second)
		return id
	}
	const secret = "re-key the vault hardware module"
	vaultStep := newTask(rfVault, "example-launch", secret)
	newTask(rfVault, "example-vault-only", "the vault's own plan")
	newTask(rfApp, "example-launch", "launch waits on the vault", vaultStep)
	newTask(rfApp, "example-launch", "launch step two")

	b, _, err := New(db, nil, budgets(), nil).Briefing(ctx, BriefingInput{CWD: rfDirs[rfApp], Source: "startup"})
	require.NoError(t, err)
	require.Contains(t, b, "- example-launch -- 0/2 done, 1 claimable, 0 in flight")
	require.NotContains(t, b, "example-vault-only")
	require.NotContains(t, b, secret)
	require.NotContains(t, b, vaultStep)
}
