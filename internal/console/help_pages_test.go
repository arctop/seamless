package console

import (
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	docssrc "github.com/arctop/seamless/docs-src"
)

// helpBookFor is the guide the binary carries.
func helpBookFor(t *testing.T) *helpBook {
	t.Helper()
	book, err := help()
	require.NoError(t, err)
	return book
}

// helpEveryText renders everything Help can answer with: each page whole, and
// each of its parts on its own.
func helpEveryText(book *helpBook, visit func(where string, text helpText)) {
	for _, at := range book.Order {
		p := book.Pages[at]
		visit(p.Path, book.whole(p, 2))
		for i := range p.Parts {
			visit(p.Path+"#"+p.Parts[i].ID, book.part(p, i, 3))
		}
	}
}

// Every embedded page comes out as clean HTML: none of the documentation
// site's own markup, no markdown left as text, no heading twice under one
// anchor.
func TestHelpPages_RenderClean(t *testing.T) {
	book := helpBookFor(t)
	require.Contains(t, book.Pages, "reference/console")
	require.Contains(t, book.Pages, "concepts", "a folder's own page is the folder's address")
	code := regexp.MustCompile(`(?s)<(pre|code)[^>]*>.*?</(pre|code)>`)
	left := regexp.MustCompile(`(?m):::|generate here|<!--|&lt;(div|span|figure|details|summary|br|p|a|small|strong)\b|&lt;/|\]\(|\{#|^#{2,6} |\*\*`)
	helpEveryText(book, func(where string, text helpText) {
		prose := code.ReplaceAllString(string(text.HTML), "")
		require.Empty(t, left.FindString(prose), "%s: markup left in the text", where)
		require.NotContains(t, prose, `href="#`, "%s: a bare anchor closes the reading panel", where)
	})
	for _, p := range book.Pages {
		require.NotEmpty(t, p.Title, p.Path)
		require.NotEmpty(t, p.Description, p.Path)
		seen := map[string]bool{}
		for _, part := range p.Parts {
			require.NotEmpty(t, part.ID, "%s: %s", p.Path, part.Name)
			require.False(t, seen[part.ID], "%s has #%s twice", p.Path, part.ID)
			seen[part.ID] = true
			require.NotContains(t, part.Name, "`", "%s: %s", p.Path, part.ID)
		}
	}
}

// Every link of the guide leads somewhere: inside Help to a page and an anchor
// that exist, or to the documentation website, and then the page it names is
// in docs-src and the link says where it goes.
func TestHelpPages_LinksLeadSomewhere(t *testing.T) {
	book := helpBookFor(t)
	link := regexp.MustCompile(`(?s)<a href="([^"]*)"([^>]*)>(.*?)</a>`)
	inside, away := 0, 0
	check := func(where, href, attrs, words string) {
		href = html.UnescapeString(href)
		if rest, ok := strings.CutPrefix(href, helpPath+"/"); ok {
			inside++
			at, id, _ := strings.Cut(rest, "?s=")
			p, ok := book.Pages[at]
			require.True(t, ok, "%s links to %s, which Help does not have", where, href)
			if id != "" {
				_, ok = p.at(id)
				require.True(t, ok, "%s links to %s: no such section", where, href)
			}
			require.NotContains(t, attrs, "_blank", "%s: %s stays in Help", where, href)
			return
		}
		require.Contains(t, attrs, `target="_blank"`, "%s: %s leaves the console", where, href)
		require.Contains(t, attrs, `rel="noopener`, "%s: %s", where, href)
		if rest, ok := strings.CutPrefix(href, helpSite); ok {
			away++
			require.Contains(t, words, "(website)", "%s: %s leaves without saying so", where, href)
			at, _, _ := strings.Cut(rest, "#")
			at = strings.Trim(at, "/")
			if at == "" {
				return
			}
			_, err := os.Stat(filepath.Join("..", "..", "docs-src", at+".md"))
			if err != nil {
				_, err = os.Stat(filepath.Join("..", "..", "docs-src", at, "index.md"))
			}
			require.NoError(t, err, "%s links to %s, which the site does not have", where, href)
		}
	}
	helpEveryText(book, func(where string, text helpText) {
		for _, m := range link.FindAllStringSubmatch(string(text.HTML), -1) {
			check(where, m[1], m[2], m[3])
		}
		for _, ref := range text.Parts {
			check(where, ref.Href, "", ref.Name)
		}
	})
	require.Greater(t, inside, 500)
	require.Greater(t, away, 50)
}

// The anchors are the site's: a link written for the documentation, with its
// #, finds the same section in Help. Each root-absolute link with an anchor
// that any page of docs-src/ writes to an embedded page resolves here.
func TestHelpPages_AnchorsAreTheSitesOwn(t *testing.T) {
	book := helpBookFor(t)
	link := regexp.MustCompile(`\]\((/[^)#\s]*)?#([^)\s]+)\)`)
	checked := 0
	require.NoError(t, fs.WalkDir(docssrc.Help, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(docssrc.Help, name)
		require.NoError(t, err)
		self := strings.TrimSuffix(strings.TrimSuffix(name, ".md"), "/index")
		for _, m := range link.FindAllStringSubmatch(string(raw), -1) {
			at := strings.Trim(m[1], "/")
			if at == "" {
				at = self
			}
			p, ok := book.Pages[at]
			if !ok {
				continue
			}
			checked++
			_, ok = p.at(m[2])
			require.True(t, ok, "%s links to %s#%s: no such section", name, at, m[2])
		}
		return nil
	}))
	require.Greater(t, checked, 200)
}

// What is in the binary, in bytes: a page added to docs-src/docssrc.go, or
// one that grows by a lot, is a decision to look at, not an accident.
func TestHelpPages_WhatIsEmbedded(t *testing.T) {
	const most = 1_100_000
	sum := 0
	require.NoError(t, fs.WalkDir(docssrc.Help, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		require.True(t, strings.HasSuffix(name, ".md"), "%s is no page", name)
		require.NotEqual(t, "changelog.md", name)
		raw, err := fs.ReadFile(docssrc.Help, name)
		sum += len(raw)
		return err
	}))
	t.Logf("the guide in the binary: %d bytes, %d pages", sum, len(helpBookFor(t).Pages))
	require.LessOrEqual(t, sum, most)
}

// Asked for one section, Help answers with that section: what the panel draws
// is a few KB, and nothing it can ask for is a whole reference. The longest is
// the console reference's table of every write, one section with no parts.
func TestHelpPages_APartIsShort(t *testing.T) {
	book := helpBookFor(t)
	longest, which, sum, n := 0, "", 0, 0
	for _, p := range book.Pages {
		for i := range p.Parts {
			size := len(book.part(p, i, 3).HTML)
			sum, n = sum+size, n+1
			if size > longest {
				longest, which = size, p.Path+"#"+p.Parts[i].ID
			}
		}
	}
	t.Logf("%d parts, %d bytes on average, the longest %s with %d", n, sum/n, which, longest)
	require.LessOrEqual(t, longest, 72<<10, which)
}
