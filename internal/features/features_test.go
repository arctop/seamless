package features

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

func TestRegistry_ResearchEntry(t *testing.T) {
	f, ok := Get(Research)
	require.True(t, ok)
	require.Equal(t, Key("research"), f.Key)
	require.Equal(t, "Research labs & trials", f.Label)
	require.NotEmpty(t, f.Blurb)
	require.Equal(t, []string{"lab_open", "trial_record", "trial_query"}, f.Tools)
	require.Equal(t, []string{"labs", "trials"}, f.NavIDs)
	require.Equal(t, []string{"/console/labs", "/console/trials"}, f.RoutePrefixes)
	require.Equal(t, "seam-research", f.Skill)
	require.False(t, f.Default, "optional features ship off")
}

// Momentum and gamification are core, always on: no registry entry, so no
// Settings switch, and an asker about either key is told it is not a feature.
func TestRegistry_MomentumAndGamificationAreNotOptional(t *testing.T) {
	for _, key := range []Key{"momentum", "gamification"} {
		_, ok := Get(key)
		require.False(t, ok, key)
		require.False(t, Enabled(config.Features{Research: true, Screening: true, RepoLocks: true, Diary: true}, key), key)
	}
}

func TestRegistry_ScreeningEntry(t *testing.T) {
	f, ok := Get(Screening)
	require.True(t, ok)
	require.Equal(t, Key("screening"), f.Key)
	require.Equal(t, "Write screening", f.Label)
	require.NotEmpty(t, f.Blurb)
	require.Empty(t, f.Tools, "screening owns no MCP tools -- it screens the existing write tools")
	require.Equal(t, []string{"held"}, f.NavIDs)
	require.Equal(t, []string{"/console/held"}, f.RoutePrefixes)
	require.Empty(t, f.Skill)
	require.NotEmpty(t, f.Surfaces, "the provenance marks are an in-page surface")
	require.False(t, f.Default, "optional features ship off")
}

func TestRegistry_RepoLocksEntry(t *testing.T) {
	f, ok := Get(RepoLocks)
	require.True(t, ok)
	require.Equal(t, Key("repo_locks"), f.Key)
	require.Equal(t, "Repo locks", f.Label)
	require.NotEmpty(t, f.Blurb)
	require.Equal(t, []string{"locks_list", "locks_declare", "locks_acquire", "locks_release", "locks_land"}, f.Tools)
	require.Equal(t, []string{"locks"}, f.NavIDs)
	require.Equal(t, []string{"/console/locks"}, f.RoutePrefixes)
	require.Empty(t, f.Skill)
	require.False(t, f.Default, "optional features ship off")
}

func TestRegistry_DiaryEntry(t *testing.T) {
	f, ok := Get(Diary)
	require.True(t, ok)
	require.Equal(t, Key("diary"), f.Key)
	require.Equal(t, "Diary", f.Label)
	require.NotEmpty(t, f.Blurb)
	require.Empty(t, f.Tools, "the Diary owns no MCP tools -- it is presentation only")
	require.Equal(t, []string{"diary"}, f.NavIDs)
	require.Equal(t, []string{"/console/diary"}, f.RoutePrefixes)
	require.Equal(t, []string{"the Open in Diary link on a Sessions day view"}, f.Surfaces,
		"each in-page surface registers its owner-facing phrase")
	require.Empty(t, f.Skill)
	require.False(t, f.Default, "optional features ship off")
}

func TestRegistry_OrderIsResearchThenScreeningThenRepoLocksThenDiary(t *testing.T) {
	reg := Registry()
	require.Len(t, reg, 8)
	require.Equal(t, Research, reg[0].Key, "registry order is the Settings card order")
	require.Equal(t, Screening, reg[1].Key)
	require.Equal(t, RepoLocks, reg[2].Key)
	require.Equal(t, Diary, reg[3].Key)
	require.Equal(t, ToolRules, reg[4].Key)
	require.Equal(t, MessageBoard, reg[5].Key)
	require.Equal(t, FamilyFences, reg[6].Key)
	require.Equal(t, Warrants, reg[7].Key)
}

// Warrants need peer_auth: off, the feature is unavailable whatever its
// switch says, and it owns no Tools entry (its tools sit beside the default
// catalog, so ToolOwners and the doctor's arithmetic are unchanged).
func TestRegistry_WarrantsNeedPeerAuth(t *testing.T) {
	f, ok := Get(Warrants)
	require.True(t, ok)
	require.True(t, f.NeedsPeerAuth)
	require.False(t, f.Default, "optional features ship off")
	require.False(t, f.Available(false))
	require.True(t, f.Available(true))
	require.Empty(t, f.Tools, "warrant tools are not in the default catalog, so the registry does not count them")
	require.NotEmpty(t, f.Surfaces)
	for _, other := range Registry() {
		if other.Key != Warrants {
			require.False(t, other.NeedsPeerAuth, "%s needs nothing", other.Key)
			require.True(t, other.Available(false))
		}
	}
	var c config.Features
	f.Set(&c, true)
	require.True(t, c.Warrants)
	require.True(t, Enabled(c, Warrants))
}

func TestRegistry_WellFormed(t *testing.T) {
	seenKey := map[Key]bool{}
	seenTool := map[string]Key{}
	for _, f := range Registry() {
		require.NotEmpty(t, f.Key)
		require.NotEmpty(t, f.Label, "%s needs a Settings label", f.Key)
		require.NotEmpty(t, f.Blurb, "%s needs a Settings blurb", f.Key)
		require.False(t, seenKey[f.Key], "duplicate feature key %s", f.Key)
		seenKey[f.Key] = true
		for _, tool := range f.Tools {
			owner, dup := seenTool[tool]
			require.False(t, dup, "tool %s claimed by both %s and %s", tool, owner, f.Key)
			seenTool[tool] = f.Key
		}
		// Every feature must be wired to a config field in both directions, or
		// its Settings toggle would silently do nothing.
		var c config.Features
		f.Set(&c, true)
		require.True(t, f.Enabled(c), "%s: Set(true) must be visible to Enabled", f.Key)
		f.Set(&c, false)
		require.False(t, f.Enabled(c), "%s: Set(false) must be visible to Enabled", f.Key)
	}
}

func TestRegistry_IsACopy(t *testing.T) {
	got := Registry()
	require.NotEmpty(t, got)
	got[0].Label = "mutated"
	require.NotEqual(t, "mutated", Registry()[0].Label, "Registry must hand out a copy")
}

func TestEnabled_UnknownKeyIsOff(t *testing.T) {
	require.False(t, Enabled(config.Features{Research: true}, Key("no-such-feature")))
}

func TestDefaults_MatchConfigDefaults(t *testing.T) {
	require.Equal(t, config.Defaults().Features, Defaults(),
		"registry defaults and config.Defaults() must agree")
	require.Equal(t, config.Features{}, Defaults(),
		"every optional feature ships off, so the zero value is the default")
}

func TestHiddenTools(t *testing.T) {
	hidden := HiddenTools(config.Features{Research: false})
	require.Equal(t, map[string]bool{"lab_open": true, "trial_record": true, "trial_query": true,
		"locks_list": true, "locks_declare": true, "locks_acquire": true, "locks_release": true, "locks_land": true,
		"board_post": true, "board_read": true, "board_channel": true}, hidden)
	require.Equal(t, map[string]bool{"locks_list": true, "locks_declare": true, "locks_acquire": true, "locks_release": true, "locks_land": true,
		"board_post": true, "board_read": true, "board_channel": true},
		HiddenTools(config.Features{Research: true}), "repo locks stay hidden until they are on")

	require.Empty(t, HiddenTools(config.Features{Research: true, RepoLocks: true, MessageBoard: true}),
		"with every feature on, nothing is hidden")
	require.Equal(t, HiddenTools(config.Features{}), HiddenTools(config.Features{Diary: true}),
		"the Diary hides and shows no agent tool")
	require.Equal(t, map[string]bool{"board_post": true, "board_read": true, "board_channel": true},
		HiddenTools(config.Features{Research: true, RepoLocks: true}), "the board stays hidden until it is on")
}

func TestToolOwners(t *testing.T) {
	owners := ToolOwners()
	require.Equal(t, Research, owners["trial_record"])
	require.Equal(t, RepoLocks, owners["locks_acquire"])
	require.Equal(t, MessageBoard, owners["board_post"])
	require.NotContains(t, owners, "session_tell", "retired with the tell feature")
	require.Len(t, owners, 11)
}

func TestRegistry_MessageBoardEntry(t *testing.T) {
	f, ok := Get(MessageBoard)
	require.True(t, ok)
	require.Equal(t, Key("message_board"), f.Key)
	require.Equal(t, "Message board", f.Label)
	require.NotEmpty(t, f.Blurb)
	require.LessOrEqual(t, len([]rune(f.Line)), lineMax)
	require.Equal(t, []string{"board_post", "board_read", "board_channel"}, f.Tools)
	require.Equal(t, []string{"board"}, f.NavIDs, "the board owns the console's Board screen (MB5)")
	require.Equal(t, []string{"/console/board"}, f.RoutePrefixes)
	require.Equal(t, []string{"the messages delivered in prompt injections, session-start briefings and tool results"},
		f.Surfaces, "its delivery rides surfaces other features own")
	require.Empty(t, f.Skill)
	require.False(t, f.Default, "optional features ship off")

	var c config.Features
	f.Set(&c, true)
	require.Equal(t, config.Features{MessageBoard: true}, c, "the board's switch is features.message_board and nothing else")
}

// Tells were retired when the message board replaced them: the registry has
// no tell key, and asking for one is asking for a feature that does not exist.
func TestRegistry_TellIsRetired(t *testing.T) {
	_, ok := Get(Key("tell"))
	require.False(t, ok)
	require.False(t, Enabled(config.Features{}, Key("tell")))
}

// Access requests are on while the config's isolation.requests is, or while
// family_fences is (owner decision F10); turning the feature off leaves the
// config's value, and no other feature turns them on.
func TestRequestsOn_ConfigOrFamilyFences(t *testing.T) {
	for _, c := range []struct {
		requests bool
		feats    config.Features
		want     bool
	}{
		{false, config.Features{}, false},
		{true, config.Features{}, true},
		{false, config.Features{FamilyFences: true}, true},
		{true, config.Features{FamilyFences: true}, true},
		{false, config.Features{Research: true, Screening: true, RepoLocks: true, Diary: true,
			ToolRules: true, MessageBoard: true, Warrants: true}, false},
	} {
		require.Equal(t, c.want, RequestsOn(c.requests, c.feats), "%+v", c)
	}
}
