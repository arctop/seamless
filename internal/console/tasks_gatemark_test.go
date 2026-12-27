package console

import (
	"database/sql"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// gmMark is the identity of the question a task's gate asks now, as every
// form that clears the gate posts it.
func gmMark(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	return store.GateMark(tkTaskByID(t, db, id).Gate)
}

var (
	gmFieldRe = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)
	gmNoteRe  = regexp.MustCompile(`<input class="[^"]+" id="([^"]+)" type="text" name="note"`)
)

// gmForm is the page's gate form for a task: what it posts beside
// the note, and the id of the field the note is typed in.
func gmForm(t *testing.T, page, id string) (form url.Values, field string) {
	t.Helper()
	at := strings.Index(page, `action="/console/tasks/`+id+`/gate/clear"`)
	require.Positive(t, at, "the page has no form for the gate")
	markup := page[at:]
	markup = markup[:strings.Index(markup, "</form>")]
	form = url.Values{}
	for _, m := range gmFieldRe.FindAllStringSubmatch(markup, -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	m := gmNoteRe.FindStringSubmatch(markup)
	require.NotNil(t, m, "the question has a field: %s", markup)
	return form, m[1]
}

// gmChange rewrites a gate as its agent does (tasks_update), leaving what
// patch does not name.
func gmChange(t *testing.T, db *sql.DB, id string, patch store.TaskGatePatch) {
	t.Helper()
	_, err := store.UpdateTaskDetailed(t.Context(), db, id, store.TaskPatch{Gate: &patch}, "", time.Now().UTC())
	require.NoError(t, err)
}

const (
	gmFirst  = "Keep the old backups?"
	gmSecond = "Delete the production table now?"
)

// gmAsk is a step whose own gate asks the owner gmFirst.
func gmAsk(t *testing.T, db *sql.DB) string {
	t.Helper()
	return ndTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: "storage", Title: "Move the data",
		Gate: core.TaskGate{Who: "owner", What: "decide", Decision: gmFirst}})
}

// The board draws a question's form in the card the owner opens, not in the
// page: the opened card carries the question's mark as every other place
// does, an answer typed under a question that changed is refused, and the
// shut card then quotes the question that waits.
func TestTaskGateClear_TheBoardsOpenedCardCarriesTheMark(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	pvProject(t, c.db, "example-ops", "Ops")
	id := gmAsk(t, c.db)
	require.NotContains(t, getHTMLBody(t, c.mux, "/console/plans"), `action="/console/tasks/`+id+`/gate/clear"`, "the board itself takes no answer")
	opened := "/console/plans/storage?project=example-ops&steps=1&next=" + url.QueryEscape("/console/plans")
	form, field := gmForm(t, getHTMLBody(t, c.mux, opened), id)
	require.Equal(t, gmMark(t, c.db, id), form.Get("mark"))
	require.True(t, strings.HasSuffix(field, "-"+form.Get("mark")), "the field is the question's own: %s", field)
	second := gmSecond
	gmChange(t, c.db, id, store.TaskGatePatch{Decision: &second})
	before := tkTaskByID(t, c.db, id)
	form.Set("note", "yes")
	rr := tkPost(t, c.mux, "/console/tasks/"+id+"/gate/clear", form, true)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Equal(t, before, tkTaskByID(t, c.db, id), "nothing is stored")
	again, newField := gmForm(t, getHTMLBody(t, c.mux, opened), id)
	require.NotEqual(t, form.Get("mark"), again.Get("mark"), "the opened card shows the question that waits")
	require.NotEqual(t, field, newField)
	require.Contains(t, pvbCard(t, getHTMLBody(t, c.mux, "/console/plans"), "example-ops", "storage"),
		`<span class="wk-waits-lead"><q>`+html.EscapeString(gmSecond)+`</q></span>`, "and the shut card quotes it")
}

// An answer reaches only the question it was typed under. Wherever a page
// draws the question, its form says which one it shows; the agent asks
// something else before the answer arrives, and the answer is stored nowhere:
// a script gets a 409, a browser with or without the console's script lands
// on a page that says so, quotes the new question and draws it with a field
// of its own, so a live refresh cannot keep the old answer in it either. Home
// refuses the same answer by the item's hash (inbox_test.go).
func TestTaskGateClear_AnAnswerReachesOnlyTheQuestionItWasTypedUnder(t *testing.T) {
	for name, path := range map[string]func(id string) string{
		"the Tasks list":          func(string) string { return "/console/tasks?steps=1" },
		"the plan's page":         func(string) string { return "/console/plans/storage?project=example-ops" },
		"the project's tab":       func(string) string { return "/console/projects/example-ops?tab=tasks" },
		"the task's own page":     func(id string) string { return "/console/tasks/" + id },
		"the task's page, a peek": func(id string) string { return "/console/tasks/" + id + "?peek=1" },
	} {
		t.Run(name, func(t *testing.T) {
			c := ndNew(t, "advanced", ndAllOn)
			pvProject(t, c.db, "example-ops", "Ops")
			id := gmAsk(t, c.db)
			form, field := gmForm(t, getHTMLBody(t, c.mux, path(id)), id)
			require.Equal(t, gmMark(t, c.db, id), form.Get("mark"))
			require.True(t, strings.HasSuffix(field, "-"+form.Get("mark")), "the field is the question's own: %s", field)
			second := gmSecond
			gmChange(t, c.db, id, store.TaskGatePatch{Decision: &second})
			before := tkTaskByID(t, c.db, id)
			moves := len(tkTransitions(t, c.db, id))
			form.Set("note", "yes")
			unchanged := func() {
				t.Helper()
				require.Equal(t, before, tkTaskByID(t, c.db, id), "nothing is stored")
				require.Len(t, tkTransitions(t, c.db, id), moves, "and nothing is recorded")
			}
			const said = "Nothing was stored: the question changed after the page showed it. It asks now: “" + gmSecond + "”"

			rr := tkPost(t, c.mux, "/console/tasks/"+id+"/gate/clear", form, true)
			require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
			var refused struct {
				Error string `json:"error"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &refused))
			require.Equal(t, said, refused.Error)
			unchanged()

			// A form without a script, then the same answer sent in place.
			landing, param, msg := tkFlash(t, tkPost(t, c.mux, "/console/tasks/"+id+"/gate/clear", form, false))
			require.Equal(t, "error", param)
			require.Equal(t, said, msg)
			unchanged()
			followed := ndPost(c.mux, "/console/tasks/"+id+"/gate/clear", form, true)
			require.Equal(t, http.StatusNoContent, followed.Code, followed.Body.String())
			require.Contains(t, followed.Header().Get("X-Seam-Location"), "error=")
			unchanged()

			page := getHTMLBody(t, c.mux, landing.RequestURI())
			require.Contains(t, page, html.EscapeString("It asks now: “"+gmSecond+"”"), "the page it lands on says what happened")
			again, newField := gmForm(t, page, id)
			require.NotEqual(t, form.Get("mark"), again.Get("mark"), "and shows the question that waits")
			require.NotEqual(t, field, newField)
			require.NotContains(t, page, field, "the old question's field is gone")
			again.Set("note", "no")
			_, param, msg = tkFlash(t, tkPost(t, c.mux, "/console/tasks/"+id+"/gate/clear", again, false))
			require.Equal(t, "notice", param, msg)
			require.Equal(t, "no", tkTaskByID(t, c.db, id).Gate.Note, "answered under its own question it is stored")
		})
	}
}

// Every line of the question is part of it: another who, another what, a
// question added or taken away, each refuses the answer to the old one, and
// the notice says what the task waits for now. When a gate is ready to be
// looked at is not.
func TestTaskGateClear_EveryLineOfTheQuestionCounts(t *testing.T) {
	str := func(s string) *string { return &s }
	for _, tc := range []struct {
		name  string
		patch store.TaskGatePatch
		said  string
	}{
		{"who", store.TaskGatePatch{Who: str("hardware")},
			"Nothing was stored: the question changed after the page showed it. It waits on hardware now: decide"},
		{"what", store.TaskGatePatch{What: str("decide about the cold copies")},
			"Nothing was stored: the question changed after the page showed it. It asks now: “" + gmFirst + "”"},
		{"no question", store.TaskGatePatch{Decision: str("")},
			"Nothing was stored: what this task waits for changed after the page showed it. It waits on you now: decide"},
		{"ready when", store.TaskGatePatch{ReadyWhen: str("the copy is done")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mux := newConsole(t)
			id := gmAsk(t, db)
			form := url.Values{"mark": {gmMark(t, db, id)}, "note": {"yes"}}
			gmChange(t, db, id, tc.patch)
			_, param, msg := tkFlash(t, tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", form, false))
			if tc.said == "" {
				require.Equal(t, "notice", param, msg)
				require.Equal(t, "yes", tkTaskByID(t, db, id).Gate.Note)
				return
			}
			require.Equal(t, "error", param)
			require.Equal(t, tc.said, msg)
			require.True(t, tkTaskByID(t, db, id).Gate.Open())
			// Mark as handled with no note says the same: it was pressed under
			// the old question.
			form.Del("note")
			require.Equal(t, http.StatusConflict, tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", form, true).Code)
			require.True(t, tkTaskByID(t, db, id).Gate.Open())
		})
	}
}

// A page drawn before the forms named their question sends no mark. Its
// plain Mark as handled is accepted, as it always was; an answer is refused,
// since nobody can say which question it was typed under.
func TestTaskGateClear_AnOldPagesAnswerIsRefusedAndItsPressIsNot(t *testing.T) {
	db, mux := newConsole(t)
	id := gmAsk(t, db)
	rr := tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", url.Values{"note": {"yes"}}, true)
	require.Equal(t, http.StatusConflict, rr.Code)
	_, param, msg := tkFlash(t, tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", url.Values{"note": {"yes"}}, false))
	require.Equal(t, "error", param)
	require.Equal(t, "Nothing was stored: this page is too old to say which question you answered. It asks now: “"+gmFirst+"”", msg)
	require.True(t, tkTaskByID(t, db, id).Gate.Open())
	require.Empty(t, tkTransitions(t, db, id))

	_, param, msg = tkFlash(t, tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", nil, false))
	require.Equal(t, "notice", param, msg)
	require.False(t, tkTaskByID(t, db, id).Gate.Open())
}

// A form sent twice clears the gate once, and the second press is told it is
// handled. A gate somebody else answered meanwhile keeps their answer, and
// the owner is told theirs was not stored.
func TestTaskGateClear_TwiceAndAfterSomebodyElse(t *testing.T) {
	db, mux := newConsole(t)
	id := gmAsk(t, db)
	form := url.Values{"mark": {gmMark(t, db, id)}, "note": {"yes"}}
	for i, want := range []string{"Answered: the step's gate is cleared.", "The gate is already handled."} {
		_, param, msg := tkFlash(t, tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", form, false))
		require.Equal(t, "notice", param, msg)
		require.Equal(t, want, msg)
		require.Len(t, tkTransitions(t, db, id), 1, "press %d", i+1)
	}
	require.Equal(t, http.StatusOK, tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", form, true).Code)

	form.Set("note", "no")
	rr := tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", form, true)
	require.Equal(t, http.StatusConflict, rr.Code)
	_, param, msg := tkFlash(t, tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", form, false))
	require.Equal(t, "error", param)
	require.Equal(t, "The gate is already handled, with “yes”: your answer was not stored.", msg)
	require.Equal(t, "yes", tkTaskByID(t, db, id).Gate.Note)

	// Asked again with another question, the first question's page is refused.
	second := gmSecond
	gmChange(t, db, id, store.TaskGatePatch{Decision: &second})
	require.True(t, tkTaskByID(t, db, id).Gate.Open())
	require.Equal(t, http.StatusConflict, tkPost(t, mux, "/console/tasks/"+id+"/gate/clear", form, true).Code)
	require.True(t, tkTaskByID(t, db, id).Gate.Open())
}
