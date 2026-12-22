package mcp

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The seam CLI is told how many notices wait for the session it acts as, and
// is told none for a call whose binding was refused, whatever the call
// answered.
func TestResultNotices_CLICountsNothingPastABindingRefusal(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	s := &Server{cfg: Config{DB: db}, logger: slog.Default()}
	require.NoError(t, store.RecordClaimNotice(ctx, db, store.ClaimNotice{SessionID: "holder", Kind: store.ClaimResourceTask,
		ResourceID: "01M9EXAMPLE0000000000000000", Reason: store.ClaimLostReclaimed, LostAt: time.Now()}))

	for _, refused := range []bool{false, true} {
		ctx := context.WithValue(ctx, sessionHandleSlotKey{}, &sessionHandleSlot{b: binding{sessionID: "holder"}, ok: true})
		ctx = context.WithValue(ctx, bindingVerdictKey{}, &bindingVerdict{})
		noteBindingJudged(ctx, refused)
		res := mcp.NewToolResultText("ok")
		s.markPendingNotices(ctx, res)
		require.Equal(t, true, res.Meta.AdditionalFields[SeamCLIMetaKey], "the answer is marked as the CLI's either way")
		if refused {
			require.NotContains(t, res.Meta.AdditionalFields, PendingNoticesMetaKey)
			continue
		}
		require.Equal(t, 1, res.Meta.AdditionalFields[PendingNoticesMetaKey])
	}
}
