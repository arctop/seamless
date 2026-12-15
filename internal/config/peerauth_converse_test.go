package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// converse on a family-shaped restricted entry: projects one agent tab may
// ask the owner for a board conversation with, and nothing else. It needs
// family and names no project any other list of the entry names -- control
// and grantable included, so converse never loosens or tightens either -- and
// a relay's entries take it too. Generic names only.
func TestPeerAuth_ConverseShape(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+`  restricted:
    - account: _example_dispatch
      family: example-co
      control: [example-ledger]
      converse: [example-safe, example-legal]
`)
	require.NoError(t, err)
	require.Equal(t, []RestrictedAccount{
		{Account: "_example_dispatch", Family: "example-co", Control: []string{"example-ledger"},
			Converse: []string{"example-safe", "example-legal"}},
	}, cfg.PeerAuth.Restricted)
	require.True(t, cfg.PeerAuth.Restricted[0].Shaped())
	require.Equal(t, []string{"example-ledger", "example-legal", "example-safe"}, cfg.PeerAuth.ReferencedProjects(),
		"converse's slugs are the block's")

	relay := func(body string) string {
		return peerBase + "  relays:\n    example-laptop:\n      owner_uid: 501\n      restricted:\n" + body
	}
	cfg, err = loadYAML(t, relay(`        _example_dispatch:
          uid: 504
          family: example-co
          converse: [example-safe]
`))
	require.NoError(t, err)
	require.Equal(t, RelayRestricted{UID: 504, Family: "example-co", Converse: []string{"example-safe"}},
		cfg.PeerAuth.Relays["example-laptop"].Restricted["_example_dispatch"])

	entry := func(body string) string { return peerBase + "  restricted:\n    - account: _example_dispatch\n" + body }
	for _, tc := range []struct{ name, yaml, want string }{
		{"converse without family", entry("      converse: [example-safe]\n"), "sets converse without family"},
		{"converse with only", entry("      only: [example-app]\n      converse: [example-safe]\n"),
			"sets converse without family"},
		{"a slug under converse and control",
			entry("      family: example-co\n      control: [example-safe]\n      converse: [example-safe]\n"),
			`lists project "example-safe" under both converse and control`},
		{"a slug under converse and grantable",
			entry("      family: example-co\n      grantable: [example-safe]\n      converse: [example-safe]\n"),
			`lists project "example-safe" under both converse and grantable`},
		{"a slug under converse and compartments",
			entry("      family: example-co\n      compartments: [example-safe]\n      converse: [example-safe]\n"),
			`lists project "example-safe" under both converse and compartments`},
		{"a slug under converse and open",
			entry("      family: example-co\n      open: [example-safe]\n      converse: [example-safe]\n"),
			`lists project "example-safe" under both converse and open`},
		{"a slug under converse and open_read",
			entry("      family: example-co\n      open_read: [example-safe]\n      converse: [example-safe]\n"),
			`lists project "example-safe" under both converse and open_read`},
		{"a slug under converse and exclude",
			entry("      family: example-co\n      exclude: [example-safe]\n      converse: [example-safe]\n"),
			`lists project "example-safe" under both converse and exclude`},
		{"an empty converse", entry("      family: example-co\n      converse: []\n"), "converse is empty"},
		{"converse as a scalar", entry("      family: example-co\n      converse: example-safe\n"),
			"converse is a list of project slugs"},
		{"a slug twice", entry("      family: example-co\n      converse: [example-safe, example-safe]\n"),
			`converse lists project "example-safe" twice`},
		{"the global scope", entry("      family: example-co\n      converse: [global]\n"), "converse names the global scope"},
		{"a mistyped converse", entry("      family: example-co\n      conversation: [example-safe]\n"),
			`unknown key "conversation"`},
		{"a relay's converse without family", relay("        _example_dispatch:\n          uid: 504\n          converse: [example-safe]\n"),
			"sets converse without family"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.yaml)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// A block built in code rather than loaded is held to the same converse
// rules.
func TestPeerAuth_ConverseShapeValidation(t *testing.T) {
	base := PeerAuth{Enabled: true, Owner: "_example_owner"}
	for _, tc := range []struct {
		name  string
		entry RestrictedAccount
		want  string
	}{
		{"without family", RestrictedAccount{Account: "_a", Converse: []string{"x"}}, "sets converse without family"},
		{"overlapping control", RestrictedAccount{Account: "_a", Family: "f", Control: []string{"x"},
			Converse: []string{"x"}}, "under both converse and control"},
		{"overlapping grantable", RestrictedAccount{Account: "_a", Family: "f", Grantable: []string{"x"},
			Converse: []string{"x"}}, "under both converse and grantable"},
		{"global", RestrictedAccount{Account: "_a", Family: "f", Converse: []string{""}}, "global scope"},
	} {
		p := base
		p.Restricted = []RestrictedAccount{tc.entry}
		err := validatePeerRestricted(p)
		require.Error(t, err, tc.name)
		require.Contains(t, err.Error(), tc.want, tc.name)
	}
	p := base
	p.Restricted = []RestrictedAccount{{Account: "_a", Family: "f", Control: []string{"y"}, Grantable: []string{"y"},
		Converse: []string{"z", "w"}}}
	require.NoError(t, validatePeerRestricted(p))
}
