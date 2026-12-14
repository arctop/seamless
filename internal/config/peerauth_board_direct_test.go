package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// board_direct (plan dispatcher-hub, DA-T5): a family-shaped entry's key that
// lets the account's sessions name, on the message board, a live session of
// any account inside the family's plain members. It is true or false, needs
// family, on this machine and on a relay's computer alike, and false needs
// nothing and changes nothing.
func TestPeerAuth_BoardDirect(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+`  restricted:
    - account: _example_hub
      family: example-co
      board_direct: true
    - account: _example_member
      family: example-co
`)
	require.NoError(t, err)
	require.Equal(t, []RestrictedAccount{
		{Account: "_example_hub", Family: "example-co", BoardDirect: true},
		{Account: "_example_member", Family: "example-co"},
	}, cfg.PeerAuth.Restricted)

	relay := func(body string) string {
		return peerBase + "  relays:\n    example-laptop:\n      owner_uid: 501\n      restricted:\n" + body
	}
	cfg, err = loadYAML(t, relay("        _example_hub:\n          uid: 504\n          family: example-co\n          board_direct: true\n"))
	require.NoError(t, err)
	require.Equal(t, RelayRestricted{UID: 504, Family: "example-co", BoardDirect: true},
		cfg.PeerAuth.Relays["example-laptop"].Restricted["_example_hub"])

	entry := func(body string) string { return peerBase + "  restricted:\n    - account: _example_hub\n" + body }
	for _, tc := range []struct{ name, yaml, want string }{
		{"without family", entry("      board_direct: true\n"), "sets board_direct without family"},
		{"beside exclude, no family", entry("      exclude: [example-web]\n      board_direct: true\n"),
			"sets board_direct without family"},
		{"beside only", entry("      only: [example-app]\n      board_direct: true\n"), "sets board_direct without family"},
		{"as a string", entry("      family: example-co\n      board_direct: \"true\"\n"), "board_direct is true or false"},
		{"as a list", entry("      family: example-co\n      board_direct: [true]\n"), "board_direct is true or false"},
		{"twice", entry("      family: example-co\n      board_direct: true\n      board_direct: false\n"),
			"sets board_direct twice"},
		{"mistyped", entry("      family: example-co\n      board-direct: true\n"), `unknown key "board-direct"`},
		{"a relay's without family", relay("        _example_hub:\n          uid: 504\n          board_direct: true\n"),
			"sets board_direct without family"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.yaml)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}

	// board_direct: false needs no family, and changes nothing.
	cfg, err = loadYAML(t, entry("      board_direct: false\n"))
	require.NoError(t, err)
	require.False(t, cfg.PeerAuth.Restricted[0].Shaped(), "{account, board_direct: false} is the plain form")

	// A block built in code is held to the same rule.
	p := PeerAuth{Enabled: true, Owner: "_example_owner",
		Restricted: []RestrictedAccount{{Account: "_a", BoardDirect: true}}}
	require.ErrorContains(t, validatePeerRestricted(p), "sets board_direct without family")
	p.Restricted[0].Family = "f"
	require.NoError(t, validatePeerRestricted(p))
}
