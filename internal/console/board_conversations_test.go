package console

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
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
	"github.com/arctop/seamless/internal/store/storetest"
)

// A board conversation's page (plan dispatcher-hub, DA-T4): its facts as JSON
// for seam approve, with the terminal approver; the page the owner decides on;
// a passkey ceremony only from the browser the owner signs in with; a denial
// only from the owner's hands, never an agent's process; and the Board
// screen's list. Generic names only.
func TestBoardConversationPage_FactsAndTheOwnersDecisions(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	session := func(name, home string) core.Session {
		_, err := store.EnsureProject(ctx, db, home, home)
		require.NoError(t, err)
		id, err := core.NewID()
		require.NoError(t, err)
		s := core.Session{ID: id, Name: name, ProjectSlug: home, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, store.CreateSession(ctx, db, s))
		return s
	}
	hub := session("cc/hub-a", "example-co-app")
	vault := session("cc/vault-a", "example-co-vault")
	c, _, err := store.RequestBoardConversation(ctx, db, store.BoardConversationRequest{Project: "example-co-vault",
		Reason: "compare the rotation notes", Duration: approval.ForSession,
		Requester: store.BoardConversationParty{Session: hub.ID, Home: "example-co-app"}, TTL: approval.RequestTTL}, now)
	require.NoError(t, err)

	policy, err := access.New(config.PeerAuth{Owner: "owner"}, func(n string) (access.Account, error) {
		if n == "owner" {
			return access.Account{UID: 501, Name: "owner"}, nil
		}
		return access.Account{}, fmt.Errorf("no %s", n)
	})
	require.NoError(t, err)
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	svc := approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin},
		Events: events.NewRecorder(db), BoardConversationLimits: store.BoardConversationLimits{MaxMessages: 200,
			MaxBytes: 262144, MaxTextBytes: 4096}})
	cs, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey, Level: "advanced", Approvals: svc,
		Features: config.Features{MessageBoard: true},
		Terminal: &TerminalApprover{Account: "_seamless", Seamlessd: "/opt/seamless/bin/seamlessd",
			Config: "/opt/seamless/etc/seamless.yaml"}})
	require.NoError(t, err)
	mux := http.NewServeMux()
	cs.Register(mux)
	path := "/console/board/conversations/"

	// The facts, as seam approve reads them.
	req := authedReq(httptest.NewRequest(http.MethodGet, path+c.Short()+"?format=json", nil))
	rr := do(mux, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var one struct {
		Conversation approval.ConversationFacts `json:"conversation"`
		Terminal     TerminalApprover           `json:"terminal"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &one))
	require.Equal(t, c.ID, one.Conversation.ID)
	require.Equal(t, "compare the rotation notes", one.Conversation.Reason)
	require.Len(t, one.Conversation.Candidates, 1)
	require.Equal(t, vault.ID, one.Conversation.Candidates[0].Session)
	require.Equal(t, "_seamless", one.Terminal.Account)
	require.NotEmpty(t, one.Conversation.Digest)
	require.Equal(t, approval.ConversationDurations, one.Conversation.Durations, "a conversation's own choices, 2h among them")

	// The page, for the owner's browser.
	rr = do(mux, authedReq(httptest.NewRequest(http.MethodGet, path+c.ID, nil)))
	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()
	require.Contains(t, body, `data-board-conversation="`+c.ID+`"`)
	require.Contains(t, body, "seam approve "+c.Short())
	require.Contains(t, body, `name="release" value="true">`, "the release is offered, unchecked")
	require.Contains(t, body, `name="for" value="session" checked>`, "the page starts at what the requester asked")
	for _, d := range []string{approval.For1h, approval.For2h, approval.For4h} {
		require.Contains(t, body, `name="for" value="`+d+`">`)
	}
	require.Contains(t, body, "> 2 hours</label>")
	rr = do(mux, authedReq(httptest.NewRequest(http.MethodGet, path+"C-ZZZZ", nil)))
	require.Equal(t, http.StatusNotFound, rr.Code)

	post := func(route string, form url.Values, agent bool) (int, string) {
		req := httptest.NewRequest(http.MethodPost, path+c.ID+route, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		if agent {
			v, ok := policy.PeerChainView(501, []access.ProcessToken{accBridge, accAgent})
			require.True(t, ok)
			req = req.WithContext(access.WithView(req.Context(), v))
		} else {
			req = authedReq(req)
		}
		rr := do(mux, req)
		return rr.Code, rr.Body.String()
	}
	choice := url.Values{"session": {vault.ID}, "for": {approval.ForSession}}

	// Opening takes the owner's passkey in the browser: the bearer key is
	// refused, and so is an agent's process for every decision.
	code, text := post("/open/begin", choice, false)
	require.Equal(t, http.StatusForbidden, code)
	require.Contains(t, text, "needs your passkey")
	for _, route := range []string{"/open/begin", "/open/finish", "/close/begin", "/close/finish", "/deny"} {
		code, text := post(route, choice, true)
		require.Equal(t, http.StatusForbidden, code, route)
		require.Contains(t, text, "this is the owner's decision", route)
	}
	got, err := store.BoardConversationByID(ctx, db, c.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationRequested, got.State)

	// The Board screen lists it, waiting for the owner.
	rr = do(mux, authedReq(httptest.NewRequest(http.MethodGet, "/console/board?format=json", nil)))
	require.Equal(t, http.StatusOK, rr.Code)
	var board struct {
		Fences []bdFence `json:"fences"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &board))
	require.Len(t, board.Fences, 1)
	require.Equal(t, store.BoardConversationRequested, board.Fences[0].State)
	require.Equal(t, "cc/hub-a", board.Fences[0].Requester)

	// The owner denies it.
	code, text = post("/deny", nil, false)
	require.Equal(t, http.StatusOK, code, text)
	got, err = store.BoardConversationByID(ctx, db, c.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationDenied, got.State)
	code, _ = post("/deny", nil, false)
	require.Equal(t, http.StatusConflict, code, "decided already")

	// The list route (seam board conversations, seam approve --watch): the
	// Board screen's conversations as JSON, a state judged now, a limit.
	list := func(query string, view *access.View) (int, []bdFence, string) {
		req := httptest.NewRequest(http.MethodGet, "/console/board/conversations"+query, nil)
		if view != nil {
			req = req.WithContext(access.WithView(req.Context(), *view))
		} else {
			req = authedReq(req)
		}
		rr := do(mux, req)
		var got struct {
			Conversations []bdFence `json:"conversations"`
		}
		if rr.Code == http.StatusOK && strings.HasPrefix(rr.Header().Get("Content-Type"), "application/json") {
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		}
		return rr.Code, got.Conversations, rr.Body.String()
	}
	code, listed, _ := list("?format=json", nil)
	require.Equal(t, http.StatusOK, code)
	require.Len(t, listed, 1)
	require.Equal(t, c.Short(), listed[0].Short)
	require.Equal(t, store.BoardConversationDenied, listed[0].State)
	require.Equal(t, "cc/hub-a", listed[0].Requester)
	require.Equal(t, "example-co-app", listed[0].RequesterHome)
	require.Equal(t, "example-co-vault", listed[0].Project)
	rr = do(mux, authedReq(httptest.NewRequest(http.MethodGet, "/console/board?format=json", nil)))
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &board))
	require.Equal(t, board.Fences, listed, "the Board screen's own list")
	code, listed, _ = list("?format=json&state=denied", nil)
	require.Equal(t, http.StatusOK, code)
	require.Len(t, listed, 1)
	code, listed, _ = list("?format=json&state=requested", nil)
	require.Equal(t, http.StatusOK, code)
	require.Empty(t, listed)
	for _, bad := range []string{"&state=waiting", "&limit=0", "&limit=501", "&limit=x"} {
		code, _, text := list("?format=json"+bad, nil)
		require.Equal(t, http.StatusBadRequest, code, bad)
		require.NotEmpty(t, text, bad)
	}
	code, _, _ = list("?format=json&limit=500", nil)
	require.Equal(t, http.StatusOK, code)

	// A browser is sent to the Board screen, which lists them.
	rr = do(mux, authedReq(httptest.NewRequest(http.MethodGet, "/console/board/conversations", nil)))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, "/console/board", rr.Header().Get("Location"))

	// An agent's process gets the answer the console gives it: the Board
	// screen's, through the same handle.
	agentView, ok := policy.PeerChainView(501, []access.ProcessToken{accBridge, accAgent})
	require.True(t, ok)
	agentCode, agentListed, _ := list("?format=json", &agentView)
	req = httptest.NewRequest(http.MethodGet, "/console/board?format=json", nil)
	rr = do(mux, req.WithContext(access.WithView(req.Context(), agentView)))
	require.Equal(t, rr.Code, agentCode, rr.Body.String())
	if rr.Code == http.StatusOK {
		var agentBoard struct {
			Fences []bdFence `json:"fences"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &agentBoard))
		require.Equal(t, agentBoard.Fences, agentListed)
	}
}

// Without peer_auth there are no conversations to list; with the board off,
// the route answers as the board's other routes do.
func TestBoardConversationList_NeedsPeerAuth(t *testing.T) {
	_, mux := newConsoleFeatures(t, config.Features{MessageBoard: true})
	rr := do(mux, authedReq(httptest.NewRequest(http.MethodGet, "/console/board/conversations?format=json", nil)))
	require.Equal(t, http.StatusNotFound, rr.Code)
	require.Contains(t, rr.Body.String(), "board conversations need peer_auth")
	_, mux = newConsoleFeatures(t, config.Features{})
	rr = do(mux, authedReq(httptest.NewRequest(http.MethodGet, "/console/board/conversations?format=json", nil)))
	require.NotEqual(t, http.StatusOK, rr.Code)
}

// The page's passkey ceremony is over the facts the page showed (DA-T7b C6):
// it posts the digest it rendered, and a reason the requester filled in after
// the page rendered -- a request filed with none, then asked again with words
// -- is refused at Begin before the passkey signs anything, as the
// access-request pages refuse a digest that moved. The digest of the facts as
// they stand now passes that check.
func TestBoardConversationPage_BeginRefusesFactsTheOwnerDidNotSee(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	session := func(name, home string) core.Session {
		_, err := store.EnsureProject(ctx, db, home, home)
		require.NoError(t, err)
		id, err := core.NewID()
		require.NoError(t, err)
		s := core.Session{ID: id, Name: name, ProjectSlug: home, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, store.CreateSession(ctx, db, s))
		return s
	}
	hub := session("cc/hub-a", "example-co-app")
	vault := session("cc/vault-a", "example-co-vault")
	ask := func(reason string) store.BoardConversation {
		c, _, err := store.RequestBoardConversation(ctx, db, store.BoardConversationRequest{Project: "example-co-vault",
			Reason: reason, Duration: approval.ForSession,
			Requester: store.BoardConversationParty{Session: hub.ID, Home: "example-co-app"}, TTL: approval.RequestTTL}, now)
		require.NoError(t, err)
		return c
	}
	c := ask("")

	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	svc := approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin},
		Events: events.NewRecorder(db), BoardConversationLimits: store.BoardConversationLimits{MaxMessages: 200,
			MaxBytes: 262144, MaxTextBytes: 4096}})
	cs, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey, Level: "advanced", Approvals: svc,
		Features: config.Features{MessageBoard: true}})
	require.NoError(t, err)
	mux := http.NewServeMux()
	cs.Register(mux)
	path := "/console/board/conversations/" + c.ID

	// The page renders the facts' digest into the form it posts.
	rr := do(mux, authedReq(httptest.NewRequest(http.MethodGet, path, nil)))
	require.Equal(t, http.StatusOK, rr.Code)
	shown, err := approval.ConversationDigest(c)
	require.NoError(t, err)
	require.Contains(t, rr.Body.String(), `<input type="hidden" name="digest" value="`+shown+`">`)

	// The requester fills in its reason once the page is open.
	again := ask("now these words, which the owner never read")
	require.Equal(t, c.ID, again.ID)
	require.Equal(t, "now these words, which the owner never read", again.Reason)

	begin := func(digest string) (int, string) {
		form := url.Values{"session": {vault.ID}, "for": {approval.ForSession}}
		if digest != "" {
			form.Set("digest", digest)
		}
		req := httptest.NewRequest(http.MethodPost, path+"/open/begin", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: consoleToken(testKey)})
		rr := do(mux, req)
		return rr.Code, rr.Body.String()
	}
	for _, digest := range []string{shown, ""} {
		code, text := begin(digest)
		require.Equal(t, http.StatusConflict, code, text)
		require.Contains(t, text, "the facts changed since this page showed them")
	}
	for _, route := range []string{"/open/finish"} {
		form := url.Values{"session": {vault.ID}, "for": {approval.ForSession}, "digest": {shown}, "id": {"x"},
			"response": {"{}"}}
		req := httptest.NewRequest(http.MethodPost, path+route, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: consoleToken(testKey)})
		rr := do(mux, req)
		require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
		require.Contains(t, rr.Body.String(), "the facts changed since this page showed them", route)
	}

	now2, err := approval.ConversationDigest(again)
	require.NoError(t, err)
	code, text := begin(now2)
	require.NotContains(t, text, "the facts changed", "the facts as they stand pass the check: %d", code)
	got, err := store.BoardConversationByID(ctx, db, c.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationRequested, got.State, "nothing was opened")
}

// A converse conversation's page: the converse badge on Into, the choices up
// to two hours with one hour preselected whatever the agent asked for, the
// two-hour cap, no release checkbox but the line saying why, and the owner's
// own sessions alone to pick from.
func TestBoardConversationPage_Converse(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	session := func(name, home, account string) core.Session {
		_, err := store.EnsureProject(ctx, db, home, home)
		require.NoError(t, err)
		id, err := core.NewID()
		require.NoError(t, err)
		s := core.Session{ID: id, Name: name, ProjectSlug: home, Status: core.SessionActive, Account: account,
			CreatedAt: now, UpdatedAt: now}
		require.NoError(t, store.CreateSession(ctx, db, s))
		return s
	}
	talker := session("_example_talker:cc/talk-a", "example-co-app", "_example_talker")
	vault := session("cc/vault-a", "example-co-vault", "")
	session("_example_talker:cc/vault-b", "example-co-vault", "_example_talker")
	c, _, err := store.RequestBoardConversation(ctx, db, store.BoardConversationRequest{Project: "example-co-vault",
		Reason: "how do the vault notes read", Duration: approval.For2h, TTL: approval.RequestTTL,
		Reach: store.BoardConversationReachConverse, Requester: store.BoardConversationParty{Session: talker.ID,
			Account: "_example_talker", Home: "example-co-app"}}, now)
	require.NoError(t, err)

	svc := approval.New(approval.Config{DB: db, Events: events.NewRecorder(db), LeaseCap: 8 * time.Hour,
		BoardConversationLimits: store.BoardConversationLimits{MaxMessages: 200, MaxBytes: 262144, MaxTextBytes: 4096}})
	cs, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey, Level: "advanced", Approvals: svc,
		Features: config.Features{MessageBoard: true}})
	require.NoError(t, err)
	mux := http.NewServeMux()
	cs.Register(mux)

	rr := do(mux, authedReq(httptest.NewRequest(http.MethodGet, "/console/board/conversations/"+c.ID+"?format=json", nil)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var one struct {
		Conversation approval.ConversationFacts `json:"conversation"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &one))
	require.Equal(t, store.BoardConversationReachConverse, one.Conversation.Reach)
	require.True(t, one.Conversation.NoRelease)
	require.Equal(t, approval.For1h, one.Conversation.Default)
	require.Len(t, one.Conversation.Candidates, 1, "the owner's own session alone")
	require.Equal(t, vault.ID, one.Conversation.Candidates[0].Session)

	rr = do(mux, authedReq(httptest.NewRequest(http.MethodGet, "/console/board/conversations/"+c.ID, nil)))
	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()
	require.Contains(t, body, `data-reach="converse"`)
	require.Contains(t, body, `data-no-release>`)
	require.NotContains(t, body, `name="release"`, "no release is offered")
	require.Contains(t, body, `name="for" value="1h" checked>`, "one hour, whatever the agent asked for")
	for _, d := range []string{approval.ForSession, approval.For2h} {
		require.Contains(t, body, `name="for" value="`+d+`">`)
	}
	require.NotContains(t, body, `value="4h"`, "nothing past two hours")
}
