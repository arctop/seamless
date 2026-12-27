package push

import (
	"context"
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/arctop/seamless/internal/capture"
)

// The kinds of registration.
const (
	KindFCM         = "fcm"         // Google's push service
	KindUnifiedPush = "unifiedpush" // the server of a distributor the owner chose
)

const (
	// googlePush is Google's push host, the one a KindFCM endpoint is at.
	googlePush = "fcm.googleapis.com"
	httpsPort  = "443"
	// maxEndpoint bounds an endpoint's length; the ones in use are under 500.
	maxEndpoint = 2048
)

// What a registration is refused for (Registration.Check). None quotes it.
var (
	// ErrKind: the kind is neither KindFCM nor KindUnifiedPush.
	ErrKind = errors.New("push: unknown kind of registration")
	// ErrEndpoint: the endpoint is not a plain https address, or too long.
	ErrEndpoint = errors.New("push: the endpoint is not a plain https address")
	// ErrHost: the kind does not go to that host or port.
	ErrHost = errors.New("push: the endpoint's host is not one this kind of registration may use")
	// ErrPhoneKey: p256dh is not a point on P-256, or auth not 16 bytes.
	ErrPhoneKey = errors.New("push: p256dh or auth is not a push key")
)

// ErrHosts is ParseHosts' refusal of the config file's list.
var ErrHosts = errors.New("push: not a host")

// Hosts are the push servers the owner lists in the config file. A listed one
// may be on the owner's own network and on a port of its own; it is a grant
// that only the file gives. The zero value lists none.
type Hosts struct {
	listed map[string]bool // by hostPort
}

// ParseHosts reads the list: each entry a host name or an address, with
// ":port" when it is not 443 (an IPv6 address in brackets then). An address of
// this computer or of a link's own range is reached only when it is itself the
// entry; a name that leads to one stays refused (capture.GuardedDialer).
func ParseHosts(entries []string) (Hosts, error) {
	h := Hosts{listed: map[string]bool{}}
	for _, e := range entries {
		host, port := e, httpsPort
		if _, err := netip.ParseAddr(e); err != nil {
			if name, p, err := net.SplitHostPort(e); err == nil {
				host, port = name, p
			}
		}
		if !validHost(host) || !validPort(port) {
			return Hosts{}, fmt.Errorf("%w: %q is neither a host name nor an address, with an optional :port and nothing else", ErrHosts, e)
		}
		h.listed[hostPort(host, port)] = true
	}
	return h, nil
}

// has reports whether the owner listed host on port, however either is
// written.
func (h Hosts) has(host, port string) bool { return h.listed[hostPort(host, port)] }

// hostPort is the one form of a host and its port.
func hostPort(host, port string) string {
	if addr, err := netip.ParseAddr(host); err == nil {
		host = addr.Unmap().String()
	}
	return net.JoinHostPort(strings.ToLower(host), port)
}

func validPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == port
}

// validHost accepts an address without a zone, and a name of letters, digits,
// hyphens and dots with no empty label.
func validHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Zone() == ""
	}
	if host == "" || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" || len(label) > 63 || strings.ContainsFunc(label, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-'
		}) {
			return false
		}
	}
	return true
}

// parseEndpoint holds endpoint to its form and to the host rule of kind. It
// resolves no name: where a name leads is judged at each dial. An endpoint
// whose host is itself an address is judged here.
func parseEndpoint(kind, endpoint string, hosts Hosts) (*url.URL, error) {
	if kind != KindFCM && kind != KindUnifiedPush {
		return nil, ErrKind
	}
	if len(endpoint) > maxEndpoint || strings.ContainsFunc(endpoint, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, ErrEndpoint
	}
	u, err := url.Parse(endpoint)
	// url.Parse's own error quotes what it was given. The prefix leaves no
	// other way to write the scheme and the host: no user before it, no
	// percent escape in it.
	if err != nil || u.User != nil || !strings.HasPrefix(endpoint, "https://"+u.Host) || strings.Contains(endpoint, "#") || !validHost(u.Hostname()) {
		return nil, ErrEndpoint
	}
	port := u.Port()
	switch {
	case port == "" && strings.HasSuffix(u.Host, ":"):
		return nil, ErrEndpoint
	case port == "":
		port = httpsPort
	case !validPort(port):
		return nil, ErrEndpoint
	}
	host := u.Hostname()
	if kind == KindFCM {
		if !strings.EqualFold(host, googlePush) || port != httpsPort {
			return nil, ErrHost
		}
		return u, nil
	}
	if hosts.has(host, port) {
		return u, nil
	}
	if port != httpsPort || !publicIfAddress(host) {
		return nil, ErrHost
	}
	return u, nil
}

var errReached = errors.New("the guard lets it pass")

// publicIfAddress reports whether the guard would dial host, if host is an
// address; for a name it is true, because only a lookup says. It asks the guard
// itself, with a dialer that dials nothing.
func publicIfAddress(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return true
	}
	guard := capture.GuardedDialer(capture.DialerConfig{
		Lookup: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.IP(addr.AsSlice())}}, nil
		},
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errReached },
	})
	_, err = guard(context.Background(), "tcp", net.JoinHostPort(host, httpsPort))
	return errors.Is(err, errReached)
}

// Registration is what a phone registers: where it is woken, and the two values
// a message to it is encrypted with, in base64url without padding.
type Registration struct {
	Kind     string
	Endpoint string
	// P256dh is the phone's public key, an uncompressed P-256 point.
	P256dh string
	// Auth is the phone's auth secret, 16 bytes.
	Auth string
}

// Check refuses a registration a push could not be sent to: ErrKind,
// ErrEndpoint, ErrHost or ErrPhoneKey, none of which quotes what the phone
// sent. It dials nothing.
func (r Registration) Check(hosts Hosts) error {
	if _, err := parseEndpoint(r.Kind, r.Endpoint, hosts); err != nil {
		return err
	}
	_, _, err := phoneKeys(r.P256dh, r.Auth)
	return err
}

func phoneKeys(p256dh, auth string) (*ecdh.PublicKey, []byte, error) {
	// Bounded before they are decoded: a phone sent them.
	if len(p256dh) != b64.EncodedLen(pointSize) || len(auth) != b64.EncodedLen(authSize) {
		return nil, nil, ErrPhoneKey
	}
	point, err := b64.DecodeString(p256dh)
	if err != nil {
		return nil, nil, ErrPhoneKey
	}
	// NewPublicKey refuses a point that is not on the curve.
	key, err := ecdh.P256().NewPublicKey(point)
	if err != nil {
		return nil, nil, ErrPhoneKey
	}
	secret, err := b64.DecodeString(auth)
	if err != nil {
		return nil, nil, ErrPhoneKey
	}
	return key, secret, nil
}

// Subscription is one phone's registration as the Store keeps it.
type Subscription struct {
	// ID is this registration's own, new each time a phone registers: what an
	// endpoint answered is about this one, and never about the one that
	// replaced it.
	ID string
	// Device is the paired phone. It has at most one registration.
	Device string
	Registration
	// Cursor is the last signal dealt with for this phone (notify.Signal's ID),
	// empty when it has none yet.
	Cursor string
}

// String is the registration without its secrets: the endpoint and the auth
// secret.
func (r Registration) String() string { return "push registration (" + r.Kind + ", " + r.Host() + ")" }

// Host is the endpoint's host, with its port when it names one: all of an
// endpoint that may be shown. Empty when the endpoint is none.
func (r Registration) Host() string {
	u, err := url.Parse(r.Endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}

// String is the subscription without the secrets of its registration.
func (s Subscription) String() string {
	return fmt.Sprintf("push registration %s of phone %s (%s, %s)", s.ID, s.Device, s.Kind, s.Host())
}

// MarshalJSON says no more than String does: encoding/json, and slog's JSON
// handler over a list or a struct that holds one, reach neither String nor
// LogValue. The Store reads and writes the fields themselves, never this.
func (r Registration) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Kind string `json:"kind"`
		Host string `json:"host"`
	}{r.Kind, r.Host()})
}

// MarshalJSON says no more than String does.
func (s Subscription) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID     string `json:"id"`
		Device string `json:"device"`
		Kind   string `json:"kind"`
		Host   string `json:"host"`
	}{s.ID, s.Device, s.Kind, s.Host()})
}

// GoString and LogValue say no more than String does.
func (r Registration) GoString() string     { return r.String() }
func (r Registration) LogValue() slog.Value { return slog.StringValue(r.String()) }
func (s Subscription) GoString() string     { return s.String() }
func (s Subscription) LogValue() slog.Value { return slog.StringValue(s.String()) }
