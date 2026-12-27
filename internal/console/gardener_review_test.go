package console

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/store"
)

// rvArchive files a background archive of a real memory with the pass's own
// reason, and returns both.
func rvArchive(t *testing.T, f gtFixture, project, name, reason string) (core.Memory, store.Proposal) {
	t.Helper()
	m := gtMemory(t, f, project, name, "body of "+name, "", time.Now().UTC().Add(-time.Hour))
	p, err := store.CreateProposal(f.ctx, f.db, store.ProposalArchive, map[string]any{
		"key": "archive:" + m.ID, "id": m.ID, "name": m.Name, "project": m.Project, "kind": string(m.Kind), "reason": reason,
	})
	require.NoError(t, err)
	return m, p
}

// rvFollow posts a form the way the in-place client does: it asks to follow
// the redirect itself, so the answer may name an Undo.
func rvFollow(mux *http.ServeMux, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set(followHeader, "1")
	return do(mux, req)
}

// rvGroup is one Review group's markup, by reason key.
func rvGroup(t *testing.T, page, key string) string {
	t.Helper()
	start := strings.Index(page, `<section class="rail-group rv-group" id="rg-`+key+`"`)
	require.NotEqual(t, -1, start, "no %s group", key)
	end := strings.Index(page[start:], "</section>")
	require.NotEqual(t, -1, end)
	return page[start : start+end]
}

var rvGroupIDs = regexp.MustCompile(`<section class="rail-group rv-group" id="rg-([a-z0-9-]+)"`)

// rvStatus reads a proposal's status.
func rvStatus(t *testing.T, f gtFixture, id string) string {
	t.Helper()
	p, ok, err := store.ProposalByID(f.ctx, f.db, id)
	require.NoError(t, err)
	require.True(t, ok)
	return p.Status
}

// A reason is a second level under the one taxonomy table: each belongs to a
// section the table lists, every proposal kind lands in a reason of its own
// section (or in one of the two that span sections), and the work record
// leads the rail.
func TestReviewReasons_SitUnderTheTaxonomy(t *testing.T) {
	seen := map[string]bool{}
	for _, rr := range reviewReasons {
		require.False(t, seen[rr.Key], "reason %s is listed twice", rr.Key)
		seen[rr.Key] = true
		require.NotEmpty(t, rr.One, rr.Key)
		require.NotEmpty(t, rr.Many, rr.Key)
		require.NotEmpty(t, rr.Icon, rr.Key)
		require.NotEmpty(t, string(icon(rr.Icon)), "reason %s names an icon the sprite lacks", rr.Key)
		if rr.Section == "" {
			require.Contains(t, []string{reasonFiled, reasonBefore}, rr.Key, "only these two span sections")
			require.Empty(t, rr.Verb, "%s is decided row by row", rr.Key)
			continue
		}
		_, ok := taxonomySection(rr.Section)
		require.True(t, ok, "reason %s names section %q, which the taxonomy lacks", rr.Key, rr.Section)
		require.NotEmpty(t, rr.Verb, rr.Key)
		require.Contains(t, rr.All, "%d", rr.Key)
	}
	for _, kind := range store.ProposalKinds {
		c := proposalCard{Kind: kind}
		key := reviewReasonOf(c)
		rr := reviewReasonFor(key, sectionOfKind[kind])
		if rr.Section != "" {
			require.Equal(t, sectionOfKind[kind], rr.Section, "kind %s lands in a reason of another section", kind)
		}
	}
	require.Equal(t, "plans", reviewReasons[0].Section, "plans lead the rail")
	firstOther := 0
	for i, rr := range reviewReasons {
		if rr.Section != "plans" && rr.Section != "tasks" {
			firstOther = i
			break
		}
	}
	for _, rr := range reviewReasons[firstOther:] {
		require.NotContains(t, []string{"plans", "tasks"}, rr.Section, "the work record comes before everything else")
	}
}

// The rail groups by reason, then project; a row's first line is its
// subject and the group's head carries the verb; a long group starts folded;
// and ?format=json keeps the taxonomy's own order and shape.
func TestReview_GroupsByReasonThenProject(t *testing.T) {
	f := gtConsole(t)
	dropTask, _, stalled, _ := wgSeedWorkRecord(t, f)
	_, stageA := rvArchive(t, f, "example-ops", "freeze-window", "stage with status done, no update in 14d")
	_, stageB := rvArchive(t, f, "example-data", "cutover-stage", "stage with status done, no update in 14d")
	var quiet []store.Proposal
	for _, name := range []string{"q-one", "q-two", "q-three", "q-four", "q-five", "q-six", "q-seven"} {
		project := "example-ops"
		if strings.HasSuffix(name, "e") {
			project = "example-data"
		}
		_, p := rvArchive(t, f, project, name, "no activity in 90d")
		quiet = append(quiet, p)
	}
	keep := gtMemory(t, f, "example-ops", "deploy-window", "Tuesdays.", "", time.Now().UTC())
	drop := gtMemory(t, f, "example-ops", "deploy-days", "Tuesday.", "", time.Now().UTC())
	merge := gtMerge(t, f, keep, drop)

	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.Contains(t, page, "<title>Review &middot; Seamless</title>")
	require.Contains(t, page, `id="gardener-review-title">`+string(icon("sprout"))+`Review</h1>`)

	var order []string
	for _, m := range rvGroupIDs.FindAllStringSubmatch(page, -1) {
		order = append(order, m[1])
	}
	require.Equal(t, []string{"stalled-plan", "empty-plan", "done-task", "stale-task", "finished-stage", "quiet", "duplicate"}, order,
		"plans and tasks first, then memory cleanup, each reason once")

	stages := rvGroup(t, page, "finished-stage")
	require.Contains(t, stages, "2 finished stages</h2>")
	require.Contains(t, stages, ">Archive all 2</button>", "the head carries the group's decision")
	require.Contains(t, stages, `data-confirm="Applies all 2 finished stages. One Undo takes them back, and each can be undone from the decision history."`,
		"a decision over several asks in the page")
	require.Contains(t, stages, `<span class="rv-subject">freeze-window</span>`, "a row's first line is its subject")
	require.NotContains(t, stages, "Archive memory", "the verb is the group's, never the row's")
	require.Less(t, strings.Index(stages, `<h3 class="rv-proj">example-data</h3>`), strings.Index(stages, `<h3 class="rv-proj">example-ops</h3>`),
		"then by project")
	require.Less(t, strings.Index(stages, `<h3 class="rv-proj">example-data</h3>`), strings.Index(stages, "cutover-stage"))
	for _, p := range []store.Proposal{stageA, stageB} {
		require.Contains(t, stages, `name="id" value="`+p.ID+`"`, "the decision names the rows shown")
	}
	require.NotContains(t, stages, "<details", "a short group shows its rows")

	q := rvGroup(t, page, "quiet")
	require.Contains(t, q, "7 quiet for 90 days</h2>")
	require.Contains(t, q, `<details class="rv-fold" id="rgl-quiet"><summary>Each of the 7, by project</summary>`, "a long group starts folded")
	require.Contains(t, q, ">Archive all 7</button>")
	require.Equal(t, 7, strings.Count(q, `class="rail-item rv-row`))

	require.Contains(t, rvGroup(t, page, "duplicate"), "1 duplicate</h2>")
	require.Contains(t, rvGroup(t, page, "duplicate"), `<span class="rv-subject">deploy-window</span><span class="rv-note">and deploy-days</span>`)
	require.Contains(t, rvGroup(t, page, "done-task"), ">Mark done</button>", "one row: the verb alone")
	require.NotContains(t, rvGroup(t, page, "done-task"), "data-confirm=\"Applies", "a single undoable apply asks nothing")
	require.Contains(t, rvGroup(t, page, "stalled-plan"), `<span class="rv-subject">Roll out the export</span>`)

	// The list URL opens the first row of the rail: the work record's.
	require.Contains(t, page, `data-auto-url="/console/gardener/`+stalled.ID+`"`)
	// The group that holds the reader's row is open, however long.
	open := getPeek(t, f.mux, "/console/gardener/"+quiet[3].ID).Body.String()
	require.Contains(t, rvGroup(t, open, "quiet"), `<details class="rv-fold" id="rgl-quiet" open>`)

	// The JSON is the CLI's: the taxonomy's order (cleanup before plans and
	// tasks), newest first within a section, and no key of the rail's.
	var got struct {
		Cards []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"cards"`
		PendingCount int `json:"pendingCount"`
	}
	raw := getPeek(t, f.mux, "/console/gardener?format=json").Body.String()
	require.NoError(t, json.Unmarshal([]byte(raw), &got))
	require.Equal(t, 14, got.PendingCount)
	require.Equal(t, merge.ID, got.Cards[0].ID, "cleanup leads the JSON, newest first, as before")
	require.Equal(t, "archive", got.Cards[1].Kind)
	require.Equal(t, dropTask.ID, got.Cards[len(got.Cards)-1].ID, "tasks close it, the oldest last")
	for _, key := range []string{`"review`, `"subject`, `"projectHead`, `"groupLabel`, `"nextId`, `"held"`} {
		require.NotContains(t, raw, key, "the JSON carries no key of the rail's")
	}
}

// A group's decision applies the ids its form named and no others, says what
// it skipped, and one Undo takes the whole group back: each proposal through
// the service's own Undo, so one the world moved past stays decided, whole,
// and the answer says so.
func TestReview_GroupDecisionAndOneUndo(t *testing.T) {
	f := gtConsole(t)
	memA, a := rvArchive(t, f, "example-ops", "freeze-window", "stage with status done, no update in 14d")
	memB, b := rvArchive(t, f, "example-ops", "cutover-stage", "stage with status done, no update in 14d")
	_, late := rvArchive(t, f, "example-ops", "late-stage", "stage with status done, no update in 14d")
	form := "group=cleanup&reason=finished-stage&id=" + a.ID + "&id=" + b.ID

	// Without script: the notice says where each undo is, and names no Undo.
	rr := postForm(f.mux, "/console/gardener/group/apply", form)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	_, param, msg := gtLocation(t, rr)
	require.Equal(t, "notice", param, msg)
	require.Equal(t, "Applied 2 finished stages. Undo any of them from the decision history.", msg)
	require.Empty(t, rr.Header().Get(undoHeader))
	require.Equal(t, store.ProposalPending, rvStatus(t, f, late.ID), "a proposal the form did not name is never applied")
	for _, m := range []core.Memory{memA, memB} {
		got, ok, err := store.MemoryByID(f.ctx, f.db, m.ID)
		require.NoError(t, err)
		require.True(t, ok)
		require.NotNil(t, got.InvalidAt, "%s is archived", m.Name)
	}
	// Take both back one by one, to apply them again the client's way.
	for _, p := range []store.Proposal{a, b} {
		require.Equal(t, http.StatusSeeOther, post(f.mux, "/console/gardener/"+p.ID+"/undo").Code)
	}

	rr = rvFollow(f.mux, "/console/gardener/group/apply", form)
	require.Equal(t, http.StatusNoContent, rr.Code)
	loc, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	require.Equal(t, "Applied 2 finished stages.", loc.Query().Get("notice"), "the toast carries the Undo, so the notice names no other")
	undo, err := url.Parse(rr.Header().Get(undoHeader))
	require.NoError(t, err)
	require.Equal(t, "/console/gardener/group/undo", undo.Path, "one Undo for the whole group")
	require.Equal(t, []string{a.ID, b.ID}, undo.Query()["id"], "it names what the decision resolved, and nothing else")
	for _, p := range []store.Proposal{a, b} {
		got, _, err := store.ProposalByID(f.ctx, f.db, p.ID)
		require.NoError(t, err)
		require.Equal(t, store.ProposalApplied, got.Status)
		require.Equal(t, gardener.ByOwner, got.ResolvedBy)
		require.NotNil(t, gtEvent(t, f, p.ID, "apply"), "each apply keeps its own event")
	}

	// The world moves past one of them: the owner restores that memory by
	// hand, so its apply has nothing left to invert.
	restored, ok, err := store.MemoryByID(f.ctx, f.db, memB.ID)
	require.NoError(t, err)
	require.True(t, ok)
	restored.InvalidAt = nil
	_, err = f.mgr.WriteMemory(f.ctx, restored)
	require.NoError(t, err)

	rr = rvFollow(f.mux, undo.Path, undo.RawQuery)
	require.Equal(t, http.StatusNoContent, rr.Code)
	require.Empty(t, rr.Header().Get(undoHeader), "an Undo's answer offers no Undo")
	loc, err = url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	require.Contains(t, loc.Query().Get("error"), "Restored 1 of 2 to the queue. 1 stays decided: ", "what it skipped, and why")
	require.Equal(t, store.ProposalPending, rvStatus(t, f, a.ID))
	require.Equal(t, store.ProposalApplied, rvStatus(t, f, b.ID), "a refused undo leaves its proposal decided, whole")

	// Refusals, each before anything is restored.
	require.Equal(t, http.StatusBadRequest, postForm(f.mux, "/console/gardener/group/undo", "").Code)
	require.Equal(t, http.StatusNotFound, postForm(f.mux, "/console/gardener/group/undo", "id=NOSUCH").Code)
	many := url.Values{}
	for range maxGroupUndo + 1 {
		id, err := core.NewID()
		require.NoError(t, err)
		many.Add("id", id)
	}
	require.Equal(t, http.StatusBadRequest, postForm(f.mux, "/console/gardener/group/undo", many.Encode()).Code)
	require.False(t, offerGroupUndo(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/x", nil), []string{a.ID}),
		"a request that does not follow gets no Undo to press")
}

// The batch is taken back last applied first: a later decision may stand on an
// earlier one, and undone in the order they were made the first would refuse.
func TestReview_GroupUndoRunsBackward(t *testing.T) {
	f := gtConsole(t)
	m, archive := rvArchive(t, f, "example-ops", "freeze-window", "stage with status done, no update in 14d")
	kind := m.Kind
	rekind, err := store.CreateProposal(f.ctx, f.db, store.ProposalRekind, map[string]any{
		"key": "rekind:" + m.ID + ":convention", "id": m.ID, "name": m.Name, "project": m.Project,
		"from": string(kind), "to": string(core.KindConvention), "rationale": "a local choice",
	})
	require.NoError(t, err)
	require.NotEqual(t, core.KindConvention, kind)
	ids := url.Values{}
	for _, p := range []store.Proposal{rekind, archive} {
		require.Equal(t, http.StatusSeeOther, post(f.mux, "/console/gardener/"+p.ID+"/apply").Code)
		require.Equal(t, store.ProposalApplied, rvStatus(t, f, p.ID))
		ids.Add("id", p.ID)
	}
	rr := rvFollow(f.mux, "/console/gardener/group/undo", ids.Encode())
	require.Equal(t, http.StatusNoContent, rr.Code)
	loc, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	require.Equal(t, "Restored 2 proposals to the queue.", loc.Query().Get("notice"), loc.Query().Get("error"))
	got, ok, err := store.MemoryByID(f.ctx, f.db, m.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Nil(t, got.InvalidAt)
	require.Equal(t, kind, got.Kind)
}

// A group that holds a proposal that may not be applied in bulk offers no
// decision on its head, only Dismiss, and says why; the route still refuses
// the whole batch before anything applies.
func TestReview_ABlockedGroupIsDecidedRowByRow(t *testing.T) {
	f := gtConsole(t)
	_, err := store.EnsureProject(f.ctx, f.db, "example-legal", "example-legal")
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(f.ctx, f.db, "example-legal", core.IsolationConfidential))
	fenced, err := store.CreateProposal(f.ctx, f.db, store.ProposalToolError, map[string]any{
		"key": "tool_error:example-legal:1", "project": "example-legal", "surface": "tool", "name": "tasks_add",
		"error_count": 3.0, "session_count": 2.0, "suggested_title": "tasks_add: unknown parameter <v>",
	})
	require.NoError(t, err)
	open, err := store.CreateProposal(f.ctx, f.db, store.ProposalToolError, map[string]any{
		"key": "tool_error:example-ops:1", "project": "example-ops", "surface": "tool", "name": "notes_read",
		"error_count": 3.0, "session_count": 2.0, "suggested_title": "notes_read: no such note",
	})
	require.NoError(t, err)

	g := rvGroup(t, getPeek(t, f.mux, "/console/gardener").Body.String(), "tool-error")
	require.Contains(t, g, "2 recurring errors</h2>")
	require.NotContains(t, g, `action="/console/gardener/group/apply"`)
	require.Contains(t, g, `<span class="rv-blocked" title="Not decided as a group: of one of them, it touches a project fenced since it was proposed.`)
	require.Contains(t, g, `formaction="/console/gardener/group/dismiss"`)

	_, param, msg := gtLocation(t, postForm(f.mux, "/console/gardener/group/apply",
		"group=errors&reason=tool-error&id="+open.ID+"&id="+fenced.ID))
	require.Equal(t, "error", param)
	require.Contains(t, msg, "Nothing was applied")
	require.Equal(t, store.ProposalPending, rvStatus(t, f, open.ID), "nothing of a refused batch applies")
}

// Dismiss on a group's head dismisses the rows the form named, skips one
// decided meanwhile, leaves one that arrived later, and offers one Undo.
func TestReview_GroupDismissNamesItsRows(t *testing.T) {
	f := gtConsole(t)
	_, a := rvArchive(t, f, "example-ops", "q-one", "no activity in 90d")
	_, b := rvArchive(t, f, "example-ops", "q-two", "no activity in 90d")
	_, late := rvArchive(t, f, "example-ops", "q-late", "no activity in 90d")
	wanted, err := store.CreateProposal(f.ctx, f.db, store.ProposalMemoryWanted, map[string]any{
		"key": "memory_wanted:example-ops:x", "project": "example-ops", "suggested_title": "x", "miss_count": 2.0,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusSeeOther, post(f.mux, "/console/gardener/"+b.ID+"/dismiss").Code)

	// An id of another section is refused before anything is dismissed.
	require.Equal(t, http.StatusBadRequest,
		postForm(f.mux, "/console/gardener/group/dismiss", "group=cleanup&id="+a.ID+"&id="+wanted.ID).Code)
	require.Equal(t, store.ProposalPending, rvStatus(t, f, a.ID))
	require.Equal(t, http.StatusNotFound, postForm(f.mux, "/console/gardener/group/dismiss", "group=cleanup&id=NOSUCH").Code)

	rr := rvFollow(f.mux, "/console/gardener/group/dismiss", "group=cleanup&reason=quiet&id="+a.ID+"&id="+b.ID)
	require.Equal(t, http.StatusNoContent, rr.Code)
	loc, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	require.Equal(t, "Dismissed 1 quiet memory. Skipped 1 already decided.", loc.Query().Get("notice"))
	require.Equal(t, "/console/gardener/group/undo?id="+a.ID, rr.Header().Get(undoHeader))
	require.Equal(t, store.ProposalDismissed, rvStatus(t, f, a.ID))
	require.Equal(t, store.ProposalPending, rvStatus(t, f, late.ID), "a proposal the form did not name stays")

	// The groups that span sections name their rows and no section.
	rr = postForm(f.mux, "/console/gardener/group/dismiss", "reason=from-nowhere&id="+late.ID+"&id="+wanted.ID)
	_, param, msg := gtLocation(t, rr)
	require.Equal(t, "notice", param, msg)
	require.Equal(t, "Dismissed 2 proposals. Undo any of them from the decision history.", msg)

	// The older forms keep working: a whole section, and a whole plan.
	require.Equal(t, http.StatusBadRequest, postForm(f.mux, "/console/gardener/group/dismiss", "").Code)
}

// The chat-model kinds stay appliable while one waits: a digest and a
// consolidation the owner once asked for in words are one group, "From
// before", decided row by row with their own confirms; what an agent files
// is its own group.
func TestReview_FromBeforeAndFiledByAgents(t *testing.T) {
	f := gtConsole(t)
	mk := func(kind string, payload map[string]any) store.Proposal {
		p, err := store.CreateProposal(f.ctx, f.db, kind, payload)
		require.NoError(t, err)
		return p
	}
	digest := mk(store.ProposalDigest, map[string]any{
		"key": "digest:example-ops:2026-10", "project": "example-ops", "month": "2026-10", "session_count": 4.0,
		"title": "October in example-ops", "body": "# October",
	})
	consolidate := mk(store.ProposalConsolidate, map[string]any{
		"key": "consolidate:a|b", "name": "unified", "kind": "runbook", "project": "example-ops", "source": "request",
		"request_text": "fold the deploy notes", "description": "unified", "body": "# Unified",
		"sources": []any{map[string]any{"id": "A", "name": "a"}},
	})
	filed := mk(store.ProposalArchive, map[string]any{
		"key": "archive:FILED", "id": "FILED", "name": "old-runbook", "project": "example-ops", "kind": "runbook",
		"source": "request", gardener.PayloadProposedBy: gardener.ByAgent, "reason": "superseded by the new runbook",
	})

	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	var order []string
	for _, m := range rvGroupIDs.FindAllStringSubmatch(page, -1) {
		order = append(order, m[1])
	}
	require.Equal(t, []string{reasonFiled, reasonBefore}, order, "what agents filed, then what is left from before, last")

	before := rvGroup(t, page, reasonBefore)
	require.Contains(t, before, "From before</h2>")
	require.NotContains(t, before, `action="/console/gardener/group/apply"`, "no decision over kinds that do not share one")
	require.Contains(t, before, `<form class="rv-decide" method="post" action="/console/gardener/group/dismiss">`)
	require.NotContains(t, before, `name="group"`, "it spans sections, so it names its rows alone")
	for _, p := range []store.Proposal{digest, consolidate} {
		require.Contains(t, before, `name="id" value="`+p.ID+`"`)
	}
	require.Contains(t, before, `<span class="rv-subject">unified</span><span class="rv-note">Consolidate 1 memory</span>`,
		"each row says its own verb there")
	require.Contains(t, before, `<span class="rv-subject">October in example-ops</span><span class="rv-note">Publish digest</span>`)

	agents := rvGroup(t, page, reasonFiled)
	require.Contains(t, agents, "1 filed by an agent</h2>")
	require.Contains(t, agents, `name="id" value="`+filed.ID+`"`)
	require.Contains(t, agents, `<span class="rv-note">Archive memory</span>`)

	// Its own confirm: a consolidation cannot be undone, and still asks.
	reader := getPeek(t, f.mux, "/console/gardener/"+consolidate.ID+"?reader=1").Body.String()
	require.Contains(t, reader, `data-confirm="This cannot be undone from the console."`)
	require.Contains(t, reader, `action="/console/gardener/`+consolidate.ID+`/apply"`, "it stays appliable")
}

// The head is one line (count, last pass, what was not checked), the reader's
// title is the subject, and Apply and Dismiss sit in the reader's pinned
// footer with the row keys.
func TestReview_HeadReaderAndBadge(t *testing.T) {
	f := gtConsole(t)
	_, p := rvArchive(t, f, "example-ops", "freeze-window", "stage with status done, no update in 14d")
	page := getPeek(t, f.mux, "/console/gardener").Body.String()

	head := page[strings.Index(page, `<header class="mv2-bar rv-bar">`):]
	head = head[:strings.Index(head, "</header>")]
	require.Contains(t, head, `<strong>1</strong>waits on you`)
	require.Contains(t, head, `id="gardener-contract"`)
	require.NotContains(t, head, "data-seam-query", "no filter rows in the head")
	require.NotContains(t, page, `class="gardener-tools"`)
	require.NotContains(t, page, `class="rail-overview"`)
	require.Contains(t, page, `<div class="rail-groups" id="rv-rail" data-rows>`, "the rail is a list of the one row model")
	require.Contains(t, page, `id="rg-finished-stage" data-row tabindex="-1"`, "a group is a row")
	require.Contains(t, page, `id="ri-`+p.ID+`" href="/console/gardener/`+p.ID+`" data-row`, "and so is each proposal, by its id")

	reader := getPeek(t, f.mux, "/console/gardener/"+p.ID+"?reader=1").Body.String()
	require.Contains(t, reader, `<span class="kind">Archive a memory</span>`)
	require.Regexp(t, `<h2 class="reader-title"><span class="gardener-sheet-icon">.*</span>freeze-window</h2>`, reader)
	footer := reader[strings.Index(reader, `<footer class="gardener-reader-actions">`):]
	require.Contains(t, footer, `data-reader-key="a"`)
	require.Contains(t, footer, `data-reader-key="x"`)
	css := string(consoleStyles())
	require.Contains(t, css, ".gardener-sheet > .gardener-reader-actions { position: sticky; bottom: 12px;",
		"the decision bar is pinned under the evidence")

	// The badge: quiet (tend), one predicate, never in Home's number.
	var entry screen
	for _, sc := range screens {
		if sc.ID == "gardener" {
			entry = sc
		}
	}
	require.Equal(t, "Review", entry.Label)
	require.Equal(t, "/console/gardener", entry.Href, "at the address it has")
	require.Equal(t, "g", entry.Key)
	require.Equal(t, badgeTend, entry.BadgeKind)
	require.Equal(t, "proposals", entry.Badge)
	for _, kind := range ownerneeds.Kinds {
		require.NotContains(t, kind, "proposal", "Home's head counts no proposal")
	}
	n, err := store.CountPendingProposals(f.ctx, f.db)
	require.NoError(t, err)
	require.Contains(t, page, `<span class="count" data-badge="tend" title="Proposals waiting for your review">`+strconv.Itoa(n)+`</span>`)
}
