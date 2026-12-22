package console

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// POST /console/access/{id}/withdraw: the agent's own route (seam access
// withdraw), and how the console shows a request its agent took back.

// withdraw posts the withdraw route for ref: as the agent whose chain and
// process header are proc's, or as the owner's browser with no proc.
func (f *accessFixture) withdraw(t *testing.T, ref string, chain ...access.ProcessToken) (int, map[string]json.RawMessage) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/console/access/"+ref+"/withdraw", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if len(chain) == 0 {
		return f.jsonDo(t, authedReq(req))
	}
	v, ok := f.policy.PeerChainView(501, chain)
	require.True(t, ok)
	req.Header.Set("X-Seamless-Agent-Process", chain[len(chain)-1].AgentID())
	return f.jsonDo(t, req.WithContext(access.WithView(req.Context(), v)))
}

func (f *accessFixture) waiting(t *testing.T) []string {
	t.Helper()
	status, out := f.jsonDo(t, authedReq(httptest.NewRequest(http.MethodGet, "/console/access?format=json", nil)))
	require.Equal(t, http.StatusOK, status)
	var rows []struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(out["requests"], &rows))
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestAccessWithdraw_OnlyTheFilingAgent(t *testing.T) {
	f := newAccessFixture(t)
	id, short := f.file(t)
	require.Equal(t, []string{id}, f.waiting(t))
	badge := func() string {
		page := axHTML(t, f.mux, "/console/access")
		link := axSection(t, page, `data-key="a"`, "</a>")
		_, count, found := strings.Cut(link, `<span class="count"`)
		if !found {
			return "0"
		}
		_, count, _ = strings.Cut(count, ">")
		count, _, _ = strings.Cut(count, "<")
		return count
	}
	require.Equal(t, "1", badge())

	stranger := access.ProcessToken{PID: 410, Version: 4100, Boot: accessBoot}
	for name, chain := range map[string][]access.ProcessToken{
		"another agent":       {accBridge, stranger},
		"the owner's browser": nil,
	} {
		status, out := f.withdraw(t, short, chain...)
		require.Equal(t, http.StatusConflict, status, name)
		require.Contains(t, string(out["error"]), "only the agent that filed a request can withdraw it", name)
		require.Equal(t, []string{id}, f.waiting(t), name)
	}

	status, out := f.withdraw(t, short, accBridge, accAgent)
	require.Equal(t, http.StatusOK, status, string(out["error"]))
	require.JSONEq(t, fmt.Sprintf(`{"id":%q,"short_id":%q,"project":"example-finance","kind":"request","status":"withdrawn"}`, id, short),
		func() string { b, _ := json.Marshal(out); return string(b) }())
	require.Empty(t, f.waiting(t), "it left the owner's queue")
	require.Equal(t, "0", badge(), "and the pending count")

	// Its page says withdrawn, never denied, and offers no decision.
	page := axHTML(t, f.mux, "/console/access/"+id)
	require.Contains(t, page, `data-result="withdrawn"`)
	result := axSection(t, page, `data-result="withdrawn"`, "</footer>")
	require.Contains(t, result, ">Withdrawn</p>")
	require.Contains(t, result, "The agent took it back before you decided it")
	require.Contains(t, page, `<span class="badge quiet">withdrawn</span>`)
	require.NotContains(t, page, "Denied")
	require.NotContains(t, page, `id="access-deny-form"`)

	// A page left open: its Deny and Approve hear what happened.
	for _, action := range []string{"deny", "approve"} {
		req := authedReq(httptest.NewRequest(http.MethodPost, "/console/access/"+id+"/"+action,
			strings.NewReader(url.Values{"duration": {"session"}, "digest": {"x"}, "response": {"{}"}}.Encode())))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		status, out = f.jsonDo(t, req)
		require.Equal(t, http.StatusConflict, status, action)
		require.Contains(t, string(out["error"]), "the agent withdrew this request: there is nothing left to decide", action)
	}

	status, out = f.withdraw(t, short, accBridge, accAgent)
	require.Equal(t, http.StatusConflict, status)
	require.Contains(t, string(out["error"]), short+" was already withdrawn")
	status, _ = f.withdraw(t, "R-0000", accBridge, accAgent)
	require.Equal(t, http.StatusConflict, status)
}

// The advisory tier: the agent process names the conversation that filed.
func TestAccessWithdraw_Advisory(t *testing.T) {
	g := newGrantConsole(t)
	rr := g.post(t, "/console/access/request", url.Values{"project": {"example-finance"}}, true)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var filed struct {
		ID, Short string
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &struct {
		ID    *string `json:"id"`
		Short *string `json:"short_id"`
	}{&filed.ID, &filed.Short}))

	keyOnly := authedReq(httptest.NewRequest(http.MethodPost, "/console/access/"+filed.Short+"/withdraw", strings.NewReader("")))
	keyOnly.Header.Set("Accept", "application/json")
	keyOnly.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	require.Equal(t, http.StatusConflict, do(g.mux, keyOnly).Code, "the bearer key alone names no agent")

	rr = g.post(t, "/console/access/"+filed.Short+"/withdraw", nil, true)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	row, err := store.AccessApprovalByID(context.Background(), g.db, filed.ID)
	require.NoError(t, err)
	require.Equal(t, store.ApprovalWithdrawn, row.Status)
}

// A restricted account hears about its requests, not the console.
func TestAccessWithdraw_RestrictedAccount(t *testing.T) {
	f := newRestrictedConsole(t, config.Features{}, true)
	req := httptest.NewRequest(http.MethodPost, "/console/access/R-7F3K/withdraw?format=json", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rr := do(f.mux, req.WithContext(access.WithView(req.Context(), restrictedConsoleView(t))))
	require.Equal(t, http.StatusForbidden, rr.Code)
	require.Contains(t, rr.Body.String(), "account "+exampleAccount+" files no access requests")
}

// A withdrawal in a project this browser has not unlocked still drops the open
// page's count: it reaches the live feed by its kind alone, as the request did.
func TestChStreamSignalsAWithdrawnRequestByItsKindAlone(t *testing.T) {
	lc := newLockedConsole(t)
	evs := []core.Event{{Kind: core.EventAccessWithdrawn, ProjectSlug: lockedSlug, SessionID: "01M8000000000000000000SESS",
		ItemID: "01M8000000000000000000REQ1", Payload: map[string]any{"kind": "request"}}}
	sentinel := core.Event{Kind: core.EventNoteWritten, ProjectSlug: openSlug, Payload: map[string]any{"slug": "sentinel"}}
	rows := chStreamRows(t, lc, "/console/events", "", evs, sentinel)
	require.Equal(t, []string{"access.withdrawn", "note.written"}, chKinds(rows))
	require.Len(t, rows[0], 3, "its id, time and kind: %v", rows[0])
	start := core.Event{Kind: core.EventSessionStarted, ProjectSlug: openSlug}
	require.Equal(t, []string{"session.started"}, chKinds(chStreamRows(t, lc, "/console/events?feed=interactions", "", evs, start)))
}
