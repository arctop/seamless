package phonemsg_test

// The pairing text's vectors (testdata/vectors/pairing.json): the lines the
// server writes for a phone to scan, its owner to type or to paste, and lines
// that are none. The good ones are internal/devices' own (devices.PairingText);
// a phone's reader is held to both lists.

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/phonemsg"
)

type (
	pvPairLine struct {
		Name string `json:"name"`
		Text string `json:"text"`
		// Origin and Leaf are what a good line says; Why is a bad one's fault.
		Origin string `json:"origin,omitempty"`
		Leaf   string `json:"leaf,omitempty"`
		Why    string `json:"why,omitempty"`
	}
	pvPairFile struct {
		About string       `json:"about"`
		Reads []pvPairLine `json:"reads"`
		// Refuse is refused whole.
		Refuse []pvPairLine `json:"refuse"`
	}
)

func pvPairing(t *testing.T) pvPairFile {
	t.Helper()
	leaf := phonemsg.Leaf(pvCertificate)
	f := pvPairFile{About: "Lines a phone is handed to find its server: the ones the server writes, each with the origin and the certificate's leaf it " +
		"names, and ones that are no pairing text, each with its one fault."}
	reads := func(name, origin string) {
		f.Reads = append(f.Reads, pvPairLine{Name: name, Text: devices.PairingText(origin, leaf), Origin: origin, Leaf: leaf})
	}
	reads("name-and-port", "https://example-server.example.ts.net:8081")
	reads("name-alone", "https://seamless.example")
	reads("port-that-is-the-default", "https://seamless.example:443")
	reads("one-label", "https://example-server:8081")
	reads("ipv4", "https://192.0.2.7:8081")
	reads("ipv6", "https://[2001:db8::7]:8081")
	reads("ipv6-alone", "https://[2001:db8::7]")
	good := devices.PairingText("https://seamless.example:8081", leaf)
	f.Reads = append(f.Reads, pvPairLine{Name: "pasted-with-space-around-it", Text: " \t" + good + "\r\n", Origin: "https://seamless.example:8081", Leaf: leaf})

	refuse := func(name, why, text string) {
		require.NotEqual(t, good, text, name)
		f.Refuse = append(f.Refuse, pvPairLine{Name: name, Text: text, Why: why})
	}
	swap := func(old, now string) string {
		require.Equal(t, 1, strings.Count(good, old), "%s stands once in %s", old, good)
		return strings.Replace(good, old, now, 1)
	}
	at := func(origin string) string { return devices.PairingText(origin, leaf) }
	refuse("empty", "nothing", "")
	refuse("a-web-address", "the server's address, and not what to hold it to", "https://seamless.example:8081")
	refuse("version-unknown", "another version of the text", swap("seamless-pair:1?", "seamless-pair:2?"))
	refuse("scheme-in-upper-case", "one meaning has one spelling", swap("seamless-pair:", "Seamless-Pair:"))
	refuse("scheme-with-slashes", "one meaning has one spelling", swap("seamless-pair:1?", "seamless-pair://1?"))
	refuse("members-the-other-way-round", "one meaning has one spelling", "seamless-pair:1?leaf="+leaf+"&url=https%3A%2F%2Fseamless.example%3A8081")
	refuse("member-unknown", "a member this client does not know", good+"&more=1")
	refuse("second-url", "two addresses", swap("&leaf=", "&url=https%3A%2F%2Fother.example&leaf="))
	refuse("second-leaf", "two certificates", good+"&leaf="+strings.Repeat("0", 64))
	refuse("leaf-missing", "nothing to hold the server to", swap("&leaf="+leaf, ""))
	refuse("leaf-empty", "nothing to hold the server to", swap(leaf, ""))
	refuse("leaf-short", "63 digits", good[:len(good)-1])
	refuse("leaf-long", "65 digits", good+"0")
	refuse("leaf-in-upper-case", "one meaning has one spelling", swap(leaf, strings.ToUpper(leaf)))
	refuse("leaf-with-a-letter-past-f", "no hex digit", swap(leaf, "g"+leaf[1:]))
	refuse("http", "a phone pairs over TLS alone", at("http://seamless.example:8081"))
	refuse("no-host", "https and nothing", at("https://"))
	refuse("port-alone", "https and a port", at("https://:8081"))
	refuse("user", "an address that names a user", at("https://owner@seamless.example:8081"))
	refuse("path", "more than an origin", at("https://seamless.example:8081/console"))
	refuse("slash-at-the-end", "one meaning has one spelling", at("https://seamless.example:8081/"))
	refuse("query", "more than an origin", at("https://seamless.example:8081?a=b"))
	refuse("fragment", "more than an origin", at("https://seamless.example:8081#a"))
	refuse("host-in-upper-case", "the server writes a host in lower case", at("https://Seamless.example:8081"))
	refuse("host-not-in-ascii", "a name is written as the certificate has it", at("https://seamle\u00df.example:8081"))
	refuse("port-of-none", "a colon and no port", at("https://seamless.example:"))
	refuse("port-zero", "no port", at("https://seamless.example:0"))
	refuse("port-too-large", "no port", at("https://seamless.example:65536"))
	refuse("port-with-a-zero-before-it", "one meaning has one spelling", at("https://seamless.example:08081"))
	refuse("ipv6-without-brackets", "where the address ends is not said", at("https://2001:db8::7"))
	refuse("signs-left-as-they-are", "the address is percent-encoded", swap("https%3A%2F%2Fseamless.example%3A8081", "https://seamless.example:8081"))
	refuse("encoded-in-lower-case", "one meaning has one spelling", swap("https%3A%2F%2F", "https%3a%2f%2f"))
	refuse("encoded-without-need", "one meaning has one spelling", swap("seamless.example", "seamless%2Eexample"))
	refuse("encoding-cut-off", "a percent sign and nothing after it", swap("%3A8081", "%3A8081%"))
	refuse("line-end-inside", "an address holds no line end", swap("%3A8081", "%3A8081%0A"))
	refuse("plus-for-a-space", "an address holds no space", swap("%3A8081", "%3A8081+"))
	refuse("space-inside", "space is dropped around a text, never inside it", swap("&leaf=", " &leaf="))
	refuse("words-after-it", "something after the text", good+" extra")
	refuse("text-before-it", "something before the text", "x"+good)
	return f
}

var (
	pcPairForm = regexp.MustCompile(`^seamless-pair:1\?url=([A-Za-z0-9_.~%-]+)&leaf=([0-9a-f]{64})$`)
	pcPairName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)
)

// pcReadPairing reads a pairing text as a phone does: the two members, then
// the address held to what an origin is, then the text built again from both.
func pcReadPairing(text string) (origin, leaf string, err error) {
	line := strings.Trim(text, " \t\r\n")
	m := pcPairForm.FindStringSubmatch(line)
	if m == nil {
		return "", "", fmt.Errorf("%w: no pairing text", errPC)
	}
	if origin, err = url.PathUnescape(m[1]); err != nil {
		return "", "", fmt.Errorf("%w: %w", errPC, err)
	}
	authority, ok := strings.CutPrefix(origin, "https://")
	if !ok {
		return "", "", fmt.Errorf("%w: not https", errPC)
	}
	host, rest := authority, ""
	if end := strings.IndexByte(authority, ']'); strings.HasPrefix(authority, "[") && end > 0 {
		host, rest = authority[1:end], authority[end+1:]
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is6() || ip.String() != host {
			return "", "", fmt.Errorf("%w: no IPv6 address", errPC)
		}
	} else {
		if colon := strings.IndexByte(authority, ':'); colon >= 0 {
			host, rest = authority[:colon], authority[colon:]
		}
		if !pcPairName.MatchString(host) {
			return "", "", fmt.Errorf("%w: no host", errPC)
		}
	}
	if rest != "" {
		port, err := strconv.Atoi(rest[1:])
		if rest[0] != ':' || err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != rest[1:] {
			return "", "", fmt.Errorf("%w: no port", errPC)
		}
	}
	if again := "seamless-pair:1?url=" + url.QueryEscape(origin) + "&leaf=" + m[2]; again != line {
		return "", "", fmt.Errorf("%w: another spelling", errPC)
	}
	return origin, m[2], nil
}

// A client reads what the server writes, and refuses every other line whole.
func TestPhoneVectors_ThePairingText(t *testing.T) {
	f := pcLoad[pvPairFile](t, "pairing.json")
	leaf := pcLoad[pvKeyFile](t, "keys.json").Certificate.Leaf
	require.NotEmpty(t, f.Reads)
	require.NotEmpty(t, f.Refuse)
	seen := map[string]bool{}
	for _, c := range f.Reads {
		origin, got, err := pcReadPairing(c.Text)
		require.NoError(t, err, c.Name)
		require.Equal(t, c.Origin, origin, c.Name)
		require.Equal(t, c.Leaf, got, c.Name)
		require.Equal(t, leaf, got, "%s: the certificate of keys.json", c.Name)
		require.False(t, seen[c.Name], c.Name)
		seen[c.Name] = true
	}
	for _, c := range f.Refuse {
		_, _, err := pcReadPairing(c.Text)
		require.ErrorIs(t, err, errPC, "%s: %s", c.Name, c.Why)
		require.NotEmpty(t, c.Why, c.Name)
		require.False(t, seen[c.Name], c.Name)
		seen[c.Name] = true
	}
}
