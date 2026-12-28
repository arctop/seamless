package push

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestMain runs the package in an environment that names a proxy, which no push
// may use. It is set before the first test: net/http reads it once a process.
func TestMain(m *testing.M) {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "ALL_PROXY"} {
		if err := os.Setenv(name, "http://10.0.0.1:3128"); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

// ppRig is a sender whose network is this machine: a TLS push service on a
// loopback socket, reached through the guard by an injected resolver and
// dialer.
type ppRig struct {
	*Sender
	svc   *ppService
	net   *ppNet
	dir   string
	phone ppPhone
}

func ppNewRig(t *testing.T, listed ...string) *ppRig {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	svc := ppServe(t, ln, googlePush, "push.example.net", "push.example.lan", "10.0.0.7")
	n := &ppNet{
		names: map[string][]string{googlePush: {"8.8.8.8"}, "push.example.net": {"8.8.4.4"}, "push.example.lan": {"10.0.0.7"},
			"bad-cert.example.net": {"8.8.4.4"}, "rebind.example.net": {"8.8.4.4", "127.0.0.1"}},
		to: func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
		},
	}
	dir := t.TempDir()
	return &ppRig{svc: svc, net: n, dir: dir, phone: ppNewPhone(t),
		Sender: newSender(SenderConfig{Keys: NewKeys(dir), Hosts: ppHosts(t, listed...)}, outside{lookup: n.lookup, dial: n.dial, roots: svc.roots})}
}

func (r *ppRig) sub(kind, endpoint string) Subscription {
	return Subscription{ID: "01REG", Device: "01PHONE", Registration: r.phone.registration(kind, endpoint)}
}

func TestSend_TheRequestWhole(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	before := time.Now()
	res := r.Send(t.Context(), r.sub(KindUnifiedPush, "https://push.example.net/up/abc?token=x%2Fy"), ppSignal)
	require.Equal(t, Sent, res.Outcome)
	require.Equal(t, http.StatusCreated, res.Status)
	require.Empty(t, res.Why)
	require.WithinDuration(t, before, res.At, time.Minute)
	require.Equal(t, []string{"8.8.4.4:443"}, r.net.dialed())

	got := r.svc.requests()
	require.Len(t, got, 1)
	require.Equal(t, "push.example.net", got[0].host)
	require.Equal(t, "POST /up/abc?token=x%2Fy", got[0].target, "the endpoint as the phone gave it")
	require.Equal(t, 2, got[0].proto)
	var message struct{ ID, Kind, TS string }
	require.NoError(t, json.Unmarshal(r.phone.open(t, got[0].body), &message))
	require.Equal(t, []string{ppSignal.ID, ppSignal.Kind}, []string{message.ID, message.Kind})
	sent, err := time.Parse(time.RFC3339Nano, message.TS)
	require.NoError(t, err)
	require.WithinDuration(t, before, sent, time.Minute, "when it was sent, not when the item began to wait")
	require.Len(t, got[0].body, bodySize)

	authorization := got[0].header.Get("Authorization")
	got[0].header.Del("Authorization")
	require.Equal(t, http.Header{
		"Content-Encoding": {"aes128gcm"}, "Content-Type": {"application/octet-stream"}, "Content-Length": {"358"},
		"Ttl": {"900"}, "Topic": {"wake"}, "Urgency": {"high"}, "User-Agent": {"web-push"},
	}, got[0].header, "and no header more")
	_, claims, _ := ppToken(t, authorization)
	exp := strings.TrimSuffix(strings.TrimPrefix(claims, `{"aud":"https://push.example.net","exp":`), "}")
	at, err := time.ParseDuration(exp + "s")
	require.NoError(t, err, "no other claim: %s", claims)
	left := time.Unix(0, 0).Add(at).Sub(before)
	require.LessOrEqual(t, left, 12*time.Hour+time.Minute)
	require.Greater(t, left, 11*time.Hour)
}

func TestSend_EveryStatusHasItsOutcome(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	sub := r.sub(KindFCM, "https://fcm.googleapis.com/wp/abc")
	for status, want := range map[int]Outcome{
		200: Sent, 201: Sent, 202: Sent, 204: Sent,
		404: Gone, 410: Gone,
		429: Later, 500: Later, 502: Later, 503: Later, 504: Later,
		300: Refused, 304: Refused, 400: Refused, 401: Refused, 413: Refused,
		403: RegisterAgain,
	} {
		r.svc.answers(status)
		res := r.Send(t.Context(), sub, ppSignal)
		require.Equal(t, want, res.Outcome, "%d", status)
		require.Equal(t, status, res.Status)
		require.Zero(t, res.wait)
	}
	r.svc.answers(503, "Retry-After", "120")
	require.Equal(t, 2*time.Minute, r.Send(t.Context(), sub, ppSignal).wait)
	r.svc.answers(403, "Retry-After", "120")
	require.Zero(t, r.Send(t.Context(), sub, ppSignal).wait)
}

// A redirect is an answer like any other: it is not followed, whether it stays
// on the host or leaves it.
func TestSend_ARedirectIsNotFollowed(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	for _, to := range []string{"/elsewhere", "https://push.example.net/elsewhere", "https://fcm.googleapis.com/elsewhere", "http://127.0.0.1/"} {
		for _, status := range []int{301, 302, 303, 307, 308} {
			before := len(r.svc.requests())
			dials := len(r.net.dialed())
			r.svc.answers(status, "Location", to)
			res := r.Send(t.Context(), r.sub(KindUnifiedPush, "https://push.example.net/up"), ppSignal)
			require.Equal(t, Result{At: res.At, Outcome: Refused, Status: status}, res)
			require.Len(t, r.svc.requests(), before+1, "%d to %s", status, to)
			require.Len(t, r.net.dialed(), dials+1)
		}
	}
}

// A dial outlives the push it was for, and what it brings is closed and not
// kept: the next push would go out on a connection judged for an earlier one.
func TestSend_NoConnectionIsLeftForTheNextPush(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	sub := r.sub(KindUnifiedPush, "https://push.example.net/up")
	dial := r.net.to
	asked, goOn, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r.net.to = func(ctx context.Context, addr string) (net.Conn, error) {
		close(asked)
		<-goOn
		c, err := dial(ctx, addr)
		return &ppClosing{Conn: c, closed: closed}, err
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-asked
		cancel()
	}()
	require.NotEqual(t, Sent, r.Send(ctx, sub, ppSignal).Outcome)
	close(goOn)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection of a push that had ended is kept")
	}

	r.net.to = dial
	require.Equal(t, Sent, r.Send(t.Context(), sub, ppSignal).Outcome)
	require.Len(t, r.net.dialed(), 2)
	require.Len(t, r.svc.requests(), 1)
}

// The same of a connection that is there when the push ends: it is closed with
// the push, whoever still holds it.
func TestSend_ItsConnectionEndsWithIt(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	dial, closed := r.net.to, make(chan struct{})
	r.net.to = func(ctx context.Context, addr string) (net.Conn, error) {
		c, err := dial(ctx, addr)
		return &ppClosing{Conn: c, closed: closed}, err
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	goOn := make(chan struct{})
	r.svc.answer = func(int, http.ResponseWriter) {
		cancel()
		<-goOn // the stream stays open at the other end
	}
	defer close(goOn)
	require.NotEqual(t, Sent, r.Send(ctx, r.sub(KindUnifiedPush, "https://push.example.net/up"), ppSignal).Outcome)
	select {
	case <-closed:
	default:
		t.Fatal("the push has ended and its connection has not")
	}
}

// ppClosing says when it is closed.
type ppClosing struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *ppClosing) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// An answer's body is not read, however it goes on.
func TestSend_NoBodyIsRead(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	written := make(chan error, 1)
	r.svc.answer = func(_ int, w http.ResponseWriter) {
		w.WriteHeader(http.StatusCreated)
		chunk := make([]byte, 64<<10)
		var err error
		for err == nil { // until the sender hangs up
			_, err = w.Write(chunk)
		}
		written <- err
	}
	require.Equal(t, Sent, r.Send(t.Context(), r.sub(KindUnifiedPush, "https://push.example.net/up"), ppSignal).Outcome)
	require.Error(t, <-written)
}

// Nor over HTTP/1.1, where the transport would read on for a while to use the
// connection again: on a bare pipe the body goes nowhere unless it is read.
func TestSend_NoBodyIsReadOverHTTP1(t *testing.T) {
	cert, roots := ppCertificate(t, "push.example.net")
	n := &ppNet{names: map[string][]string{"push.example.net": {"8.8.4.4"}}}
	wrote := make(chan error, 1)
	n.to = func(context.Context, string) (net.Conn, error) {
		near, far := net.Pipe()
		go func() {
			defer func() { _ = far.Close() }()
			c := tls.Server(far, &tls.Config{Certificates: []tls.Certificate{cert}})
			req, err := http.ReadRequest(bufio.NewReader(c))
			if err == nil {
				_, err = io.Copy(io.Discard, req.Body)
			}
			if err == nil {
				_, err = io.WriteString(c, "HTTP/1.1 201 Created\r\nContent-Length: 65536\r\n\r\n")
			}
			if err != nil {
				t.Error("the request:", err)
			}
			_, err = c.Write(make([]byte, 64<<10))
			wrote <- err
		}()
		return near, nil
	}
	s := newSender(SenderConfig{Keys: NewKeys(t.TempDir()), Hosts: ppHosts(t, ppUsual...)}, outside{lookup: n.lookup, dial: n.dial, roots: roots})
	sub := Subscription{ID: "01REG", Device: "01PHONE", Registration: ppNewPhone(t).registration(KindUnifiedPush, "https://push.example.net/up")}
	require.Equal(t, Sent, s.Send(t.Context(), sub, ppSignal).Outcome)
	require.Error(t, <-wrote)
}

// An answer whose headers have no end is cut off.
func TestSend_HeadersAreBounded(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	r.svc.answer = func(_ int, w http.ResponseWriter) {
		w.Header().Set("X-Long", strings.Repeat("x", 4*maxAnswer))
		w.WriteHeader(http.StatusCreated)
	}
	res := r.Send(t.Context(), r.sub(KindUnifiedPush, "https://push.example.net/up"), ppSignal)
	require.Equal(t, Result{At: res.At, Outcome: Later, Why: WhyConnection}, res)
}

// Where a push may go, asked again at every push: to what the owner lists and
// nowhere else. An address the guard refuses is not dialed, and a host the list
// does not hold not even looked up.
func TestSend_WhereItMayGo(t *testing.T) {
	for _, c := range []struct {
		name, kind, endpoint string
		listed               []string
		why                  string
		dialed               []string
	}{
		{"google that is listed", KindFCM, "https://fcm.googleapis.com/wp/x", []string{googlePush}, "", []string{"8.8.8.8:443"}},
		{"google, not listed", KindFCM, "https://fcm.googleapis.com/wp/x", nil, WhyEndpoint, nil},
		{"google beside a listed host", KindFCM, "https://fcm.googleapis.com/wp/x", []string{"push.example.net"}, WhyEndpoint, nil},
		{"a public host that is listed", KindUnifiedPush, "https://push.example.net/x", []string{"push.example.net"}, "", []string{"8.8.4.4:443"}},
		{"a public host, not listed", KindUnifiedPush, "https://push.example.net/x", nil, WhyEndpoint, nil},
		{"a public address, not listed", KindUnifiedPush, "https://8.8.4.4/x", nil, WhyEndpoint, nil},
		{"a private host", KindUnifiedPush, "https://push.example.lan/x", nil, WhyEndpoint, nil},
		{"a private host that is listed", KindUnifiedPush, "https://push.example.lan/x", []string{"push.example.lan"}, "", []string{"10.0.0.7:443"}},
		{"a private host listed on its port", KindUnifiedPush, "https://push.example.lan:8443/x", []string{"push.example.lan:8443"}, "", []string{"10.0.0.7:8443"}},
		{"a private host listed on another port", KindUnifiedPush, "https://push.example.lan/x", []string{"push.example.lan:8443"}, WhyEndpoint, nil},
		{"a private address", KindUnifiedPush, "https://10.0.0.7/x", nil, WhyEndpoint, nil},
		{"a private address that is listed", KindUnifiedPush, "https://10.0.0.7/x", []string{"10.0.0.7"}, "", []string{"10.0.0.7:443"}},
		{"a listed name that leads to this computer", KindUnifiedPush, "https://rebind.example.net/x", []string{"rebind.example.net"}, WhyAddress, nil},
		{"another port", KindUnifiedPush, "https://push.example.net:8443/x", nil, WhyEndpoint, nil},
		{"google's kind on another host", KindFCM, "https://push.example.net/x", nil, WhyEndpoint, nil},
		{"http", KindUnifiedPush, "http://push.example.net/x", nil, WhyEndpoint, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := ppNewRig(t, c.listed...)
			res := r.Send(t.Context(), r.sub(c.kind, c.endpoint), ppSignal)
			require.Equal(t, c.dialed, r.net.dialed())
			if c.why == "" {
				require.Equal(t, Sent, res.Outcome, res.Why)
				return
			}
			require.Equal(t, NotSent, res.Outcome)
			require.Equal(t, c.why, res.Why)
			require.Empty(t, r.svc.requests())
			if c.why == WhyEndpoint {
				require.Empty(t, r.net.lookups, "not even a name is asked for")
				_, err := os.Stat(filepath.Join(r.dir, "push"))
				require.ErrorIs(t, err, os.ErrNotExist, "and no key pair is made")
			}
		})
	}
}

// Without an answer the reason is a fixed word: nothing an error says of the
// endpoint, and nothing the server says of itself.
func TestSend_WithoutAnAnswer(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	push := func(ctx context.Context, endpoint string) Result {
		res := r.Send(ctx, r.sub(KindUnifiedPush, endpoint), ppSignal)
		require.NoError(t, res.cause)
		require.Zero(t, res.Status)
		return Result{Outcome: res.Outcome, Why: res.Why}
	}
	require.Equal(t, Result{Outcome: Later, Why: WhyName}, push(t.Context(), "https://nowhere.example.net/up"))
	require.Equal(t, Result{Outcome: Later, Why: WhyCertificate}, push(t.Context(), "https://bad-cert.example.net/up"))
	late, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	require.Equal(t, Result{Outcome: Later, Why: WhyTimeout}, push(late, "https://push.example.net/up"))
	r.net.to = func(context.Context, string) (net.Conn, error) { return nil, errors.New("connection refused") }
	require.Equal(t, Result{Outcome: Later, Why: WhyConnection}, push(t.Context(), "https://push.example.net/up"))

	// A certificate of the host's own that no authority signed.
	stranger := httptest.NewUnstartedServer(http.NotFoundHandler())
	stranger.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	stranger.StartTLS()
	defer stranger.Close()
	r.net.to = func(ctx context.Context, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", stranger.Listener.Addr().String())
	}
	require.Equal(t, Result{Outcome: Later, Why: WhyCertificate}, push(t.Context(), "https://push.example.net/up"))
}

// What stands in the way on this side is not sent and not retried, and says
// why without the phone's secrets.
func TestSend_WhatCannotBeSent(t *testing.T) {
	r := ppNewRig(t, ppUsual...)
	sub := r.sub(KindUnifiedPush, "https://push.example.net/up")
	broken := sub
	broken.Auth = "short"
	require.Equal(t, WhyPhoneKey, r.Send(t.Context(), broken, ppSignal).Why)
	long := ppSignal
	long.Kind = strings.Repeat("k", paddedSize)
	res := r.Send(t.Context(), sub, long)
	require.Equal(t, WhyMessage, res.Why)
	require.ErrorIs(t, res.cause, errTooLong)
	_, err := os.Stat(filepath.Join(r.dir, "push"))
	require.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, os.Mkdir(filepath.Join(r.dir, "push"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "push", "vapid.pem"), []byte("not a key"), 0o600))
	res = r.Send(t.Context(), sub, ppSignal)
	require.Equal(t, NotSent, res.Outcome)
	require.Equal(t, WhyKeyFile, res.Why)
	require.ErrorIs(t, res.cause, ErrKeyFile)
	require.Empty(t, r.net.dialed())
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC)
	in := func(d time.Duration) string { return now.Add(d).Format(http.TimeFormat) }
	for header, want := range map[string]time.Duration{
		"": 0, "0": 0, "1": time.Second, " 30 ": 30 * time.Second, "900": worth, "901": worth, "86400": worth,
		"99999999999999999999999999": worth, "-5": 0, "1.5": 0, "soon": 0, "+3": 0,
		in(time.Minute): time.Minute, in(-time.Minute): 0, in(time.Hour): worth, in(24 * 3650 * time.Hour): worth,
	} {
		require.Equal(t, want, retryAfter(header, now), "%q", header)
	}
}

func TestOrigin(t *testing.T) {
	for endpoint, want := range map[string]string{
		"https://push.example.net/up?x=1":     "https://push.example.net",
		"https://push.example.net:443/up":     "https://push.example.net",
		"https://PUSH.example.net/up":         "https://push.example.net",
		"https://push.example.lan:8443/up":    "https://push.example.lan:8443",
		"https://[fd00::5]:8443/up":           "https://[fd00::5]:8443",
		"https://[2606:2800:220:1::1]:443/up": "https://[2606:2800:220:1::1]",
	} {
		u, err := parseEndpoint(KindUnifiedPush, endpoint, ppHosts(t, "push.example.net", "push.example.lan:8443", "[fd00::5]:8443", "2606:2800:220:1::1"))
		require.NoError(t, err)
		require.Equal(t, want, origin(u))
	}
}

// The dial goes by the list too, whatever asked for it.
func TestGuarded_DialsNothingThatIsNotListed(t *testing.T) {
	r := ppNewRig(t)
	dial := guarded(ppHosts(t, "push.example.lan"), outside{lookup: r.net.lookup, dial: r.net.dial})
	for _, addr := range []string{"push.example.net:443", "push.example.lan:8443", "10.0.0.7:443", "push.example.lan"} {
		_, err := dial(t.Context(), "tcp", addr)
		require.ErrorIs(t, err, errUnlisted, addr)
	}
	require.Empty(t, r.net.lookups)
	require.Empty(t, r.net.dialed())
	conn, err := dial(t.Context(), "tcp", "push.example.lan:443")
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}
