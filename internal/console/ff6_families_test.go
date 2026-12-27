package console

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// FF6: the family page. Every change previews first and applies with the
// preview's hash; a release takes the owner's passkey under peer_auth and the
// loosen proof (refusedFromAgent plus the confirm) without it; a pure
// tightening takes a confirm, an agent's process included; switched off, a
// fence that exists still shows, read-only.

const (
	ffFamily = "example-co"
	ffAlpha  = "example-alpha"
	ffBeta   = "example-beta"
	ffGamma  = "example-gamma"
	ffOutTo  = "example-outside"
)

// ffProjects registers the fixture's open projects.
func ffProjects(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, slug := range []string{ffAlpha, ffBeta, ffGamma, ffOutTo} {
		_, err := store.EnsureProject(context.Background(), db, slug, slug)
		require.NoError(t, err)
	}
}

// ffPreviewAnswer is the preview's JSON answer.
type ffPreviewAnswer struct {
	Summary string `json:"summary"`
	Hash    string `json:"hash"`
	Release bool   `json:"release"`
	Blocked bool   `json:"blocked"`
	Proof   string `json:"proof"`
}

// ffPreviewPath is a change's preview route: a fence's from the index, any
// other from its family's page.
func ffPreviewPath(change url.Values) string {
	if change.Get("kind") == store.FamilyChangeFence {
		v := url.Values{"family": {ffFamily}}
		for k, vals := range change {
			v[k] = vals
		}
		return "/console/families?" + v.Encode()
	}
	return "/console/families/" + ffFamily + "/change?" + change.Encode()
}

// ffPreviewPage is the page a browser gets for it: the index's address opens
// the section.
func ffPreviewPage(change url.Values) string {
	return strings.Replace(ffPreviewPath(change), "/console/families?", "/console/settings?s=families&", 1)
}

// ffPreview reads change's preview as JSON with the bearer key.
func ffPreview(t *testing.T, mux http.Handler, change url.Values) ffPreviewAnswer {
	t.Helper()
	req := authedReq(httptest.NewRequest(http.MethodGet, ffPreviewPath(change), nil))
	req.Header.Set("Accept", "application/json")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var p ffPreviewAnswer
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &p))
	require.NotEmpty(t, p.Hash)
	return p
}

// ffApplyForm is change's apply form: its fields, the hash and the confirm.
func ffApplyForm(change url.Values, hash string) url.Values {
	form := url.Values{"hash": {hash}, "confirm": {"1"}}
	for k, vals := range change {
		form[k] = vals
	}
	return form
}

// ffPost posts form to path with dress applied (the bearer key when nil),
// asking for JSON.
func ffPost(t *testing.T, mux http.Handler, path string, form url.Values, dress func(*http.Request) *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8081"+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if dress == nil {
		req = authedReq(req)
	} else {
		req = dress(req)
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

const ffChangePath = "/console/families/" + ffFamily + "/change"

// ffEvents is every family.changed event, newest first.
func ffEvents(t *testing.T, db *sql.DB) []core.Event {
	t.Helper()
	evs, err := events.NewRecorder(db).ByKinds(context.Background(), []core.EventKind{core.EventFamilyChanged}, "", "", 50)
	require.NoError(t, err)
	return evs
}

// ffAgentSocket dresses a request as an agent's process on the peer_auth
// socket, the owner's uid: FromAgent answers true.
func ffAgentSocket(t *testing.T, policy *access.Policy) func(*http.Request) *http.Request {
	t.Helper()
	view, ok := policy.PeerView(501)
	require.True(t, ok)
	return func(req *http.Request) *http.Request {
		ctx := access.WithAgentChain(access.WithView(req.Context(), view), func() bool { return true })
		return req.WithContext(ctx)
	}
}

// Off with no fenced family: the Families screen is the open families' (they
// are core), and nothing of a fence shows. No level key, no fence offered on
// a card or a family's page, no level in the new family's dialog; the fence
// preview answers the switched-off page, and nothing applies.
func TestFF6Families_OffWithNoFenceOffersNoFence(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{})
	ffProjects(t, db)
	_, err := store.SaveProjectFamily(context.Background(), db, "", ffFamily, []string{ffAlpha, ffBeta})
	require.NoError(t, err)

	index := getHTMLBody(t, mux, "/console/settings?s=families")
	require.Contains(t, index, `data-open-family="`+ffFamily+`"`)
	require.Contains(t, index, "data-family-new")
	for _, fence := range []string{`class="fam-key"`, "kind=fence", `<input type="radio" name="level"`, "data-families-readonly"} {
		require.NotContains(t, index, fence)
	}
	page := getHTMLBody(t, mux, "/console/families/"+ffFamily)
	require.Contains(t, page, `data-member="`+ffAlpha+`"`)
	require.NotContains(t, page, "kind=fence")

	for _, path := range []string{ffPreviewPath(url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha}}),
		"/console/families/" + ffFamily + "/change?kind=fence&level=sealed"} {
		req := authedReq(httptest.NewRequest(http.MethodGet, path, nil))
		req.Header.Set("Accept", "application/json")
		rr := do(mux, req)
		require.Equal(t, http.StatusForbidden, rr.Code, path)
		require.Contains(t, rr.Body.String(), "disabled", path)
	}
	rr := ffPost(t, mux, ffChangePath, url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha},
		"hash": {"sha256:x"}, "confirm": {"1"}}, nil)
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	// A new family at a fenced level is refused too, before any preview.
	rr = postForm(mux, "/console/families/save", url.Values{"name": {"example-new"}, "level": {"sealed"},
		"members": {ffGamma}}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")
	fenced, err := store.FencedFamilies(context.Background(), db)
	require.NoError(t, err)
	require.Empty(t, fenced)
	settings := getHTMLBody(t, mux, "/console/settings?s=workspaces")
	require.Contains(t, settings, "data-families-link", "the open families have the screen")
	require.NotContains(t, settings, "workspace-tag fenced")
}

// Off with a fence that exists: the page shows it, read-only, with nothing
// to press, and every change route answers the switched-off page.
func TestFF6Families_OffShowsAFenceReadOnly(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{})
	storetest.FenceFamily(t, db, ffFamily, core.IsolationConfidential, map[string]core.Isolation{
		ffAlpha: core.IsolationOpen, ffBeta: core.IsolationSealed})

	var data familiesData
	getJSON(t, mux, "/console/families?format=json", &data)
	require.False(t, data.On)
	require.True(t, data.ReadOnly)
	require.Len(t, data.Families, 1)
	require.Equal(t, ffFamily, data.Families[0].Name)

	page := getHTMLBody(t, mux, "/console/families/"+ffFamily)
	require.Contains(t, page, "data-families-readonly")
	require.Contains(t, page, `data-member="`+ffAlpha+`"`)
	require.Contains(t, page, `data-member="`+ffBeta+`"`)
	require.Contains(t, page, "sealed compartment")
	require.NotContains(t, page, `name="kind"`, "no change form while off")
	require.NotContains(t, page, "data-seam-query data-role-to", "no member menu while off")
	index := getHTMLBody(t, mux, "/console/settings?s=families")
	require.Contains(t, index, "data-families-readonly")
	require.Contains(t, index, `class="fam-key"`, "a fence that holds keeps the key that reads it")
	require.Contains(t, index, `View<svg`, "switched off, a fenced card opens its page to read, not to manage")
	require.NotContains(t, index, `Manage<svg`)
	workspaces := getHTMLBody(t, mux, "/console/settings?s=workspaces")
	require.Contains(t, workspaces, "data-families-link")
	require.Contains(t, workspaces, `<a class="workspace-tag fenced lv-confidential" href="/console/families/`+ffFamily+`"`)

	change := url.Values{"kind": {"level"}, "level": {"sealed"}}
	preview := ffPreview(t, mux, change)
	previewPage := getHTMLBody(t, mux, ffPreviewPage(change))
	require.NotContains(t, previewPage, `name="confirm"`, "a preview offers nothing to press while off")
	rr := ffPost(t, mux, ffChangePath, ffApplyForm(change, preview.Hash), nil)
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "disabled")
	require.Empty(t, ffEvents(t, db))
}

// Without peer_auth every change kind previews, then applies with its hash
// and a confirm: a tightening and a release alike (the release's loosen
// proof is refusedFromAgent plus the confirm). Each records its change and a
// family.changed event with ids and hashes only, and the page shows the
// family's members, level, flows and change record.
func TestFF6Families_EveryChangePreviewsThenApplies(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	ctx := context.Background()

	index := getHTMLBody(t, mux, "/console/settings?s=families")
	require.Contains(t, index, "data-family-new")
	require.Contains(t, index, `value="`+ffAlpha+`"`)

	steps := []struct {
		change  url.Values
		release bool
	}{
		{url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha, ffBeta}}, false},
		{url.Values{"kind": {"attach"}, "project": {ffGamma}, "own": {"open"}}, true},
		{url.Values{"kind": {"role"}, "project": {ffGamma}, "own": {"confidential"}}, false},
		{url.Values{"kind": {"level"}, "level": {"sealed"}}, false},
		{url.Values{"kind": {"flow_add"}, "project": {ffOutTo}, "kinds": {"task", "note"}}, true},
		{nil, false}, // flow_end: its flow's id is read once the flow exists
		{url.Values{"kind": {"detach"}, "project": {ffGamma}}, true},
		{url.Values{"kind": {"unfence"}}, true},
	}
	for i, step := range steps {
		change := step.change
		if change == nil {
			flows, err := store.FamilyFlows(ctx, db, ffFamily)
			require.NoError(t, err)
			require.Len(t, flows, 1)
			change = url.Values{"kind": {"flow_end"}, "flow": {flows[0].ID}}
		}
		kind := change.Get("kind")
		p := ffPreview(t, mux, change)
		require.Equal(t, step.release, p.Release, kind)
		require.Equal(t, store.FamilyProofConfirm, p.Proof, kind)
		page := getHTMLBody(t, mux, ffPreviewPage(change))
		require.Contains(t, page, "data-family-preview", kind)
		require.Contains(t, page, p.Hash, "%s: the page shows the hash it approves", kind)
		require.Contains(t, page, `name="confirm" value="1"`, kind)
		const opensWords = "This change lets content reach a place it could not reach before."
		switch kind {
		case "flow_add":
			// A flow is its own edge, outside the fences' reach: the preview
			// words it from the change (R2, 2026-12-08: it showed no line).
			require.Contains(t, page, "plain members may now send note and task items into "+ffOutTo+" through this flow")
			require.Contains(t, page, opensWords, "a flow opens an edge")
		case "unfence":
			// A release by its kind whose lines all close says so (R2: the
			// banner claimed reach opens over lines that all closed).
			require.Contains(t, page, "An unfence is always a release, so it takes your approval even though")
			require.NotContains(t, page, opensWords)
		}

		rr := ffPost(t, mux, ffChangePath, ffApplyForm(change, p.Hash), nil)
		require.Equal(t, http.StatusOK, rr.Code, "%s: %s", kind, rr.Body.String())
		var got familyApplyAnswer
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		require.True(t, got.Applied, kind)
		require.Equal(t, p.Hash, got.Change.Hash, kind)
		require.Equal(t, store.FamilyProofConfirm, got.Change.Proof, kind)
		require.Equal(t, store.FamilyDecidedByOwner, got.Change.DecidedBy, kind)

		evs := ffEvents(t, db)
		require.Len(t, evs, i+1, kind)
		e := evs[0]
		require.Equal(t, got.Change.ID, e.ItemID, kind)
		require.Empty(t, e.ProjectSlug, "%s: no project rides the event", kind)
		require.Equal(t, kind, e.Payload["kind"])
		require.Equal(t, p.Hash, e.Payload["preview_hash"])
		require.Equal(t, step.release, e.Payload["release"])
		require.Equal(t, store.FamilyProofConfirm, e.Payload["proof"])
		require.Equal(t, "console", e.Payload["by"])
		raw, err := json.Marshal(e.Payload)
		require.NoError(t, err)
		for _, slug := range []string{ffFamily, ffAlpha, ffBeta, ffGamma, ffOutTo} {
			require.NotContains(t, string(raw), slug, "%s: ids and hashes only", kind)
		}

		if kind == "level" {
			// Mid-way, the family's page shows it whole.
			var data familiesData
			getJSON(t, mux, "/console/families/"+ffFamily+"?format=json", &data)
			require.NotNil(t, data.Family)
			require.Equal(t, core.IsolationSealed, data.Family.Level)
			require.Len(t, data.Family.Members, 3)
			require.Len(t, data.Family.Changes, 4, "the change record")
			page := getHTMLBody(t, mux, "/console/families/"+ffFamily)
			require.Contains(t, page, `id="family-changes"`)
			require.Contains(t, page, `data-member="`+ffGamma+`" data-role="compartment"`)
		}
		if kind == "flow_add" {
			page := getHTMLBody(t, mux, "/console/families/"+ffFamily)
			require.Contains(t, page, "into <a href=\"/console/projects/"+ffOutTo+"\">")
		}
	}
	fenced, err := store.FencedFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, fenced, "unfenced")
	changes, err := store.FamilyChanges(ctx, db, ffFamily)
	require.NoError(t, err)
	require.Len(t, changes, len(steps), "the record outlives the family")
}

// A browser's form posts land back on the family page's change record, and
// a preview offers the confirm form, with an in-page confirm.
func TestFF6Families_BrowserFollowsToTheRecord(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	change := url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha}}
	p := ffPreview(t, mux, change)
	page := getHTMLBody(t, mux, ffPreviewPage(change))
	require.Contains(t, page, `action="`+ffChangePath+`"`)
	require.Contains(t, page, "data-confirm=")

	req := httptest.NewRequest(http.MethodPost, ffChangePath, strings.NewReader(ffApplyForm(change, p.Hash).Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := do(mux, authedReq(req))
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	loc := rr.Header().Get("Location")
	require.True(t, strings.HasPrefix(loc, "/console/families/"+ffFamily+"?notice="), loc)
	require.True(t, strings.HasSuffix(loc, "#family-changes"), loc)
}

// A decision whose preview moved applies nothing and answers the preview as
// it stands; a missing confirm or hash is refused before anything is read.
func TestFF6Families_AMovedHashAnswersAFreshPreview(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	storetest.FenceFamily(t, db, ffFamily, core.IsolationConfidential, map[string]core.Isolation{ffAlpha: core.IsolationOpen})

	attach := url.Values{"kind": {"attach"}, "project": {ffBeta}, "own": {"open"}}
	stale := ffPreview(t, mux, attach)
	// The world moves: the family's level changes after the preview.
	storetest.FamilyChange(t, db, store.FamilyChange{Kind: store.FamilyChangeLevel, Family: ffFamily, Level: core.IsolationSealed})
	fresh := ffPreview(t, mux, attach)
	require.NotEqual(t, stale.Hash, fresh.Hash)

	rr := ffPost(t, mux, ffChangePath, ffApplyForm(attach, stale.Hash), nil)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	var moved struct {
		Moved   bool            `json:"moved"`
		Preview ffPreviewAnswer `json:"preview"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &moved))
	require.True(t, moved.Moved)
	require.Equal(t, fresh.Hash, moved.Preview.Hash, "the preview as it stands now")
	require.Empty(t, ffEvents(t, db))

	// A browser is sent to that fresh preview, with the reason.
	req := httptest.NewRequest(http.MethodPost, ffChangePath, strings.NewReader(ffApplyForm(attach, stale.Hash).Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = do(mux, authedReq(req))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), ffChangePath+"?")
	require.Contains(t, rr.Header().Get("Location"), "error=")

	for name, form := range map[string]url.Values{
		"no confirm": {"kind": {"attach"}, "project": {ffBeta}, "own": {"open"}, "hash": {fresh.Hash}},
		"no hash":    {"kind": {"attach"}, "project": {ffBeta}, "own": {"open"}, "confirm": {"1"}},
		"two hashes": {"kind": {"attach"}, "project": {ffBeta}, "own": {"open"}, "confirm": {"1"}, "hash": {fresh.Hash, fresh.Hash}},
		"a family":   {"kind": {"attach"}, "project": {ffBeta}, "own": {"open"}, "confirm": {"1"}, "hash": {fresh.Hash}, "family": {"x"}},
	} {
		rr := ffPost(t, mux, ffChangePath, form, nil)
		require.Equal(t, http.StatusBadRequest, rr.Code, "%s: %s", name, rr.Body.String())
	}
	require.Empty(t, ffEvents(t, db))
}

// Without peer_auth, an agent's process (FromAgent) is refused a release --
// the loosen proof -- and confirms a pure tightening, recorded as an agent's
// decision.
func TestFF6Families_AnAgentsProcessTightensButNeverReleases(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	storetest.FenceFamily(t, db, ffFamily, core.IsolationConfidential, map[string]core.Isolation{
		ffAlpha: core.IsolationOpen, ffBeta: core.IsolationOpen})
	agent := ffAgentSocket(t, consolePolicy(t))
	agentKeyed := func(req *http.Request) *http.Request { return agent(authedReq(req)) }

	release := url.Values{"kind": {"flow_add"}, "project": {ffOutTo}, "kinds": {"board"}}
	p := ffPreview(t, mux, release)
	require.True(t, p.Release)
	rr := ffPost(t, mux, ffChangePath, ffApplyForm(release, p.Hash), agentKeyed)
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "a process an agent started")
	require.Empty(t, ffEvents(t, db))

	tighten := url.Values{"kind": {"role"}, "project": {ffBeta}, "own": {"confidential"}}
	p = ffPreview(t, mux, tighten)
	require.False(t, p.Release)
	rr = ffPost(t, mux, ffChangePath, ffApplyForm(tighten, p.Hash), agentKeyed)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var got familyApplyAnswer
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	require.Equal(t, familyDecidedByAgent, got.Change.DecidedBy)
	evs := ffEvents(t, db)
	require.Len(t, evs, 1)
	require.Equal(t, familyDecidedByAgent, evs[0].Payload["by"])
}

// Under peer_auth: a pure tightening takes a confirm, a release only the
// owner's passkey, over the change's canonical hash, from the browser the
// owner signed in. The confirm route refuses a release; the ceremony refuses
// the bearer key, an agent's process, a tightening and a hash that moved.
func TestFF6Families_UnderPeerAuthEveryReleaseTakesThePasskey(t *testing.T) {
	lc := signinNewLockedConsole(t, func(c *Config) { c.Features = config.Features{FamilyFences: true} })
	ffProjects(t, lc.db)
	browser := func(req *http.Request) *http.Request {
		b := lc.browser(req.Method, strings.TrimPrefix(req.URL.String(), "http://localhost:8081"), "", nil)
		b.Body, b.ContentLength = req.Body, req.ContentLength
		b.Header.Set("Accept", "application/json")
		return b
	}

	// A tightening: fencing two open projects, confirmed in the browser.
	fence := url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha, ffBeta}}
	p := ffPreview(t, lc.mux, fence)
	require.False(t, p.Release)
	require.Equal(t, store.FamilyProofConfirm, p.Proof)
	rr := ffPost(t, lc.mux, ffChangePath, ffApplyForm(fence, p.Hash), browser)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// A release: attaching a project.
	attach := url.Values{"kind": {"attach"}, "project": {ffGamma}, "own": {"open"}}
	p = ffPreview(t, lc.mux, attach)
	require.True(t, p.Release)
	require.Equal(t, store.FamilyProofPasskey, p.Proof)
	rr = ffPost(t, lc.mux, ffChangePath, ffApplyForm(attach, p.Hash), browser)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "takes your passkey")

	_, page := lc.get(t, ffPreviewPage(attach), "")
	require.Contains(t, page, "data-needs-passkey", "no passkey is enrolled yet")
	ceremony := url.Values{"hash": {p.Hash}}
	for k, v := range attach {
		ceremony[k] = v
	}
	rr = ffPost(t, lc.mux, ffChangePath+"/begin", ceremony, browser)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "Approvers page")

	key, err := passkeytest.New(true)
	require.NoError(t, err)
	cred := enrollPasskeyByCode(t, lc.db, lc.svc, key, "key")
	_, page = lc.get(t, ffPreviewPage(attach), "")
	require.Contains(t, page, `id="fam-passkey"`)
	require.Contains(t, page, `data-passkey-begin="`+ffChangePath+`/begin"`)
	require.NotContains(t, page, `name="confirm" value="1"`, "a release offers no confirm under peer_auth")

	// The bearer key and an agent's process never begin one.
	rr = ffPost(t, lc.mux, ffChangePath+"/begin", ceremony, nil)
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	rr = ffPost(t, lc.mux, ffChangePath+"/begin", ceremony, ffAgentSocket(t, lc.policy))
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "a process an agent started")
	// Nor does a tightening.
	tighten := url.Values{"kind": {"role"}, "project": {ffBeta}, "own": {"sealed"}}
	tp := ffPreview(t, lc.mux, tighten)
	tc := url.Values{"hash": {tp.Hash}}
	for k, v := range tighten {
		tc[k] = v
	}
	rr = ffPost(t, lc.mux, ffChangePath+"/begin", tc, browser)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "only tightens")
	// Nor a hash that is not the preview's.
	bad := url.Values{"hash": {"sha256:" + strings.Repeat("0", 64)}}
	for k, v := range attach {
		bad[k] = v
	}
	rr = ffPost(t, lc.mux, ffChangePath+"/begin", bad, browser)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"moved": true`)

	rr = ffPost(t, lc.mux, ffChangePath+"/begin", ceremony, browser)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var begun struct {
		ID      string          `json:"id"`
		Options json.RawMessage `json:"options"`
		Hash    string          `json:"hash"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &begun))
	require.Equal(t, p.Hash, begun.Hash)
	want, err := approval.HashChallenge(p.Hash)
	require.NoError(t, err)
	require.Contains(t, string(begun.Options), base64.RawURLEncoding.EncodeToString(want),
		"the passkey signs the change's canonical hash")
	assertion, err := key.Get(begun.Options, approverOrigin)
	require.NoError(t, err)
	finish := url.Values{"id": {begun.ID}, "response": {string(assertion)}}
	for k, v := range ceremony {
		finish[k] = v
	}
	rr = ffPost(t, lc.mux, ffChangePath+"/finish", finish, browser)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var got familyApplyAnswer
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	require.Equal(t, store.FamilyProofPasskey, got.Change.Proof)
	require.Equal(t, cred.ID, got.Change.CredentialID)
	require.Equal(t, store.FamilyDecidedByOwner, got.Change.DecidedBy)
	evs := ffEvents(t, lc.db)
	require.Len(t, evs, 2)
	require.Equal(t, cred.ID, evs[0].Payload["credential"])
	require.Equal(t, store.FamilyProofPasskey, evs[0].Payload["proof"])
	require.Equal(t, true, evs[0].Payload["release"])

	// A finish replayed finds no ceremony: single use.
	rr = ffPost(t, lc.mux, ffChangePath+"/finish", finish, browser)
	require.NotEqual(t, http.StatusOK, rr.Code, rr.Body.String())

	// An agent's process confirms a pure tightening under peer_auth too, at
	// the preview as it stands since the attach.
	rr = ffPost(t, lc.mux, ffChangePath, ffApplyForm(tighten, tp.Hash), ffAgentSocket(t, lc.policy))
	require.Equal(t, http.StatusConflict, rr.Code, "the attach moved the role change's preview")
	tp = ffPreview(t, lc.mux, tighten)
	rr = ffPost(t, lc.mux, ffChangePath, ffApplyForm(tighten, tp.Hash), ffAgentSocket(t, lc.policy))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	require.Equal(t, familyDecidedByAgent, got.Change.DecidedBy)
}

// Open families show beside the fenced ones, each offering to fence it: its
// card's Fence menu and its page's level tiles each open the preview of that
// open family's fence, and its members move with it.
func TestFF6Families_OpenFamiliesOfferFenceIt(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	_, err := store.SaveProjectFamily(context.Background(), db, "", ffFamily, []string{ffAlpha, ffBeta})
	require.NoError(t, err)

	index := getHTMLBody(t, mux, "/console/settings?s=families")
	for _, level := range []string{"confidential", "sealed"} {
		require.Contains(t, index, `<a href="/console/families/`+ffFamily+`/change?kind=fence&amp;level=`+level+`" data-seam-query>`)
	}
	var data familiesData
	getJSON(t, mux, "/console/families?format=json", &data)
	require.Len(t, data.Open, 1)
	require.Empty(t, data.Families)

	page := getHTMLBody(t, mux, "/console/families/"+ffFamily)
	require.Contains(t, page, `<section class="fam-map lv-open" id="family-members"`)
	require.Contains(t, page, `<div class="fam-tile lv-open is-current" aria-current="true">`)
	for _, level := range []string{"confidential", "sealed"} {
		require.Contains(t, page, `href="/console/families/`+ffFamily+`/change?kind=fence&amp;level=`+level+`" data-seam-query data-fence-to="`+level+`"`)
	}

	fence := url.Values{"kind": {"fence"}, "level": {"sealed"}}
	req := authedReq(httptest.NewRequest(http.MethodGet, ffChangePath+"?"+fence.Encode(), nil))
	req.Header.Set("Accept", "application/json")
	rr := do(mux, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var p ffPreviewAnswer
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &p))
	require.False(t, p.Release, "fencing open projects only tightens")
	rr = ffPost(t, mux, ffChangePath, ffApplyForm(fence, p.Hash), nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	fenced, err := store.FencedFamilies(context.Background(), db)
	require.NoError(t, err)
	require.Len(t, fenced, 1)
	open, err := store.ProjectFamilies(context.Background(), db)
	require.NoError(t, err)
	require.NotContains(t, open, ffFamily, "the open family moved out of the setting")
}

// A family preview leaves out a locked project's work: under peer_auth, a
// browser that has not unlocked the locked member sees neither its live
// conversations nor the items a detach would release from it, and one line
// says so, with no number; the unlocked members' counts still show, and the
// hash is still the one over the whole world. Unlocked, the browser sees it.
func TestFF6Families_APreviewWithholdsALockedProjectsWork(t *testing.T) {
	lc := signinNewLockedConsole(t, func(c *Config) { c.Features = config.Features{FamilyFences: true} })
	ffProjects(t, lc.db)
	ctx := context.Background()
	storetest.FamilyChange(t, lc.db, store.FamilyChange{Kind: store.FamilyChangeFence, Family: ffFamily,
		Level: core.IsolationConfidential, Members: []string{ffAlpha, ffBeta, lockedSlug}})
	now := time.Now().UTC()
	session := func(project, name string) string {
		id := mustID(t)
		require.NoError(t, store.CreateSession(ctx, lc.db, core.Session{ID: id, Name: name, ProjectSlug: project,
			Status: core.SessionActive, Ambient: true, CreatedAt: now, UpdatedAt: now}))
		return id
	}
	fromAlpha := session(ffAlpha, "cc/alpha-live")
	session(lockedSlug, "cc/locked-live")
	for _, project := range []string{lockedSlug, ffBeta} {
		require.NoError(t, store.CreateTask(ctx, lc.db, core.Task{ID: mustID(t), ProjectSlug: project, Title: "written from alpha",
			Status: core.TaskOpen, CreatedBy: fromAlpha, CreatedAt: now, UpdatedAt: now}))
	}

	type previewInfo struct {
		Hash     string `json:"hash"`
		Withheld bool   `json:"withheld"`
		Preview  struct {
			Info store.FamilyChangeInfo `json:"info"`
		} `json:"preview"`
	}
	read := func(change url.Values, unlock string) (previewInfo, string) {
		t.Helper()
		path := ffPreviewPath(change)
		req := lc.browser(http.MethodGet, path, unlock, nil)
		req.Header.Set("Accept", "application/json")
		rr := lc.do(req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var p previewInfo
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &p))
		code, page := lc.get(t, path, unlock)
		require.Equal(t, http.StatusOK, code)
		return p, page
	}
	full := func(change store.FamilyChange) store.FamilyChangePreview {
		t.Helper()
		p, err := store.PreviewFamilyChange(ctx, lc.db, change, time.Now().UTC())
		require.NoError(t, err)
		return p
	}

	// A level change moves every member's fence: the locked member's live
	// conversation stays out, the plain member's shows.
	level := url.Values{"kind": {"level"}, "level": {"sealed"}}
	world := full(store.FamilyChange{Kind: store.FamilyChangeLevel, Family: ffFamily, Level: core.IsolationSealed})
	require.Len(t, world.Info.Conversations, 2, "the world holds both homes' conversations")
	p, page := read(level, "")
	require.Equal(t, world.Hash, p.Hash, "the hash is over the whole world")
	require.True(t, p.Withheld)
	require.Equal(t, []store.HomeCount{{Project: ffAlpha, Count: 1}}, p.Preview.Info.Conversations)
	require.Contains(t, page, "homed in "+ffAlpha)
	require.NotContains(t, page, "homed in "+lockedSlug)
	require.Contains(t, page, familyWithheldWords)

	// A detach of the locked member: the copies it would release stay out.
	detachLocked := url.Values{"kind": {"detach"}, "project": {lockedSlug}}
	world = full(store.FamilyChange{Kind: store.FamilyChangeDetach, Family: ffFamily, Project: lockedSlug})
	require.Equal(t, 1, world.Info.Copies)
	p, page = read(detachLocked, "")
	require.Equal(t, world.Hash, p.Hash)
	require.True(t, p.Withheld)
	require.Zero(t, p.Preview.Info.Copies)
	require.Empty(t, p.Preview.Info.Conversations)
	require.NotContains(t, page, "written by sessions homed elsewhere")
	require.Contains(t, page, familyWithheldWords)

	// A detach of an unlocked member keeps its count, and says nothing more.
	p, page = read(url.Values{"kind": {"detach"}, "project": {ffBeta}}, "")
	require.False(t, p.Withheld)
	require.Equal(t, 1, p.Preview.Info.Copies)
	require.Contains(t, page, "1 item in "+ffBeta+" was written by sessions homed elsewhere")
	require.NotContains(t, page, familyWithheldWords)

	// A browser that unlocked the project sees what the change touches there.
	begun, cookie := lc.beginTerminal(t, lockedSlug, "")
	lc.approveCode(t, lockedSlug, begun.Code)
	p, page = read(level, cookie)
	require.False(t, p.Withheld)
	require.Len(t, p.Preview.Info.Conversations, 2)
	require.Contains(t, page, "homed in "+lockedSlug)
	require.NotContains(t, page, familyWithheldWords)
	p, _ = read(detachLocked, cookie)
	require.Equal(t, 1, p.Preview.Info.Copies)
}

// Families is a section of Settings with its chord, and its pages light
// Settings and mark its row. With fences on, or a fence that still holds with
// them off, it is listed at every level; with neither it is the open
// families' section, from Standard up.
func TestFF6Families_SettingsSection(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	link := `<a href="/console/settings?s=families" data-jump="`
	for _, path := range []string{"/console/settings?s=families",
		ffPreviewPage(url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha}})} {
		page := sbPage(t, mux, path)
		nav := sbNav(t, page)
		require.Regexp(t, `<a href="/console/settings" data-key="," data-tip="Settings" class="active" aria-current="page">`, nav, path)
		require.Contains(t, page, `data-section-link="families" class="active" aria-current="page"`, path)
		require.NotRegexp(t, `<a href="/console/projects"[^>]*class="[^"]*active`, nav, path)
	}
	require.Contains(t, sbNav(t, sbPage(t, mux, "/console/")), link, "offered on another screen")

	_, basic := newConsoleLevel(t, config.Features{FamilyFences: true}, "basic")
	require.Contains(t, sbNav(t, sbPage(t, basic, "/console/")), link, "Basic shows a section its owner turned on")

	offDB, off := newConsoleLevel(t, config.Features{}, "basic")
	require.NotContains(t, sbNav(t, sbPage(t, off, "/console/")), "s=families", "Basic, off, nothing fenced")
	storetest.FenceFamily(t, offDB, ffFamily, core.IsolationConfidential, map[string]core.Isolation{ffAlpha: core.IsolationOpen})
	require.Contains(t, sbNav(t, sbPage(t, off, "/console/")), link, "a fence that still holds keeps its section")

	for _, lvl := range []string{"standard", "advanced"} {
		_, plain := newConsoleLevel(t, config.Features{}, lvl)
		require.Contains(t, sbNav(t, sbPage(t, plain, "/console/")), link, "%s: the open families' section", lvl)
		require.Contains(t, sbPage(t, plain, "/console/settings?s=families"), `data-section-link="families" class="active" aria-current="page"`, lvl)
	}
}

// Settings > Workspaces keeps no family of its own: its head opens the
// Families screen, its count of families counts both kinds and opens it too,
// and its Family column names each project's family, a fenced one in its
// level's tone, each a way into that family's page.
func TestFF6Families_SettingsWorkspacesLinksFamilies(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	page := getHTMLBody(t, mux, "/console/settings?s=workspaces")
	require.Contains(t, page, `<a class="btn small" href="/console/families" data-families-link>`)
	require.Contains(t, page, `<strong>0</strong> families</a>`)

	_, err := store.SaveProjectFamily(context.Background(), db, "", "example-open", []string{ffGamma, ffOutTo})
	require.NoError(t, err)
	storetest.FenceFamily(t, db, ffFamily, core.IsolationConfidential, map[string]core.Isolation{
		ffAlpha: core.IsolationOpen, ffBeta: core.IsolationSealed})
	page = getHTMLBody(t, mux, "/console/settings?s=workspaces")
	require.Contains(t, page, `<strong>2</strong> families</a>`, "one open and one fenced")
	require.Contains(t, page, `<a class="workspace-tag fenced lv-confidential" href="/console/families/`+ffFamily+`"`)
	require.Contains(t, page, `<a class="workspace-tag fenced lv-sealed" href="/console/families/`+ffFamily+`"`)
	require.Equal(t, 2, strings.Count(page, `<a class="workspace-tag family" href="/console/families/example-open"`))
	require.NotContains(t, page, "data-fenced-famil", "no fenced families panel")
}

// A fenced family's member changes its role, or leaves, from one menu on its
// row: each entry opens that change's preview.
func TestFF6Families_MemberMenuOpensPreviews(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	storetest.FenceFamily(t, db, ffFamily, core.IsolationConfidential, map[string]core.Isolation{
		ffAlpha: core.IsolationOpen, ffBeta: core.IsolationSealed})
	page := getHTMLBody(t, mux, "/console/families/"+ffFamily)
	base := `href="/console/families/` + ffFamily + `/change?kind=`
	// A plain member may become either compartment; a sealed compartment may
	// become plain or confidential; neither is offered the role it has.
	require.Contains(t, page, base+`role&amp;own=confidential&amp;project=`+ffAlpha+`"`)
	require.Contains(t, page, base+`role&amp;own=sealed&amp;project=`+ffAlpha+`"`)
	require.NotContains(t, page, base+`role&amp;own=open&amp;project=`+ffAlpha+`"`)
	require.Contains(t, page, base+`role&amp;own=open&amp;project=`+ffBeta+`"`)
	require.NotContains(t, page, base+`role&amp;own=sealed&amp;project=`+ffBeta+`"`)
	require.Contains(t, page, base+`detach&amp;project=`+ffBeta+`"`)
	for _, link := range []url.Values{
		{"kind": {"role"}, "own": {"sealed"}, "project": {ffAlpha}},
		{"kind": {"detach"}, "project": {ffBeta}},
	} {
		require.Contains(t, getHTMLBody(t, mux, ffPreviewPage(link)), "data-family-preview", link.Encode())
	}
}

// The Attach form's default is "at its own level": an attach that names no
// level joins the project at its own isolation, so a confidential project
// comes in as a confidential compartment and an open one as a plain member.
// Joining at a looser level takes the form's choice by name. The preview
// carries the level it resolved into its apply form.
func TestFF6Families_AttachDefaultsToTheProjectsOwnLevel(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	ctx := context.Background()
	require.NoError(t, store.SetProjectIsolation(ctx, db, ffGamma, core.IsolationConfidential))

	fence := url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha, ffBeta}}
	rr := ffPost(t, mux, ffChangePath, ffApplyForm(fence, ffPreview(t, mux, fence).Hash), nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	page := getHTMLBody(t, mux, "/console/families/"+ffFamily)
	require.Contains(t, page, `<select class="kit-select" name="own"><option value="" selected>at its own level</option>`,
		"the attach form's default names no level")

	for _, tc := range []struct {
		slug    string
		summary string
		own     core.Isolation
		role    string
	}{
		{ffGamma, "Attach " + ffGamma + " to family " + ffFamily + " as a confidential compartment", core.IsolationConfidential, "compartment"},
		{ffOutTo, "Attach " + ffOutTo + " to family " + ffFamily + " as a plain member", core.IsolationOpen, "plain"},
	} {
		attach := url.Values{"kind": {"attach"}, "project": {tc.slug}, "own": {""}}
		p := ffPreview(t, mux, attach)
		require.Equal(t, tc.summary, p.Summary, tc.slug)
		preview := getHTMLBody(t, mux, ffPreviewPage(attach))
		require.Contains(t, preview, `name="own" value="`+string(tc.own)+`"`, "%s: the apply form names the level", tc.slug)

		resolved := url.Values{"kind": {"attach"}, "project": {tc.slug}, "own": {string(tc.own)}}
		rr := ffPost(t, mux, ffChangePath, ffApplyForm(resolved, p.Hash), nil)
		require.Equal(t, http.StatusOK, rr.Code, "%s: %s", tc.slug, rr.Body.String())
		page := getHTMLBody(t, mux, "/console/families/"+ffFamily)
		require.Contains(t, page, `data-member="`+tc.slug+`" data-role="`+tc.role+`"`, tc.slug)
	}

	// Named, a looser level is still the form's choice: a release.
	const loose = "example-loose"
	_, err := store.EnsureProject(ctx, db, loose, loose)
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(ctx, db, loose, core.IsolationConfidential))
	p := ffPreview(t, mux, url.Values{"kind": {"attach"}, "project": {loose}, "own": {"open"}})
	require.Equal(t, "Attach "+loose+" to family "+ffFamily+" as a plain member", p.Summary)
	require.True(t, p.Release)
}
