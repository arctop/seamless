package relay

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/update"
)

// The headers of the wire contract between a relay and its server, which
// reads them only on a request its edge matched to an active relay's
// certificate. The relay sets all four, once each, on every request it
// forwards, after removing every header under devices.RelayAttributePrefix a
// local client sent.
const (
	// HeaderVersion is the contract's version, WireVersion.
	HeaderVersion = devices.RelayVersionHeader
	// HeaderUID is the local caller's uid, decimal.
	HeaderUID = devices.RelayUIDHeader
	// HeaderChain is the local caller's process chain: access.ProcessToken
	// keys ("<boot>:<pid>:<version>"), the peer first, joined by "," with no
	// spaces, 1 to access.MaxChainHops of them.
	HeaderChain = devices.RelayChainHeader
	// HeaderPrograms names the program of every process of the chain, in its
	// order, as this computer's kernel names it (access.ProgramOf): one entry
	// per process, devices.EncodeRelayProgram's form, joined by ",". The
	// server's anchor rule judges them as it judges its own socket's.
	HeaderPrograms = devices.RelayProgramsHeader
	// WireVersion is the contract version this relay speaks, 2: the one that
	// names programs. The server's edge reads it and version 1
	// (devices.ParseRelayAttributes).
	WireVersion = devices.RelayWireVersion2
)

// idleConnsPerServer is how many idle connections to the server the relay
// keeps: each agent's bridge holds a stream open beside its calls.
const idleConnsPerServer = 16

// tlsHandshakeTimeout bounds a handshake with the server (net/http's
// DefaultTransport's bound): config.Config.HTTPClient bounds the dial alone.
const tlsHandshakeTimeout = 10 * time.Second

// Forwarder is the relay's one handler: every local request goes to the
// server it paired with, carrying the caller's uid and process chain, and the
// answer streams back as it arrives. It is safe for concurrent use.
type Forwarder struct {
	server *url.URL
	pin    string
	proxy  *httputil.ReverseProxy
	logger *slog.Logger
	// programOf names a process of this computer for the wire: its program as
	// the kernel names it (access.ProgramOf), "" when it names none.
	programOf func(access.ProcessToken) string
	// self is the relay's own account, set by RefusingAccount: a caller of
	// that uid is refused. hasSelf is false until then.
	self    uint32
	hasSelf bool
	// again is the command that pairs this relay again
	// (State.PairAgainCommand), set by PairingAgainWith, for the words of a
	// refusal of another server certificate than the pinned one.
	again string
	// build is the build token of the seamlessd this relay runs
	// (update.BuildToken), set by ReportingBuild: every forwarded request
	// carries it as update.RelayBuildHeader. "" sends none.
	build string
}

// ReportingBuild makes f name, on every request it forwards, the build of the
// seamlessd it runs: update.RelayBuildHeader set to
// update.BuildToken(distribution, version), after removing any copy the local
// caller sent. The server records it per device, and its routes read it as
// this relay's own report. It returns f.
func (f *Forwarder) ReportingBuild(distribution, version string) *Forwarder {
	f.build = update.BuildToken(distribution, version)
	return f
}

// PairingAgainWith makes f's refusal of a server certificate other than the
// pinned one print again, the command that pairs this relay again
// (State.PairAgainCommand). It returns f.
func (f *Forwarder) PairingAgainWith(again string) *Forwarder {
	f.again = again
	return f
}

type attrKey struct{}

// NewForwarder forwards to server (https://host:port) over rt, which must
// present the relay's certificate and pin the server's (Transport builds it).
// pin is the pinned fingerprint, for the refusal's words. A ReverseProxy
// follows no redirect: a 3xx goes back to the local client as the server sent
// it.
func NewForwarder(server *url.URL, pin string, rt http.RoundTripper, logger *slog.Logger) *Forwarder {
	if logger == nil {
		logger = slog.Default()
	}
	f := &Forwarder{server: server, pin: pin, logger: logger, programOf: access.ProgramOf}
	f.proxy = &httputil.ReverseProxy{
		Rewrite:   f.rewrite,
		Transport: rt,
		// Every write goes out at once: an SSE event, an elicitation, a
		// streamed tool result. The relay holds nothing back.
		FlushInterval: -1,
		// A protocol switch would make the relay a raw pipe on its own
		// certificate, carrying whatever the caller writes next -- relay
		// headers included -- unrewritten (review L2). No route upgrades;
		// a 101 is refused whatever asked for it.
		ModifyResponse: func(res *http.Response) error {
			if res.StatusCode == http.StatusSwitchingProtocols {
				return errUpgradeAnswer
			}
			return nil
		},
		ErrorHandler: f.upstreamError,
		ErrorLog:     slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
	}
	return f
}

// errUpgradeAnswer is a server's 101 Switching Protocols: never carried.
var errUpgradeAnswer = errors.New("the server answered with a protocol switch")

// upgradeAsked reports whether a local request asks for a protocol switch
// (an Upgrade header, or Connection naming upgrade): the relay forwards
// requests, never a raw connection.
func upgradeAsked(h http.Header) bool {
	if h.Get("Upgrade") != "" {
		return true
	}
	for _, v := range h.Values("Connection") {
		for tok := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				return true
			}
		}
	}
	return false
}

// Forwarder builds the relay's forwarder from its pairing in dataDir.
func (s State) Forwarder(dataDir string, logger *slog.Logger) (*Forwarder, error) {
	rt, err := s.Transport(dataDir)
	if err != nil {
		return nil, err
	}
	u, err := ServerURLOf(s.ServerURL)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	return NewForwarder(u, s.ServerFingerprint, rt, logger).PairingAgainWith(s.PairAgainCommand(dataDir)), nil
}

// Transport is the relay's transport to the server it paired with: the one
// trust decision every surface makes (config.Config.HTTPClient: the system's
// roots, plus the CA copied at pairing), the relay's certificate presented,
// and the server's certificate pinned (devices.RelayTransport). No proxy
// environment can move it off TLS: whatever carries the connection, the
// handshake is the server's.
func (s State) Transport(dataDir string) (*http.Transport, error) {
	cfg := config.Defaults()
	cfg.AdvertisedURL = s.ServerURL
	cfg.TLS.CAFile = s.CAPath(dataDir)
	client, err := cfg.HTTPClient(0)
	if err != nil {
		return nil, fmt.Errorf("relay: the server's trust: %w", err)
	}
	id, err := s.Identity()
	if err != nil {
		return nil, err
	}
	tr, err := devices.RelayTransport(client, id, s.ServerFingerprint)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	tr.MaxIdleConnsPerHost = idleConnsPerServer
	tr.IdleConnTimeout = 90 * time.Second
	// A server that takes the connection and stalls the handshake fails the
	// call, as one that refuses it does; the answer itself may take as long
	// as the server takes (a tool that waits on the embeddings provider, an
	// elicitation's wait).
	tr.TLSHandshakeTimeout = tlsHandshakeTimeout
	return tr, nil
}

// RefusingAccount makes f refuse every caller whose uid is uid: the relay's
// own account, which the preflight holds to the account root pinned as the
// daemon's on this computer (else a system account). It is the client's half
// of the rule serve's preflight applies on the server, which refuses a
// restricted account that is the pinned one: the account that holds the
// relay's key is never a caller the relay vouches for, whatever the server
// maps its uid to. It returns f.
func (f *Forwarder) RefusingAccount(uid uint32) *Forwarder {
	f.self, f.hasSelf = uid, true
	return f
}

// errOwnAccount is a caller running as the relay's own account
// (RefusingAccount).
var errOwnAccount = errors.New("the caller runs as the relay's own account, which holds the relay's key: the relay vouches " +
	"for other accounts' processes, never its own -- run agents as another account")

// ServeHTTP reads the local caller from the connection (ConnContext) and
// forwards the request, or refuses it when the kernel named no caller, or
// named the relay's own account (RefusingAccount).
func (f *Forwarder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if upgradeAsked(r.Header) {
		f.logger.Warn("relay: refused a protocol switch", "path", r.URL.Path)
		writeRefusal(w, http.StatusBadRequest, "the relay forwards requests, never a protocol switch: nothing was sent")
		return
	}
	a, err := attributesOf(r.Context(), f.programOf)
	if err == nil && f.hasSelf && a.UID == f.self {
		err = errOwnAccount
	}
	if err != nil {
		f.logger.Warn("relay: refused a request whose caller it does not forward", "error", err)
		writeRefusal(w, http.StatusForbidden, err.Error())
		return
	}
	f.logger.Debug("relay: forwarding", "method", r.Method, "path", r.URL.Path, "uid", a.UID, "hops", len(a.Chain))
	// The request's body belongs to the transport until the transport is done
	// with it, which can be after the answer's headers went back: the
	// transport reads a body once more past its last byte, to see it end, and
	// a server that has the bytes may answer first (an MCP tool call's SSE
	// stream starts at once). By default net/http's server consumes and closes
	// the body when the answer's headers go out; that last read then fails,
	// and the transport closes the connection the answer is streaming on, so
	// the call's stream breaks mid-call. Full duplex leaves the body alone.
	if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
		f.logger.Debug("relay: the local connection has no full duplex", "path", r.URL.Path, "error", err)
	}
	f.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), attrKey{}, a)))
}

// rewrite is the outgoing request: the server's address, the caller's
// attributes, this relay's build (ReportingBuild), and nothing a local client
// said about any of them. ReverseProxy has already removed the hop-by-hop
// headers and every X-Forwarded-* header, but puts an upgrade's Connection
// and Upgrade back: they go too, so a server could never be asked to switch
// (ServeHTTP refuses such a request first).
func (f *Forwarder) rewrite(pr *httputil.ProxyRequest) {
	pr.SetURL(f.server)
	for _, h := range []http.Header{pr.Out.Header, pr.Out.Trailer} {
		if h == nil {
			continue
		}
		devices.StripRelayAttributes(h)
		devices.StripRelayBuild(h)
		h.Del("Authorization")
		h.Del("Upgrade")
		h.Del("Connection")
	}
	a, _ := pr.In.Context().Value(attrKey{}).(Attributes)
	pr.Out.Header.Set(HeaderVersion, WireVersion)
	pr.Out.Header.Set(HeaderUID, strconv.FormatUint(uint64(a.UID), 10))
	pr.Out.Header.Set(HeaderChain, strings.Join(a.Chain, ","))
	pr.Out.Header.Set(HeaderPrograms, devices.EncodeRelayPrograms(a.Programs))
	if f.build != "" {
		pr.Out.Header.Set(update.RelayBuildHeader, f.build)
	}
}

// upstreamError answers a request the server did not: unreachable, or a TLS
// handshake that failed (another certificate than the pinned one, one that
// does not verify, or the server refusing the relay's). Nothing is ever
// answered from memory: the caller gets 502 and the one-line reason.
func (f *Forwarder) upstreamError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		// The local caller went away; nobody reads an answer.
		f.logger.Debug("relay: the caller ended the request", "path", r.URL.Path, "error", err)
		return
	}
	msg := f.reason(err)
	f.logger.Warn("relay: the server did not answer", "server", f.server.Redacted(), "path", r.URL.Path, "error", err)
	writeRefusal(w, http.StatusBadGateway, msg)
}

// reason words an upstream failure for the local caller.
func (f *Forwarder) reason(err error) string {
	server := f.server.Redacted()
	var verify *tls.CertificateVerificationError
	switch {
	case errors.Is(err, devices.ErrServerFingerprint):
		return CertificateChanged(server, f.pin, err, f.again)
	case errors.As(err, &verify):
		return fmt.Sprintf("the server at %s presented a certificate that does not verify (%v), so nothing was sent", server, verify.Err)
	case errors.Is(err, errUpgradeAnswer):
		return fmt.Sprintf("the server at %s answered with a protocol switch, which the relay never carries: the connection "+
			"was closed and nothing more was sent", server)
	}
	return fmt.Sprintf("the server at %s could not be reached (%v); nothing is answered from memory, so every call fails until it answers", server, err)
}

// CertificateChanged words the refusal of a server whose certificate is not
// the one this relay pinned at pairing (devices.ErrServerFingerprint; owner
// decision R-D2, which keeps the exact pin): the pinned fingerprint, the
// offered one and its dates when the handshake saw them
// (devices.OfferedCertificate), that a renewal means pairing every relay
// again, and again, the command that pairs this one again
// (State.PairAgainCommand). That command pins the fingerprint the server
// itself shows, never the one offered here: a changed certificate is also
// what an interception looks like. An empty again names the bare command.
func CertificateChanged(server, pin string, err error, again string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "the server at %s presented a certificate other than the one this relay pinned at pairing, so nothing was "+
		"sent: pinned SHA-256 %s", server, pin)
	if offered, ok := devices.OfferedCertificate(err); ok && offered.Offered != "" {
		fmt.Fprintf(&b, "; offered SHA-256 %s, valid %s to %s", offered.Offered, offered.NotBefore.UTC().Format(time.DateOnly),
			offered.NotAfter.UTC().Format(time.DateOnly))
	}
	b.WriteString(". A renewed server certificate means pairing every relay again: compare the offered fingerprint with the " +
		"one the server itself shows (its Devices page, or seamlessd doctor there) and pin that one, never the one offered " +
		"here, since a changed certificate is also what an interception looks like. Then revoke this relay on the server's " +
		"Devices page, get a pairing code there, and run here, as an administrator: ")
	if again == "" {
		again = "seamlessd relay pair --replace, as the relay's account"
	}
	b.WriteString(again)
	return b.String()
}

// writeRefusal answers with the relay's own refusal: a JSON error, the shape
// the console's API answers with, so seam shows the reason on every surface.
func writeRefusal(w http.ResponseWriter, status int, msg string) {
	body, err := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: "seamless relay: " + msg})
	if err != nil {
		http.Error(w, "seamless relay: "+msg, status)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// The answer is committed: a write error is the caller gone.
	_, _ = w.Write(append(body, '\n'))
}
