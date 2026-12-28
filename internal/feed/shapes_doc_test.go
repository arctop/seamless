package feed

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// shapeCode is one code word of a documentation table's cell.
var shapeCode = regexp.MustCompile("`([^`]+)`")

// shapeRows reads the tables of page whose columns are Event, Class, Severity
// and Outcome: for each kind the code words of the last three.
func shapeRows(t *testing.T, page string) map[core.EventKind][3][]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs-src", filepath.FromSlash(page)))
	require.NoError(t, err)
	words := func(cell string) []string {
		var out []string
		for _, m := range shapeCode.FindAllStringSubmatch(cell, -1) {
			out = append(out, m[1])
		}
		return out
	}
	rows, in := map[core.EventKind][3][]string{}, false
	for line := range strings.SplitSeq(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "| Event | Class | Severity | Outcome |"):
			in = true
		case !strings.HasPrefix(line, "|"):
			in = false
		case in && !strings.HasPrefix(line, "|---"):
			cells := strings.Split(strings.Trim(line, "|"), " | ")
			require.GreaterOrEqual(t, len(cells), 4, line)
			for _, kind := range words(cells[0]) {
				require.NotContains(t, rows, core.EventKind(kind), "%s names it twice", page)
				rows[core.EventKind(kind)] = [3][]string{words(cells[1]), words(cells[2]), words(cells[3])}
			}
		}
	}
	require.NotEmpty(t, rows, page)
	return rows
}

// TestShapes_AreWhatTheGuidesSay holds the class, severity and outcome a
// monitor's owner reads in the guides to what the feed sends, in both
// directions. A kind taken out of shapes would otherwise reach the monitor as
// any agent's work, and a new one would be told nowhere. Where a cell has
// conditions, the shape is one of its words, and the tests of the frames hold
// which.
func TestShapes_AreWhatTheGuidesSay(t *testing.T) {
	told := map[core.EventKind]bool{}
	for _, page := range []string{"guides/security-monitor.md", "guides/warrants.md"} {
		for kind, row := range shapeRows(t, page) {
			told[kind] = true
			shape, ok := shapes[kind]
			if !ok {
				shape = eventShape{"agent", "info", "success"}
			}
			for i, sent := range []string{shape.class, shape.severity, shape.outcome} {
				require.True(t, slices.Contains(row[i], sent), "%s: %s says %v, the feed sends %s", page, kind, row[i], sent)
			}
		}
	}
	// The message board's are told in sentences there; TestFrames_Board and
	// TestFrames_BoardConversation hold them.
	board, err := os.ReadFile(filepath.Join("..", "..", "docs-src", "reference", "mcp", "board.md"))
	require.NoError(t, err)
	for kind := range shapes {
		if strings.HasPrefix(string(kind), "board.") {
			require.Contains(t, string(board), "`"+string(kind)+"`")
			continue
		}
		require.True(t, told[kind], "no guide says how %s reaches a monitor", kind)
	}
}
