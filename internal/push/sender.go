package push

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/capture"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/push/pushcfg"
)

const (
	// worth is how long a message is worth delivering: an access request waits
	// fifteen minutes. The push service drops one it could not hand over by
	// then (the TTL header), and the Worker gives up one it could not hand
	// to the push service.
	worth = 15 * time.Minute
	// topic is one for every message, so the push service keeps only the newest
	// one for a phone it cannot reach. It names no software and no kind.
	topic = "wake"
	// userAgent is fixed: no name, version or system of this install.
	userAgent = "web-push"

	sendTimeout = 15 * time.Second // the whole request
	dialTimeout = 10 * time.Second // of which the name and the connection
	maxAnswer   = 32 << 10         // the answer's headers
)

// Outcome is what became of a push.
type Outcome string

// The outcomes.
const (
	Sent    Outcome = "sent"    // the push service took it
	Gone    Outcome = "gone"    // 404 or 410: the registration is no more, and is deleted
	Later   Outcome = "later"   // 429, a 5xx or no answer: it is tried again
	Refused Outcome = "refused" // any other answer: it is not tried again
	// RegisterAgain is an answer of 403, which is how a push service refuses a
	// key that is not the one the endpoint was made for (RFC 8292, section 4.2):
	// this install's key pair is another one now (Keys), and no push reaches the
	// phone until it registers an endpoint made with that one.
	RegisterAgain Outcome = "register-again"
	NotSent       Outcome = "not-sent" // nothing was dialed that may be: it is not tried again
	GaveUp        Outcome = "gave-up"  // still Later when the message was worth nothing any more
)

// The words of Result.Why.
const (
	WhyEndpoint    = "endpoint"    // the endpoint breaks the rule of its kind (Registration.Check)
	WhyAddress     = "address"     // its host is at an address the guard refuses
	WhyPhoneKey    = "phone-key"   // the phone's keys are none (Registration.Check)
	WhyMessage     = "message"     // the message cannot be built, or is too long
	WhyKeyFile     = "key-file"    // this install's own key pair cannot be used (Keys)
	WhyName        = "name"        // its host's name was not found
	WhyCertificate = "certificate" // its certificate is not trusted for that host
	WhyTimeout     = "timeout"
	WhyConnection  = "connection"
)

// Result is what became of one attempt. It holds nothing of the endpoint and
// nothing the push service wrote but its status, so it may be shown and logged.
type Result struct {
	At      time.Time
	Outcome Outcome
	// Status is the answer's HTTP status, 0 when there was no answer.
	Status int
	// Why is a fixed word (the Why constants) when there was no answer, and
	// empty when there was one.
	Why string

	// wait is the answer's Retry-After, at most worth.
	wait time.Duration
	// cause is what went wrong on this side, for the log. Never a network
	// error, which quotes the endpoint.
	cause error
}

// SenderConfig wires a Sender.
type SenderConfig struct {
	Keys *Keys
	// Hosts are the push servers the owner lists in the config file.
	Hosts pushcfg.Hosts
	// Contact is what a token tells the push service of the server's owner
	// (pushcfg.CheckContact). Empty, the default, tells it nothing.
	Contact string
}

// Sender makes one request to a push service.
type Sender struct {
	cfg    SenderConfig
	client *http.Client
}

// NewSender returns a Sender. It dials nothing, and reads no key before the
// first push.
func NewSender(cfg SenderConfig) *Sender { return newSender(cfg, outside{}) }

// outside is what a test puts in the network's place: a resolver, a dialer and
// the authorities to trust. Its zero value is the system's.
type outside struct {
	lookup func(context.Context, string) ([]net.IPAddr, error)
	dial   func(ctx context.Context, network, addr string) (net.Conn, error)
	roots  *x509.CertPool
}

func newSender(cfg SenderConfig, out outside) *Sender {
	guard := guarded(cfg.Hosts, out)
	return &Sender{cfg: cfg, client: &http.Client{
		Timeout: sendTimeout,
		// The answer is the redirect itself, a status like any other.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			// Never the environment's: the guard would judge the proxy and not
			// the push host (capture.GuardedDialer).
			Proxy: nil,
			// A dial does not end with the request it is for, so it has an end
			// of its own.
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				ctx, cancel := context.WithTimeout(ctx, dialTimeout)
				defer cancel()
				return guard(ctx, network, addr)
			},
			TLSClientConfig:        &tls.Config{RootCAs: out.roots, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:    dialTimeout,
			MaxResponseHeaderBytes: maxAnswer,
			ForceAttemptHTTP2:      true,
			// No Accept-Encoding: no body is read.
			DisableCompression: true,
		},
	}}
}

// guarded is the address guard with what the owner lists. A host in a listed
// range has no name in the list, so its name is looked up here, once, and the
// guard judges and dials those addresses and no others.
func guarded(hosts pushcfg.Hosts, out outside) func(ctx context.Context, network, addr string) (net.Conn, error) {
	lookup := out.lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		found, failed := lookup(ctx, host)
		return capture.GuardedDialer(capture.DialerConfig{
			Ports:  []int{443},
			Listed: func(host, port string) bool { return hosts.Has(host, port) || hosts.HasAll(found, port) },
			Lookup: func(context.Context, string) ([]net.IPAddr, error) { return found, failed },
			Dial:   out.dial,
		})(ctx, network, addr)
	}
}

// Send tells sub's phone that sig began to wait, in one request. It never
// retries and never writes to the Store; the Worker does both.
func (s *Sender) Send(ctx context.Context, sub Subscription, sig notify.Signal) Result {
	res := s.send(ctx, sub, sig)
	res.At = time.Now().UTC()
	return res
}

func (s *Sender) send(ctx context.Context, sub Subscription, sig notify.Signal) Result {
	// Again, and not only at registration: the owner's list may have changed.
	u, err := parseEndpoint(sub.Kind, sub.Endpoint, s.cfg.Hosts)
	if err != nil {
		return Result{Outcome: NotSent, Why: WhyEndpoint, cause: err}
	}
	p256dh, auth, err := phoneKeys(sub.P256dh, sub.Auth)
	if err != nil {
		return Result{Outcome: NotSent, Why: WhyPhoneKey, cause: err}
	}
	// The time a phone judges a message's age by is this attempt's: after an
	// outage the signal may be hours old and the item still waits.
	sig.Time = time.Now()
	message, err := payload(sig)
	if err != nil {
		return Result{Outcome: NotSent, Why: WhyMessage, cause: err}
	}
	body, err := encrypt(p256dh, auth, message)
	if err != nil {
		return Result{Outcome: NotSent, Why: WhyMessage, cause: err}
	}
	authorization, err := s.cfg.Keys.authorization(origin(u), s.cfg.Contact, time.Now().Add(tokenLife))
	if err != nil {
		return Result{Outcome: NotSent, Why: WhyKeyFile, cause: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil { // not err itself: it quotes the endpoint
		return Result{Outcome: NotSent, Why: WhyEndpoint, cause: ErrEndpoint}
	}
	// Each push is dialed, and so judged, anew; and a connection that is not
	// used again has no reason to read on in a body.
	req.Close = true
	req.Header = http.Header{
		"Authorization":    {authorization},
		"Content-Encoding": {"aes128gcm"},
		"Content-Type":     {"application/octet-stream"},
		"Ttl":              {strconv.Itoa(int(worth / time.Second))},
		"Topic":            {topic},
		"Urgency":          {"high"},
		"User-Agent":       {userAgent},
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return unanswered(err)
	}
	// The body is closed unread: whatever it says, it is not for the log.
	_ = resp.Body.Close() //nolint:errcheck // nothing was read, and the answer is in hand
	return answered(resp)
}

// origin is u's origin as a token's audience names it (RFC 6454, section 6): no
// path, and no port when it is the scheme's own.
func origin(u *url.URL) string {
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && port != httpsPort {
		host += ":" + port
	}
	return "https://" + host
}

func answered(resp *http.Response) Result {
	res := Result{Status: resp.StatusCode}
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		res.Outcome = Sent
	case code == http.StatusNotFound || code == http.StatusGone:
		res.Outcome = Gone
	case code == http.StatusTooManyRequests || code >= 500:
		res.Outcome, res.wait = Later, retryAfter(resp.Header.Get("Retry-After"), time.Now())
	case code == http.StatusForbidden:
		res.Outcome = RegisterAgain
	default:
		res.Outcome = Refused
	}
	return res
}

// unanswered names why there was no answer, without a word of err: an
// *url.Error quotes the endpoint, and a server chooses what its certificate
// says.
func unanswered(err error) Result {
	var name *net.DNSError
	var untrusted *tls.CertificateVerificationError
	var request *url.Error
	switch {
	case errors.Is(err, capture.ErrPrivateIP), errors.Is(err, capture.ErrDisallowedPort):
		return Result{Outcome: NotSent, Why: WhyAddress}
	case errors.As(err, &untrusted):
		return Result{Outcome: Later, Why: WhyCertificate}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &request) && request.Timeout():
		return Result{Outcome: Later, Why: WhyTimeout}
	case errors.As(err, &name):
		return Result{Outcome: Later, Why: WhyName}
	}
	return Result{Outcome: Later, Why: WhyConnection}
}

// retryAfter is how long a Retry-After header asks to wait, in either of its
// forms, and at most worth: a push service does not silence a phone for longer
// than a message lives. It is 0 when the header is missing or says neither.
func retryAfter(header string, now time.Time) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	if strings.Trim(header, "0123456789") == "" {
		seconds, err := strconv.Atoi(header)
		if err != nil || seconds > int(worth/time.Second) {
			return worth
		}
		return time.Duration(seconds) * time.Second
	}
	at, err := http.ParseTime(header)
	if err != nil {
		return 0
	}
	return min(max(at.Sub(now), 0), worth)
}
