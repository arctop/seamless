package console

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
	"github.com/arctop/seamless/warrant"
)

// WR6: the Overview's item the Warrants badge counts.

// wr6Overview reads the Overview's model as JSON.
func wr6Overview(t *testing.T, r *wrtRig) ndOverview {
	t.Helper()
	var ov ndOverview
	rr := r.do(wrtJSON(wrtBrowser(http.MethodGet, "/console/?format=json", nil)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &ov), rr.Body.String())
	return ov
}

// The Warrants badge counts what the Overview's warrant-signature item
// counts, through one predicate (store.Warrant.AwaitsSignature) and one read:
// the signed tier's requested warrants, not the automatic ones, not one
// signed, declined or withdrawn, and not a locked project's. Nothing waiting
// is neither.
func TestWr6Needs_TheBadgeEqualsTheItem(t *testing.T) {
	r := newWRT(t, func(s *wrtSetup) {
		s.lock = true
		s.warrants = func(w *config.Warrants) {
			w.Tiers = map[string]string{wrtCatalog + "/create_change": config.WarrantTierAutomatic}
		}
	})
	equal := func(want int) {
		t.Helper()
		page := r.page("/console/")
		badge := sbBadges(t, page)["/console/warrants"]
		cards := wr6Overview(t, r).Attention
		if want == 0 {
			require.False(t, badge.Drawn, "a queue badge hides at zero")
			require.NotContains(t, ndKinds(cards), needWarrantSignature)
			return
		}
		card := ndCard(t, cards, needWarrantSignature)
		require.Equal(t, "queue", badge.Kind)
		require.Equal(t, want, badge.Count)
		require.Equal(t, badge.Count, card.Count, "the badge counts what the item counts")
		require.True(t, card.Blocking, "its requester waits on it")
		require.Equal(t, warrantsPath+"#awaiting", card.Href)
		require.Contains(t, page, `data-need="`+needWarrantSignature+`"`)
	}
	equal(0)

	auto := r.request(wrtCreateChange("automatic"))
	require.Equal(t, store.WarrantTierAutomatic, auto.Tier)
	equal(0)

	merge := r.request(wrtMergeChange())
	publish := r.request(wrtPublishRelease())
	declined := r.request(wrtMergeChange())
	withdrawn := r.request(wrtMergeChange())
	locked := wrtMergeChange()
	locked.SessionID = r.locked
	r.request(locked)
	equal(4)

	_, err := r.ws.Decline(r.ctx, declined.ID, "console")
	require.NoError(t, err)
	_, err = r.ws.Withdraw(r.as(wrtDispatcher), r.session, withdrawn.ID)
	require.NoError(t, err)
	equal(2)

	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	sig, err := key.Sign(warrant.Namespace, r.warrant(publish.ID).Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.ws.AttachSSHSig(r.ctx, warrants.Target{Warrant: publish.ID}, sig)
	require.NoError(t, err)
	equal(1)
	require.Equal(t, store.WarrantRequested, r.warrant(merge.ID).State)
}
