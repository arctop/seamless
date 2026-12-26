package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/mcp"
)

// Seamless once asked a chat model for monthly digests, for a cleanup or a
// split in words, and for drafted tool-time rules. The two tools, the two
// passes and their settings are gone. The guard below keeps their names out of
// every text a person or an agent reads as true today.

// removedTools are the two MCP tools that asked a chat model.
var removedTools = []string{"gardener_request", "gardener_split"}

// removedName is one pattern the guard refuses, with a lowercase text that
// every match of it holds. A text without the literal cannot match, and looking
// for it first is what keeps the guard fast: the files are six megabytes, and
// thirty patterns over each line took two minutes under the race detector.
type removedName struct {
	literal string
	re      *regexp.Regexp
}

// removedNames are the patterns of the removed tools, passes and settings. The
// settings come from config.RetiredChatKeys: the dotted key, its environment
// variable, and the key's last part where that part names nothing else.
func removedNames() []removedName {
	word := func(name string) removedName {
		return removedName{strings.ToLower(name), regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(name) + `($|[^A-Za-z0-9_])`)}
	}
	var out []removedName
	for _, name := range removedTools {
		out = append(out, word(name))
	}
	out = append(out,
		word("mishap-trigger"),
		// "digest" alone also names a hash and a kind of proposal an older
		// release may have left waiting, so the pass is found by its row in a
		// table of passes and by what it wrote.
		removedName{"digest", regexp.MustCompile(`\|\s*\**digest\**\s*\|`)},
		removedName{"digest", regexp.MustCompile(`(?i)\b(digest pass|monthly (session )?digests?)\b`)},
	)
	seen := map[string]bool{}
	for _, k := range config.RetiredChatKeys {
		for _, name := range []string{k.Key, k.Env, k.Key[strings.LastIndex(k.Key, ".")+1:]} {
			if name == "api_key" || name == "base_url" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, word(name))
		}
	}
	return out
}

// removedNamesSections are the two places that tell an owner what became of
// the removed names. Only the section is exempt, not its page.
var removedNamesSections = map[string]string{
	"docs-src/reference/configuration.md": "retired-chat-keys",
	"docs-src/updating.md":                "no-chat-model",
}

// removedNamesPages are the files the guard reads, as patterns from the
// repository's root: the hand-written pages with their scripts, the texts
// beside them, and the console's own words. docs-src/ is walked whole.
var removedNamesPages = []string{
	"docs/index.html", "docs/*/index.html", "docs/static/*.js", "docs/install", "docs/install.ps1",
	"README.md", "SECURITY.md", "SITE.md", "AGENTS.md", "CLAUDE.md",
	"seamless.yaml.example", "server.json", "glama.json",
	"cmd/docsgen/*.md",
	"internal/console/*.go", "internal/console/templates/*.html", "internal/console/static/*.js",
	"internal/console/static/*.css",
}

// removedNameHits returns one "path:line: name" per line of text that says a
// removed name.
func removedNameHits(file, text string, names []removedName) []string {
	lower := strings.ToLower(text)
	names = slices.DeleteFunc(slices.Clone(names), func(n removedName) bool { return !strings.Contains(lower, n.literal) })
	if len(names) == 0 {
		return nil
	}
	var hits []string
	for i, line := range strings.Split(text, "\n") {
		for _, n := range names {
			if m := n.re.FindString(line); m != "" {
				hits = append(hits, file+":"+strconv.Itoa(i+1)+": "+strings.TrimSpace(m))
				break
			}
		}
	}
	return hits
}

var headingLine = regexp.MustCompile(`^(#{1,6}) `)

// splitSection parts a page into the section whose heading carries {#anchor},
// up to the next heading of its level or above, and the rest. Both keep the
// page's line numbers. ok is false when no heading carries the anchor.
func splitSection(text, anchor string) (section, rest string, ok bool) {
	lines := strings.Split(text, "\n")
	in, out := make([]string, len(lines)), make([]string, len(lines))
	level, fenced := 0, false
	for i, line := range lines {
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
		}
		if m := headingLine.FindStringSubmatch(line); m != nil && !fenced {
			switch {
			case strings.Contains(line, "{#"+anchor+"}"):
				level, ok = len(m[1]), true
			case level > 0 && len(m[1]) <= level:
				level = 0
			}
		}
		if level > 0 {
			in[i] = line
		} else {
			out[i] = line
		}
	}
	return strings.Join(in, "\n"), strings.Join(out, "\n"), ok
}

// TestNothingNamesTheRemovedChatParts refuses a removed tool, pass or setting
// in the docs' sources, the hand-written pages, the example config and the
// console. The changelog is generated and says what each release said.
func TestNothingNamesTheRemovedChatParts(t *testing.T) {
	repoRoot(t)
	files := []string{}
	require.NoError(t, filepath.WalkDir("docs-src", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != "changelog.md" {
			files = append(files, filepath.ToSlash(p))
		}
		return err
	}))
	for _, pattern := range removedNamesPages {
		found, err := filepath.Glob(filepath.FromSlash(pattern))
		require.NoError(t, err)
		require.NotEmpty(t, found, "%s matches no file: the guard's list is stale", pattern)
		for _, p := range found {
			if !strings.HasSuffix(p, "_test.go") {
				files = append(files, filepath.ToSlash(p))
			}
		}
	}

	names := removedNames()
	var hits []string
	sections := 0
	for _, p := range files {
		raw, err := os.ReadFile(p)
		require.NoError(t, err)
		text := string(raw)
		if anchor, exempt := removedNamesSections[p]; exempt {
			section, rest, ok := splitSection(text, anchor)
			require.True(t, ok, "%s has no section {#%s}", p, anchor)
			require.NotEmpty(t, removedNameHits(p, section, names),
				"%s#%s names nothing removed any more: drop its exemption", p, anchor)
			sections++
			text = rest
		}
		hits = append(hits, removedNameHits(p, text, names)...)
	}
	require.Len(t, removedNamesSections, sections, "a page with an exempt section was not read")
	require.Empty(t, hits, "Seamless has no chat model, and these name a tool, a pass or a setting that went with it "+
		"(what became of them is told in docs-src/updating.md and docs-src/reference/configuration.md):\n%s",
		strings.Join(hits, "\n"))
}

// TestRemovedNameHits pins what the guard refuses and what it leaves alone.
func TestRemovedNameHits(t *testing.T) {
	names := removedNames()
	for _, s := range []string{
		"ask with `gardener_request`",
		"planned as a unit by gardener_split.",
		"its [mishap-trigger pass](/x/)",
		"| digest | Enough recent activity |",
		"| **digest** | Two or more sessions |",
		"The gardener's monthly digests send",
		"write a monthly session digest",
		"within `gardener.digest_days`",
		"SEAMLESS_GARDENER_DIGEST_DAYS=30",
		"  chat_model: gpt-4o",
		"`llm.anthropic.api_key`",
		"SEAMLESS_ANTHROPIC_BASE_URL",
		"`gardener.trigger_mishaps` reports in `trigger_mishap_days` days",
	} {
		require.Len(t, removedNameHits("x.md", "clean\n"+s, names), 1, s)
	}
	for _, s := range []string{
		"file it with `gardener_propose`",
		"a waiting **digest** can still be applied",
		"the backup's sha256 digest",
		"Seamless runs no chat model",
		"`llm.openai.api_key` and `llm.openai.base_url`",
		"a mishap report names a memory with no trigger",
	} {
		require.Empty(t, removedNameHits("x.md", s, names), s)
	}

	page := "## One\ngardener_split\n### Gone {#gone}\ngardener_request\n```\n# not a heading\n```\nchat_model\n#### Deeper\ndigest_days\n### Next\ngardener_split\n"
	section, rest, ok := splitSection(page, "gone")
	require.True(t, ok)
	require.Len(t, removedNameHits("x.md", section, names), 3)
	require.Equal(t, []string{"x.md:2: gardener_split", "x.md:12: gardener_split"}, removedNameHits("x.md", rest, names))
	_, _, ok = splitSection(page, "elsewhere")
	require.False(t, ok)

	// The tools stay removed: one that came back would make the guard wrong.
	for _, tool := range mcp.Catalog() {
		require.NotContains(t, removedTools, tool.Name)
	}
}
