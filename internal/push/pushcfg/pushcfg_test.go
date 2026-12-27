package pushcfg

import (
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func pcHosts(t *testing.T, entries ...string) Hosts {
	t.Helper()
	h, err := ParseHosts(entries)
	require.NoError(t, err)
	return h
}

func TestParseHosts_RefusesWhatIsNoHost(t *testing.T) {
	for _, bad := range []string{"", " ", "https://push.example.lan", "push.example.lan/up", "push.example.lan:", "push.example.lan:0",
		"push.example.lan:65536", "push.example.lan:https", "*.example.lan", "[fd00::5]", "fe80::1%en0", "user@push.example.lan", ".", "a..b"} {
		_, err := ParseHosts([]string{"push.example.net", bad})
		require.ErrorIs(t, err, ErrHosts, "%q", bad)
	}
	_, err := ParseHosts(slices.Repeat([]string{"push.example.net"}, MaxHosts+1))
	require.ErrorIs(t, err, ErrHosts)
}

// A range is one of a private network or a tailnet, from its first address:
// never this computer, a link, where a cloud's metadata answers, a public one,
// or one wide enough to hold any of them.
func TestParseHosts_RefusesARangeThatIsNoPrivateNetworks(t *testing.T) {
	for _, bad := range []string{"0.0.0.0/0", "::/0", "127.0.0.0/8", "169.254.0.0/16", "::1/128", "fe80::/10", "8.8.8.0/24", "10.0.0.0/7",
		"172.16.0.0/11", "100.64.0.0/9", "10.1.2.3/8", "10.0.0.0/33", "10.0.0.0/8:8443", "10.0.0.0/", "2001:db8::/32", "::ffff:10.0.0.0/104",
		"64:ff9b::/96", "224.0.0.0/4", "push.example.lan/16"} {
		_, err := ParseHosts([]string{bad})
		require.ErrorIs(t, err, ErrHosts, "%q", bad)
	}
	pcHosts(t, "10.0.0.0/8", "172.20.0.0/16", "192.168.1.7/32", "100.64.0.0/10", "fd00::/8")
}

func TestHosts_HasWhatIsListed(t *testing.T) {
	require.False(t, Hosts{}.Has("push.example.lan", "443"))
	require.False(t, pcHosts(t).Has("push.example.lan", "443"))
	h := pcHosts(t, "push.example.lan", "other.example.lan:8443", "fd00::5", "[fd00::6]:8443", "10.20.0.0/16")
	for _, in := range [][2]string{{"push.example.lan", "443"}, {"PUSH.Example.LAN", "443"}, {"other.example.lan", "8443"}, {"fd00:0::5", "443"},
		{"fd00::6", "8443"}, {"10.20.0.1", "443"}, {"10.20.255.255", "443"}, {"::ffff:10.20.0.1", "443"}} {
		require.True(t, h.Has(in[0], in[1]), in)
	}
	for _, out := range [][2]string{{"push.example.lan", "8443"}, {"other.example.lan", "443"}, {"a.push.example.lan", "443"}, {"fd00::6", "443"},
		{"10.20.0.1", "8443"}, {"10.21.0.1", "443"}, {"10.20.0.1.example.lan", "443"}, {"", "443"}} {
		require.False(t, h.Has(out[0], out[1]), out)
	}
}

// A name is in a range when every one of its addresses is: one outside, a
// public one too, and it is not, so nothing is let through beside it.
func TestHosts_HasAllAsksEveryAddress(t *testing.T) {
	h := pcHosts(t, "10.20.0.0/16", "fd00:20::/32", "push.example.lan")
	at := func(ips ...string) (out []net.IPAddr) {
		for _, ip := range ips {
			out = append(out, net.IPAddr{IP: net.ParseIP(ip)})
		}
		return out
	}
	require.True(t, h.HasAll(at("10.20.0.1"), "443"))
	require.True(t, h.HasAll(at("10.20.0.1", "fd00:20::1"), "443"))
	require.False(t, h.HasAll(at("10.20.0.1"), "8443"))
	require.False(t, h.HasAll(nil, "443"))
	require.False(t, h.HasAll(at("not an address"), "443"))
	for _, other := range []string{"10.21.0.1", "127.0.0.1", "169.254.169.254", "203.0.113.7", "fd00:21::1"} {
		require.False(t, h.HasAll(at("10.20.0.1", other), "443"), other)
		require.False(t, h.HasAll(at(other), "443"), other)
	}
	require.False(t, Hosts{}.HasAll(at("10.20.0.1"), "443"))
}

func TestCheckContact(t *testing.T) {
	for _, ok := range []string{"", "mailto:push@example.com", "https://example.com/contact"} {
		require.NoError(t, CheckContact(ok), ok)
	}
	for _, bad := range []string{"push@example.com", "mailto:", "https://", "http://example.com", "MAILTO:push@example.com",
		"mailto:a b@example.com", "mailto:push@example.com\n", "mailto:ünsafe@example.com", "https://" + strings.Repeat("a", 250)} {
		require.ErrorIs(t, CheckContact(bad), ErrContact, bad)
	}
}
