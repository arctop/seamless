package console

import (
	"html"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// A client computer's Updates section names the path its binaries really
// take (plan:client-updates): they follow the server's release by themselves,
// and `seamlessd update` installs that release by hand. The pairing commands
// are not how a client updates any more.
func TestClientFollowUpdatesSection_NamesTheRealPath(t *testing.T) {
	now := time.Now()
	st := releaseStatus(now)
	st.Install = update.Detect(update.Probe{Distribution: update.DistributionRelease, Version: "0.7.2", Client: true})
	require.Equal(t, update.KindClient, st.Install.Kind)
	_, mux, _ := newUpdatesConsole(t, config.Update{}, &st)
	sec := html.UnescapeString(updatesSection(t, mux))

	require.Contains(t, sec, "a client computer, following its server's release")
	require.Contains(t, sec, `<span class="mono">seamlessd update</span>`)
	require.Contains(t, sec, "its seam and seamlessd follow the release its server runs")
	require.Contains(t, sec, "On macOS and Linux an installer-made install updates itself at a session start")
	require.Contains(t, sec, "unless update.auto or update.check is false in this computer's config")
	require.Contains(t, sec, "seamlessd update installs the server's release by hand")
	require.NotContains(t, sec, "pairing commands")
	require.NotContains(t, sec, "client-config")
	require.NotContains(t, sec, "never installs one by itself here", "a client is not left to the owner")
}

// Every other kind keeps its words: the client's are its own.
func TestClientFollowHandWhy_OnlyTheClientsChanges(t *testing.T) {
	st := releaseStatus(time.Now())
	st.Install = update.Install{Kind: update.KindUnknown, Reason: "the service runs another binary", Hint: update.Hint(update.KindUnknown)}
	require.Equal(t, "Seamless tells you about new releases and never installs one by itself here: the service runs another binary.", handWhy(st))
	st.Install = update.Install{Kind: update.KindClient, Hint: update.Hint(update.KindClient)}
	require.Equal(t, clientFollowWhy, handWhy(st))
	require.Equal(t, "installed by the installer", installedWords(update.KindInstaller))
	require.Equal(t, "a client computer, following its server's release", installedWords(update.KindClient))
}
