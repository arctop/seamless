package ownerapi

// The golden files: every answer of the API from the fixed fixture, byte for
// byte. golden/<name>.json is what the reference page shows for the endpoint
// of that name, so the page's example is an answer the handler gave.
//
// OWNERAPI_GOLDEN=write go test ./internal/ownerapi -run 'TestGolden' writes
// them anew; read the diff before it is kept: a member that moved is a
// contract that moved.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/needs"
)

// apiGolden holds got to the golden file name, or writes it.
func apiGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("golden", name)
	if os.Getenv("OWNERAPI_GOLDEN") == "write" {
		require.NoError(t, os.WriteFile(path, got, 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "no golden file: write it with OWNERAPI_GOLDEN=write")
	require.Equal(t, string(want), string(got), "the answer is not the golden file %s", name)
	embedded, ok := golden.ReadFile(path)
	require.NoError(t, ok)
	require.Equal(t, string(want), string(embedded))
}

// apiIndent is a JSON answer as a golden file holds it.
func apiIndent(t *testing.T, raw []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, json.Indent(&b, bytes.TrimSpace(raw), "", "  "), string(raw))
	return append(b.Bytes(), '\n')
}

// apiExact requires that raw is exactly an answer of the wire type of zero:
// every member it has is one the type declares, and the type writes it back
// byte for byte.
func apiExact(t *testing.T, raw []byte, zero any) {
	t.Helper()
	v := reflect.New(reflect.TypeOf(zero))
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(v.Interface()), string(raw))
	again, err := json.Marshal(v.Elem().Interface())
	require.NoError(t, err)
	require.JSONEq(t, string(raw), string(again))
}

// reset puts the fake back to the fixture.
func (f *apiFake) reset(t testing.TB) {
	n := newAPIFake(t)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.locked, f.open, f.items, f.extras, f.entry, f.first, f.firstErr = n.locked, n.open, n.items, n.extras, n.entry, n.first, n.firstErr
	f.calls, f.naked, f.writes, f.failReach, f.failDecide, f.failRead, f.slow = 0, 0, 0, nil, nil, nil, 0
}

// unlock opens project for p, through the API.
func (r *apiRig) unlock(p *apiPhone, project string) {
	r.t.Helper()
	status, raw := r.do(p, http.MethodPost, "unlock/"+project+"/begin", "")
	require.Equal(r.t, 200, status, string(raw))
	status, raw = r.do(p, http.MethodPost, "unlock/"+project, exampleUnlock)
	require.Equal(r.t, 200, status, string(raw))
}

// The fixture's wake rows.
const (
	apiRow1 = "01JPH0NE0000000000000000R1"
	apiRow2 = "01JPH0NE0000000000000000R2"
	apiRow3 = "01JPH0NE0000000000000000R3"
)

// wake puts the fixture's two wake rows in place: one in the open project,
// one in the locked one.
func (r *apiRig) wake() {
	r.wakes.add(apiRow1, needs.Gates, apiGate, apiOps, apiNow.Add(-50*time.Minute))
	r.wakes.add(apiRow2, needs.Gates, apiSecret, apiFinance, apiNow.Add(-40*time.Minute))
}

// apiPath is the request an endpoint's example makes.
func apiPath(e Endpoint) string {
	switch {
	case strings.HasPrefix(e.Example, "?"):
		return e.Path + e.Example
	case e.Example != "":
		return strings.Replace(e.Path, "{project}", e.Example, 1)
	}
	return e.Path
}

// TestGoldenAnswers holds every endpoint's example to its golden file: the
// request the reference page prints, sent as it stands.
func TestGoldenAnswers(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.wake()
	gate := r.fake.item(needs.ItemID(needs.Gates, apiGate))
	require.Contains(t, exampleItems, gate.Hash,
		"the reference's example decides the fixture's gate: its hash in reference.go (exampleItems) must be %s", gate.Hash)
	// What an example needs in place before it is asked.
	prepare := map[string]func(){
		"unlock-project-open": func() {},
		"unlock-project-end":  func() { r.unlock(p, apiFinance) },
		"unlocks":             func() { r.unlock(p, apiFinance) },
	}
	served := 0
	for _, e := range Reference() {
		if e.Elsewhere || e.Push || e.Path == "stream" {
			// The edge's and the push package's answers are their own
			// tests' to hold.
			continue
		}
		served++
		t.Run(e.Name(), func(t *testing.T) {
			r.fake.reset(t)
			if prep := prepare[e.Name()]; prep != nil {
				prep()
			}
			status, raw := r.do(p, e.Method, apiPath(e), e.ExampleBody)
			require.Equal(t, 200, status, string(raw))
			require.NotNil(t, e.Answer, "an endpoint this package serves states its answer as a type")
			apiExact(t, raw, e.Answer)
			apiGolden(t, e.Name()+".json", apiIndent(t, raw))
		})
	}
	require.Equal(t, 14, served, "an endpoint was added or removed: its golden file and the page move with it")
}

// item is the fixture's item id, whoever may see it.
func (f *apiFake) item(id string) needs.Item {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, it := range f.items {
		if it.ID == id {
			return it
		}
	}
	return needs.Item{}
}

// TestGoldenItems holds one item of every kind the fixture has to its golden
// file: the detail's marks are part of the contract.
func TestGoldenItems(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.unlock(p, apiFinance)
	for name, id := range map[string]string{
		"item-access":    needs.ItemID(needs.Access, apiAccess),
		"item-held":      needs.ItemID(needs.Held, apiHeld),
		"item-lock":      needs.ItemID(needs.Locks, apiLock),
		"item-gate":      needs.ItemID(needs.Gates, apiGate),
		"item-plan":      needs.ItemID(needs.Plans, apiNote),
		"item-mishaps":   needs.ItemID(needs.Mishaps, "review"),
		"item-proposals": needs.ItemID(needs.Proposals, "review") + "&limit=2",
	} {
		t.Run(name, func(t *testing.T) {
			status, raw := r.do(p, http.MethodGet, "item?id="+strings.Replace(id, ":", "%3A", 1), "")
			require.Equal(t, 200, status, string(raw))
			apiExact(t, raw, Item{})
			apiGolden(t, name+".json", apiIndent(t, raw))
		})
	}
}

// TestGoldenProblems holds the refusals that carry members to their golden
// files.
func TestGoldenProblems(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	stale := strings.Replace(exampleAsk, r.fake.item(needs.ItemID(needs.Gates, apiGate)).Hash, "sha256:"+strings.Repeat("0", 64), 1)
	require.NotEqual(t, exampleAsk, stale)
	for _, c := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"problem-changed", http.MethodPost, "decide/begin", stale, 409},
		{"problem-locked", http.MethodGet, "plans?project=" + apiFinance, "", 403},
		{"problem-gone", http.MethodGet, "item?id=gates%3A" + apiSecret, "", 404},
		{"problem-input", http.MethodGet, "needs?limit=0", "", 400},
		{"problem-session", http.MethodGet, "needs", "", 401},
	} {
		t.Run(c.name, func(t *testing.T) {
			edit := as(p)
			if c.status == 401 {
				edit = nil
			}
			status, _, raw := r.send(c.method, c.path, c.body, edit)
			require.Equal(t, c.status, status, string(raw))
			apiExact(t, raw, Problem{})
			apiGolden(t, c.name+".json", apiIndent(t, raw))
		})
	}
}

// apiEvent is one event of a stream as a client reads it.
type apiEvent struct {
	name, id, data string
	raw            string
}

// apiStream is an open stream.
type apiStream struct {
	t      testing.TB
	status int
	header http.Header
	events chan apiEvent
	cancel context.CancelFunc
}

// stream opens the stream as p. edit may change the request.
func (r *apiRig) stream(p *apiPhone, query string, edit func(*http.Request)) *apiStream {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.srv.URL+Prefix+"/stream"+query, nil)
	require.NoError(r.t, err)
	if p != nil {
		as(p)(req)
	}
	if edit != nil {
		edit(req)
	}
	resp, err := r.srv.Client().Do(req)
	require.NoError(r.t, err)
	s := &apiStream{t: r.t, status: resp.StatusCode, header: resp.Header, events: make(chan apiEvent, 256), cancel: cancel}
	go func() {
		defer close(s.events)
		defer func() { _ = resp.Body.Close() }()
		sc := bufio.NewScanner(resp.Body)
		var ev apiEvent
		for sc.Scan() {
			line := sc.Text()
			ev.raw += line + "\n"
			switch {
			case line == "":
				s.events <- ev
				ev = apiEvent{}
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "id: "):
				ev.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			}
		}
		if ev.raw != "" {
			// Bytes that are no whole event: a refusal's body, a cut answer.
			s.events <- apiEvent{name: "torn", raw: ev.raw}
		}
	}()
	r.t.Cleanup(cancel)
	return s
}

// next is the stream's next event; "closed" once the answer ended.
func (s *apiStream) next() apiEvent {
	s.t.Helper()
	select {
	case ev, ok := <-s.events:
		if !ok {
			return apiEvent{name: "closed"}
		}
		return ev
	case <-time.After(20 * time.Second):
		require.FailNow(s.t, "the stream sent nothing for 20 seconds")
		return apiEvent{}
	}
}

// want is next, required to be an event of name.
func (s *apiStream) want(name string) apiEvent {
	s.t.Helper()
	ev := s.next()
	require.Equal(s.t, name, ev.name, ev.raw)
	return ev
}

// TestGoldenStream holds a stream's whole answer to its golden file: rows in
// a locked project come reduced, the same project's rows come whole once the
// phone opened it, and the stream ends when the unlock does.
func TestGoldenStream(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.wake()
	s := r.stream(p, "?after=0", nil)
	require.Equal(t, 200, s.status)
	require.Equal(t, "text/event-stream; charset=utf-8", s.header.Get("Content-Type"))
	require.Equal(t, "no-store", s.header.Get("Cache-Control"))
	require.Equal(t, "nosniff", s.header.Get("X-Content-Type-Options"))
	var transcript strings.Builder
	take := func(name string) apiEvent {
		ev := s.want(name)
		transcript.WriteString(ev.raw)
		return ev
	}
	take(eventOpen)
	full := take(eventWake)
	require.Contains(t, full.data, apiGate)
	reduced := take(eventWake)
	require.NotContains(t, reduced.data, "item", "a row in a locked project names no item")
	require.NotContains(t, reduced.data, apiSecret)

	r.unlock(p, apiFinance)
	r.wakes.add(apiRow3, needs.Held, apiHeld, apiFinance, apiNow.Add(-time.Minute))
	opened := take(eventWake)
	require.Contains(t, opened.data, apiHeld, "the reach is read again for every batch")

	status, raw := r.do(p, http.MethodPost, "unlock/"+apiFinance+"/end", "")
	require.Equal(t, 200, status, string(raw))
	end := take(eventEnd)
	require.JSONEq(t, `{"reason":"unlock"}`, end.data)
	require.Equal(t, "closed", s.next().name)
	apiGolden(t, "stream.txt", []byte(transcript.String()))
	require.Eventually(t, func() bool { return r.h.Streams() == 0 && r.wakes.open() == 0 }, 5*time.Second, 5*time.Millisecond,
		"a stream that ended holds nothing")
}

// TestReferenceWrites writes the reference's generated part to the file
// OWNERAPI_REFERENCE names: a way to read it without building the site.
func TestReferenceWrites(t *testing.T) {
	path := os.Getenv("OWNERAPI_REFERENCE")
	if path == "" {
		t.Skip("OWNERAPI_REFERENCE names no file")
	}
	require.NoError(t, os.WriteFile(path, []byte(Markdown()), 0o600))
}
