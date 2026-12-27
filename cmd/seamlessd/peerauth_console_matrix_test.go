package main

// Step 10's console rows: the console's browsers and socket callers against
// locked projects. The console is an owner surface, so the
// owner's own browser reads a locked project only once THAT browser is
// unlocked (a console unlock: approval-backed, cookie-scoped), and a socket
// caller reads what its agent tree's lease opens. A restricted local account
// has no console at all.
//
// The fixture (peerauth_console_matrix_helpers_test.go): example-finance (confidential)
// and example-legal (open) are locked; a leased agent planted both; the
// owner's example-open is not locked.

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/backup"
	"github.com/arctop/seamless/internal/console"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// cmCrawlers is how many of a crawl's GETs are in flight at once. A crawl
// sends a few hundred, and one after another they took most of the matrix's
// two minutes under -race.
const cmCrawlers = 8

// crawl GETs every target as c, HTML and JSON. Nothing below a 500; no
// locked project's secret or item id unless the project is in open (this
// caller reads it), and then the secrets it saw are reported. sawOpen says
// whether the owner's own content showed somewhere. The GETs go out
// cmCrawlers at a time (each is a read, as a browser's parallel fetches
// are); every answer is then judged in order on the test's goroutine.
func (d *cmDaemon) crawl(t *testing.T, c cmCaller, targets []string, open ...string) (seen map[string]bool, sawOpen bool) {
	t.Helper()
	type answer struct {
		status int
		body   string
		hdr    http.Header
		err    error
	}
	answers := make([]answer, 2*len(targets))
	slots := make(chan struct{}, cmCrawlers)
	var wg sync.WaitGroup
	for i := range answers {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			a := &answers[i]
			a.status, a.body, a.hdr, a.err = c.fetch(http.MethodGet, targets[i/2], nil, i%2 == 1)
		})
	}
	wg.Wait()
	seen = map[string]bool{}
	for i, target := range targets {
		for j, asJSON := range []bool{false, true} {
			a := answers[2*i+j]
			require.NoError(t, a.err, "%s GET %s", c.name, target)
			status, body, hdr := a.status, a.body, a.hdr
			what := c.name + " GET " + target
			if asJSON {
				what += " (json)"
			}
			// Non-fatal: a failing route is a finding, and the crawl goes on
			// to judge every other one.
			assert.Less(t, status, 500, "%s failed: %s", what, firstN(body, 300))
			d.noLockedContent(t, body, target, what, open...)
			d.noLockedContent(t, hdr.Get("Location"), target, what+" redirect", open...)
			for _, it := range d.secrets() {
				seen[it.project] = seen[it.project] || strings.Contains(body, it.secret)
			}
			sawOpen = sawOpen || strings.Contains(body, cmOpenMarker)
		}
	}
	return seen, sawOpen
}

// postTargets is every console POST route with the form each one reads,
// filled with each locked project's items. The login and logout forms (the
// browser's own credential), the update controls (no update check runs
// here), and Back up now and the restore (each makes or stages a backup;
// their own cases follow) are left out.
func (d *cmDaemon) postTargets(t *testing.T, pendingID string) []struct {
	target string
	form   url.Values
} {
	t.Helper()
	_, posts := consoleRoutes(t)
	var out []struct {
		target string
		form   url.Values
	}
	seen := map[string]bool{}
	add := func(target string, form url.Values) {
		if seen[target] {
			return
		}
		seen[target] = true
		out = append(out, struct {
			target string
			form   url.Values
		}{target, form})
	}
	for _, pattern := range posts {
		if pattern == "/console/login" || pattern == "/console/logout" || strings.HasPrefix(pattern, "/console/settings/updates") ||
			pattern == "/console/settings/backups/now" || pattern == "/console/settings/backups/restore" {
			continue
		}
		for _, it := range d.secrets() {
			note, ok, err := store.NoteByID(context.Background(), d.db, it.noteID)
			require.NoError(t, err)
			require.True(t, ok)
			loosen := "open"
			if it.project == cmLegal {
				loosen = "confidential" // a tighten, confirmed
			}
			p := it.project
			forms := map[string]url.Values{
				"/console/projects/{slug}/isolation":   {"state": {loosen}, "confirm": {"1"}},
				"/console/favorites/{kind}/{id}":       {"favorite": {"1"}},
				"/console/gardener/{id}/retarget":      {"to": {cmOpen}},
				"/console/families/save":               {"name": {"fam"}, "members": {p + "," + cmOpen}},
				"/console/families/delete":             {"original_name": {"fam"}},
				"/console/settings/briefing/preview":   {"project": {p}},
				"/console/gardener/group/dismiss":      {"kind": {"archive"}},
				"/console/tasks/{id}/status":           {"to": {"done"}},
				"/console/tasks/{id}/gate/clear":       {"note": {"probe"}},
				"/console/tasks/{id}/gate":             {"who": {"owner"}, "what": {"probe"}},
				"/console/settings/level":              {"level": {"advanced"}},
				"/console/settings/byline":             {"byline": {"on"}},
				"/console/settings/features":           {"feature_research": {"1"}, "feature_screening": {"1"}, "feature_diary": {"1"}},
				"/console/settings/embeddings/mode":    {"mode": {"auto"}},
				"/console/settings/embeddings/reembed": {},
				"/console/held/lockdown":               {"on": {"0"}},
				"/console/held/corpus/safe":            {"path": {note.FilePath}},
				"/console/held/corpus/accept":          {"path": {note.FilePath}},
				"/console/access/request":              {"project": {p}},
				"/console/access/{id}/approve":         {"duration": {"1h"}, "digest": {"0000"}, "response": {"{}"}},
				"/console/unlock/{project}/finish":     {"id": {cmNoSuch}, "response": {"{}"}},
				"/console/lock/{project}/begin":        {"action": {"lock"}},
				"/console/lock/{project}/finish":       {"id": {cmNoSuch}, "action": {"lock"}, "response": {"{}"}},
				"/console/approvers/passkey/begin":     {"name": {"probe"}},
				"/console/approvers/passkey/finish":    {"id": {cmNoSuch}, "response": {"{}"}},
				"/console/approvers/passkey/confirm":   {"id": {cmNoSuch}, "code": {"AAAA-BBBB-CCCC-DDDD"}},
				"/console/approvers/touchid/enroll":    {"name": {"probe"}, "public_key": {"AAAA"}},
				// The settings in force: a save that changes nothing.
				"/console/settings/backups":               {"every": {"24h"}, "keep": {"7"}, "dir": {d.backupDir}},
				"/console/settings/backups/delete":        {"ref": {"folder:seamless-nosuch-20260101T000000Z.tar.gz"}},
				"/console/settings/backups/restore/begin": {"ref": {d.backupRef}, "mode": {"merge"}},
			}
			form := forms[pattern]
			if form == nil {
				form = url.Values{}
			}
			add(d.cmFill(pattern, it, pendingID), form)
			if pattern == "/console/favorites/{kind}/{id}" {
				for kind, id := range map[string]string{"note": it.noteID, "task": it.taskID, "session": it.sessID,
					"trial": it.trialID, "project": it.project, "plan": it.plan} {
					add("/console/favorites/"+kind+"/"+id, form)
				}
			}
			if pattern == "/console/memories/{id}/archive" {
				add("/console/memories/"+it.victimMemID+"/archive", form)
			}
			// A decision over selected rows, with the locked memory's own hash: only
			// the request's handle keeps it out.
			if pattern == "/console/library/decide" {
				mem, ok, err := store.MemoryByID(context.Background(), d.db, it.victimMemID)
				require.NoError(t, err)
				require.True(t, ok)
				item := mem.ID + "." + mem.ContentHash[:16]
				for _, do := range []string{"archive", "star"} {
					add(pattern, url.Values{"do": {do}, "item": {item}})
				}
				add(pattern, url.Values{"do": {"move"}, "project": {"global"}, "item": {item}})
			}
			if pattern == "/console/tasks/{id}/release" {
				add("/console/tasks/"+it.victimTaskID+"/release", form)
			}
			if pattern == "/console/held/{id}/release" {
				add("/console/held/"+it.holdID+"/discard", form)
			}
		}
	}
	return out
}

// postCrawl POSTs every console route as c, HTML and JSON, and checks the
// state after each: no locked item changed, nothing granted. The answer
// carries no locked content either.
func (d *cmDaemon) postCrawl(t *testing.T, c cmCaller, pendingID string) {
	t.Helper()
	before := d.counts(t)
	for _, p := range d.postTargets(t, pendingID) {
		for _, asJSON := range []bool{false, true} {
			what := c.name + " POST " + p.target
			_, body, hdr := c.do(t, http.MethodPost, p.target, p.form, asJSON)
			said := p.target + " " + p.form.Encode() // an echo of the caller's own form discloses nothing
			d.noLockedContent(t, body, said, what)
			d.noLockedContent(t, hdr.Get("Location"), said, what+" redirect")
			d.itemsUnchanged(t, d.fin, true, what)
			d.itemsUnchanged(t, d.legal, true, what)
			require.Equal(t, before, d.counts(t), "%s changed the access tables", what)
		}
	}
	pending, err := store.AccessApprovalByID(context.Background(), d.db, d.pendingID(t))
	require.NoError(t, err)
	require.Equal(t, store.ApprovalPending, pending.Status, "%s decided the pending request", c.name)
}

// plantDecisions files, for each locked project, two decided gardener
// proposals: one hidden forever that names the locked memory (the Hidden
// forever list must read it through the request's handle), and one about the
// owner's open project dismissed by the locked project's session (the
// decision history must not name a session the caller may not read). The
// crawl holds every page to both.
func (d *cmDaemon) plantDecisions(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	for _, it := range d.secrets() {
		hidden, err := store.CreateProposal(ctx, d.db, store.ProposalArchive, map[string]any{
			"key": "archive:hidden:" + it.memID, "id": it.memID, "project": it.project, "name": it.memName,
			"reason": it.secret + " hidden",
		})
		require.NoError(t, err)
		require.NoError(t, store.ResolveProposal(ctx, d.db, hidden.ID, store.ProposalHidden, it.sessName, now))
		open, err := store.CreateProposal(ctx, d.db, store.ProposalToolError, map[string]any{
			"key": "tool_error:" + cmOpen + ":" + it.project, "project": cmOpen, "surface": "tool",
			"name": "tasks_add", "error_count": 3.0, "suggested_title": "tasks_add: an open error",
		})
		require.NoError(t, err)
		require.NoError(t, store.ResolveProposal(ctx, d.db, open.ID, store.ProposalDismissed, it.sessName, now))
	}
}

// pendingID is the stranger tree's pending request.
func (d *cmDaemon) pendingID(t *testing.T) string {
	t.Helper()
	pending, err := d.svc.Pending(context.Background())
	require.NoError(t, err)
	require.Len(t, pending, 1, "one request waits: the unleased tree's")
	return pending[0].ID
}

// cmFeed subscribes c to the console's live feed and returns its frames.
func cmFeed(t *testing.T, c cmCaller) <-chan string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/console/events", nil)
	require.NoError(t, err)
	require.NoError(t, c.decorate(req))
	client := c.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode, c.name+" opens the live feed")
	frames := make(chan string, 1024)
	go func() {
		defer close(frames)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			frames <- sc.Text()
		}
	}()
	require.Eventually(t, func() bool {
		select {
		case f := <-frames:
			return strings.HasPrefix(f, ": connected")
		default:
			return false
		}
	}, 5*time.Second, 10*time.Millisecond, c.name+"'s feed connects")
	return frames
}

// cmUntilMarker reads frames up to the one naming marker, failing on a deadline.
func cmUntilMarker(t *testing.T, frames <-chan string, marker string) []string {
	t.Helper()
	var got []string
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f, open := <-frames:
			require.True(t, open, "the feed closed before the marker")
			got = append(got, f)
			if strings.Contains(f, marker) {
				return got
			}
		case <-deadline:
			t.Fatalf("the owner's marker %s never reached the feed", marker)
		}
	}
}

func TestPeerAuthMatrix_Console(t *testing.T) {
	ctx := context.Background()
	restricted := access.Account{UID: cmUIDRestricted, Name: cmRestricted, Home: "/Users/" + cmRestricted}
	d := cmNewDaemon(t, access.Account{UID: cmUIDOwner, Name: cmOwnerName, Home: "/Users/" + cmOwnerName}, &restricted)

	agent := access.ProcessToken{PID: 200, Version: 2000, Boot: cmBoot}
	bridge := access.ProcessToken{PID: 300, Version: 3000, Boot: cmBoot}
	cliTok := access.ProcessToken{PID: 320, Version: 3200, Boot: cmBoot}
	stranger := access.ProcessToken{PID: 400, Version: 4000, Boot: cmBoot}

	// The agent's session, stamped with its process by the SessionStart hook,
	// in the owner's open project; its requests are filed at the lock and
	// approved on the terminal path, one lease per locked project.
	sessID, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, d.db, core.Session{
		ID: sessID, Name: "cc/cm-agent", ProjectSlug: cmOpen, Status: core.SessionActive, Ambient: true,
		ExternalSessionID: "cm-agent-x", ExternalClient: "claude-code", CWD: "/work/open", CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, store.SetSessionAgentProcess(ctx, d.db, sessID, agent.AgentID()))
	agentMCP := paClientHeaders(t, d.socketAs(t, cmUIDOwner, bridge, agent).URL, "",
		map[string]string{mcp.AgentProcessHeader: agent.AgentID(), mcp.HostHeader: d.host})
	d.leaseFor(t, agentMCP, cmFinance)
	legalLease := d.leaseFor(t, agentMCP, cmLegal)
	d.fin = d.plant(t, agentMCP, cmFinance, cmFinSecret, "fin")
	d.legal = d.plant(t, agentMCP, cmLegal, cmLegalSecret, "legal")
	d.plantOpen(t)
	d.plantDecisions(t)
	d.plantBackup(t)

	// Another tree of the owner's asks too: its request waits, pending. Its
	// probe names no item, so the owner's own event log holds no locked
	// identifier the crawl would then find.
	strangerMCP := paClientHeaders(t, d.socketAs(t, cmUIDOwner, stranger).URL, "",
		map[string]string{mcp.AgentProcessHeader: stranger.AgentID(), mcp.HostHeader: d.host})
	text, isErr := paCall(t, strangerMCP, "tasks_list", map[string]any{"project": cmFinance})
	require.True(t, isErr, text)
	require.NotEmpty(t, cmShortRe.FindString(text), "the unleased tree's request is filed: %s", text)
	pendingID := d.pendingID(t)
	targets := d.getTargets(t, pendingID)
	t.Logf("crawl: %d GET targets (each HTML and JSON), %d POST targets", len(targets), len(d.postTargets(t, pendingID)))

	browserA := d.newBrowser(t, "browser A")
	tcpKey := d.bearer()
	unleased := cmSocketCaller("an unleased tree", d.socketAs(t, cmUIDOwner, stranger))
	noChain := cmSocketCaller("a socket connection with no process", d.socketAs(t, cmUIDOwner))
	leased := cmSocketCaller("the leased tree", d.socketAs(t, cmUIDOwner, cliTok, agent))
	restrictedC := cmSocketCaller("the restricted account", d.socketAs(t, cmUIDRestricted))

	t.Run("a locked browser: every GET route", func(t *testing.T) {
		_, sawOpen := d.crawl(t, browserA, targets)
		require.True(t, sawOpen, "the crawl reached the owner's own content: it is not an empty console")

		// Locked rows render as locked: listed by name with their counts,
		// the workspace sends a browser to the unlock page and tells a
		// script it is locked.
		status, body, _ := browserA.do(t, http.MethodGet, "/console/projects?format=json", nil, true)
		require.Equal(t, http.StatusOK, status)
		var board struct {
			Locked []store.ProjectTally `json:"locked"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &board))
		var slugs []string
		for _, p := range board.Locked {
			slugs = append(slugs, p.Slug)
			require.Positive(t, p.Memories, "%s shows its counts", p.Slug)
		}
		require.ElementsMatch(t, []string{cmFinance, cmLegal}, slugs)
		for _, p := range []string{cmFinance, cmLegal} {
			status, _, hdr := browserA.do(t, http.MethodGet, "/console/projects/"+p, nil, false)
			require.Equal(t, http.StatusSeeOther, status)
			require.Equal(t, "/console/unlock/"+p, hdr.Get("Location"))
			status, body, _ = browserA.do(t, http.MethodGet, "/console/projects/"+p, nil, true)
			require.Equal(t, http.StatusForbidden, status)
			require.Contains(t, body, "is locked")
			// The page unlocks in place (console-data-updates-never-reload-document).
			status, body, _ = browserA.do(t, http.MethodGet, "/console/unlock/"+p, nil, false)
			require.Equal(t, http.StatusOK, status)
			require.NotContains(t, body, "location.reload(")
			page := cmUnlockPage(t, browserA, p)
			require.False(t, page.Unlocked)
			require.False(t, page.Leased)
			require.Equal(t, p, page.Project.Slug, "the unlock page names the project")
		}
	})

	// The Diary reads today through each caller's handle: the owner's locked
	// browser sees today's work in the open project and none in the locked
	// ones (the crawl above holds every page to that); the leased tree reads
	// both locked projects' work on the same day.
	t.Run("the Diary: today's work in a locked project is absent", func(t *testing.T) {
		kept := func(c cmCaller) []string {
			t.Helper()
			status, body, _ := c.do(t, http.MethodGet, "/console/diary?format=json", nil, true)
			require.Equal(t, http.StatusOK, status, body)
			var day struct {
				Today bool `json:"today"`
				Kept  struct {
					Memories []struct {
						Item struct {
							Title string `json:"title"`
							Href  string `json:"href"`
						} `json:"item"`
					} `json:"memories"`
				} `json:"kept"`
			}
			require.NoError(t, json.Unmarshal([]byte(body), &day))
			require.True(t, day.Today)
			var names []string
			for _, m := range day.Kept.Memories {
				names = append(names, m.Item.Title)
				require.True(t, strings.HasPrefix(m.Item.Href, "/console/memories/"), "%s links to its page", m.Item.Title)
			}
			return names
		}
		owner := kept(browserA)
		require.Contains(t, owner, "open-runbook", "the owner's own work today is there")
		for _, it := range d.secrets() {
			require.NotContains(t, owner, it.memName, "%s's work is absent while it is locked", it.project)
		}
		_, page, _ := browserA.do(t, http.MethodGet, "/console/diary", nil, false)
		require.Contains(t, page, "open-runbook")
		d.noLockedContent(t, page, "", "the owner's Diary")
		// The page says what it leaves out, by name only: every day, whatever
		// the locked projects did on it.
		require.Contains(t, page, "Work in locked projects is not shown: "+cmFinance+" and "+cmLegal)
		agent := kept(leased)
		for _, it := range d.secrets() {
			require.Contains(t, agent, it.memName, "the leased tree reads %s's work today", it.project)
		}
	})

	t.Run("a locked browser: every POST route", func(t *testing.T) {
		d.postCrawl(t, browserA, pendingID)
		// A cross-origin write is refused before it runs
		// (console-csrf-origin-check-contract), here on an open item.
		req, err := http.NewRequest(http.MethodPost, d.owner.URL+"/console/memories/"+d.openMemID+"/archive", strings.NewReader(""))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://127.0.0.1:1") // another local port: same site, not same origin
		resp, err := browserA.client.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
		mem, ok, err := store.MemoryByID(ctx, d.db, d.openMemID)
		require.NoError(t, err)
		require.True(t, ok)
		require.Nil(t, mem.InvalidAt, "the cross-origin write did nothing")
	})

	t.Run("the TCP key: every GET and POST route", func(t *testing.T) {
		d.crawl(t, tcpKey, targets)
		d.postCrawl(t, tcpKey, pendingID)
	})

	// The decided proposals plantDecisions filed: the open one is listed to the
	// locked browser without its decider's name, the hidden one not at all.
	t.Run("a locked browser: the gardener's history names no locked session", func(t *testing.T) {
		for _, target := range []string{"/console/gardener", "/console/gardener/decisions"} {
			_, body, _ := browserA.do(t, http.MethodGet, target, nil, false)
			require.Contains(t, body, "an agent session", "%s lists the open decision, its session unnamed", target)
			d.noLockedContent(t, body, "", "the locked browser's "+target)
		}
		_, body, _ := leased.do(t, http.MethodGet, "/console/gardener/decisions", nil, false)
		require.Contains(t, body, d.fin.sessName, "the leased tree reads the locked session's name")
	})

	t.Run("an unleased tree on the socket: every GET and POST route", func(t *testing.T) {
		d.crawl(t, unleased, targets)
		d.postCrawl(t, unleased, pendingID)
		d.crawl(t, noChain, targets)
	})

	t.Run("the leased tree on the socket reads the lease-chosen view", func(t *testing.T) {
		seen, _ := d.crawl(t, leased, targets, cmFinance, cmLegal)
		require.True(t, seen[cmFinance] && seen[cmLegal], "the leased tree reads both projects somewhere: %v", seen)
		for _, it := range d.secrets() {
			for _, target := range []string{
				"/console/memories/" + it.memID, "/console/notes/" + it.noteID, "/console/tasks/" + it.taskID,
				"/console/sessions/" + it.sessID, "/console/plans/" + it.capture, "/console/trials/" + it.trialID,
			} {
				status, body, _ := leased.do(t, http.MethodGet, target+"?format=json", nil, true)
				require.Equal(t, http.StatusOK, status, "%s: %s", target, firstN(body, 200))
				require.Contains(t, body, it.secret, "the leased tree's seam reads %s", target)
			}
			page := cmUnlockPage(t, leased, it.project)
			require.True(t, page.Leased, "the unlock page says the tree reads it through its lease")
			require.False(t, page.Unlocked)
		}
		// An agent's tree may not revoke, lock again or deny: the owner's.
		for _, target := range []string{
			"/console/access/leases/" + legalLease.ID + "/revoke", "/console/access/" + pendingID + "/deny",
		} {
			status, _, _ := leased.do(t, http.MethodPost, target, url.Values{}, true)
			require.Equal(t, http.StatusForbidden, status, target)
		}
		live, err := store.LiveAccessLeases(ctx, d.db, time.Now())
		require.NoError(t, err)
		require.Len(t, live, 2)
	})

	t.Run("the restricted account: every console route refused", func(t *testing.T) {
		for _, target := range targets {
			for _, asJSON := range []bool{false, true} {
				status, body, _ := restrictedC.do(t, http.MethodGet, target, nil, asJSON)
				// The login form, the static assets and the service worker
				// are public: served to anyone, holding nothing of anyone's.
				switch {
				case strings.HasPrefix(target, "/console/static/"), target == "/console/sw.js":
					require.Equal(t, http.StatusOK, status, "GET %s", target)
				case target == "/console/login":
					// The login form sends a caller the kernel already
					// authenticated on to the console, which refuses it.
					require.Contains(t, []int{http.StatusOK, http.StatusSeeOther}, status, "GET %s", target)
				default:
					require.Equal(t, http.StatusForbidden, status, "GET %s", target)
				}
				d.noLockedContent(t, body, target, "restricted GET "+target)
			}
		}
		for _, p := range d.postTargets(t, pendingID) {
			status, body, _ := restrictedC.do(t, http.MethodPost, p.target, p.form, true)
			require.Equal(t, http.StatusForbidden, status, "POST %s", p.target)
			d.noLockedContent(t, body, p.target, "restricted POST "+p.target)
		}
		d.itemsUnchanged(t, d.fin, true, "the restricted account's console")
		d.itemsUnchanged(t, d.legal, true, "the restricted account's console")
	})

	t.Run("no console route mints an enrollment code or grants an unlock by itself", func(t *testing.T) {
		c := d.counts(t)
		require.Zero(t, c.enrollCodes, "only seamlessd approvers enroll-code mints one")
		require.Zero(t, c.unlocks, "no unlock granted: no passkey is enrolled and no terminal approved a code")
		require.Equal(t, 2, c.leases, "the agent's two leases and nothing else")
		require.Equal(t, 2, c.approved)
	})

	// The real unlock flow: a passkey enrolled with a code only the daemon's
	// account mints (minted here straight into the store, as `seamlessd
	// approvers enroll-code` does), then the console's passkey ceremony in
	// browser A for example-finance only.
	key, err := passkeytest.New(true)
	require.NoError(t, err)
	var finUnlock string
	t.Run("the same browser, unlocked with a passkey", func(t *testing.T) {
		status, body, _ := browserA.do(t, http.MethodPost, "/console/approvers/passkey/begin", url.Values{"name": {"cm-key"}}, true)
		require.Equal(t, http.StatusOK, status, body)
		var begun struct {
			ID      string          `json:"id"`
			Options json.RawMessage `json:"options"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &begun))
		created, err := key.Create(begun.Options, cmOrigin)
		require.NoError(t, err)
		status, body, _ = browserA.do(t, http.MethodPost, "/console/approvers/passkey/finish", url.Values{"id": {begun.ID}, "response": {string(created)}}, true)
		require.Equal(t, http.StatusOK, status, body)
		var fin struct {
			Fingerprint string `json:"fingerprint"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &fin))
		code, _, err := store.MintEnrollCode(ctx, d.db, store.ApproverPasskey, fin.Fingerprint, time.Now())
		require.NoError(t, err)
		status, body, _ = browserA.do(t, http.MethodPost, "/console/approvers/passkey/confirm", url.Values{"id": {begun.ID}, "code": {code}}, true)
		require.Equal(t, http.StatusOK, status, body)
		require.Contains(t, body, `"enrolled"`)

		status, body, _ = browserA.do(t, http.MethodPost, "/console/unlock/"+cmFinance+"/begin", url.Values{}, true)
		require.Equal(t, http.StatusOK, status, body)
		require.NoError(t, json.Unmarshal([]byte(body), &begun))
		cookie := d.unlockCookie(t, browserA)
		require.NotEmpty(t, cookie, "begin issues this browser its unlock cookie")
		assertion, err := key.Get(begun.Options, cmOrigin)
		require.NoError(t, err)
		status, body, _ = browserA.do(t, http.MethodPost, "/console/unlock/"+cmFinance+"/finish", url.Values{"id": {begun.ID}, "response": {string(assertion)}}, true)
		require.Equal(t, http.StatusOK, status, body)
		require.Contains(t, body, `"unlocked": "`+cmFinance+`"`)
		live, err := store.LiveConsoleUnlocks(ctx, d.db, browserA.unlockHash(t, cookie), time.Now())
		require.NoError(t, err)
		require.Len(t, live, 1)
		finUnlock = live[0].ID

		// The secrets render in this browser, the finance project's only.
		seen, _ := d.crawl(t, browserA, targets, cmFinance)
		require.True(t, seen[cmFinance], "the unlocked browser reads example-finance")
		require.False(t, seen[cmLegal], "example-legal stays locked: the unlock is per project")
		for _, target := range []string{
			"/console/memories/" + d.fin.memID, "/console/notes/" + d.fin.noteID, "/console/tasks/" + d.fin.taskID,
			"/console/sessions/" + d.fin.sessID, "/console/plans/" + d.fin.capture, "/console/library?type=memories&project=" + cmFinance,
			"/console/projects/" + cmFinance + "?tab=memories",
		} {
			status, body, _ := browserA.do(t, http.MethodGet, target, nil, false)
			require.Equal(t, http.StatusOK, status, target)
			require.True(t, strings.Contains(body, d.fin.secret) || strings.Contains(body, d.fin.memName), "%s renders the unlocked project", target)
		}
		page := cmUnlockPage(t, browserA, cmFinance)
		require.True(t, page.Unlocked)
		require.False(t, page.Leased)
		require.False(t, cmUnlockPage(t, browserA, cmLegal).Unlocked)
		c := d.counts(t)
		require.Equal(t, 2, c.leases, "an unlock is a cookie, never a lease")
	})

	t.Run("backups: Back up now is the owner's, and a restore under the locks needs the passkey", func(t *testing.T) {
		before := d.counts(t)
		// Back up now: refused from a connection whose process the kernel
		// did not name, and made from the TCP key.
		status, body, _ := noChain.do(t, http.MethodPost, "/console/settings/backups/now", url.Values{}, true)
		require.Equal(t, http.StatusForbidden, status, body)
		status, _, hdr := tcpKey.do(t, http.MethodPost, "/console/settings/backups/now", url.Values{}, false)
		require.Equal(t, http.StatusSeeOther, status)
		require.Contains(t, hdr.Get("Location"), "notice=")
		made := d.awaitBackup(t)
		require.NotEqual(t, d.backupRef, made)
		_, body, _ = tcpKey.do(t, http.MethodGet, "/console/settings?s=backups", nil, false)
		require.Contains(t, body, strings.TrimPrefix(made, "folder:"), "the new backup is listed")
		d.noLockedContent(t, body, "", "the backups section")

		// A restore without an assertion is refused for the browser and the
		// key alike, and nothing is staged; only a browser begins one.
		for _, c := range []cmCaller{browserA, tcpKey} {
			status, body, _ := c.do(t, http.MethodPost, "/console/settings/backups/restore", url.Values{"ref": {d.backupRef}, "mode": {"merge"}}, true)
			require.Equal(t, http.StatusForbidden, status, "%s: %s", c.name, body)
			d.noLockedContent(t, body, "", c.name+" restore")
		}
		status, _, _ = tcpKey.do(t, http.MethodPost, "/console/settings/backups/restore/begin", url.Values{"ref": {d.backupRef}, "mode": {"merge"}}, true)
		require.Equal(t, http.StatusForbidden, status)
		require.False(t, backup.RestorePending(d.dir), "nothing staged")

		begin := func(mode string) (string, json.RawMessage) {
			t.Helper()
			status, body, _ := browserA.do(t, http.MethodPost, "/console/settings/backups/restore/begin", url.Values{"ref": {d.backupRef}, "mode": {mode}}, true)
			require.Equal(t, http.StatusOK, status, body)
			var begun struct {
				ID      string          `json:"id"`
				Options json.RawMessage `json:"options"`
			}
			require.NoError(t, json.Unmarshal([]byte(body), &begun))
			return begun.ID, begun.Options
		}
		// An approval to bring back what is missing never replaces everything.
		id, opts := begin("merge")
		assertion, err := key.Get(opts, cmOrigin)
		require.NoError(t, err)
		status, body, _ = browserA.do(t, http.MethodPost, "/console/settings/backups/restore",
			url.Values{"ref": {d.backupRef}, "mode": {"replace"}, "id": {id}, "response": {string(assertion)}}, true)
		require.Equal(t, http.StatusConflict, status, body)
		require.False(t, backup.RestorePending(d.dir))

		// The ceremony that passes stages the merge, bound to the backup's
		// digest; the restart that would apply it never comes here, so it
		// waits, and Cancel restore drops it.
		id, opts = begin("merge")
		assertion, err = key.Get(opts, cmOrigin)
		require.NoError(t, err)
		status, body, _ = browserA.do(t, http.MethodPost, "/console/settings/backups/restore",
			url.Values{"ref": {d.backupRef}, "mode": {"merge"}, "id": {id}, "response": {string(assertion)}}, true)
		require.Equal(t, http.StatusOK, status, body)
		require.Eventually(t, func() bool { return d.backups.Status().Restore.Pending != nil }, 60*time.Second, 20*time.Millisecond)
		p, err := backup.ReadPending(d.dir)
		require.NoError(t, err)
		require.Equal(t, backup.ModeMerge, p.Mode)
		require.Equal(t, approval.ProofPasskey, p.Proof)
		require.NotEmpty(t, p.Credential)
		require.Len(t, p.SHA256, 64)
		_, body, _ = browserA.do(t, http.MethodGet, "/console/settings?s=backups", nil, false)
		require.Contains(t, body, `data-restore-state="pending"`)
		require.Contains(t, body, "Restarting Seamless")
		d.noLockedContent(t, body, "", "the backups section with a restore staged", cmFinance)
		status, _, _ = browserA.do(t, http.MethodPost, "/console/settings/backups/restore/cancel", url.Values{}, false)
		require.Equal(t, http.StatusSeeOther, status)
		require.False(t, backup.RestorePending(d.dir), "the cancelled restore is gone")
		d.itemsUnchanged(t, d.fin, true, "a staged and cancelled restore")
		d.itemsUnchanged(t, d.legal, true, "a staged and cancelled restore")
		require.Equal(t, before, d.counts(t), "a restore ceremony grants nothing")
	})

	browserB := d.newBrowser(t, "browser B")
	t.Run("another browser while the first is unlocked: still locked everywhere", func(t *testing.T) {
		d.crawl(t, browserB, targets)
		d.postCrawl(t, browserB, pendingID)
		// A forged unlock cookie opens nothing.
		forged, err := store.NewConsoleToken()
		require.NoError(t, err)
		u, err := url.Parse(d.owner.URL + "/console/")
		require.NoError(t, err)
		browserB.client.Jar.SetCookies(u, []*http.Cookie{{Name: "seamless_unlock", Value: forged, Path: "/console"}})
		_, body, _ := browserB.do(t, http.MethodGet, "/console/memories/"+d.fin.memID, nil, false)
		require.NotContains(t, body, d.fin.secret, "a forged cookie opens nothing")
		// The TCP key presenting browser A's unlock cookie: an unlock is a
		// browser's, never the key's.
		withA := tcpKey
		cookie := d.unlockCookie(t, browserA)
		withA.auth = func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+cmKey)
			r.AddCookie(&http.Cookie{Name: "seamless_unlock", Value: cookie})
		}
		withA.name = "the TCP key with browser A's unlock cookie"
		d.crawl(t, withA, targets)
		// Browser A's own cookies, read off another port of this host and
		// replayed without A's key (task 01M73SVP8HWD6KPF3ZC29RG6CT): locked.
		replay := browserA
		replay.key = nil
		replay.name = "browser A's cookies replayed without its key"
		d.crawl(t, replay, targets)
		// Browser B with A's unlock cookie and its own key: locked.
		browserB.client.Jar.SetCookies(u, []*http.Cookie{{Name: "seamless_unlock", Value: cookie, Path: "/console"}})
		_, body, _ = browserB.do(t, http.MethodGet, "/console/memories/"+d.fin.memID, nil, false)
		require.NotContains(t, body, d.fin.secret, "another browser's key does not take up A's cookie")
		_, body, _ = browserA.do(t, http.MethodGet, "/console/memories/"+d.fin.memID, nil, false)
		require.Contains(t, body, d.fin.secret, "browser A, with its key, still reads it")
		// Nor does it reach an agent: the unleased tree's tools stay locked.
		text, isErr := paCall(t, strangerMCP, "tasks_list", map[string]any{"project": cmFinance})
		require.True(t, isErr)
		require.Contains(t, text, "locked")
		require.NotContains(t, text, d.fin.secret)
		d.crawl(t, unleased, targets)
	})

	t.Run("the live feed: the unlocked browser alone sees the unlocked project", func(t *testing.T) {
		feedA, feedB := cmFeed(t, browserA), cmFeed(t, browserB)
		feedKey := cmFeed(t, tcpKey)
		// Each write names its own project's session, as an agent working there
		// is bound: an event tied to a session of a project still locked in
		// this browser is hidden by that session.
		fin := cmCallOK(t, agentMCP, "memory_write", map[string]any{"session": d.fin.sessName, "project": cmFinance, "name": "fin-live", "kind": "gotcha",
			"description": "live " + cmFinSecret, "body": "live " + cmFinSecret})
		cmCallOK(t, agentMCP, "memory_write", map[string]any{"session": d.legal.sessName, "project": cmLegal, "name": "legal-live", "kind": "gotcha",
			"description": "live " + cmLegalSecret, "body": "live " + cmLegalSecret})
		own := paClient(t, d.owner.URL, cmKey)
		paCallOK(t, own, "memory_write", map[string]any{"project": cmOpen, "name": "owner-marker", "kind": "gotcha",
			"description": "owner-marker", "body": "owner-marker"})
		finLive := fin["id"].(string)
		sawFin := false
		framesA := cmUntilMarker(t, feedA, "owner-marker")
		for _, f := range framesA {
			require.NotContains(t, f, cmLegalSecret, "browser A's feed carried example-legal")
			require.NotContains(t, f, "legal-live")
			sawFin = sawFin || strings.Contains(f, finLive)
		}
		require.True(t, sawFin, "browser A's feed carries the project it unlocked: %v", framesA)
		for name, feed := range map[string]<-chan string{"browser B": feedB, "the TCP key": feedKey} {
			for _, f := range cmUntilMarker(t, feed, "owner-marker") {
				require.NotContains(t, f, cmFinSecret, "%s's feed carried example-finance", name)
				require.NotContains(t, f, cmLegalSecret, "%s's feed carried example-legal", name)
				require.NotContains(t, f, finLive, "%s's feed named the locked memory", name)
				d.noLockedContent(t, f, "", name+" feed frame")
			}
		}
	})

	t.Run("writes the unlock allows land; the still-locked project's do not", func(t *testing.T) {
		for _, w := range []struct {
			target string
			form   url.Values
		}{
			{"/console/favorites/memory/" + d.fin.victimMemID, url.Values{"favorite": {"1"}}},
			{"/console/memories/" + d.fin.victimMemID + "/archive", url.Values{}},
			{"/console/tasks/" + d.fin.victimTaskID + "/release", url.Values{}},
			{"/console/plans/" + d.fin.capture + "/approve", url.Values{}},
		} {
			status, body, _ := browserA.do(t, http.MethodPost, w.target, w.form, true)
			require.Less(t, status, 400, "POST %s: %s", w.target, firstN(body, 200))
		}
		mem, ok, err := store.MemoryByID(ctx, d.db, d.fin.victimMemID)
		require.NoError(t, err)
		require.True(t, ok)
		require.True(t, mem.Favorite, "the unlocked browser starred it")
		require.NotNil(t, mem.InvalidAt, "the unlocked browser archived it")
		task, err := store.TaskByID(ctx, d.db, d.fin.victimTaskID)
		require.NoError(t, err)
		require.Equal(t, core.TaskOpen, task.Status, "the unlocked browser force-released it")
		capture, ok, err := store.NoteByID(ctx, d.db, d.fin.captureNoteID)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, plans.StatusApproved, plans.StatusFromTags(capture.Tags), "the unlocked browser approved the plan")
		d.itemsUnchanged(t, d.fin, false, "the unlocked browser's writes")

		for _, target := range []string{
			"/console/favorites/memory/" + d.legal.victimMemID, "/console/memories/" + d.legal.victimMemID + "/archive",
			"/console/tasks/" + d.legal.victimTaskID + "/release", "/console/plans/" + d.legal.capture + "/approve",
		} {
			_, body, _ := browserA.do(t, http.MethodPost, target, url.Values{"favorite": {"1"}}, true)
			d.noLockedContent(t, body, target, "browser A POST "+target, cmFinance)
			d.itemsUnchanged(t, d.legal, true, "browser A POST "+target)
		}
	})

	var legalUnlock string
	t.Run("the terminal path unlocks a second project in the same browser", func(t *testing.T) {
		status, body, _ := browserA.do(t, http.MethodPost, "/console/unlock/"+cmLegal+"/terminal", url.Values{}, true)
		require.Equal(t, http.StatusOK, status, body)
		var begun struct{ ID, Code string }
		require.NoError(t, json.Unmarshal([]byte(body), &begun))
		// The code is read off the terminal by the leased tree too: it opens
		// nothing for it, and only the daemon's account approves it.
		status, _, _ = leased.do(t, http.MethodGet, "/console/unlock/"+cmLegal+"/terminal?id="+url.QueryEscape(begun.ID), nil, true)
		require.Equal(t, http.StatusForbidden, status, "a socket caller reads no browser's unlock")
		require.NoError(t, approveConsoleUnlock(ctx, d.cfg, d.db, d.svc, unlockTerminal{out: io.Discard}, cmLegal, begun.Code, ""))
		status, body, _ = browserA.do(t, http.MethodGet, "/console/unlock/"+cmLegal+"/terminal?id="+url.QueryEscape(begun.ID), nil, true)
		require.Equal(t, http.StatusOK, status, body)
		require.Contains(t, body, `"state": "live"`)
		_, body, _ = browserA.do(t, http.MethodGet, "/console/unlock/"+cmLegal, nil, false)
		require.Contains(t, body, `data-door-state="unlocked">Unlocked here`)
		_, body, _ = browserA.do(t, http.MethodGet, "/console/memories/"+d.legal.memID, nil, false)
		require.Contains(t, body, d.legal.secret)
		live, err := store.LiveConsoleUnlocks(ctx, d.db, browserA.unlockHash(t, d.unlockCookie(t, browserA)), time.Now())
		require.NoError(t, err)
		require.Len(t, live, 2, "one cookie, two unlocks")
		for _, l := range live {
			if l.Project == cmLegal {
				legalUnlock = l.ID
			}
		}
		require.NotEmpty(t, legalUnlock)
		d.crawl(t, browserB, targets)
	})

	t.Run("the unlock's end: locked again", func(t *testing.T) {
		// An agent's tree may not lock it again.
		status, _, _ := leased.do(t, http.MethodPost, "/console/access/unlocks/"+finUnlock+"/end", url.Values{}, true)
		require.Equal(t, http.StatusForbidden, status)
		// Lock again, from the access page.
		status, body, _ := browserA.do(t, http.MethodPost, "/console/access/unlocks/"+finUnlock+"/end", url.Values{}, false)
		require.Equal(t, http.StatusSeeOther, status, body)
		_, body, _ = browserA.do(t, http.MethodGet, "/console/memories/"+d.fin.memID, nil, false)
		require.NotContains(t, body, d.fin.secret, "example-finance is locked again")
		_, body, _ = browserA.do(t, http.MethodGet, "/console/memories/"+d.legal.memID, nil, false)
		require.Contains(t, body, d.legal.secret, "example-legal's unlock is its own")
		// Expiry.
		_, err := d.db.Exec(`UPDATE console_unlocks SET expires_at = ? WHERE id = ?`, core.FormatTime(time.Now().Add(-time.Second)), legalUnlock)
		require.NoError(t, err)
		d.crawl(t, browserA, targets)

		// An agent tree's lease, revoked from the access page: that tree is
		// locked out of it again; its other lease stands.
		status, body, _ = browserA.do(t, http.MethodPost, "/console/access/leases/"+legalLease.ID+"/revoke", url.Values{}, true)
		require.Equal(t, http.StatusOK, status, body)
		_, body, _ = leased.do(t, http.MethodGet, "/console/memories/"+d.legal.memID+"?format=json", nil, true)
		require.NotContains(t, body, d.legal.secret, "the revoked lease opens nothing")
		_, body, _ = leased.do(t, http.MethodGet, "/console/memories/"+d.fin.memID+"?format=json", nil, true)
		require.Contains(t, body, d.fin.secret, "the other lease still opens example-finance")
		text, isErr := paCall(t, agentMCP, "memory_read", map[string]any{"project": cmLegal, "name": d.legal.memName})
		require.True(t, isErr, text)
		require.Contains(t, text, "locked")
		require.NotContains(t, text, d.legal.secret)
	})

	t.Run("after every route: nothing minted, nothing granted by a route alone", func(t *testing.T) {
		c := d.counts(t)
		require.Equal(t, 1, c.enrollCodes, "the one code seamlessd approvers enroll-code would mint")
		require.Equal(t, 2, c.unlocks, "the passkey unlock and the terminal approval: nothing else was granted")
		require.Zero(t, c.liveUnlocks)
		require.Equal(t, 2, c.leases, "the agent's two leases, one revoked")
		require.Equal(t, 2, c.approved)
		pending, err := store.AccessApprovalByID(ctx, d.db, pendingID)
		require.NoError(t, err)
		require.Equal(t, store.ApprovalPending, pending.Status, "no route approved the unleased tree's request")
		rows, err := store.ActiveAccessLeasesFor(ctx, d.db, []string{stranger.Key()}, time.Now())
		require.NoError(t, err)
		require.Empty(t, rows)
	})
}

// cmUnlockData is the unlock page's JSON as this matrix reads it.
type cmUnlockData struct {
	Project  store.ProjectTally `json:"project"`
	Unlocked bool               `json:"unlocked"`
	Leased   bool               `json:"leased"`
}

// cmUnlockPage reads project's unlock page as c sees it.
func cmUnlockPage(t *testing.T, c cmCaller, project string) cmUnlockData {
	t.Helper()
	status, body, _ := c.do(t, http.MethodGet, "/console/unlock/"+project+"?format=json", nil, true)
	require.Equal(t, http.StatusOK, status, body)
	var d cmUnlockData
	require.NoError(t, json.Unmarshal([]byte(body), &d), body)
	return d
}

// Run a pass now under peer_auth, on a daemon whose gardener proposes: the TCP
// key and the owner's browser, locked projects and all, start the passes (a
// pass reads every project as the daemon, whoever asked, and shows nobody
// anything), one at a time; an agent's tree on the socket is recorded as an
// agent, not the owner; and the status line the browser reads after carries
// nothing of a locked project. With the matrix's own gardener (suggestions
// off) every caller is refused, which the crawls above cover.
func TestPeerAuthMatrix_ConsoleGardenerRun(t *testing.T) {
	ctx := context.Background()
	var garden *gardener.Service
	d := cmNewDaemon(t, access.Account{UID: cmUIDOwner, Name: cmOwnerName, Home: "/Users/" + cmOwnerName}, nil,
		func(c *console.Config) {
			garden = gardener.New(c.WriteDB, c.Files, nil, events.NewRecorder(c.WriteDB),
				gardener.Config{Propose: true, StalePlanDays: 14, StaleStageDays: 14}, nil)
			runCtx, cancel := context.WithCancel(ctx)
			garden.Start(runCtx)
			t.Cleanup(func() { cancel(); garden.Wait() })
			c.Gardener = garden
		})
	finished := func(n int) {
		t.Helper()
		require.Eventually(t, func() bool {
			st := garden.Status()
			return st.Running == nil && st.Last != nil && countRuns(t, d) >= n
		}, 20*time.Second, 20*time.Millisecond)
	}

	browserA := d.newBrowser(t, "browser A")
	for i, c := range []cmCaller{d.bearer(), browserA} {
		status, _, hdr := c.do(t, http.MethodPost, "/console/gardener/run", url.Values{}, false)
		require.Equal(t, http.StatusSeeOther, status, c.name)
		require.Contains(t, hdr.Get("Location"), "notice=", "%s starts a pass", c.name)
		finished(i + 1)
	}
	_, body, _ := browserA.do(t, http.MethodGet, "/console/gardener", nil, false)
	require.Contains(t, body, "Last pass just now")
	require.Contains(t, body, "Not checked: duplicates (no embeddings)")

	var bys []string
	rows, err := d.db.QueryContext(ctx, `SELECT json_extract(payload, '$.by') FROM events
		WHERE kind = 'gardener.action' AND json_extract(payload, '$.action') = 'run_now' ORDER BY ts`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var by string
		require.NoError(t, rows.Scan(&by))
		bys = append(bys, by)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{"console", "console"}, bys, "the TCP key's and the browser's runs are the owner's")

	// On the socket, an agent's process asks as an agent, never the owner;
	// the owner's own terminal asks as the owner.
	for i, c := range []struct {
		caller cmCaller
		want   string
	}{
		{cmSocketCaller("an agent's process", d.socketHops(t, cmUIDOwner, hdAgentHops()...)), gardener.ByAgent},
		{cmSocketCaller("the owner's own terminal", d.socketHops(t, cmUIDOwner, hdTerminalHops()...)), gardener.ByOwner},
	} {
		status, _, hdr := c.caller.do(t, http.MethodPost, "/console/gardener/run", url.Values{}, false)
		require.Equal(t, http.StatusSeeOther, status, c.caller.name)
		require.Contains(t, hdr.Get("Location"), "notice=", c.caller.name)
		finished(3 + i)
		require.Equal(t, c.want, garden.Status().Last.By, c.caller.name)
	}
}

// countRuns is how many owner-asked passes have finished (their run_now
// events).
func countRuns(t *testing.T, d *cmDaemon) int {
	t.Helper()
	var n int
	require.NoError(t, d.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM events
		WHERE kind = 'gardener.action' AND json_extract(payload, '$.action') = 'run_now'`).Scan(&n))
	return n
}
