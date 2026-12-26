package console

import (
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// knStatic reads a file under static/.
func knStatic(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile("static/" + name)
	require.NoError(t, err)
	return string(src)
}

var (
	knFontUseRe = regexp.MustCompile(`var\((--font-[a-z0-9-]+)`)
	knFontDefRe = regexp.MustCompile(`(?m)^\s*(--font-[a-z0-9-]+)\s*:`)
)

// --font-body was used once and defined nowhere, so that declaration was
// void. Every font token the stylesheet takes is one it defines.
func TestKnowCSS_EveryFontTokenIsDefined(t *testing.T) {
	css := knStatic(t, "console.css")
	defined := map[string]bool{}
	for _, m := range knFontDefRe.FindAllStringSubmatch(css, -1) {
		defined[m[1]] = true
	}
	require.NotEmpty(t, defined)
	for _, m := range knFontUseRe.FindAllStringSubmatch(css, -1) {
		require.True(t, defined[m[1]], "var(%s) is used and never defined", m[1])
	}
}

// kit-chips, kit-head-end and kit-ico were styled and used by no template,
// Go file or script. They are gone from the stylesheet, and nothing names
// them.
func TestKnowCSS_TheUnusedKitClassesAreGone(t *testing.T) {
	gone := regexp.MustCompile(`kit-(chips|head-end|ico)\b`)
	require.Empty(t, gone.FindAllString(knStatic(t, "console.css"), -1))
	for _, dir := range []string{"templates", "static"} {
		entries, err := fs.ReadDir(os.DirFS("."), dir)
		require.NoError(t, err)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			src, err := os.ReadFile(dir + "/" + e.Name())
			require.NoError(t, err)
			require.Empty(t, gone.FindAllString(string(src), -1), "%s/%s", dir, e.Name())
		}
	}
}

// The rules this step's screens rest on, each one a declaration a later edit
// could drop without any other test noticing.
func TestKnowCSS_TheRulesThisStepRestsOn(t *testing.T) {
	css := knStatic(t, "console.css")
	for _, want := range []string{
		// The Gardener's rail head no longer lets rows read through it.
		".gardener-page .rail-group-hd { background: var(--paper); -webkit-backdrop-filter: none; backdrop-filter: none; }",
		// A note's context column, with its outline, stays beside the text.
		`.item-page[data-item="note"] .item-side { position: sticky; top: 16px; max-height: calc(100vh - 32px); overflow-y: auto; }`,
		// No dead weight is a quiet panel, not a green one.
		".retrieval-deadweight-panel.quiet { border-color: var(--border); }",
	} {
		require.Contains(t, css, want)
	}
	require.NotContains(t, css, ".retrieval-deadweight-panel.healthy")
	require.False(t, strings.Contains(css, ".gardener-ask-off a"), "the ask line has no link to style")
}
