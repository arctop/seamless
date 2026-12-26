package console

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

var hrTags = regexp.MustCompile(`<[^>]+>`)

// hrLead is a held card's lead, by hold id: what the card opens on.
func hrLead(t *testing.T, page, id string) string {
	t.Helper()
	at := strings.Index(page, `data-hold="`+id+`"`)
	require.NotEqual(t, -1, at, "no card for %s", id)
	card := page[at:]
	card = card[:strings.Index(card, "</article>")]
	start := strings.Index(card, `<div class="held-lead" data-held-lead>`)
	require.NotEqual(t, -1, start, "the card has no lead")
	end := strings.Index(card[start:], `<details class="held-preview-box`)
	require.NotEqual(t, -1, end, "the raw file follows the lead")
	return card[start : start+end]
}

// hrHoldPlanted holds a memory write with a hidden character and a secret
// planted in both its description and its body.
func hrHoldPlanted(t *testing.T, f heldFixture, hidden, key string) store.HeldWrite {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	mem := core.Memory{ID: id, Kind: core.KindConstraint, Name: "planted-rule", Project: "app",
		Description: "Rotate with " + key + " " + hidden + " weekly",
		Body:        "Step one: " + hidden + ".\n\nThe token is " + key + ".\n",
		Created:     now, Updated: now, ValidFrom: now}
	content, err := files.RenderMemory(mem)
	require.NoError(t, err)
	h, err := f.scr.Hold(context.Background(), store.HeldWrite{
		Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: id, Project: "app",
		Name: mem.Name, MemoryKind: core.KindConstraint, Content: content,
		Reasons: []string{"unicode.zero_width", "secret.github_token"},
		Detail:  map[string]string{"path": files.MemoryRelPath("app", mem.Name)},
	})
	require.NoError(t, err)
	return h
}

// While write screening is on, held writes are Review's first section, each
// card opening on what the write says: its description and its body as
// text, the raw file folded below. A hidden character and a secret planted in
// both read in the lead exactly as they do in the raw view: spelled out,
// redacted, marked, and never raw. Release and Discard decide it from there
// and land back on Review, Discard still asks, and lockdown is one press away.
func TestHeldReview_LeadsWithWhatTheWriteSays(t *testing.T) {
	f := newHeldConsole(t, config.Features{Screening: true}, "basic")
	// The daemon's wiring: the service knows the feature is on.
	f.scr = screening.New(screening.Config{DB: f.db, Files: f.mgr, Events: events.NewRecorder(f.db),
		Enabled: func(context.Context) bool { return true }})
	f.mux = rewire(t, f)
	hidden := "visible" + string(rune(0x200B)) + "text"
	key := "ghp_" + strings.Repeat("Q1w2", 9)
	h := hrHoldPlanted(t, f, hidden, key)

	hiddenMark := `visible<mark class="held-mark" data-family="unicode" title="unicode.zero_width: ` +
		screening.Describe(screening.UnicodeZeroWidth) + `">[U+200B]</mark>text`
	secretMark := `<mark class="held-mark" data-family="secret" title="secret.github_token: ` +
		screening.Describe(screening.SecretGitHubToken) + `">[redacted secret]</mark>`

	for _, path := range []string{"/console/gardener", "/console/held"} {
		rr := getPeek(t, f.mux, path)
		require.Equal(t, http.StatusOK, rr.Code, path)
		page := rr.Body.String()
		require.NotContains(t, page, hidden, "%s: never the raw hidden character", path)
		require.NotContains(t, page, string(rune(0x200B)), path)
		require.NotContains(t, page, key, "%s: never the secret", path)

		lead := hrLead(t, page, h.ID)
		require.Contains(t, lead, "What the write says")
		desc := lead[strings.Index(lead, `<p class="held-lead-desc">`):]
		desc = desc[:strings.Index(desc, "</p>")]
		require.Contains(t, desc, secretMark, "%s: the description's secret is redacted and marked", path)
		require.Contains(t, desc, hiddenMark, "%s: the description's hidden character is spelled out and marked", path)
		require.NotContains(t, desc, "description:", "the lead says the description, not its key")
		body := lead[strings.Index(lead, `<div class="held-lead-body">`):]
		require.Contains(t, body, "Step one: "+hiddenMark+".", path)
		require.Contains(t, body, "The token is "+secretMark+".", path)
		require.NotContains(t, body, "---", "the frontmatter is the raw file's")

		// The raw file below treats them the same way: the lead's every mark
		// is one of the raw view's, cut from the same preview.
		raw := page[strings.Index(page, `data-hold="`+h.ID+`"`):]
		raw = raw[strings.Index(raw, `<pre class="held-preview">`):]
		raw = raw[:strings.Index(raw, "</pre>")]
		require.Equal(t, 2, strings.Count(raw, hiddenMark), path)
		require.Equal(t, 2, strings.Count(raw, secretMark), path)
		require.Equal(t, strings.Count(raw, "<mark "), strings.Count(lead, "<mark "), "%s: mark for mark", path)
		require.Contains(t, hrTags.ReplaceAllString(raw, ""), strings.TrimSpace(hrTags.ReplaceAllString(body, "")),
			"%s: the lead's body is the raw file's text, letter for letter", path)
		require.Regexp(t, `<details class="held-preview-box">\s*<summary>The raw file, as an agent would read it`, page,
			"%s: the raw file is folded", path)
		require.Contains(t, page, `data-confirm="Discard this held write? Nothing lands, and its text is erased."`, path)
	}

	// On Review the section leads, and its decisions come back to it.
	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	held := strings.Index(page, `<section class="kit-sec rv-held" id="rv-held"`)
	require.NotEqual(t, -1, held)
	if queue := strings.Index(page, `class="lib-layout"`); queue != -1 {
		require.Less(t, held, queue, "held writes come before the queue")
	}
	section := page[held:]
	section = section[:strings.Index(section, "</section>")]
	require.Contains(t, section, `data-lockdown="off"`)
	require.Contains(t, section, `action="/console/held/lockdown"`, "lockdown is one press away")
	require.Contains(t, section, `data-confirm="Turn lockdown on? Agents receive only confirmed or reviewed memories, and their changes to binding rules wait for you."`)
	require.Contains(t, section, `<a href="/console/held">Everything on Held writes</a>`)
	require.Equal(t, 3, strings.Count(section, `<input type="hidden" name="return" value="/console/gardener">`),
		"lockdown, Release and Discard each name Review")
	require.NotContains(t, getPeek(t, f.mux, "/console/held").Body.String(), `name="return"`, "on its own screen a card returns there")

	rr := postForm(f.mux, "/console/held/lockdown", "on=1&return=/console/gardener")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/gardener?notice="), rr.Header().Get("Location"))
	require.Contains(t, getPeek(t, f.mux, "/console/gardener").Body.String(), `<span class="badge warn">lockdown on</span>`)

	rr = postForm(f.mux, "/console/held/"+h.ID+"/discard", "return=/console/gardener")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/gardener?notice=Discarded"), rr.Header().Get("Location"))
	after := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.NotContains(t, after, `data-hold="`+h.ID+`"`)
	require.Contains(t, after, "Nothing is held.")

	// A return that names no console page lands on the Held screen.
	for _, bad := range []string{"https://example.com/", "//example.com/console/", "/elsewhere"} {
		rr = postForm(f.mux, "/console/held/lockdown", "on=0&return="+bad)
		require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/held?notice="), "%s: %s", bad, rr.Header().Get("Location"))
	}
}

// With write screening off and no restricted account, Review has no held
// section at all, and the lead's cut never invents text: a write with no
// frontmatter is body throughout, and one with no text has no lead.
func TestHeldReview_OffAndEdges(t *testing.T) {
	off := newHeldConsole(t, config.Features{}, "basic")
	require.NotContains(t, getPeek(t, off.mux, "/console/gardener").Body.String(), `id="rv-held"`)

	f := newHeldConsole(t, config.Features{Screening: true}, "basic")
	require.Nil(t, f.cs.heldLeadOf("", nil))
	lead := f.cs.heldLeadOf("just a body\nwith <b>markup</b>\n", nil)
	require.NotNil(t, lead)
	require.Empty(t, lead.Description)
	require.Equal(t, "just a body\nwith &lt;b&gt;markup&lt;/b&gt;", string(lead.Body), "escaped, as the raw view escapes it")
	lead = f.cs.heldLeadOf("---\nname: x\ndescription: says so\n---\n\nthe body\n", nil)
	require.Equal(t, "says so", string(lead.Description))
	require.Equal(t, "the body", string(lead.Body))
	// An unclosed frontmatter is not trusted to be one.
	lead = f.cs.heldLeadOf("---\ndescription: not a head\nbody\n", nil)
	require.Empty(t, lead.Description)
	require.Contains(t, string(lead.Body), "description: not a head")
}
