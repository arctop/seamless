package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A family-shaped restricted entry (plan family-fences-board-warrants, FF3;
// FF1 section 4.2): family, with compartments, control, open, exclude and
// tighten. compartments, control, open and tighten need family; only never
// combines with family; no slug is in both compartments and control; every
// list is non-empty, names no slug twice and never the global scope. A
// relay's entries take the same shapes.
func TestPeerAuth_FamilyShapes(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+`  restricted:
    - account: _example_agent
      family: example-co
      compartments: [example-vault]
      exclude: [example-web]
      open: [example-tracker]
    - account: _example_dispatch
      family: example-co
      control: [example-vault-two, example-ledger]
      tighten: true
    - account: _example_member
      family: example-co
`)
	require.NoError(t, err)
	require.Equal(t, []RestrictedAccount{
		{Account: "_example_agent", Family: "example-co", Compartments: []string{"example-vault"},
			Exclude: []string{"example-web"}, Open: []string{"example-tracker"}},
		{Account: "_example_dispatch", Family: "example-co", Control: []string{"example-vault-two", "example-ledger"}, Tighten: true},
		{Account: "_example_member", Family: "example-co"},
	}, cfg.PeerAuth.Restricted)
	for _, e := range cfg.PeerAuth.Restricted {
		require.True(t, e.Shaped(), "%s: a family is a shape", e.Account)
	}
	require.Equal(t, []string{"example-ledger", "example-tracker", "example-vault", "example-vault-two", "example-web"},
		cfg.PeerAuth.ReferencedProjects(), "the lists' slugs are the block's; a family's name is not a project's")

	relay := func(body string) string {
		return peerBase + "  relays:\n    example-laptop:\n      owner_uid: 501\n      restricted:\n" + body
	}
	cfg, err = loadYAML(t, relay(`        _example_dispatch:
          uid: 504
          family: example-co
          control: [example-ledger]
          tighten: true
`))
	require.NoError(t, err)
	require.Equal(t, RelayRestricted{UID: 504, Family: "example-co", Control: []string{"example-ledger"}, Tighten: true},
		cfg.PeerAuth.Relays["example-laptop"].Restricted["_example_dispatch"])

	entry := func(body string) string { return peerBase + "  restricted:\n    - account: _example_agent\n" + body }
	for _, tc := range []struct{ name, yaml, want string }{
		{"compartments without family", entry("      compartments: [example-vault]\n"), "sets compartments without family"},
		{"control without family", entry("      control: [example-vault]\n"), "sets control without family"},
		{"open without family", entry("      open: [example-tracker]\n"), "sets open without family"},
		{"tighten without family", entry("      tighten: true\n"), "sets tighten without family"},
		{"compartments beside exclude, no family", entry("      exclude: [example-web]\n      compartments: [example-vault]\n"),
			"sets compartments without family"},
		{"only with family", entry("      family: example-co\n      only: [example-app]\n"), "sets both family and only"},
		{"a slug under compartments and control",
			entry("      family: example-co\n      compartments: [example-vault]\n      control: [example-ledger, example-vault]\n"),
			`lists project "example-vault" under both compartments and control`},
		{"an empty compartments", entry("      family: example-co\n      compartments: []\n"), "compartments is empty"},
		{"an empty control", entry("      family: example-co\n      control: []\n"), "control is empty"},
		{"an empty open", entry("      family: example-co\n      open: []\n"), "open is empty"},
		{"a slug twice", entry("      family: example-co\n      control: [example-ledger, example-ledger]\n"),
			`control lists project "example-ledger" twice`},
		{"the global scope under open", entry("      family: example-co\n      open: [global]\n"), "open names the global scope"},
		{"the global scope under compartments", entry("      family: example-co\n      compartments: [_global]\n"),
			"compartments names the global scope"},
		{"an invalid slug", entry("      family: example-co\n      control: [\"a/b\"]\n"), "invalid project"},
		{"a padded slug", entry("      family: example-co\n      open: [\" example-tracker\"]\n"), "without surrounding space"},
		{"an empty family", entry("      family: \"\"\n"), "family is empty"},
		{"a null family", entry("      family:\n"), "must not be null"},
		{"a family list", entry("      family: [example-co]\n"), "family is a fenced family's name"},
		{"a family that is no name", entry("      family: \"a/b\"\n"), "is not a family's name"},
		{"a padded family", entry("      family: \" example-co\"\n"), "without surrounding space"},
		{"family twice", entry("      family: example-co\n      family: example-lab\n"), "sets family twice"},
		{"tighten as a string", entry("      family: example-co\n      tighten: \"true\"\n"), "tighten is true or false"},
		{"tighten as a list", entry("      family: example-co\n      tighten: [true]\n"), "tighten is true or false"},
		{"a mistyped compartments", entry("      family: example-co\n      compartment: [example-vault]\n"),
			`unknown key "compartment"`},
		{"a relay's control without family", relay("        _example_dispatch:\n          uid: 504\n          control: [example-ledger]\n"),
			"sets control without family"},
		{"a relay's only with family", relay("        _example_dispatch:\n          uid: 504\n          family: example-co\n          only: [example-app]\n"),
			"sets both family and only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.yaml)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}

	// tighten: false needs no family, and changes nothing.
	cfg, err = loadYAML(t, entry("      tighten: false\n"))
	require.NoError(t, err)
	require.False(t, cfg.PeerAuth.Restricted[0].Shaped(), "{account, tighten: false} is the plain form")
}

// A block built in code rather than loaded is held to the same family rules.
func TestPeerAuth_FamilyShapeValidation(t *testing.T) {
	base := PeerAuth{Enabled: true, Owner: "_example_owner"}
	for _, tc := range []struct {
		name  string
		entry RestrictedAccount
		want  string
	}{
		{"compartments without family", RestrictedAccount{Account: "_a", Compartments: []string{"x"}}, "without family"},
		{"only with family", RestrictedAccount{Account: "_a", Family: "f", Only: []string{"x"}}, "both family and only"},
		{"both lists", RestrictedAccount{Account: "_a", Family: "f", Compartments: []string{"x"}, Control: []string{"x"}},
			"under both compartments and control"},
		{"a bad family", RestrictedAccount{Account: "_a", Family: "a:b"}, "is not a family's name"},
		{"global", RestrictedAccount{Account: "_a", Family: "f", Open: []string{""}}, "global scope"},
	} {
		p := base
		p.Restricted = []RestrictedAccount{tc.entry}
		err := validatePeerRestricted(p)
		require.Error(t, err, tc.name)
		require.Contains(t, err.Error(), tc.want, tc.name)
	}
	p := base
	p.Restricted = []RestrictedAccount{{Account: "_a", Family: "f", Compartments: []string{"x"}, Control: []string{"y"},
		Open: []string{"z"}, Exclude: []string{"w"}, Tighten: true}}
	require.NoError(t, validatePeerRestricted(p))
}
