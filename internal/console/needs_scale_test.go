package console

import (
	"database/sql"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/retrieve"
)

// TestNeedsScale_Statements measures, on a copy of a seeded database
// (NEEDS_SCALE_DB, the review harness's instance A: the owner's scale), how
// many statements the Overview takes and how many the needs list takes. It
// is a measurement, run by hand: without the variable it does nothing.
//
//	NEEDS_SCALE_DB=/abs/copy/of/seam.db go test -run TestNeedsScale_Statements -v ./internal/console/
func TestNeedsScale_Statements(t *testing.T) {
	path := os.Getenv("NEEDS_SCALE_DB")
	if path == "" {
		t.Skip("NEEDS_SCALE_DB names no database")
	}
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(path) +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	log := &pgQueryLog{}
	counted := sql.OpenDB(pgConnector{Connector: inner, log: log})
	counted.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = counted.Close() })
	svc, err := New(Config{
		DB: counted, Events: events.NewRecorder(counted), APIKey: testKey,
		Retrieve: retrieve.New(counted, nil, config.Defaults().Budgets, nil),
		Level:    "advanced",
		Features: config.Features{Research: true, Screening: true, RepoLocks: true, Diary: true, ToolRules: true,
			MessageBoard: true, FamilyFences: true, Warrants: true},
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)

	for _, p := range []string{"/console/", "/console/needs?format=json"} {
		if getPeek(t, mux, p).Code != http.StatusOK {
			t.Logf("%s: not served by this tree", p)
			log.take()
			continue
		}
		log.take()
		rec := getPeek(t, mux, p)
		statements := log.take()
		byTable := map[string]int{}
		for _, q := range statements {
			byTable[nsTable(q)]++
		}
		tables := make([]string, 0, len(byTable))
		for table := range byTable {
			tables = append(tables, table)
		}
		sort.Strings(tables)
		t.Logf("%s: %d statements, %d bytes", p, len(statements), rec.Body.Len())
		for _, table := range tables {
			t.Logf("  %4d  %s", byTable[table], table)
		}
	}
}

// nsTable names the first table a statement reads.
func nsTable(q string) string {
	fields := strings.Fields(q)
	for i, f := range fields {
		if strings.EqualFold(f, "FROM") && i+1 < len(fields) {
			return strings.Trim(fields[i+1], "(),")
		}
	}
	if len(fields) > 0 {
		return strings.ToUpper(fields[0])
	}
	return ""
}
