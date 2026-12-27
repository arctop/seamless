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

// WR6: the rows of Home the Warrants badge counts.

// wr6Home reads Home as JSON.
func wr6Home(t *testing.T, r *wrtRig) homeData {
	t.Helper()
	var d homeData
	rr := r.do(wrtJSON(wrtBrowser(http.MethodGet, homePath+"?format=json", nil)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &d), rr.Body.String())
	return d
}

// Home's badge counts its warrant rows, the one kind this fixture has,
// through one predicate (store.Warrant.AwaitsSignature) and one read:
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
		badge := sbBadges(t, page)[homePath]
		rows := ndOf(wr6Home(t, r), needWarrantSignature)
		if want == 0 {
			require.False(t, badge.Drawn, "a queue badge hides at zero")
			require.Empty(t, rows)
			return
		}
		require.Equal(t, "queue", badge.Kind)
		require.Equal(t, want, badge.Count)
		require.Len(t, rows, badge.Count, "the badge counts the rows")
		queue := r.page(homeItemsPath)
		for _, row := range rows {
			require.True(t, row.Blocking, "its requester waits on it")
			require.Contains(t, queue, `id="`+row.Dom+`"`)
		}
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
