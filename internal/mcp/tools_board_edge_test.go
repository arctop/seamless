package mcp_test

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// The board's edge policy (plan family-fences-board-warrants, MB3): one test
// per edge of MB1's table (E1-E23, the owner's rows E10 and E11 dropped at
// G1), each with what passes and what is refused, through the real tools.

// The fixture's projects. example-co is a confidential family with two plain
// members, two confidential compartments and a sealed one; example-lab a
// second confidential family; example-tracker an open project the co family
// has a standing flow of kind board into, and example-backlog one it has a
// task-only flow into; the rest stand alone.
const (
	beOpen    = "example-open"
	beOpen2   = "example-open2"
	beConf    = "example-conf"
	beSeal    = "example-seal"
	beApp     = "example-co-app"
	beWeb     = "example-co-web"
	beVault   = "example-co-vault"
	beDesk    = "example-co-desk"
	beSafe    = "example-co-safe"
	beLabA    = "example-lab-a"
	beLabB    = "example-lab-b"
	beTracker = "example-tracker"
	beBacklog = "example-backlog"
)

// beSessions are the fixture's agents: each session's name and its project.
// Two sessions share each project a same-project edge needs.
var beSessions = map[string]string{
	"cc/open": beOpen, "cc/open-b": beOpen, "cc/open2": beOpen2, "cc/global": "",
	"cc/conf": beConf, "cc/conf-b": beConf, "cc/seal": beSeal, "cc/seal-b": beSeal,
	"cc/app": beApp, "cc/web": beWeb, "cc/vault": beVault, "cc/vault-b": beVault, "cc/desk": beDesk,
	"cc/safe": beSafe, "cc/safe-b": beSafe, "cc/lab-a": beLabA, "cc/lab-b": beLabB,
	"cc/tracker": beTracker, "cc/backlog": beBacklog,
}

type beFix struct {
	t       *testing.T
	url     string
	db      *sql.DB
	ids     map[string]string
	procs   map[string]string
	clients map[string]*mcpclient.Client
}

// beFixture builds the projects, the two fenced families and their flows
// through the real preview-and-apply path, and one agent per beSessions
// entry. tune adjusts the server's config (nil for none).
func beFixture(t *testing.T, tune func(*mcpserver.Config)) *beFix {
	t.Helper()
	ctx := context.Background()
	url, db := newServerCfg(t, tune)
	for slug, state := range map[string]core.Isolation{
		beOpen: core.IsolationOpen, beOpen2: core.IsolationOpen, beConf: core.IsolationConfidential,
		beSeal: core.IsolationSealed, beApp: core.IsolationOpen, beWeb: core.IsolationOpen,
		beVault: core.IsolationConfidential, beDesk: core.IsolationConfidential, beSafe: core.IsolationSealed,
		beLabA: core.IsolationOpen, beLabB: core.IsolationOpen, beTracker: core.IsolationOpen, beBacklog: core.IsolationOpen,
	} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if state != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, state))
		}
	}
	familyApply(t, ctx, db, store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co",
		Level: core.IsolationConfidential, Members: []string{beApp, beWeb, beVault, beDesk, beSafe}})
	familyApply(t, ctx, db, store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-lab",
		Level: core.IsolationConfidential, Members: []string{beLabA, beLabB}})
	familyApply(t, ctx, db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: "example-co",
		Project: beTracker, Kinds: []string{access.FlowKindBoard, access.FlowKindTask}})
	familyApply(t, ctx, db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: "example-co",
		Project: beBacklog, Kinds: []string{access.FlowKindTask, access.FlowKindNote}})

	f := &beFix{t: t, url: url, db: db, ids: map[string]string{}, procs: map[string]string{},
		clients: map[string]*mcpclient.Client{}}
	for i, name := range slices.Sorted(maps.Keys(beSessions)) {
		proc := strconv.Itoa(1000+i) + ".1"
		f.procs[name] = proc
		f.ids[name] = seedAgentAmbient(t, ctx, db, name, beSessions[name], "/work/"+name, proc)
	}
	return f
}

// as is the agent name's connection, dialed once.
func (f *beFix) as(name string) *mcpclient.Client {
	f.t.Helper()
	if cli, ok := f.clients[name]; ok {
		return cli
	}
	proc, ok := f.procs[name]
	require.True(f.t, ok, "no agent %s", name)
	cli := dialAgent(f.t, context.Background(), f.url, proc)
	f.clients[name] = cli
	return cli
}

// holds makes name's conversation hold project: a second session of the same
// conversation worked there, as an agent that bound to it would leave.
func (f *beFix) holds(name, project string) {
	f.t.Helper()
	id, err := core.NewID()
	require.NoError(f.t, err)
	now := time.Now().UTC().Add(-30 * time.Second)
	require.NoError(f.t, store.CreateSession(context.Background(), f.db, core.Session{
		ID: id, Name: name + "-in-" + project, ProjectSlug: project, Status: core.SessionCompleted,
		ExternalSessionID: name + "-full", ExternalClient: "claude-code", CreatedAt: now, UpdatedAt: now,
	}))
}

// beTypes are the three message types, and beArgs one valid post of each.
var beTypes = []string{"text", "control", "status"}

func beArgs(to, typ string) map[string]any {
	switch typ {
	case "control":
		return map[string]any{"to": to, "type": "control", "fields": map[string]any{"verb": "pause", "reason": "budget"}}
	case "status":
		return map[string]any{"to": to, "type": "status", "fields": map[string]any{"state": "working", "reason": "none"}}
	}
	return map[string]any{"to": to, "text": "the build is green"}
}

// edge requires that from may send to exactly the types in pass, and that
// every other type is refused in the words of its reason: a fence when
// nothing passes, a type otherwise. Nothing refused is written.
func (f *beFix) edge(from, to string, pass ...string) {
	f.t.Helper()
	for _, typ := range beTypes {
		before := bdCount(f.t, f.db, `SELECT COUNT(*) FROM board_messages`)
		text, refused := bdCall(f.t, f.as(from), "board_post", beArgs(to, typ))
		if slices.Contains(pass, typ) {
			require.False(f.t, refused, "%s -> %s: %s must pass: %s", from, to, typ, text)
			continue
		}
		require.True(f.t, refused, "%s -> %s: %s must be refused: %s", from, to, typ, text)
		require.Equal(f.t, before, bdCount(f.t, f.db, `SELECT COUNT(*) FROM board_messages`), "a refusal writes nothing")
		if len(pass) == 0 {
			require.Contains(f.t, text, "no message can go from this session to "+to+": the two work on opposite sides of a fence")
		} else {
			require.Contains(f.t, text, to+" takes only typed ")
		}
		require.NotContains(f.t, strings.ReplaceAll(text, to, ""), "open", "a refusal never calls a side open")
		for _, p := range []string{beVault, beDesk, beSafe, beConf, beSeal, "example-co", "example-lab"} {
			require.NotContains(f.t, text, p, "a refusal names no project")
		}
	}
}

// position is the sender position the newest message from name recorded.
func (f *beFix) position(name string) string {
	f.t.Helper()
	var pos string
	require.NoError(f.t, f.db.QueryRow(`SELECT sender_position FROM board_messages WHERE sender_session = ?
		ORDER BY seq DESC LIMIT 1`, f.ids[name]).Scan(&pos))
	return pos
}

// E1: open to open, free -- within one open project, between two, and the
// global scope among them.
func TestBoardEdge_OpenToOpenFree(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/open", "cc/open-b", beTypes...)
	f.edge("cc/open", "cc/open2", beTypes...)
	f.edge("cc/open2", "cc/global", beTypes...)
	f.edge("cc/global", "cc/open", beTypes...)
	require.Equal(t, "open", f.position("cc/global"))
}

// E2: plain to plain in one fenced family, free.
func TestBoardEdge_PlainToPlainSameFamilyFree(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/app", "cc/web", beTypes...)
	f.edge("cc/web", "cc/app", beTypes...)
	require.Equal(t, "plain:example-co", f.position("cc/web"))
}

// E3: within one compartment, free -- a sealed one too.
func TestBoardEdge_SameCompartmentFree(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/vault", "cc/vault-b", beTypes...)
	f.edge("cc/safe", "cc/safe-b", beTypes...)
	require.Equal(t, "compartment:"+beSafe, f.position("cc/safe"))
}

// E4: within one standalone fenced project, free.
func TestBoardEdge_SameStandaloneFree(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/conf", "cc/conf-b", beTypes...)
	f.edge("cc/seal-b", "cc/seal", beTypes...)
	require.Equal(t, "standalone:"+beSeal, f.position("cc/seal-b"))
}

// E5: a plain member into a compartment of its family, control only: the
// matrix would let it write there, and the board still keeps text out.
func TestBoardEdge_PlainToCompartmentControlOnly(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/app", "cc/vault", "control")
	got := bdRefused(t, f.as("cc/app"), "board_post", beArgs("cc/vault", "text"))
	require.Equal(t, "board_post: cc/vault takes only typed control messages from this session (type=control; "+
		"control/1: pause, resume, wrap_up, reread_task, warrant_expiring, pool_switch). Send one of those; to say more, "+
		"put it in a task it can read and send reread_task naming that task", got)
}

// E6: a compartment out to a plain member of its family, status only.
func TestBoardEdge_CompartmentToPlainStatusOnly(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/vault", "cc/app", "status")
	got := bdRefused(t, f.as("cc/vault"), "board_post", beArgs("cc/web", "control"))
	require.Equal(t, "board_post: cc/web takes only typed status messages from this session (type=status; status/1: "+
		"state, reason, task, ids, needs_owner). Send one of those, naming the tasks and notes it concerns in ids", got)
}

// E7: a plain member into a sealed compartment, control only.
func TestBoardEdge_PlainToSealedCompartmentControlOnly(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/web", "cc/safe", "control")
}

// E8: a sealed compartment out to a plain member, status only.
func TestBoardEdge_SealedCompartmentToPlainStatusOnly(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/safe", "cc/web", "status")
}

// E9: one compartment to another of the same family, nothing -- either way,
// sealed or not.
func TestBoardEdge_CompartmentToCompartmentRefused(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/vault", "cc/desk")
	f.edge("cc/desk", "cc/vault")
	f.edge("cc/safe", "cc/vault")
	f.edge("cc/vault", "cc/safe")
}

// E12: from outside into a fenced family, nothing: the matrix lets an open
// project write into a confidential family, and the board does not.
func TestBoardEdge_OutsiderIntoFamilyRefused(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/open", "cc/app")
	f.edge("cc/global", "cc/web")
}

// E13: from a fenced family out, nothing.
func TestBoardEdge_FamilyToOutsiderRefused(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/app", "cc/open")
	f.edge("cc/web", "cc/global")
}

// E14: an open standing flow of kind board opens the edge between the
// family's plain members and the flow's destination, both ways. A flow that
// names other kinds opens nothing, and a family's flow carries no
// compartment's messages.
func TestBoardEdge_StandingBoardFlowOpensEdge(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/app", "cc/tracker", beTypes...)
	f.edge("cc/tracker", "cc/web", beTypes...)
	f.edge("cc/app", "cc/backlog")
	f.edge("cc/backlog", "cc/app")
	f.edge("cc/vault", "cc/tracker")
	f.edge("cc/tracker", "cc/vault")
}

// E15: outside and a compartment, nothing either way.
func TestBoardEdge_OutsiderCompartmentRefused(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/open", "cc/vault")
	f.edge("cc/vault", "cc/open")
	f.edge("cc/safe", "cc/open2")
	f.edge("cc/tracker", "cc/safe")
}

// E16: two fenced families, nothing -- until a standing flow of kind board
// joins them, which lets free text go where the recipient's home is cleared
// for everything the sender holds, and typed messages back where it is not.
func TestBoardEdge_AcrossFamiliesRefused(t *testing.T) {
	f := beFixture(t, nil)
	f.edge("cc/app", "cc/lab-a")
	f.edge("cc/lab-b", "cc/web")
	familyApply(t, context.Background(), f.db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: "example-co",
		Project: beLabB, Kinds: []string{access.FlowKindBoard}})
	f.edge("cc/app", "cc/lab-b", beTypes...)
	f.edge("cc/lab-b", "cc/app", "control", "status")
	got := bdRefused(t, f.as("cc/lab-b"), "board_post", beArgs("cc/web", "text"))
	require.Contains(t, got, "cc/web takes only typed messages from this session (type=control or type=status): this "+
		"conversation holds content that may not be written where it goes, so text from it stays here")
	f.edge("cc/app", "cc/lab-a") // the flow names lab-b alone
}

// E17: a standalone fenced project reaches nothing but itself.
func TestBoardEdge_StandaloneOnlyWithin(t *testing.T) {
	f := beFixture(t, nil)
	for _, pair := range [][2]string{
		{"cc/conf", "cc/open"}, {"cc/open", "cc/conf"}, {"cc/conf", "cc/seal"}, {"cc/seal", "cc/conf"},
		{"cc/conf", "cc/app"}, {"cc/app", "cc/seal"}, {"cc/seal", "cc/global"}, {"cc/global", "cc/conf"},
	} {
		f.edge(pair[0], pair[1])
	}
}

// E18: a sender whose conversation holds content the recipient's home is not
// cleared for sends no text there, and falls back to the typed messages its
// home's edges allow (MB1 had a mixed label reach only the owner; with no
// owner edges it keeps those). A plain member that holds a compartment's
// content still writes into its own home (the clearance rule's native home
// flow), so it is recorded at its home's position; an open project's session
// that holds a fenced project's content is cleared nowhere open, and is
// recorded as mixed.
func TestBoardEdge_MixedLabelNoFreeText(t *testing.T) {
	f := beFixture(t, nil)
	f.holds("cc/app", beVault)
	f.edge("cc/app", "cc/web", "control", "status")
	require.Equal(t, "plain:example-co", f.position("cc/app"))
	f.edge("cc/app", "cc/vault", "control")
	f.edge("cc/app", "cc/desk", "control")
	got := bdRefused(t, f.as("cc/app"), "board_post", beArgs("cc/web", "text"))
	require.Contains(t, got, "cc/web takes only typed messages from this session (type=control or type=status): this "+
		"conversation holds content that may not be written where it goes, so text from it stays here")

	f.holds("cc/open", beConf)
	f.edge("cc/open", "cc/open2", "control", "status")
	require.Equal(t, "mixed", f.position("cc/open"))
	f.edge("cc/open", "cc/open-b", "control", "status")
	f.edge("cc/open", "cc/conf")
	f.edge("cc/open2", "cc/open", beTypes...) // the recipient's holdings are its own affair
}

// E19: across accounts, the positions decide and the account never does: a
// restricted account's session and the owner's agents meet in a shared
// channel exactly as two sessions of one account would, and an agent in the
// owner's account is held to its home's fence like any other (no owner
// edge).
func TestBoardEdge_AcrossAccountsFollowsPosition(t *testing.T) {
	r := newWkRig(t)
	ctx := context.Background()
	require.NoError(t, store.SetFeaturesConfig(ctx, r.db, config.Features{Research: true, MessageBoard: true}))
	now := time.Now().UTC()
	r.ambient("cc/acct-agent", wkOpen, wkAcct, wkAcctProc, core.SessionActive, now)
	r.ambient("cc/owner-other", wkOther, "", wkOwnerProc, core.SessionActive, now)
	r.ambient("cc/owner-conf", wkConf, "", wkPeerProc, core.SessionActive, now)
	acct, owner, ownerConf := r.acct(wkAcctProc), r.owner(wkOwnerProc), r.owner(wkPeerProc)

	r.ok(acct, "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	r.ok(owner, "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	r.ok(acct, "board_post", map[string]any{"to": "channel:mission-42", "text": "from the account"})
	r.ok(owner, "board_post", map[string]any{"to": "channel:mission-42", "text": "from the owner's agent"})
	require.Len(t, bdMessages(t, r.ok(acct, "board_read", map[string]any{})), 1)

	// The owner's account is no way across a fence.
	list := r.ok(ownerConf, "board_channel", map[string]any{"action": "list"})
	chans, _ := list["channels"].([]any)
	require.Len(t, chans, 1)
	row, _ := chans[0].(map[string]any)
	require.Equal(t, false, row["may_join"])
	require.Contains(t, r.refused(ownerConf, "board_channel", map[string]any{"action": "join", "name": "mission-42"}),
		"this session may not join channel mission-42: it works on the other side of a fence from the channel's project")
	require.Contains(t, r.refused(ownerConf, "board_post", map[string]any{"to": "cc/owner-other", "text": "x"}),
		"no message can go from this session to cc/owner-other: the two work on opposite sides of a fence")
}

// E20: a session in a project locked to the sender (peer_auth, no lease) is
// answered exactly as a session that does not exist.
func TestBoardEdge_LockedRecipientIsNotFound(t *testing.T) {
	r := newWkRig(t)
	ctx := context.Background()
	require.NoError(t, store.SetFeaturesConfig(ctx, r.db, config.Features{Research: true, MessageBoard: true}))
	now := time.Now().UTC()
	r.ambient("cc/owner-agent", wkOpen, "", wkOwnerProc, core.SessionActive, now)
	locked := r.ambient("cc/locked-agent", wkLocked, "", wkPeerProc, core.SessionActive, now)
	owner := r.owner(wkOwnerProc)

	missing := r.refused(owner, "board_post", map[string]any{"to": "cc/nobody-here", "text": "x"})
	for _, ref := range []string{"cc/locked-agent", locked.ID} {
		got := r.refused(owner, "board_post", map[string]any{"to": ref, "text": "x"})
		require.Equal(t, strings.ReplaceAll(missing, "cc/nobody-here", ref), got)
	}
	require.Zero(t, r.count(`SELECT COUNT(*) FROM board_messages`))
}

// E21: a channel post may be what every edge from its sender lets through --
// into the channel's home and to every live member -- and each member's list
// row says what that is.
func TestBoardChannel_EffectiveTypeIsMeetOfEdges(t *testing.T) {
	f := beFixture(t, nil)
	ctx := context.Background()
	callJSON(t, ctx, f.as("cc/app"), "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	callJSON(t, ctx, f.as("cc/web"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	mayPost := func(name string) string {
		t.Helper()
		list := callJSON(t, ctx, f.as(name), "board_channel", map[string]any{"action": "list"})
		chans, _ := list["channels"].([]any)
		require.Len(t, chans, 1)
		row, _ := chans[0].(map[string]any)
		require.Equal(t, true, row["member"])
		got, _ := row["you_may_post"].(string)
		return got
	}
	require.Equal(t, "free", mayPost("cc/app"))

	// A compartment's session may join a channel homed on the plain side.
	callJSON(t, ctx, f.as("cc/vault"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	require.Equal(t, "control", mayPost("cc/app"), "free to web, control to vault")
	require.Equal(t, "control", mayPost("cc/web"))
	require.Equal(t, "status", mayPost("cc/vault"), "status out to the home and to both plain members")
	out := callJSON(t, ctx, f.as("cc/app"), "board_post", beArgs("channel:mission-42", "control"))
	require.EqualValues(t, 2, out["recipients"])
	callJSON(t, ctx, f.as("cc/vault"), "board_post", beArgs("channel:mission-42", "status"))
	require.Contains(t, bdRefused(t, f.as("cc/vault"), "board_post", beArgs("channel:mission-42", "text")),
		"channel:mission-42 takes only typed status messages from this session, because a post reaches every member or none")

	// A second compartment: the meet of status and nothing is nothing.
	callJSON(t, ctx, f.as("cc/desk"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	require.Equal(t, "none", mayPost("cc/vault"))
	require.Equal(t, "control", mayPost("cc/app"))
	got := bdRefused(t, f.as("cc/vault"), "board_post", beArgs("channel:mission-42", "status"))
	require.Equal(t, "board_post: no message can go from this session to channel:mission-42: it would reach a member "+
		"across a fence from this session, and a post reaches every member or none (board_channel action=list shows "+
		"what you may post where)", got)

	// A member whose session ended no longer narrows the meet.
	_, err := f.db.ExecContext(ctx, `UPDATE sessions SET status = 'completed' WHERE id = ?`, f.ids["cc/desk"])
	require.NoError(t, err)
	require.Equal(t, "status", mayPost("cc/vault"))
}

// E21 (M4): a post some member's edge refuses is refused whole: nothing is
// written, no member is handed it -- not even those whose edges would take it
// -- and the refusal names no member and no project.
func TestBoardChannel_RefusedWholeNeverPartial(t *testing.T) {
	f := beFixture(t, nil)
	ctx := context.Background()
	callJSON(t, ctx, f.as("cc/app"), "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	callJSON(t, ctx, f.as("cc/web"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	callJSON(t, ctx, f.as("cc/vault"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})

	got := bdRefused(t, f.as("cc/app"), "board_post", map[string]any{"to": "channel:mission-42", "text": "for web only"})
	require.Contains(t, got, "channel:mission-42 takes only typed control messages from this session, because a post "+
		"reaches every member or none")
	for _, leak := range []string{"vault", "cc/web", beApp, "example-co"} {
		require.NotContains(t, got, leak)
	}
	require.Zero(t, bdCount(t, f.db, `SELECT COUNT(*) FROM board_messages`))
	require.Empty(t, bdMessages(t, callJSON(t, ctx, f.as("cc/web"), "board_read", map[string]any{})), "web is handed nothing")

	callJSON(t, ctx, f.as("cc/vault"), "board_channel", map[string]any{"action": "leave", "name": "mission-42"})
	callJSON(t, ctx, f.as("cc/app"), "board_post", map[string]any{"to": "channel:mission-42", "text": "for web only"})
	require.Equal(t, []string{"for web only"}, bdTexts(bdMessages(t, callJSON(t, ctx, f.as("cc/web"), "board_read", map[string]any{}))))
}

// A channel's record is shown to a member that joined later only as far as
// its own edges allow: a compartment's session that joins a channel homed on
// the plain side never reads the text posted there before it came, by
// history or by id, while the members that were there read it all.
func TestBoardRead_ChannelRecordShownAsFarAsTheReadersEdges(t *testing.T) {
	f := beFixture(t, nil)
	ctx := context.Background()
	callJSON(t, ctx, f.as("cc/app"), "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	callJSON(t, ctx, f.as("cc/web"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	text := callJSON(t, ctx, f.as("cc/app"), "board_post", map[string]any{"to": "channel:mission-42", "text": "plain words"})
	callJSON(t, ctx, f.as("cc/app"), "board_post", beArgs("channel:mission-42", "control"))

	callJSON(t, ctx, f.as("cc/vault"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	hist := bdMessages(t, callJSON(t, ctx, f.as("cc/vault"), "board_read", map[string]any{"channel": "mission-42"}))
	require.Len(t, hist, 1)
	require.Equal(t, "control", hist[0]["type"])
	require.Equal(t, "control/1", hist[0]["schema"])
	textID, _ := text["id"].(string)
	got := bdRefused(t, f.as("cc/vault"), "board_read", map[string]any{"id": textID})
	require.Equal(t, `board_read: no message "`+textID+`" you sent or received`, got)
	require.Contains(t, bdRefused(t, f.as("cc/vault"), "board_post", map[string]any{"to": "channel:mission-42",
		"type": "status", "fields": map[string]any{"state": "ack", "reason": "none"}, "reply_to": textID}), "reply_to: no message")

	webHist := bdMessages(t, callJSON(t, ctx, f.as("cc/web"), "board_read", map[string]any{"channel": "mission-42"}))
	require.Len(t, webHist, 2, "the members that were there read the whole record")
	require.Equal(t, "plain words", webHist[0]["text"])
}

// E22: a reply reaches the session of another account whose message it
// answers -- with to omitted, the one way besides a shared channel -- and the
// edge back is judged afresh, as of now, never inherited from the message it
// answers.
func TestBoardAddress_ReplyAcrossAccountsJudgedAfresh(t *testing.T) {
	r := newWkRig(t)
	ctx := context.Background()
	require.NoError(t, store.SetFeaturesConfig(ctx, r.db, config.Features{Research: true, MessageBoard: true}))
	now := time.Now().UTC()
	accts := r.ambient("cc/acct-agent", wkOpen, wkAcct, wkAcctProc, core.SessionActive, now)
	owners := r.ambient("cc/owner-agent", wkOther, "", wkOwnerProc, core.SessionActive, now)
	acct, owner := r.acct(wkAcctProc), r.owner(wkOwnerProc)

	r.ok(owner, "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	r.ok(acct, "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	posted := r.ok(acct, "board_post", map[string]any{"to": "channel:mission-42", "text": "who reviews this?"})
	got := bdMessages(t, r.ok(owner, "board_read", map[string]any{}))
	require.Len(t, got, 1)
	require.Equal(t, "a session in account "+wkAcct, got[0]["from"])

	reply := r.ok(owner, "board_post", map[string]any{"reply_to": posted["id"], "text": "I do"})
	require.Equal(t, "session", reply["to_kind"])
	require.Equal(t, "a session in account "+wkAcct, reply["to"], "named as the sender may see it")
	var toSession string
	require.NoError(t, r.db.QueryRow(`SELECT to_session FROM board_messages WHERE id = ?`, reply["id"]).Scan(&toSession))
	require.Equal(t, accts.ID, toSession)
	back := bdMessages(t, r.ok(acct, "board_read", map[string]any{}))
	require.Len(t, back, 1)
	require.Equal(t, posted["id"], back[0]["reply_to"])
	require.Equal(t, "a session in the owner's account", back[0]["from"])

	// The account answers the reply the same way, to a session it could
	// never name.
	answer := r.ok(acct, "board_post", map[string]any{"reply_to": reply["id"], "text": "thanks"})
	require.NoError(t, r.db.QueryRow(`SELECT to_session FROM board_messages WHERE id = ?`, answer["id"]).Scan(&toSession))
	require.Equal(t, owners.ID, toSession)

	// Judged afresh: once the owner's agent holds a confidential project's
	// content, its text no longer goes back, though its typed messages do.
	id, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateSession(ctx, r.db, core.Session{ID: id, Name: "cc/owner-agent-conf", ProjectSlug: wkConf,
		Status: core.SessionCompleted, Host: wkHost, ExternalSessionID: owners.ExternalSessionID, ExternalClient: "claude-code",
		CreatedAt: now, UpdatedAt: now}))
	require.Contains(t, r.refused(owner, "board_post", map[string]any{"reply_to": answer["id"], "text": "and more"}),
		"a session in account "+wkAcct+" takes only typed messages from this session")
	r.ok(owner, "board_post", map[string]any{"reply_to": answer["id"], "type": "status",
		"fields": map[string]any{"state": "ack", "reason": "none"}})
}

// E23: another account's session by name -- no shared channel, no reply --
// is answered exactly as a session that does not exist, from either side.
func TestBoardAddress_OtherAccountNeedsChannelOrReply(t *testing.T) {
	r := newWkRig(t)
	ctx := context.Background()
	require.NoError(t, store.SetFeaturesConfig(ctx, r.db, config.Features{Research: true, MessageBoard: true}))
	now := time.Now().UTC()
	accts := r.ambient("cc/acct-agent", wkOpen, wkAcct, wkAcctProc, core.SessionActive, now)
	owners := r.ambient("cc/owner-agent", wkOpen, "", wkOwnerProc, core.SessionActive, now)
	peers := r.ambient("cc/peer-agent", wkOpen, wkPeer, wkPeerProc, core.SessionActive, now)
	acct, owner, peer := r.acct(wkAcctProc), r.owner(wkOwnerProc), r.peer(wkPeerProc)

	for _, tc := range []struct {
		cli  *mcpclient.Client
		refs []string
	}{
		{owner, []string{wkQual("cc/acct-agent"), accts.ID, peers.ID}},
		{acct, []string{"cc/owner-agent", owners.ID, peers.ID}},
		{peer, []string{accts.ID, owners.ID}},
	} {
		missing := r.refused(tc.cli, "board_post", map[string]any{"to": "01NOSUCHSESSIONAAAAAAAAAAA", "text": "x"})
		for _, ref := range tc.refs {
			got := r.refused(tc.cli, "board_post", map[string]any{"to": ref, "text": "x"})
			require.Equal(t, strings.ReplaceAll(missing, "01NOSUCHSESSIONAAAAAAAAAAA", ref), got)
		}
	}
	require.Zero(t, r.count(`SELECT COUNT(*) FROM board_messages`))
}

// With to omitted, reply_to says where a post goes: an answer goes to the
// sender of the message it answers, and a correction of one's own message
// goes where that message went -- a session or a channel.
func TestBoardPost_ReplyWithoutToGoesBack(t *testing.T) {
	f := beFixture(t, nil)
	ctx := context.Background()
	first := callJSON(t, ctx, f.as("cc/app"), "board_post", map[string]any{"to": "cc/web", "text": "the build is red"})
	answer := callJSON(t, ctx, f.as("cc/web"), "board_post", map[string]any{"reply_to": first["id"], "text": "looking"})
	require.Equal(t, "cc/app", answer["to"])
	fix := callJSON(t, ctx, f.as("cc/app"), "board_post", map[string]any{"reply_to": first["id"], "text": "green now"})
	require.Equal(t, "cc/web", fix["to"], "a correction goes where the original went")

	callJSON(t, ctx, f.as("cc/app"), "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	callJSON(t, ctx, f.as("cc/web"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	posted := callJSON(t, ctx, f.as("cc/app"), "board_post", map[string]any{"to": "channel:mission-42", "text": "standup at 9"})
	moved := callJSON(t, ctx, f.as("cc/app"), "board_post", map[string]any{"reply_to": posted["id"], "text": "standup at 10"})
	require.Equal(t, "channel:mission-42", moved["to"])
	direct := callJSON(t, ctx, f.as("cc/web"), "board_post", map[string]any{"reply_to": posted["id"], "text": "fine"})
	require.Equal(t, "cc/app", direct["to"], "an answer to a channel post goes to its sender")

	require.Contains(t, bdRefused(t, f.as("cc/web"), "board_post", map[string]any{"text": "x"}),
		"to is required: a session's name or ULID, or channel:<name> (or reply_to alone, to answer that message's sender)")
}
