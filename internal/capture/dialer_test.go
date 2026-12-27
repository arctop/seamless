package capture

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

// gdProbe asks the exported guard for addr, with names resolving to ips, and
// returns what it dialed.
func gdProbe(t *testing.T, listed func(host, port string) bool, ports []int, addr string, ips ...string) (dialed []string, err error) {
	t.Helper()
	errDialed := errors.New("dialed")
	_, err = GuardedDialer(DialerConfig{Ports: ports, Listed: listed,
		Lookup: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			if net.ParseIP(host) != nil {
				ips = []string{host} // as the system's resolver answers an address
			}
			return staticLookup(ips...)(ctx, host)
		},
		Dial: func(_ context.Context, _, a string) (net.Conn, error) {
			dialed = append(dialed, a)
			return nil, errDialed
		},
	})(t.Context(), "tcp", addr)
	require.Error(t, err)
	if len(dialed) > 0 {
		require.ErrorIs(t, err, errDialed)
	}
	return dialed, err
}

// With nothing listed the exported dialer is the fetcher's own guard.
func TestGuardedDialer_IsTheFetchersGuard(t *testing.T) {
	for _, listed := range []func(string, string) bool{nil, func(string, string) bool { return false }} {
		dialed, _ := gdProbe(t, listed, nil, "pub.test:443", "8.8.8.8", "1.1.1.1")
		require.Equal(t, []string{"8.8.8.8:443", "1.1.1.1:443"}, dialed, "the addresses themselves, in order")
		for _, ip := range []string{"10.0.0.5", "127.0.0.1", "169.254.169.254", "100.64.0.1", "::1", "fd00::1", "fe80::1", "64:ff9b::7f00:1", "0.0.0.0"} {
			dialed, err := gdProbe(t, listed, nil, "rebind.test:443", "8.8.8.8", ip)
			require.ErrorIs(t, err, ErrPrivateIP, ip)
			require.Empty(t, dialed)
		}
		dialed, err := gdProbe(t, listed, nil, "pub.test:8443", "8.8.8.8")
		require.ErrorIs(t, err, ErrDisallowedPort)
		require.Empty(t, dialed)
		dialed, _ = gdProbe(t, listed, []int{8443}, "pub.test:8443", "8.8.8.8")
		require.Equal(t, []string{"8.8.8.8:8443"}, dialed)
		_, err = gdProbe(t, listed, []int{443}, "pub.test:80", "8.8.8.8")
		require.ErrorIs(t, err, ErrDisallowedPort)
	}
}

// A listed host may be at an address of the owner's own network, on its own
// port; and this computer or a link's own range only as the entry itself.
func TestGuardedDialer_AListedHost(t *testing.T) {
	listed := func(host, port string) bool {
		return port == "8443" && (host == "push.example.lan" || host == "127.0.0.1" || host == "fe80::1" || host == "0.0.0.0" || host == "224.0.0.1")
	}
	for _, ip := range []string{"10.0.0.5", "192.168.1.5", "172.16.0.1", "100.64.0.1", "fd00::1", "8.8.8.8", "2606:4700::1"} {
		dialed, _ := gdProbe(t, listed, nil, "push.example.lan:8443", ip)
		require.Equal(t, []string{net.JoinHostPort(ip, "8443")}, dialed)
	}
	for _, ip := range []string{"127.0.0.1", "::1", "169.254.169.254", "fe80::1", "0.0.0.0", "::", "224.0.0.1", "240.0.0.1", "198.18.0.1",
		"192.0.0.1", "64:ff9b::7f00:1", "64:ff9b::a00:5", "2002:7f00:1::1"} {
		dialed, err := gdProbe(t, listed, nil, "push.example.lan:8443", "10.0.0.5", ip)
		require.ErrorIs(t, err, ErrPrivateIP, ip)
		require.Empty(t, dialed)
	}
	for _, addr := range []string{"127.0.0.1:8443", "[fe80::1]:8443"} {
		dialed, _ := gdProbe(t, listed, nil, addr)
		require.Equal(t, []string{addr}, dialed)
	}
	for _, addr := range []string{"0.0.0.0:8443", "224.0.0.1:8443", "127.0.0.2:8443"} {
		dialed, err := gdProbe(t, listed, []int{8443}, addr)
		require.ErrorIs(t, err, ErrPrivateIP, addr)
		require.Empty(t, dialed)
	}
	_, err := gdProbe(t, listed, nil, "push.example.lan:9443", "10.0.0.5")
	require.ErrorIs(t, err, ErrDisallowedPort, "a port that is not listed with it")
	_, err = gdProbe(t, listed, nil, "push.example.lan:443", "10.0.0.5")
	require.ErrorIs(t, err, ErrPrivateIP)
	_, err = gdProbe(t, listed, []int{8443}, "other.example.lan:8443", "10.0.0.5")
	require.ErrorIs(t, err, ErrPrivateIP, "another host at the same address")
}

// The zero config has the system's resolver and dialer; an address that is
// refused needs neither.
func TestGuardedDialer_ZeroConfig(t *testing.T) {
	_, err := GuardedDialer(DialerConfig{})(t.Context(), "tcp", "127.0.0.1:443")
	require.ErrorIs(t, err, ErrPrivateIP)
	_, err = GuardedDialer(DialerConfig{})(t.Context(), "tcp", "127.0.0.1:8081")
	require.ErrorIs(t, err, ErrDisallowedPort)
}
