package console

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
)

// serverTimingValue is the header as serverTimed writes it: one metric, the
// handler's time in milliseconds to a tenth.
var serverTimingValue = regexp.MustCompile(`^handler;dur=\d+\.\d$`)

// serverTimingRequire requires an answer to carry exactly one Server-Timing
// value.
func serverTimingRequire(t *testing.T, h http.Header, what string) {
	t.Helper()
	require.Len(t, h.Values(serverTimingHeader), 1, "%s: one Server-Timing header", what)
	require.Regexp(t, serverTimingValue, h.Get(serverTimingHeader), what)
}

// serverTimingRequireNone requires an answer to carry no Server-Timing.
func serverTimingRequireNone(t *testing.T, h http.Header, what string) {
	t.Helper()
	require.Empty(t, h.Values(serverTimingHeader), "%s: an answer to a request that is not signed in says nothing of its handler's time", what)
}

// serverTimingOwner signs a request in with the key, as the CLI does.
func serverTimingOwner(r *http.Request) *http.Request {
	r.Header.Set("Authorization", "Bearer "+testKey)
	return r
}

// serverTimingForm is a POST of an empty form.
func serverTimingForm(path string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(""))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// Every console answer to a signed-in request says how long its handler took,
// whatever kind of answer it is: the header rides the one helper Register
// mounts every route through, and auth says which requests are signed in. A
// page, the JSON the CLI reads, a fragment, a patch, a not-found page and a
// POST all carry it, for the key and for the browser's cookie, and each body
// is still the body its handler wrote.
func TestServerTiming_OnEveryAnswerToASignedInRequest(t *testing.T) {
	db, mux := newConsole(t)
	eventID, err := events.NewRecorder(db).Record(context.Background(), core.Event{
		Kind: core.EventMemoryWritten, Payload: map[string]any{"name": "watcher-race"},
	})
	require.NoError(t, err)
	get := func(path string) *http.Request { return httptest.NewRequest(http.MethodGet, path, nil) }
	browser := func(r *http.Request) *http.Request {
		r.AddCookie(&http.Cookie{Name: cookieName, Value: consoleToken(testKey)})
		return r
	}

	for _, tc := range []struct {
		name string
		req  *http.Request
		code int
		// body checks the answer is still the handler's own.
		body func(t *testing.T, body string)
	}{
		{"a page", serverTimingOwner(get("/console/")), http.StatusOK, func(t *testing.T, body string) {
			require.True(t, strings.HasPrefix(strings.ToLower(body), "<!doctype html>"), "a whole document")
			require.Contains(t, body, "</html>")
		}},
		{"a page for the browser's cookie", browser(get("/console/")), http.StatusOK, func(t *testing.T, body string) {
			require.Contains(t, body, "</html>")
		}},
		{"a page as JSON", serverTimingOwner(get("/console/?format=json")), http.StatusOK, func(t *testing.T, body string) {
			require.True(t, json.Valid([]byte(body)), "the CLI's answer is still JSON")
		}},
		{"a fragment", serverTimingOwner(get("/console/events/" + eventID + "?peek=1")), http.StatusOK, func(t *testing.T, body string) {
			require.NotContains(t, body, "<html", "a fragment, not a document")
			require.Contains(t, body, "memory.written")
		}},
		{"a live patch", func() *http.Request {
			r := browser(get("/console/"))
			r.Header.Set("X-Seam-Live", "1")
			return r
		}(), http.StatusOK, nil},
		{"a page that is not there", serverTimingOwner(get("/console/no-such-page")), http.StatusNotFound, nil},
		{"a POST", serverTimingOwner(serverTimingForm("/console/mishaps/reviewed")), http.StatusSeeOther, nil},
		{"a POST from the browser", func() *http.Request {
			r := browser(serverTimingForm("/console/mishaps/reviewed"))
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			return r
		}(), http.StatusSeeOther, nil},
		{"a POST the page follows itself", func() *http.Request {
			r := serverTimingOwner(serverTimingForm("/console/mishaps/reviewed"))
			r.Header.Set(followHeader, "1")
			return r
		}(), http.StatusNoContent, func(t *testing.T, body string) { require.Empty(t, body) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := do(mux, tc.req)
			require.Equal(t, tc.code, rr.Code, rr.Body.String())
			serverTimingRequire(t, rr.Header(), tc.name)
			require.Equal(t, "nosniff", rr.Header().Get("X-Content-Type-Options"), "the security headers are still there")
			if tc.body != nil {
				tc.body(t, rr.Body.String())
			}
		})
	}
}

// A request that is not signed in learns nothing of how long its handler
// took. Another local account can reach the port before sign-in, and a
// handler's time with nothing of the network in it would be a timing oracle
// on the login page, a wrong key, a refusal. So nothing auth did not pass on
// is stamped: a request with no credential or a wrong one, a browser's write
// from another origin, and every route registered outside auth (the login
// page and the static files), whoever asks for it.
func TestServerTiming_NothingForARequestThatIsNotSignedIn(t *testing.T) {
	_, mux := newConsole(t)
	get := func(path string) *http.Request { return httptest.NewRequest(http.MethodGet, path, nil) }
	const css = "/console/static/console.css"
	etag := do(mux, get(css)).Header().Get("ETag")
	require.NotEmpty(t, etag, "a static file names its version")

	for _, tc := range []struct {
		name string
		req  *http.Request
		code int
	}{
		{"the login page", get("/console/login"), http.StatusOK},
		{"a redirect to the login page", get("/console/"), http.StatusSeeOther},
		{"a JSON refusal", get("/console/?format=json"), http.StatusUnauthorized},
		{"a wrong key", func() *http.Request {
			r := get("/console/")
			r.Header.Set("Authorization", "Bearer "+testKey+"x")
			return r
		}(), http.StatusSeeOther},
		{"a wrong key asking for JSON", func() *http.Request {
			r := get("/console/?format=json")
			r.Header.Set("Authorization", "Bearer not-the-key")
			return r
		}(), http.StatusUnauthorized},
		{"a wrong cookie", func() *http.Request {
			r := get("/console/")
			r.AddCookie(&http.Cookie{Name: cookieName, Value: consoleToken(testKey + "x")})
			return r
		}(), http.StatusSeeOther},
		{"a wrong key at the login form", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/console/login", strings.NewReader(url.Values{"key": {"not-the-key"}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return r
		}(), http.StatusOK},
		{"the event stream without a credential", get("/console/events"), http.StatusSeeOther},
		{"a static file with no cookie", get(css), http.StatusOK},
		{"a static file that has not changed", func() *http.Request {
			r := get(css)
			r.Header.Set("If-None-Match", etag)
			return r
		}(), http.StatusNotModified},
		// A static file is registered outside auth, so nobody reads the
		// credential a request for it carries: it is never stamped.
		{"a static file for the owner's key", serverTimingOwner(get(css)), http.StatusOK},
		{"the service worker", get("/console/sw.js"), http.StatusOK},
		// The cookie is right, but auth refuses the write before it passes
		// the request on.
		{"a browser's write from another origin", func() *http.Request {
			r := serverTimingForm("/console/mishaps/reviewed")
			r.AddCookie(&http.Cookie{Name: cookieName, Value: consoleToken(testKey)})
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			return r
		}(), http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := do(mux, tc.req)
			require.Equal(t, tc.code, rr.Code, rr.Body.String())
			serverTimingRequireNone(t, rr.Header(), tc.name)
			require.Equal(t, "nosniff", rr.Header().Get("X-Content-Type-Options"), "the security headers are still there")
		})
	}
}

// The caller the rule is for: a restricted local account on the peer_auth
// socket. The kernel names it, so it carries a credential of a kind, but the
// console is the owner's surface and auth refuses it before anything is
// passed on. Its refusal says nothing of the handler's time, as a page or as
// JSON.
func TestServerTiming_NothingForARestrictedAccount(t *testing.T) {
	_, mux := newConsole(t)
	for _, path := range []string{"/console/", "/console/?format=json", "/console/events"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := do(mux, req.WithContext(access.WithView(req.Context(), restrictedConsoleView(t))))
		require.Equal(t, http.StatusForbidden, rr.Code, path)
		serverTimingRequireNone(t, rr.Header(), "a restricted account's "+path)
	}
}

// Passkey sign-in is the other way a browser signs in, and the rule is the
// same there: nothing before the sign-in (the redirect, the sign-in page, the
// ceremony's own answers), the handler's time once the browser is signed in,
// and nothing again for the same cookie replayed without the browser's proof.
func TestServerTiming_PasskeySignIn(t *testing.T) {
	sc := signinNewConsole(t, nil)
	a := signinAuthenticator(t)
	sc.signinEnroll(t, a, "owner laptop")
	b := signinNewBrowser(t)

	rr := sc.do(nil, b.request(t, http.MethodGet, "/console/", nil))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	serverTimingRequireNone(t, rr.Header(), "the redirect to the sign-in page")
	rr = sc.do(nil, b.request(t, http.MethodGet, "/console/login", nil))
	require.Equal(t, http.StatusOK, rr.Code)
	serverTimingRequireNone(t, rr.Header(), "the sign-in page")
	rr = sc.do(nil, b.request(t, http.MethodPost, "/console/signin/begin", url.Values{}))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	serverTimingRequireNone(t, rr.Header(), "the ceremony's first answer")
	rr = sc.do(nil, b.request(t, http.MethodPost, "/console/signin/finish", url.Values{"ticket": {"no-such-ticket"}, "response": {"{}"}}))
	require.GreaterOrEqual(t, rr.Code, http.StatusBadRequest, "a finish with no ticket is refused")
	serverTimingRequireNone(t, rr.Header(), "a refused sign-in")

	sc.signinSignIn(t, b, a)
	rr = sc.do(nil, b.request(t, http.MethodGet, "/console/", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	serverTimingRequire(t, rr.Header(), "a page for the signed-in browser")
	rr = sc.do(nil, b.request(t, http.MethodGet, "/console/?format=json", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	serverTimingRequire(t, rr.Header(), "a JSON answer for the signed-in browser")

	// The cookie alone is no sign-in here: without the browser's proof the
	// request is not signed in, and its answer says nothing.
	replay := &signinBrowser{key: b.key, cookies: b.cookies, unsigned: true}
	rr = sc.do(nil, replay.request(t, http.MethodGet, "/console/", nil))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	serverTimingRequireNone(t, rr.Header(), "the cookie replayed without its proof")
}

// serverTimingClock is a clock a test moves by hand.
type serverTimingClock struct{ now time.Time }

func (c *serverTimingClock) Now() time.Time { return c.now }

func serverTimingNewClock() *serverTimingClock {
	return &serverTimingClock{now: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)}
}

// What is timed is the handler up to the first byte it sends. A header cannot
// follow the body, so the number is fixed when the status line is written,
// whichever call writes it: WriteHeader, the first Write, or a Flush before
// either. Work after that is not in it, and a handler that writes nothing is
// timed to its return. The handlers here sign the request in first, as auth
// does where it passes a request on; the last three do not, or do it too
// late, and their answers carry nothing.
func TestServerTiming_TimesTheHandlerUpToItsFirstByte(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler func(clock *serverTimingClock) http.HandlerFunc
		want    string
		code    int
	}{
		{"the status line", func(clock *serverTimingClock) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				serverTimingSignedIn(r)
				clock.now = clock.now.Add(40*time.Millisecond + 260*time.Microsecond)
				w.WriteHeader(http.StatusAccepted)
				clock.now = clock.now.Add(time.Second)
				_, _ = w.Write([]byte("late"))
			}
		}, "handler;dur=40.3", http.StatusAccepted},
		{"the first write", func(clock *serverTimingClock) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				serverTimingSignedIn(r)
				clock.now = clock.now.Add(7 * time.Millisecond)
				_, _ = w.Write([]byte("first"))
				clock.now = clock.now.Add(time.Second)
				_, _ = w.Write([]byte("second"))
			}
		}, "handler;dur=7.0", http.StatusOK},
		{"a flush before any write", func(clock *serverTimingClock) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				serverTimingSignedIn(r)
				clock.now = clock.now.Add(3 * time.Millisecond)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				clock.now = clock.now.Add(time.Second)
				_, _ = w.Write([]byte("after"))
			}
		}, "handler;dur=3.0", http.StatusOK},
		{"a handler that writes nothing", func(clock *serverTimingClock) http.HandlerFunc {
			return func(_ http.ResponseWriter, r *http.Request) {
				serverTimingSignedIn(r)
				clock.now = clock.now.Add(1500 * time.Microsecond)
			}
		}, "handler;dur=1.5", http.StatusOK},
		{"a handler with a metric of its own", func(clock *serverTimingClock) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				serverTimingSignedIn(r)
				w.Header().Set(serverTimingHeader, "db;dur=1.0")
				clock.now = clock.now.Add(5 * time.Millisecond)
				w.WriteHeader(http.StatusOK)
			}
		}, "db;dur=1.0, handler;dur=5.0", http.StatusOK},
		{"a signed-in request further down, in a context derived from the wrapper's", func(clock *serverTimingClock) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				type key struct{}
				inner := r.WithContext(context.WithValue(r.Context(), key{}, "as auth derives its own"))
				serverTimingSignedIn(inner)
				clock.now = clock.now.Add(2 * time.Millisecond)
				w.WriteHeader(http.StatusOK)
			}
		}, "handler;dur=2.0", http.StatusOK},
		{"a request nobody signed in", func(clock *serverTimingClock) http.HandlerFunc {
			return func(w http.ResponseWriter, _ *http.Request) {
				clock.now = clock.now.Add(7 * time.Millisecond)
				_, _ = w.Write([]byte("the login page"))
			}
		}, "", http.StatusOK},
		{"a request nobody signed in, answered with nothing", func(clock *serverTimingClock) http.HandlerFunc {
			return func(http.ResponseWriter, *http.Request) {
				clock.now = clock.now.Add(7 * time.Millisecond)
			}
		}, "", http.StatusOK},
		{"an answer sent before the request was signed in", func(clock *serverTimingClock) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				clock.now = clock.now.Add(7 * time.Millisecond)
				w.WriteHeader(http.StatusSeeOther)
				serverTimingSignedIn(r)
				_, _ = w.Write([]byte("too late"))
			}
		}, "", http.StatusSeeOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := serverTimingNewClock()
			rr := httptest.NewRecorder()
			serverTimedBy(clock.Now, tc.handler(clock))(rr, httptest.NewRequest(http.MethodGet, "/", nil))
			res := rr.Result()
			require.Equal(t, tc.code, res.StatusCode)
			require.Equal(t, tc.want, strings.Join(res.Header.Values(serverTimingHeader), ", "))
		})
	}

	// Outside the wrapper the call does nothing, and does not fail.
	serverTimingSignedIn(httptest.NewRequest(http.MethodGet, "/", nil))
}

// An informational answer (103 Early Hints) is not the handler's answer: the
// number is fixed at the status line that follows it.
func TestServerTiming_AnInformationalAnswerIsNotTheFirstByte(t *testing.T) {
	clock := serverTimingNewClock()
	w := &serverTimingPlainWriter{header: http.Header{}}
	serverTimedBy(clock.Now, func(w http.ResponseWriter, r *http.Request) {
		serverTimingSignedIn(r)
		clock.now = clock.now.Add(2 * time.Millisecond)
		w.WriteHeader(http.StatusEarlyHints)
		clock.now = clock.now.Add(9 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	})(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, []int{http.StatusEarlyHints, http.StatusOK}, w.codes)
	require.Equal(t, []string{"", "handler;dur=11.0"}, w.timed, "the header as it stood at each status line")
}

// serverTimingPlainWriter is a response writer that cannot flush. It keeps
// each status line it was given, and the Server-Timing header as it stood
// then.
type serverTimingPlainWriter struct {
	header http.Header
	codes  []int
	timed  []string
}

func (w *serverTimingPlainWriter) Header() http.Header         { return w.header }
func (w *serverTimingPlainWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w *serverTimingPlainWriter) WriteHeader(code int) {
	w.codes = append(w.codes, code)
	w.timed = append(w.timed, w.header.Get(serverTimingHeader))
}

// The wrapper never claims more than the writer under it can do. The event
// stream asks its writer whether it can flush and answers "streaming
// unsupported" when it cannot; a wrapper that always had a Flush would turn
// that refusal into a stream that never arrives. And the response controller
// still reaches the connection through it, which is how the stream clears
// its read deadline.
func TestServerTiming_TheWriterKeepsWhatItCouldDo(t *testing.T) {
	var flushes, reached bool
	probe := func(w http.ResponseWriter, r *http.Request) {
		serverTimingSignedIn(r)
		_, flushes = w.(http.Flusher)
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		reached = ok && u.Unwrap() != nil
	}

	serverTimed(probe)(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	require.True(t, flushes, "over a writer that flushes, the handler's writer flushes")
	require.True(t, reached, "the response controller reaches the writer underneath")

	plain := &serverTimingPlainWriter{header: http.Header{}}
	serverTimed(probe)(plain, httptest.NewRequest(http.MethodGet, "/", nil))
	require.False(t, flushes, "over a writer that cannot flush, the handler's writer does not say it can")
	require.True(t, reached)
	serverTimingRequire(t, plain.header, "a writer that cannot flush")

	// The stream itself, over such a writer, still refuses as it did.
	db, _ := newConsole(t)
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey})
	require.NoError(t, err)
	refused := &serverTimingPlainWriter{header: http.Header{}}
	serverTimed(svc.sse)(refused, httptest.NewRequest(http.MethodGet, "/console/events", nil))
	require.Equal(t, []int{http.StatusInternalServerError}, refused.codes)
}

// The event stream is the one answer that never ends, and it flushes each
// frame. Through the wrapper it still opens at once, carries the header on
// its first bytes (the time to open the stream), and delivers an event while
// the handler is still running.
func TestServerTiming_TheEventStreamStillFlushes(t *testing.T) {
	db, _ := newConsole(t)
	rec := events.NewRecorder(db)
	svc, err := New(Config{DB: db, Events: rec, APIKey: testKey})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/console/events", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, resp.Header.Get("Content-Type"), "text/event-stream")
	serverTimingRequire(t, resp.Header, "the event stream")

	// The header arrived, so the stream is subscribed: an event recorded now
	// reaches the client as a frame, while the stream stays open.
	_, err = rec.Record(context.Background(), core.Event{
		Kind: core.EventMemoryWritten, Payload: map[string]any{"name": "watcher-race"},
	})
	require.NoError(t, err)
	var row string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "data:") && strings.Contains(line, "memory.written") {
			row = line
			break
		}
	}
	require.NotEmpty(t, row, "the event arrives as a frame while the stream is open")
	require.Contains(t, row, "watcher-race")
}
