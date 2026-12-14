package store

// DA-T7a review (task 01M9V3MQ3R4QMTH87XGJSQRQM9) of board_direct (DA-T5): each
// test FAILS on the reviewed tree and proves one finding of the note "DA-T7a
// review". Probes, not fixes.

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

type countingQuerier struct {
	db *sql.DB
	n  int
}

func (c *countingQuerier) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.n++
	return c.db.QueryContext(ctx, query, args...)
}

// REVIEW-A (timing): BoardDirectUnit's comment says "the fences are read all
// the same, so a name that matches nothing costs what one outside the unit
// does". But a name that matches nothing passes home "" and fenceOfTx answers
// "" without a query: one SQLite read fewer than a name that exists anywhere
// (any account, any project, ended or not -- SessionByStoredName's lookup
// carries no filter). A database the test closes shows it end to end: the
// missing name's judgment never touches it.
func TestBoardDirectReview_UnitCostDiffersForMissingName(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	missing := &countingQuerier{db: db}
	_, _, err := fencePair(ctx, missing, "example-co-app", "") // the not-found path's pair
	require.NoError(t, err)
	found := &countingQuerier{db: db}
	_, _, err = fencePair(ctx, found, "example-co-app", "example-tracker") // a name found outside the unit
	require.NoError(t, err)
	t.Logf("queries: missing name %d, existing name outside the unit %d", missing.n, found.n)

	closed := openTestDB(t)
	require.NoError(t, closed.Close())
	_, errMissing := BoardDirectUnit(ctx, closed, "", "", "example-co")
	_, errFound := BoardDirectUnit(ctx, closed, "", "example-tracker", "example-co")
	t.Logf("closed db: missing err=%v, found err=%v", errMissing, errFound)

	require.Equal(t, found.n, missing.n, "a missing name reads fewer fences than an existing one: a timing oracle")
}
