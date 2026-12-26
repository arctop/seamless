package console

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sqlite "modernc.org/sqlite"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// TestReviewScale_Statements measures Review on a copy of a seeded data dir
// (REVIEW_SCALE_DATA, the review harness's instance A: the owner's scale):
// the statements, bytes and elements of the page, of its JSON, of one
// proposal read in place, and of Held writes. REVIEW_SCALE_SQL names a
// folder to write each page's statements into. A measurement, run by hand:
// without the first variable it does nothing.
//
//	REVIEW_SCALE_DATA=/abs/copy/of/.seamless go test -run TestReviewScale_Statements -v ./internal/console/
func TestReviewScale_Statements(t *testing.T) {
	dir := os.Getenv("REVIEW_SCALE_DATA")
	if dir == "" {
		t.Skip("REVIEW_SCALE_DATA names no data dir")
	}
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(filepath.Join(dir, "seam.db")) +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	log := &pgQueryLog{}
	counted := sql.OpenDB(pgConnector{Connector: inner, log: log})
	counted.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = counted.Close() })
	mgr, err := files.NewManager(dir, counted, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	rec := events.NewRecorder(counted)
	on := func(context.Context) bool { return true }
	svc, err := New(Config{
		DB: counted, Files: mgr, Events: rec, DataDir: dir, APIKey: testKey,
		Gardener:  gardener.New(counted, mgr, nil, rec, gardener.FromConfig(config.Gardener{}), slog.Default()),
		Screening: screening.New(screening.Config{DB: counted, Files: mgr, Events: rec, Enabled: on}),
		Retrieve:  retrieve.New(counted, nil, config.Defaults().Budgets, nil),
		Level:     "advanced",
		Features: config.Features{Research: true, Screening: true, RepoLocks: true, Diary: true, ToolRules: true,
			MessageBoard: true, FamilyFences: true, Warrants: true},
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)

	pending, err := store.PendingProposals(context.Background(), counted, "")
	require.NoError(t, err)
	require.NotEmpty(t, pending, "the seed leaves proposals waiting")
	one := "/console/gardener/" + pending[0].ID
	for _, p := range []string{"/console/gardener", "/console/gardener?format=json", one, one + "?reader=1", "/console/held"} {
		getPeek(t, mux, p)
		log.take()
		began := time.Now()
		res := getPeek(t, mux, p)
		took := time.Since(began)
		body := res.Body.String()
		ran := log.take()
		t.Logf("%s: %d, %d statements, %d bytes, %d elements, %s", strings.Replace(p, pending[0].ID, "{id}", 1), res.Code,
			len(ran), len(body), strings.Count(body, "<")-strings.Count(body, "</")-strings.Count(body, "<!"),
			took.Round(time.Millisecond))
		if out := os.Getenv("REVIEW_SCALE_SQL"); out != "" {
			// Each statement on a line, for a diff against another build's.
			name := strings.NewReplacer("/", "_", "?", "_", "=", "_", pending[0].ID, "id").Replace(p)
			lines := make([]string, len(ran))
			for i, q := range ran {
				lines[i] = strings.Join(strings.Fields(q), " ")
			}
			require.NoError(t, os.WriteFile(filepath.Join(out, name+".sql"), []byte(strings.Join(lines, "\n")+"\n"), 0o600))
		}
	}
}
