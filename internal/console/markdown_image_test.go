package console

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// Text an agent wrote draws no image on any page that shows it: a memory and
// a note whose bodies link images of another address, as markdown and as raw
// HTML, come back with a link in place of each and no <img> at all, in the
// page, the reading panel's fragment and the reader. The console's own markup
// holds no <img> either, so the whole answer is searched. internal/markdown's
// image_test.go holds the rule itself; this holds that the console's pages
// are drawn through it.
func TestMarkdownImage_AgentTextDrawsNoImage(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	body := "## Probe\n\n![probe](https://tracker.example/p.png) and ![](//tracker.example/q.png)\n\n" +
		"[![badge](https://tracker.example/b.svg)](https://example.com/build)\n\n" +
		`<img src="https://tracker.example/r.png" alt="raw">` + "\n"

	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	m, err := mgr.WriteMemory(context.Background(), core.Memory{
		ID: id, Kind: core.KindGotcha, Name: "image-probe", Description: "a body with images",
		Project: "example-ops", Body: body, Created: now, Updated: now, ValidFrom: now,
	})
	require.NoError(t, err)
	n := writeNote(t, mgr, "example-ops", "image-probe", "Image probe", body)

	for _, path := range []string{
		"/console/memories/" + m.ID,
		"/console/memories/" + m.ID + "?peek=1",
		"/console/memories/" + m.ID + "?reader=1",
		"/console/notes/" + n.ID,
		"/console/notes/" + n.ID + "?peek=1",
		"/console/notes/" + n.ID + "?reader=1",
	} {
		page := getPage(t, mux, path)
		require.NotContains(t, strings.ToLower(page), "<img", path)
		require.NotContains(t, page, `src="https://tracker.example`, path)
		require.NotContains(t, page, `src="//tracker.example`, path)
		require.Contains(t, page, `<a href="https://tracker.example/p.png">probe</a>`, path)
		require.Contains(t, page, `<a href="//tracker.example/q.png">image</a>`, path)
		require.Contains(t, page, `<a href="https://example.com/build">badge</a>`, path)
	}
}
