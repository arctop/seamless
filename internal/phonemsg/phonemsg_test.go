package phonemsg

import (
	"go/build"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMessages_AreTheseBytes(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  interface{ Message() ([]byte, error) }
		want string
	}{
		{"pairing", Pairing{TransportKey: []byte{0xfb, 0xff}, ApproverKey: []byte{4, 1}, Leaf: "ab", Name: "Phone \"one\""},
			TagPairing + "\x00" + `{"approver_key":"BAE","leaf":"ab","name":"Phone \"one\"","transport_key":"-_8"}`},
		{"session", Session{Challenge: []byte{1}, Device: "D", Leaf: "ab", Ticket: "T"},
			TagSession + "\x00" + `{"challenge":"AQ","device":"D","leaf":"ab","ticket":"T"}`},
		{"decision", Decision{Bind: Values{"mark": "m"}, Challenge: []byte{1}, Credential: "C", Decision: "clear", Device: "D",
			Items: []Item{{ID: "gates:1", Hash: "sha256:00"}}, Params: Values{"note": "yes, go"}, Ticket: "T"},
			TagDecision + "\x00" + `{"bind":{"mark":"m"},"challenge":"AQ","credential":"C","decision":"clear","device":"D",` +
				`"items":[{"hash":"sha256:00","id":"gates:1"}],"params":{"note":"yes, go"},"ticket":"T"}`},
		{"a decision with nothing to bind", Decision{Decision: "release"},
			TagDecision + "\x00" + `{"bind":{},"challenge":"","credential":"","decision":"release","device":"","items":[],"params":{},"ticket":""}`},
		{"a list", Decision{Params: Values{"entries": []string{"b", "a"}}},
			TagDecision + "\x00" + `{"bind":{},"challenge":"","credential":"","decision":"","device":"","items":[],"params":{"entries":["b","a"]},"ticket":""}`},
		{"unlock", Unlock{Challenge: []byte{1}, Credential: "C", Device: "D", Project: "example-ops", Unlock: "U"},
			TagUnlock + "\x00" + `{"challenge":"AQ","credential":"C","device":"D","project":"example-ops","unlock":"U"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.msg.Message()
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

func TestTerms_AreTheSignedMembersWithoutTheTicket(t *testing.T) {
	got, err := Terms("clear", []Item{{ID: "gates:1", Hash: "h"}}, Values{"note": "n"}, Values{"mark": "m"})
	require.NoError(t, err)
	require.JSONEq(t, `{"bind":{"mark":"m"},"decision":"clear","items":[{"hash":"h","id":"gates:1"}],"params":{"note":"n"}}`, string(got))
}

func TestMessages_RefuseWhatAPhoneCouldEncodeOtherwise(t *testing.T) {
	for name, v := range map[string]any{"number": 1, "boolean": true, "null": nil, "object": map[string]any{}, "mixed list": []any{"a"}} {
		t.Run(name, func(t *testing.T) {
			_, err := Decision{Params: Values{"x": v}}.Message()
			require.ErrorIs(t, err, ErrValue)
			_, err = Terms("d", nil, nil, Values{"x": v})
			require.ErrorIs(t, err, ErrValue)
		})
	}
	_, err := Pairing{Name: "bad \xff"}.Message()
	require.ErrorIs(t, err, ErrValue, "invalid UTF-8 is refused, never repaired")
}

func TestTags_NoneBeginsAnother(t *testing.T) {
	tags := []string{TagPairing, TagSession, TagDecision, TagUnlock}
	for _, a := range tags {
		require.NotContains(t, a, "\x00")
		for _, b := range tags {
			if a != b {
				require.False(t, strings.HasPrefix(b+"\x00", a+"\x00"), "%q begins %q", a, b)
			}
		}
	}
}

func TestEncodings(t *testing.T) {
	const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	require.Equal(t, "sha256:"+empty, Hash(nil))
	require.Equal(t, empty, Leaf(nil))
}

func TestPackageIsALeaf(t *testing.T) {
	pkg, err := build.ImportDir(".", 0)
	require.NoError(t, err)
	for _, imp := range pkg.Imports {
		if strings.Contains(imp, ".") {
			require.Equal(t, "github.com/arctop/seamless/jcs", imp)
		}
	}
}
