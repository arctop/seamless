package console

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// One glossary line for each kind core accepts, and none for a kind it does
// not: a kind added to core without its line fails here.
func TestLibKindGlossaryCoversEveryCoreKind(t *testing.T) {
	for _, k := range core.MemoryKinds {
		line := kindGloss(string(k))
		require.NotEmpty(t, line, "kind %s has no glossary line in kinds.go", k)
		require.NotContains(t, line, "\n", "%s: one line", k)
		require.LessOrEqual(t, len(line), 100, "%s: one short line", k)
		require.True(t, strings.HasSuffix(line, "."), "%s: a sentence", k)
	}
	for k := range kindGlossary {
		require.True(t, k.Valid(), "kinds.go explains %q, which core does not accept", k)
	}
	require.Len(t, kindGlossary, len(core.MemoryKinds))
	require.Empty(t, kindGloss("bogus"))
}

// A kind explains itself wherever it shows: under its group's heading in a
// project's list, on the kind's row of the Library's rail, and in the reader
// and the peek. A row of the list names its kind without the line: a page
// holds fifty rows, and the same few lines once a row were its weight.
func TestLibKindChipsExplainThemselves(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	m := writeMemory(t, mgr, core.KindStage, "pay", "launch-stage", "where the launch stands")
	gloss := kindGloss(string(core.KindStage))
	chip := `<span class="mem-kind" data-memory-kind="stage" title="` + gloss + `">stage</span>`

	project := getHTMLBody(t, mux, "/console/memories?project=pay")
	require.Contains(t, project, `<h2 id="ml-gh-stage">Stages</h2><p class="ml-gloss">`+gloss+`</p>`, "a kind group's heading")
	flat := getHTMLBody(t, mux, "/console/memories")
	require.Contains(t, flat, string(memKindRow(core.KindStage)), "a row's kind: the word, no line")
	require.NotContains(t, flat, chip, "no row carries the line")
	require.Contains(t, flat, `title="`+gloss+`"><i class="kdot" data-kind="stage"></i>stage<span class="n">1</span></a>`, "the kind chip")
	reader := getPeek(t, mux, "/console/memories/"+m.ID+"?peek=1").Body.String()
	require.Contains(t, reader, chip, "the reader's kind")
	peek := getPeek(t, mux, "/console/memories/"+m.ID+"?peek=1").Body.String()
	require.Contains(t, peek, chip)
}

// The kind colors paint the kind dots only. A bare [data-kind="..."] rule
// also matched the one list's kind chip (it carries data-kind for its
// accent), filled it with the kind's color under a word in that same
// color, and left a solid blob nobody could read. Each kind sets --kind in
// one place, for the dots of the charts and filters (.kdot) and of the kind's
// word (.mem-kind), and only a dot, a mark or a rule reads it: a kind is never
// the color of a word or the fill of a chip, where a status goes.
func TestConsoleCSS_KindColorsPaintOnlyTheDots(t *testing.T) {
	css := string(consoleCSS)
	for _, k := range core.MemoryKinds {
		require.Equal(t, 1, strings.Count(css, "\n[data-memory-kind=\""+string(k)+"\"], .kdot[data-kind=\""+string(k)+"\"] { --kind: var(--k-"+string(k)+"); }\n"),
			"one rule gives kind %s its color", k)
	}
	require.Equal(t, len(core.MemoryKinds), strings.Count(css, "{ --kind: "), "no other rule sets a kind's color")
	require.Equal(t, len(core.MemoryKinds), strings.Count(css, "[data-memory-kind=\""), "no rule draws one kind its own way")
	rule := func(selector string) string {
		t.Helper()
		i := strings.Index(css, "\n"+selector+" {")
		require.GreaterOrEqual(t, i, 0, "no %s rule", selector)
		return css[i : i+strings.Index(css[i:], "}")]
	}
	word := rule(".mem-kind")
	require.Contains(t, word, "color: var(--ink-2);", "the kind's word reads in ink")
	require.NotContains(t, word, "background", "the word sits on the page's own ground: a dot, not a chip")
	require.NotContains(t, word, "--kind")
	require.Contains(t, rule(".mem-kind::before, .ml-group[data-memory-kind] .ml-group-hd h2::before"), "background: var(--kind, var(--muted));", "the dot wears the kind's color")
	require.Regexp(t, `(?s)\.search-kind::before, [^{]*\{[^}]*background: var\(--search-accent\);`, css, "a search result's kind has its dot too")
	require.NotContains(t, css, ".search-breakdown span, .search-kind { color:", "and its word reads in ink")
	chip := rule(".lib-tab .ml-chip")
	require.NotContains(t, chip, "--k-", "a kind chip's color is its dot's")
	require.NotContains(t, css, ".ri-kind", "the rail's kind chip went with the rail")
	require.NotContains(t, css, ".ml-kind {", "a row's kind is the kit's part")
	require.NotContains(t, css, ".item-kind", "so is a memory page's")
}

// Every page and peek that names a memory's kind draws the kit's part: the
// kind's word behind its dot, so a kind added to core needs no template.
func TestLibKindMarkupIsOnePart(t *testing.T) {
	require.Equal(t, `<span class="mem-kind" data-memory-kind="gotcha" title="`+kindGloss("gotcha")+`">gotcha</span>`, string(memKind(core.KindGotcha)))
	require.Equal(t, `<span class="mem-kind" data-memory-kind="&lt;b&gt;">&lt;b&gt;</span>`, string(memKind("<b>")), "a kind core does not know keeps its word, escaped")
	require.Empty(t, memKind(""), "a memory with no kind draws nothing")
	require.Equal(t, `<span class="mem-kind" data-memory-kind="gotcha">gotcha</span>`, string(memKindRow(core.KindGotcha)), "a dense list's row: the word and the dot, no tooltip")

	db, mgr, mux := newConsoleWithFiles(t)
	_, err := store.EnsureProject(t.Context(), db, "pay", "pay")
	require.NoError(t, err)
	m := writeMemory(t, mgr, core.KindRunbook, "pay", "rotate-keys", "how the keys rotate")
	// The reader draws the part with its line, a list's rows the row part.
	for path, want := range map[string]string{
		"/console/memories":                     string(memKindRow(core.KindRunbook)),
		"/console/memories/" + m.ID + "?peek=1": string(memKind(core.KindRunbook)),
		"/console/projects/pay?tab=memories":    string(memKindRow(core.KindRunbook)),
	} {
		require.Contains(t, getPeek(t, mux, path).Body.String(), want, "%s draws the kind its own way", path)
	}
	require.NoError(t, fs.WalkDir(templateFS, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := templateFS.ReadFile(path)
		if err != nil {
			return err
		}
		require.NotRegexp(t, `class="(kind|badge|ml-kind|item-kind)[^"]*"[^>]*>\{\{\$?(memory)?\.(Memory\.)?(MemoryKind|KindGloss)`, string(b), "%s: use memKind", path)
		require.NotContains(t, string(b), ".KindGloss", "%s: memKind carries the glossary line", path)
		return nil
	}))
}
