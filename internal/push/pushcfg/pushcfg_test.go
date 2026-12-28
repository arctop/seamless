package pushcfg

import (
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
		"push.example.lan:65536", "push.example.lan:https", "*.example.lan", "[fd00::5]", "fe80::1%en0", "user@push.example.lan", ".", "a..b",
		"10.20.0.0/16", "192.168.1.7/32", "fd00::/8", "0.0.0.0/0"} {
		_, err := ParseHosts([]string{"push.example.net", bad})
		require.ErrorIs(t, err, ErrHosts, "%q", bad)
	}
	_, err := ParseHosts(slices.Repeat([]string{"push.example.net"}, MaxHosts+1))
	require.ErrorIs(t, err, ErrHosts)
}

func TestHosts_HasWhatIsListed(t *testing.T) {
	require.False(t, Hosts{}.Has("push.example.lan", "443"))
	require.False(t, pcHosts(t).Has("push.example.lan", "443"))
	h := pcHosts(t, "push.example.lan", "other.example.lan:8443", "fd00::5", "[fd00::6]:8443", "10.20.0.1")
	for _, in := range [][2]string{{"push.example.lan", "443"}, {"PUSH.Example.LAN", "443"}, {"other.example.lan", "8443"}, {"fd00:0::5", "443"},
		{"fd00::6", "8443"}, {"10.20.0.1", "443"}, {"::ffff:10.20.0.1", "443"}} {
		require.True(t, h.Has(in[0], in[1]), in)
	}
	for _, out := range [][2]string{{"push.example.lan", "8443"}, {"other.example.lan", "443"}, {"a.push.example.lan", "443"}, {"fd00::6", "443"},
		{"10.20.0.1", "8443"}, {"10.20.0.2", "443"}, {"10.20.0.1.example.lan", "443"}, {"", "443"}} {
		require.False(t, h.Has(out[0], out[1]), out)
	}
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
