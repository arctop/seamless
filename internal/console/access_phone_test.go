package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/store"
)

// The request's page on a phone (static/screen-access.css): what can be held
// without a browser -- the reading order, the links and words a phone needs,
// that every state renders, and the rules the layout stands on.

// phoneHTML is axHTML with the request read on host.
func phoneHTML(t *testing.T, mux *http.ServeMux, host, path string) string {
	t.Helper()
	req := authedReq(httptest.NewRequest(http.MethodGet, path, nil))
	req.Host = host
	rr := do(mux, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	return rr.Body.String()
}

// phoneOrder requires marks in page, each after the one before it.
func phoneOrder(t *testing.T, page string, marks ...string) {
	t.Helper()
	at := 0
	for _, m := range marks {
		i := strings.Index(page[at:], m)
		require.GreaterOrEqual(t, i, 0, "%s comes after what is read before it", m)
		at += i + len(m)
	}
}

// phoneTab files one agent tab's request for example-legal: a restricted
// account's, read and write (approval/tab.go).
func phoneTab(t *testing.T, f *accessFixture) store.AccessApproval {
	t.Helper()
	ctx := context.Background()
	for _, slug := range []string{"example-legal", "example-ops"} {
		_, err := store.EnsureProject(ctx, f.db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, f.db, "example-legal", core.IsolationConfidential))
	carry, err := store.CarryOf("example-ops", []string{"example-legal"}, []string{"example-legal"})
	require.NoError(t, err)
	tab := access.ProcessToken{PID: 640, Version: 6400, Boot: accessBoot}
	a, err := store.CreateGrantRequest(ctx, f.db, store.GrantRequest{Project: "example-legal", From: "example-ops",
		Account: "_example_talker", Access: store.GrantAccessWrite, Lease: time.Hour, TTL: 15 * time.Minute, PeerUID: 502,
		PeerPID: tab.PID, ProcessKey: tab.Key(), Program: "/opt/example/claude", Carry: carry}, time.Now())
	require.NoError(t, err)
	return a
}

// Every state a request can be in renders, under its own stylesheet, and is
// read in one order: who asks for what, the warnings, the agent's own words,
// what Seamless checked and what the agent reported, and only then the
// decision, or what became of it.
func TestAccessPhone_FactsAndWarningsComeBeforeTheDecision(t *testing.T) {
	f := newAccessFixtureWith(t, true)
	ctx := context.Background()
	f.enrollPasskey(t)
	facts := []string{`class="ax-ask"`, `class="ax-reason"`, `data-facts="checked"`, `data-facts="reported"`}
	warned := append([]string{facts[0], `id="ax-warnings"`}, facts[1:]...)

	pending := axHTML(t, f.mux, "/console/access/"+axRequest(t, f).ID)
	require.Equal(t, []string{coreStylesheet, "screen-access.css"}, kitStyleLinks(pending))
	phoneOrder(t, pending, append(warned, `data-access-id=`, `id="access-choose"`, `id="access-approve"`, `id="access-deny"`, `class="ax-terminal"`)...)
	require.Equal(t, []string{coreStylesheet, "screen-access.css"}, kitStyleLinks(axHTML(t, f.mux, "/console/access")))

	// Beside the decision, the time left and the way back up to the warnings.
	recap := between(t, pending, `class="ax-wait-note ax-recap"`, "<p", "</p>")
	require.Contains(t, recap, "data-left")
	require.Regexp(t, `<a href="#ax-warnings"><svg.*</svg> 1 warning above</a>`, recap)

	file := func(kind string, ttl time.Duration, at time.Time) store.AccessApproval {
		t.Helper()
		a, err := store.CreateAccessApproval(ctx, f.db, store.AccessRequest{Project: "example-finance", Kind: kind,
			Lease: time.Hour, TTL: ttl, PeerUID: 501, PeerPID: accAgent.PID, ProcessKey: accAgent.Key(), Program: "/opt/example/claude"}, at)
		require.NoError(t, err)
		return a
	}
	refresh := axHTML(t, f.mux, "/console/access/"+file(store.AccessKindRefresh, 15*time.Minute, time.Now()).ID)
	phoneOrder(t, refresh, append(warned, `id="access-approve"`)...)

	now := time.Now()
	approved := file(store.AccessKindRequest, 15*time.Minute, now)
	_, err := store.ApproveAccessFor(ctx, f.db, approved.ID, approved.Challenge, axDecidedByTerminal, time.Hour, now)
	require.NoError(t, err)
	denied := file(store.AccessKindRequest, 15*time.Minute, now)
	require.NoError(t, f.svc.Deny(ctx, denied.ID, "console"))
	withdrawn := file(store.AccessKindRequest, 15*time.Minute, now)
	require.NoError(t, store.WithdrawAccess(ctx, f.db, withdrawn.ID, now))
	expired := file(store.AccessKindRequest, 15*time.Minute, now.Add(-20*time.Minute))
	for status, a := range map[string]store.AccessApproval{store.ApprovalApproved: approved, store.ApprovalDenied: denied,
		store.ApprovalWithdrawn: withdrawn, store.ApprovalExpired: expired} {
		page := axHTML(t, f.mux, "/console/access/"+a.ID)
		phoneOrder(t, page, append(facts, `data-result="`+status+`"`)...)
		require.NotContains(t, page, "ax-recap", "%s: nothing is left to decide", status)
		require.NotContains(t, page, `id="access-approve"`, status)
	}
}

// A server reached by its IP address has its passkeys on its own localhost.
// Read on a phone that link would open the phone itself, so the page says
// where they work and gives the terminal command. A browser on the server
// still gets the link, and so does any browser when the origin has a name.
func TestAccessPhone_ALoopbackOriginIsNoLinkFromAnotherDevice(t *testing.T) {
	f := newAccessFixture(t)
	bare, _ := f.file(t)
	require.Contains(t, phoneHTML(t, f.mux, "192.0.2.20:8081", "/console/access/"+bare), "No passkey is enrolled here, so approve it")
	require.NoError(t, f.svc.Deny(context.Background(), bare, "console"))
	f.enrollPasskey(t)
	id, short := f.file(t)
	const only = "A passkey works only on "

	away := phoneHTML(t, f.mux, "192.0.2.20:8081", "/console/access/"+id)
	require.Contains(t, away, "The passkeys here work only in a browser on the server itself, so approve it in your own terminal: <code>seam approve "+short+"</code>")
	require.NotContains(t, away, `href="`+approverOrigin)
	require.NotContains(t, away, only)
	require.NotContains(t, away, `id="access-approve"`)
	require.Contains(t, away, `id="access-deny"`, "a phone can still deny it")

	require.Contains(t, phoneHTML(t, f.mux, "127.0.0.1:8081", "/console/access/"+id),
		only+`<a href="`+approverOrigin+"/console/access/"+id+`?for=session">`+approverOrigin+"</a>.</span>")

	const named = "https://seamless.example.net"
	v, err := passkey.New(passkey.Config{RPID: "seamless.example.net", Origins: []string{named}})
	require.NoError(t, err)
	cs, err := New(Config{DB: f.db, APIKey: testKey, Level: "advanced",
		Approvals: approval.New(approval.Config{DB: f.db, Passkeys: v, Origins: []string{named}})})
	require.NoError(t, err)
	mux := http.NewServeMux()
	cs.Register(mux)
	require.Contains(t, phoneHTML(t, mux, "192.0.2.20:8081", "/console/access/"+id), only+`<a href="`+named+"/console/access/"+id)
}

// One agent tab of a restricted account asks to read and write: the page
// says so in every fact, and never that the grant is read-only or for the
// sessions of the project it asks from.
func TestAccessPhone_ATabRequestSaysWhatItOpens(t *testing.T) {
	f := newAccessFixtureWith(t, true)
	a := phoneTab(t, f)
	page := axHTML(t, f.mux, "/console/access/"+a.ID)
	require.Contains(t, page, "asks to <strong>read and write</strong> it, for one agent tab of the restricted account _example_talker.")
	checked := axSection(t, page, `data-facts="checked"`, "</section>")
	for _, want := range []string{"<dt>Account</dt><dd>uid 502, the restricted account _example_talker</dd>",
		"<dt>Asks for</dt><dd>read and write, for one agent tab</dd>",
		"<dt>Kind</dt><dd>a grant to one agent tab of a restricted account, reading and writing</dd>",
		"<dt>Opens</dt><dd>read and write</dd>"} {
		require.Contains(t, checked, want)
	}
	require.NotContains(t, checked, "read-only")
	require.NotContains(t, checked, "sessions working in")
	card := between(t, axHTML(t, f.mux, "/console/access"), `data-request="`+a.ID+`"`, `<li class="ax-card"`, "</li>")
	require.Contains(t, card, `<span class="ax-quiet">for one agent tab of account _example_talker</span>`)

	// Once approved it writes into that project alone, and nowhere after.
	_, err := store.GrantAccessApprove(context.Background(), f.db, a.ID, a.Challenge, axDecidedByTerminal, time.Hour,
		store.GrantAccessWrite, time.Now())
	require.NoError(t, err)
	row := between(t, axHTML(t, f.mux, "/console/access"), `data-grant="`, `<li class="ax-open-row`, "</li>")
	require.Contains(t, row, "read and write")
	require.Contains(t, row, "writes only into example-legal while this lasts, and nowhere after")
	require.NotContains(t, row, "from now on")
}

// A browser that is not signed in lands on the request it was sent to, its
// choices kept, and opening one never decides it.
func TestAccessPhone_SigningInComesBackToTheRequest(t *testing.T) {
	f := newAccessFixture(t)
	f.enrollPasskey(t)
	id, _ := f.file(t)
	path := "/console/access/" + id + "?for=1h"
	rr := do(f.mux, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	login := do(f.mux, httptest.NewRequest(http.MethodGet, rr.Header().Get("Location"), nil))
	require.Equal(t, http.StatusOK, login.Code)
	require.Contains(t, login.Body.String(), `<input type="hidden" name="next" value="`+path+`">`)

	require.Contains(t, axHTML(t, f.mux, path), "Approve for 1 hour</button>")
	a, err := store.AccessApprovalByID(context.Background(), f.db, id)
	require.NoError(t, err)
	require.Equal(t, store.ApprovalPending, a.Status, "opening the page approves nothing")
}

// What the layout stands on: no rule of the decision floats over the facts
// (only a settled request's foot sticks), the controls have a finger's size,
// and the list's cards cannot outgrow the window.
func TestAccessPhone_TheStylesheet(t *testing.T) {
	css := string(staticFiles["screen-access.css"].body)
	phone := lvBody(t, css, "@media (max-width: 720px) {")
	touch := lvBody(t, css, "@media (pointer: coarse) {")

	pinned := regexp.MustCompile(`(?m)^.*position: (?:sticky|fixed).*$`).FindAllString(css, -1)
	require.Len(t, pinned, 1, "Approve is never pinned over a fact or a warning")
	require.Contains(t, pinned[0], ".ax-one .ax-result {")
	require.Contains(t, pinned[0], "env(safe-area-inset-bottom, 0px)")
	require.Contains(t, a11yRule(t, phone, "\n  .ax-one"), "overflow: clip;", "hidden would hold the foot in the card")

	require.Contains(t, a11yRule(t, touch, ".ax-page .hint-btn"), "width: 44px; height: 44px;")
	require.Contains(t, a11yRule(t, touch, ".ax-one .copy-btn"), "width: 44px; height: 44px;")
	require.Contains(t, a11yRule(t, touch, ".ax-one .set-seg input + span"), "min-height: 44px;")
	require.Contains(t, a11yRule(t, phone, ".ax-one .set-seg input:checked + span"), "2px var(--brand)", "the choice that is signed")
	require.Contains(t, a11yRule(t, phone, ".ax-page .hint-pop"), "width: auto;", "a hint never widens the page")
	require.Contains(t, a11yRule(t, css, ".ax-page .ax-cards"), "minmax(0, 1fr)")
}

// Where a request's page and a conversation's have no button that approves,
// they name the ways there are. A paired phone is one, and is named exactly
// when it may approve (approval.Service.Ways): not without the feature, not
// before one is paired, and not for a locked project it is kept out of.
func TestAccessPhone_APageWithNoPasskeyNamesThePairedPhone(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name                          string
		on, paired, keptOut           bool
		wantRequest, wantConversation bool
	}{
		{name: "no phones feature"},
		{name: "none paired", on: true},
		{name: "paired", on: true, paired: true, wantRequest: true, wantConversation: true},
		{name: "kept out of locked projects", on: true, paired: true, keptOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAccessFixture(t)
			svc := f.svc
			if tc.on {
				svc = unlockPhoneApprovals(t, f.db, tc.keptOut)
			}
			if tc.paired {
				unlockPhonePair(t, f.db, "phone-one")
			}
			cs, err := New(Config{DB: f.db, Events: events.NewRecorder(f.db), APIKey: testKey, Level: "advanced", Approvals: svc,
				Features: config.Features{MessageBoard: true}})
			require.NoError(t, err)
			mux := http.NewServeMux()
			cs.Register(mux)

			now := time.Now()
			a, err := store.CreateAccessApproval(ctx, f.db, store.AccessRequest{Project: "example-finance", Kind: store.AccessKindRequest,
				Lease: time.Hour, TTL: 15 * time.Minute, PeerUID: 501, PeerPID: accAgent.PID, ProcessKey: accAgent.Key(), Program: "/opt/example/claude"}, now)
			require.NoError(t, err)
			page := axHTML(t, mux, "/console/access/"+a.ID)
			require.Contains(t, page, "No passkey is enrolled here, so approve it ")
			require.Contains(t, page, "in your own terminal: <code>seam approve ")
			require.Equal(t, tc.wantRequest, strings.Contains(page, "so approve it on your paired phone, or in your own terminal"))

			_, err = store.EnsureProject(ctx, f.db, "example-ops", "example-ops")
			require.NoError(t, err)
			id, err := core.NewID()
			require.NoError(t, err)
			require.NoError(t, store.CreateSession(ctx, f.db, core.Session{ID: id, Name: "cc/ops-a", ProjectSlug: "example-ops",
				Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
			c, _, err := store.RequestBoardConversation(ctx, f.db, store.BoardConversationRequest{Project: "example-finance",
				Reason: "compare the rotation notes", Duration: approval.ForSession,
				Requester: store.BoardConversationParty{Session: id, Home: "example-ops"}, TTL: approval.RequestTTL}, now)
			require.NoError(t, err)
			page = axHTML(t, mux, "/console/board/conversations/"+c.ID)
			require.Contains(t, page, "data-approval-passkey-needed")
			require.Equal(t, tc.wantConversation, strings.Contains(page, "Or open it on your paired phone, or run <code>seam approve "))
			require.Equal(t, !tc.wantConversation, strings.Contains(page, "Or run <code>seam approve "))
		})
	}
}
