package console

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
)

// precheck is the executor posting flags on warrant id.
func (r *wrtRig) precheck(id string, flags ...string) {
	r.t.Helper()
	_, err := r.ws.Receipt(r.as(wrtExecAcct), warrants.Receipt{ID: id, Precheck: true, Flags: flags})
	require.NoError(r.t, err)
}

// polled is the executor's list, which hands it every re-check asked for: the
// warrants it is asked to look at again.
func (r *wrtRig) polled() []string {
	r.t.Helper()
	views, err := r.ws.List(r.as(wrtExecAcct), warrants.ListRequest{})
	require.NoError(r.t, err)
	out := []string{}
	for _, v := range views {
		if v.RecheckAskedAt != nil {
			out = append(out, v.Warrant.ID)
		}
	}
	return out
}

// askRecheck posts a page's ask and returns how many warrants it asked about
// and the address that says what became of it.
func (r *wrtRig) askRecheck(page string) (asked int, state string) {
	r.t.Helper()
	status, out := r.postJSON(page+"/recheck", url.Values{})
	require.Equal(r.t, http.StatusOK, status, string(out["error"]))
	require.NoError(r.t, json.Unmarshal(out["asked"], &asked))
	if asked == 0 {
		require.NotContains(r.t, out, "at", "no ask has no instant")
		return 0, ""
	}
	return asked, page + "/recheck?at=" + url.QueryEscape(wrtString(r.t, out["at"]))
}

// A sign page's re-check: the page offers it, its ask reaches the executor's
// next list, and the flags the executor posts then are the answer -- a head
// that moved after the page's own flags were posted shows before the owner
// signs.
func TestWr_RecheckShowsAMovedHead(t *testing.T) {
	r := newWRT(t)
	r.enroll("laptop")
	res := r.request(wrtMergeChange())
	page := warrantsPath + "/" + res.ID
	r.precheck(res.ID, "ci_status:green")

	body := r.page(page)
	require.Contains(t, body, `id="wr-recheck" data-live-skip data-base="`+page+`" data-wait="20" data-seen="`+res.ID+`=ci_status:green"`)
	require.Empty(t, r.polled(), "drawing the page asks nothing: a GET changes nothing")

	asked, state := r.askRecheck(page)
	require.Equal(t, 1, asked)
	var st wrRecheckState
	r.data(state, &st)
	require.Equal(t, wrRecheckState{Waiting: 1, Asked: 1, Flags: []string{"ci_status:green"}, Seen: res.ID + "=ci_status:green"}, st)

	require.Equal(t, []string{res.ID}, r.polled())
	r.precheck(res.ID, "head_moved")
	r.data(state, &st)
	require.Zero(t, st.Waiting)
	require.False(t, st.Closed)
	require.Equal(t, []string{"head_moved"}, st.Flags)
	require.Equal(t, res.ID+"=head_moved", st.Seen)
	require.Less(t, st.AgeS, 5)
	require.Empty(t, r.polled())
	require.Contains(t, r.page(page), `data-wr-flag>head_moved<`)
}

// The hold is the page's alone. The server signs whether or not a re-check is
// answered, so an executor that knows none costs the owner a wait and nothing
// else; and once a warrant left the queue the page is told to draw itself
// again.
func TestWr_RecheckNeverRefusesASignature(t *testing.T) {
	r := newWRT(t)
	key := r.enroll("laptop")
	res := r.request(wrtMergeChange())
	page := warrantsPath + "/" + res.ID
	r.precheck(res.ID, "ci_status:green")
	_, state := r.askRecheck(page)
	r.sign(key, res.ID)
	require.Equal(t, store.WarrantSigned, r.warrant(res.ID).State)
	var st wrRecheckState
	r.data(state, &st)
	require.True(t, st.Closed)
	require.Zero(t, st.Waiting)
	asked, _ := r.askRecheck(page)
	require.Zero(t, asked, "a signed warrant is not checked again")
	require.NotContains(t, r.page(page), `id="wr-recheck"`)
}

// An executor that posts no prechecks is never waited for: its warrants'
// pages have no re-check, and are as they were without one.
func TestWr_RecheckNeedsAnExecutorThatPrechecks(t *testing.T) {
	r := newWRT(t)
	r.enroll("laptop")
	res := r.request(wrtMergeChange())
	page := warrantsPath + "/" + res.ID
	body := r.page(page)
	require.Contains(t, body, `id="wr-passkey-go"`)
	require.NotContains(t, body, `id="wr-recheck"`)
	asked, _ := r.askRecheck(page)
	require.Zero(t, asked)
	require.Empty(t, r.polled())
	rr := r.do(wrtBrowser(http.MethodPost, page+"/recheck", url.Values{}))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), page+"?notice=")
	for _, at := range []string{"", "?at=yesterday"} {
		rr = r.do(wrtJSON(wrtBrowser(http.MethodGet, page+"/recheck"+at, nil)))
		require.Equal(t, http.StatusBadRequest, rr.Code, at)
	}
}

// A batch asks about each of its warrants, and is answered once every one is.
func TestWr_RecheckABatch(t *testing.T) {
	r := newWRT(t)
	one, two := r.request(wrtCreateChange("one")), r.request(wrtCreateChange("two"))
	r.precheck(one.ID, "large_diff")
	status, out := r.postJSON(warrantsPath+"/batch", url.Values{"id": {one.ID, two.ID}})
	require.Equal(t, http.StatusOK, status, string(out["error"]))
	page := wrtString(t, out["url"])
	require.Contains(t, r.page(page), `data-seen="`+one.ID+`=large_diff `+two.ID+`="`)

	asked, state := r.askRecheck(page)
	require.Equal(t, 2, asked)
	require.ElementsMatch(t, []string{one.ID, two.ID}, r.polled())
	r.precheck(one.ID, "large_diff")
	var st wrRecheckState
	r.data(state, &st)
	require.Equal(t, 1, st.Waiting)
	require.Equal(t, 2, st.Asked)
	r.precheck(two.ID, "head_moved", "large_diff")
	r.data(state, &st)
	require.Zero(t, st.Waiting)
	require.Equal(t, []string{"head_moved", "large_diff"}, st.Flags)
	require.Equal(t, one.ID+"=large_diff "+two.ID+"=head_moved,large_diff", st.Seen)
}

// Flags an executor posts again unchanged are one line on the page, as old as
// the newest look, and the record keeps every one.
func TestWr_RepeatedPrechecksAreOneLine(t *testing.T) {
	r := newWRT(t)
	res := r.request(wrtMergeChange())
	for _, flags := range [][]string{{"ci_status:pending"}, {"ci_status:green"}, {"ci_status:green"}, {"ci_status:pending"}} {
		r.precheck(res.ID, flags...)
	}
	kept, err := store.WarrantPrechecksOf(r.ctx, r.db, res.ID)
	require.NoError(t, err)
	require.Len(t, kept, 4)
	var d wrWarrantData
	r.data(warrantsPath+"/"+res.ID, &d)
	require.Len(t, d.Prechecks, 3)
	require.Equal(t, []string{"ci_status:green"}, d.Prechecks[1].Flags)
	require.True(t, d.Prechecks[1].At.Equal(kept[2].At))
}

// Both routes are the owner's alone, and a locked project's warrant is
// absent from them as from every other.
func TestWr_RecheckIsTheOwnersAlone(t *testing.T) {
	r := newWRT(t, func(s *wrtSetup) { s.lock = true })
	open := r.request(wrtMergeChange())
	r.precheck(open.ID, "ci_status:green")
	req := wrtMergeChange()
	req.SessionID = r.locked
	hidden := r.request(req)
	const at = "?at=2026-12-07T12:00:00Z"
	status, _ := r.postJSON(warrantsPath+"/"+hidden.ID+"/recheck", url.Values{})
	require.Equal(t, http.StatusNotFound, status)
	rr := r.do(wrtJSON(wrtBrowser(http.MethodGet, warrantsPath+"/"+hidden.ID+"/recheck"+at, nil)))
	require.Equal(t, http.StatusNotFound, rr.Code)

	socket, ok := r.policy.PeerView(501)
	require.True(t, ok)
	agent := access.WithAgentChain(access.WithView(r.ctx, socket), func() bool { return true })
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		rr := r.do(wrtBearer(method, warrantsPath+"/"+open.ID+"/recheck"+at, url.Values{}).WithContext(agent))
		require.Equal(t, http.StatusForbidden, rr.Code, method)
		require.Contains(t, rr.Body.String(), "came from a process an agent started", method)
	}
	require.Empty(t, r.polled(), "nothing was asked")
}

// A check the config calls slow outlasts the hold as a rule, so its page says
// how long it takes, carries the flags it has with their age, and listens for
// longer. Every other page says nothing of the kind, and lapses as before.
func TestWr_RecheckOfASlowCheck(t *testing.T) {
	r := newWRT(t, func(s *wrtSetup) {
		s.warrants = func(w *config.Warrants) {
			w.SlowPrechecks = map[string]config.Duration{wrtCatalog + "/merge_change": config.Duration(time.Minute)}
		}
	})
	r.enroll("laptop")
	box := func(id string) string {
		_, rest, ok := strings.Cut(r.page(warrantsPath+"/"+id), `<div class="wr-recheck" id="wr-recheck"`)
		require.True(t, ok)
		tag, _, _ := strings.Cut(rest, ">")
		return tag
	}
	lapse := func(id string) (s int) {
		status, out := r.postJSON(warrantsPath+"/"+id+"/recheck", url.Values{})
		require.Equal(t, http.StatusOK, status)
		require.NoError(t, json.Unmarshal(out["lapse_s"], &s))
		return s
	}
	slow, other := r.request(wrtMergeChange()), r.request(wrtCreateChange("one"))
	r.precheck(other.ID, "large_diff")
	require.Contains(t, box(slow.ID), `data-wait="20"`, "the hold is no longer")
	require.Contains(t, box(slow.ID), `data-slow="about a minute" data-flags=""`)
	require.NotContains(t, box(slow.ID), "data-posted", "no flags have no age")
	r.precheck(slow.ID)
	require.Regexp(t, `data-slow="about a minute" data-flags="none" data-posted="[0-4]"`, box(slow.ID))
	r.precheck(slow.ID, "large_diff", "ci_status:pending")
	require.Contains(t, box(slow.ID), `data-flags="ci_status:pending, large_diff"`)
	require.Equal(t, 180, lapse(slow.ID))

	require.Contains(t, box(other.ID), `data-wait="20"`)
	require.NotContains(t, box(other.ID), "data-slow")
	require.Equal(t, 60, lapse(other.ID))
}

func TestWrAbout(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second: "about 30 seconds", 45 * time.Second: "about a minute", time.Minute: "about a minute",
		89 * time.Second: "about a minute", 90 * time.Second: "about 2 minutes", 10 * time.Minute: "about 10 minutes",
	} {
		require.Equal(t, want, wrAbout(d), d)
	}
}

// What the page says when its hold ends with no answer, by its shape too: for
// a slow check, how long it takes and that the page is still listening, never
// that something is missing; for every other, that the executor did not
// answer.
func TestWr_RecheckSaysWhatAnEndedWaitMeans(t *testing.T) {
	src, err := os.ReadFile("templates/warrants.html")
	require.NoError(t, err)
	_, script, ok := strings.Cut(cspInlined(t, string(src)), `{{define "scripts"}}`)
	require.True(t, ok)
	_, ended, ok := strings.Cut(script, "mine.timer = setTimeout(")
	require.True(t, ok)
	ended, _, ok = strings.Cut(ended, "}, wait * 1000);")
	require.True(t, ok)
	slow, other, ok := strings.Cut(ended, "return;\n      }\n")
	require.True(t, ok)
	require.Contains(t, slow, "if (slow) {")
	require.Contains(t, slow, "'This check takes ' + slow + '. You can sign now, or wait: the page updates when the executor answers.'")
	require.Contains(t, slow, "flagsSoFar(box)")
	for _, alarm := range []string{"did not answer", "no answer", "out of date", "only "} {
		require.NotContains(t, slow, alarm)
	}
	require.Contains(t, other, "'The executor did not answer in ' + wait + ' s'")
	require.Contains(t, other, "so its flags may be out of date")

	_, lapsed, ok := strings.Cut(script, "Date.now() > mine.lapses) {")
	require.True(t, ok)
	lapsed, _, _ = strings.Cut(lapsed, "return;")
	require.Contains(t, lapsed, "if (box && mine.slow) tell('No newer flags yet.' + flagsSoFar(box)")
}

// The script's half, pinned by its shape (there is no JS harness here): both
// ways to sign wait on it, the wait has an end of its own whatever the
// requests do.
func TestWr_RecheckScript(t *testing.T) {
	src, err := os.ReadFile("templates/warrants.html")
	require.NoError(t, err)
	page := cspInlined(t, string(src))
	require.Equal(t, 2, strings.Count(page, `type="submit" data-wr-arm>`), "the passkey's button and the SSH signature's")
	_, script, ok := strings.Cut(page, `{{define "scripts"}}`)
	require.True(t, ok)
	require.Contains(t, script, `if (asking && asking.held) return;`, "a held page starts no ceremony")
	require.Contains(t, script, `if (asking && asking.held) arm(false);`, "a redraw under the hold keeps it")
	hold, post := strings.Index(script, "mine.timer = setTimeout("), strings.Index(script, "pk.post(mine.path, {})")
	require.Positive(t, hold)
	require.Greater(t, post, hold, "the wait's end is set before the ask is sent")
	require.Contains(t, script, `if (!box || (asking && asking.held) || !pk || pk.busy()) return;`,
		"Check again asks again once the hold is over, while the old ask is still listened for")
	replies := script[post:]
	require.Equal(t, 2, strings.Count(replies[:strings.Index(replies, "// A page opened in a background tab")], "if (asking !== mine) return;"),
		"a replaced ask's late reply or failure leaves the new one alone")
}
