package push

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/notify"
)

// ppPhone is a phone's half: the keys it registers, and what opens a message.
type ppPhone struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func ppNewPhone(t *testing.T) ppPhone {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	auth := make([]byte, authSize)
	_, err = rand.Read(auth)
	require.NoError(t, err)
	return ppPhone{key: key, auth: auth}
}

func (p ppPhone) registration(kind, endpoint string) Registration {
	return Registration{Kind: kind, Endpoint: endpoint,
		P256dh: b64.EncodeToString(p.key.PublicKey().Bytes()), Auth: b64.EncodeToString(p.auth)}
}

// open is the message in body, as a phone reads it: the header's fields, the
// record's end mark, and nothing but zeros after it.
func (p ppPhone) open(t *testing.T, body []byte) []byte {
	t.Helper()
	require.Greater(t, len(body), saltSize+5+pointSize)
	salt, rest := body[:saltSize], body[saltSize:]
	require.Equal(t, uint32(recordSize), binary.BigEndian.Uint32(rest))
	require.Equal(t, pointSize, int(rest[4]))
	point, record := rest[5:5+pointSize], rest[5+pointSize:]
	server, err := ecdh.P256().NewPublicKey(point)
	require.NoError(t, err)
	shared, err := p.key.ECDH(server)
	require.NoError(t, err)
	key, nonce, err := contentKeys(shared, salt, p.key.PublicKey().Bytes(), point, p.auth)
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	plain, err := gcm.Open(nil, nonce, record, nil)
	require.NoError(t, err)
	end := len(plain) - 1
	for end > 0 && plain[end] == 0 {
		end--
	}
	require.Equal(t, byte(lastRecord), plain[end])
	return plain[:end]
}

// ppRequest is a request a push service got.
type ppRequest struct {
	at     time.Time
	host   string
	target string
	header http.Header
	proto  int
	body   []byte
}

// ppService is a push service on this machine: a TLS server that answers what
// it is told to and keeps what it got.
type ppService struct {
	mu     sync.Mutex
	got    []ppRequest
	answer func(n int, w http.ResponseWriter) // the nth request's, from 1; nil is 201
	seen   chan struct{}                      // a token when something came
	roots  *x509.CertPool
}

// ppServe serves on ln, with a certificate for hosts, until the test ends:
// HTTP/2 on a socket, HTTP/1.1 on a pipe, so the sender is held to both.
func ppServe(t *testing.T, ln net.Listener, hosts ...string) *ppService {
	t.Helper()
	cert, roots := ppCertificate(t, hosts...)
	s := &ppService{seen: make(chan struct{}, 1), roots: roots}
	srv := &http.Server{Handler: s, ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}, ReadHeaderTimeout: time.Minute}
	_, pipe := ln.(*ppPipe)
	if pipe {
		srv.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.ServeTLS(ln, "", "")
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
		if pipe { // a dial that hangs has an end of its own
			<-time.After(2 * dialTimeout)
		}
	})
	return s
}

func (s *ppService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.got = append(s.got, ppRequest{at: time.Now(), host: r.Host, target: r.Method + " " + r.URL.RequestURI(),
		header: r.Header.Clone(), proto: r.ProtoMajor, body: body})
	n, answer := len(s.got), s.answer
	s.mu.Unlock()
	if answer == nil {
		w.WriteHeader(http.StatusCreated)
	} else {
		answer(n, ppAnswer{ResponseWriter: w, gone: r.Context()})
	}
	select {
	case s.seen <- struct{}{}:
	default:
	}
}

// ppAnswer is an answer that knows when nobody waits for it any more.
type ppAnswer struct {
	http.ResponseWriter
	gone context.Context
}

func (s *ppService) requests() []ppRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ppRequest(nil), s.got...)
}

// answers makes every request from now on get status, with a header or two.
func (s *ppService) answers(status int, header ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = func(_ int, w http.ResponseWriter) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(status)
	}
}

func ppCertificate(t *testing.T, hosts ...string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "a push service"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(1000 * time.Hour), IsCA: true, BasicConstraintsValid: true}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, roots
}

// ppNet is the network a test's sender sees: names, and a dialer that writes
// down each address and leads every one to the push service on this machine.
type ppNet struct {
	names map[string][]string
	to    func(ctx context.Context, addr string) (net.Conn, error)

	mu      sync.Mutex
	lookups []string
	dials   []string
}

func (n *ppNet) lookup(_ context.Context, host string) ([]net.IPAddr, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.lookups = append(n.lookups, host)
	addrs := n.names[host]
	if ip := net.ParseIP(host); ip != nil {
		addrs = []string{host}
	}
	if len(addrs) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	out := make([]net.IPAddr, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, net.IPAddr{IP: net.ParseIP(a)})
	}
	return out, nil
}

func (n *ppNet) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	n.mu.Lock()
	n.dials = append(n.dials, addr)
	n.mu.Unlock()
	return n.to(ctx, addr)
}

func (n *ppNet) dialed() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.dials...)
}

// ppPipe is a listener in memory. In a synctest bubble a socket's reader keeps
// the clock from moving; a pipe's does not.
type ppPipe struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func ppNewPipe() *ppPipe { return &ppPipe{conns: make(chan net.Conn), closed: make(chan struct{})} }

func (p *ppPipe) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.closed:
		return nil, net.ErrClosed
	}
}

func (p *ppPipe) Close() error { p.once.Do(func() { close(p.closed) }); return nil }

func (p *ppPipe) Addr() net.Addr { return &net.UnixAddr{Name: "pipe", Net: "pipe"} }

func (p *ppPipe) dial(ctx context.Context, _ string) (net.Conn, error) {
	near, far := net.Pipe()
	select {
	case p.conns <- ppBuffer(far):
		return ppBuffer(near), nil
	case <-p.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ppConn is one end of a pipe whose writes do not wait for the other end to
// read, as a socket's do not: both ends of a TLS connection say goodbye with a
// lock held, and on a bare pipe each would wait for the other.
type ppConn struct {
	net.Conn
	out    chan []byte
	closed chan struct{}
	once   sync.Once
}

func ppBuffer(c net.Conn) net.Conn {
	b := &ppConn{Conn: c, out: make(chan []byte, 1024), closed: make(chan struct{})}
	go b.pump()
	return b
}

func (c *ppConn) pump() {
	defer func() { _ = c.Conn.Close() }()
	for {
		select {
		case p := <-c.out:
			if _, err := c.Conn.Write(p); err != nil {
				return
			}
		case <-c.closed:
			for len(c.out) > 0 {
				if _, err := c.Conn.Write(<-c.out); err != nil {
					return
				}
			}
			return
		}
	}
}

func (c *ppConn) Write(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	case c.out <- append([]byte(nil), p...):
		return len(p), nil
	}
}

// Close gives what was written a second to be read.
func (c *ppConn) Close() (err error) {
	c.once.Do(func() {
		close(c.closed)
		err = c.Conn.SetWriteDeadline(time.Now().Add(time.Second))
	})
	return err
}

func (c *ppConn) SetDeadline(t time.Time) error    { return c.SetReadDeadline(t) }
func (c *ppConn) SetWriteDeadline(time.Time) error { return nil }

var ppSignal = notify.Signal{ID: "01MAQ0000000000000000000AA", Kind: "access",
	Time: time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC)}
