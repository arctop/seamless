package access

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// A family-shaped entry's converse list: projects one agent tab may ask the
// owner for a board conversation into, and nothing else. Converse adds no
// reach, no control and no grant; a tab that heard such a conversation is
// confined to its project (Grants.ConverseConfines). Generic names only.
func TestConverse_AsksAndNothingElse(t *testing.T) {
	p, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: tgAccount, Family: frFamily, Control: []string{frLedger}, Converse: []string{frSafe, frOther}},
	}}, frResolve)
	require.NoError(t, err)
	v := tgView(t, p, tgAccount, frChain).WithReachStates(tgStates())

	for _, project := range []string{frSafe, frOther} {
		require.True(t, v.ConversationAsks(project), project)
		require.True(t, v.ConverseOnly(project), project)
		require.False(t, v.Visible(project), "%s: no reach", project)
		require.False(t, v.Writable(project), project)
		require.False(t, v.Controls(project), "%s: no control view", project)
		require.False(t, v.ControlListed(project), project)
		require.False(t, v.Grantable(project), "%s: no grant to ask for", project)
	}
	require.True(t, v.ConversationAsks(frLedger), "a control project asks with a conversation's ordinary conditions")
	require.False(t, v.ConverseOnly(frLedger))
	require.False(t, v.ConversationAsks(frOpen), "a project on no list")
	require.False(t, v.ConverseOnly(""))

	// Without a kernel-verified chain, nothing is asked.
	bare, ok := p.PeerView(frAccounts[tgAccount].UID)
	require.True(t, ok)
	require.False(t, bare.ConversationAsks(frSafe))
	require.False(t, bare.ConverseOnly(frSafe))
	// The owner's view asks anywhere, never through converse.
	owner := p.OwnerView()
	require.False(t, owner.ConverseOnly(frSafe))
}

func TestGrants_ConverseConfines(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	none := JudgeRecorded(now, Conversation{Processes: []string{"p1"}})
	require.Empty(t, none.ConverseHeard())
	require.False(t, none.ConverseConfines(""))
	require.False(t, none.ConverseConfines(frApp))

	one := JudgeRecorded(now, Conversation{Processes: []string{"p1"}, Converse: []string{frSafe, frSafe}})
	require.Equal(t, []string{frSafe}, one.ConverseHeard())
	require.False(t, one.ConverseConfines(frSafe), "its own project")
	for _, p := range []string{"", frApp, frOther, frOpen} {
		require.True(t, one.ConverseConfines(p), "anything else: %q", p)
	}

	two := JudgeRecorded(now, Conversation{Processes: []string{"p1"}, Converse: []string{frOther, frSafe}})
	require.Equal(t, []string{frSafe, frOther}, two.ConverseHeard(), "sorted")
	for _, p := range []string{frSafe, frOther} {
		require.True(t, two.ConverseConfines(p), "a tab that heard two projects can send to neither: %s", p)
	}
}
