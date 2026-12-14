package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// grantable on a family-shaped restricted entry (plan dispatcher-hub, DA-T3):
// compartments of the family, or standalone fenced projects, that one agent
// tab may ask the owner for. It needs family, names no project that
// compartments or open also name, and may overlap control; a relay's entries
// take it too. Generic names only.
func TestPeerAuth_GrantableShape(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+`  restricted:
    - account: _example_dispatch
      family: example-co
      control: [example-vault, example-ledger]
      grantable: [example-vault, example-ledger]
      tighten: true
    - account: _example_agent
      family: example-co
      compartments: [example-desk]
`)
	require.NoError(t, err)
	require.Equal(t, []RestrictedAccount{
		{Account: "_example_dispatch", Family: "example-co", Control: []string{"example-vault", "example-ledger"},
			Grantable: []string{"example-vault", "example-ledger"}, Tighten: true},
		{Account: "_example_agent", Family: "example-co", Compartments: []string{"example-desk"}},
	}, cfg.PeerAuth.Restricted, "an entry without grantable loads as before; grantable may overlap control")
	require.True(t, cfg.PeerAuth.Restricted[0].Shaped())
	require.Equal(t, []string{"example-desk", "example-ledger", "example-vault"}, cfg.PeerAuth.ReferencedProjects(),
		"grantable's slugs are the block's")

	relay := func(body string) string {
		return peerBase + "  relays:\n    example-laptop:\n      owner_uid: 501\n      restricted:\n" + body
	}
	cfg, err = loadYAML(t, relay(`        _example_dispatch:
          uid: 504
          family: example-co
          grantable: [example-vault]
`))
	require.NoError(t, err)
	require.Equal(t, RelayRestricted{UID: 504, Family: "example-co", Grantable: []string{"example-vault"}},
		cfg.PeerAuth.Relays["example-laptop"].Restricted["_example_dispatch"])

	entry := func(body string) string { return peerBase + "  restricted:\n    - account: _example_dispatch\n" + body }
	for _, tc := range []struct{ name, yaml, want string }{
		{"grantable without family", entry("      grantable: [example-vault]\n"), "sets grantable without family"},
		{"grantable beside exclude, no family", entry("      exclude: [example-web]\n      grantable: [example-vault]\n"),
			"sets grantable without family"},
		{"grantable with only", entry("      only: [example-app]\n      grantable: [example-vault]\n"),
			"sets grantable without family"},
		{"a slug under grantable and compartments",
			entry("      family: example-co\n      compartments: [example-vault]\n      grantable: [example-vault]\n"),
			`lists project "example-vault" under both grantable and compartments`},
		{"a slug under grantable and open",
			entry("      family: example-co\n      open: [example-tracker]\n      grantable: [example-tracker]\n"),
			`lists project "example-tracker" under both grantable and open`},
		{"an empty grantable", entry("      family: example-co\n      grantable: []\n"), "grantable is empty"},
		{"grantable as a scalar", entry("      family: example-co\n      grantable: example-vault\n"),
			"grantable is a list of project slugs"},
		{"a slug twice", entry("      family: example-co\n      grantable: [example-vault, example-vault]\n"),
			`grantable lists project "example-vault" twice`},
		{"the global scope", entry("      family: example-co\n      grantable: [global]\n"), "grantable names the global scope"},
		{"a padded slug", entry("      family: example-co\n      grantable: [\" example-vault\"]\n"), "without surrounding space"},
		{"grantable twice", entry("      family: example-co\n      grantable: [example-a]\n      grantable: [example-b]\n"),
			"sets grantable twice"},
		{"a mistyped grantable", entry("      family: example-co\n      grantables: [example-vault]\n"),
			`unknown key "grantables"`},
		{"a relay's grantable without family", relay("        _example_dispatch:\n          uid: 504\n          grantable: [example-vault]\n"),
			"sets grantable without family"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.yaml)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// A block built in code rather than loaded is held to the same grantable
// rules.
func TestPeerAuth_GrantableShapeValidation(t *testing.T) {
	base := PeerAuth{Enabled: true, Owner: "_example_owner"}
	for _, tc := range []struct {
		name  string
		entry RestrictedAccount
		want  string
	}{
		{"without family", RestrictedAccount{Account: "_a", Grantable: []string{"x"}}, "sets grantable without family"},
		{"overlapping compartments", RestrictedAccount{Account: "_a", Family: "f", Compartments: []string{"x"},
			Grantable: []string{"x"}}, "under both grantable and compartments"},
		{"overlapping open", RestrictedAccount{Account: "_a", Family: "f", Open: []string{"x"}, Grantable: []string{"x"}},
			"under both grantable and open"},
		{"global", RestrictedAccount{Account: "_a", Family: "f", Grantable: []string{""}}, "global scope"},
	} {
		p := base
		p.Restricted = []RestrictedAccount{tc.entry}
		err := validatePeerRestricted(p)
		require.Error(t, err, tc.name)
		require.Contains(t, err.Error(), tc.want, tc.name)
	}
	p := base
	p.Restricted = []RestrictedAccount{{Account: "_a", Family: "f", Compartments: []string{"x"}, Control: []string{"y"},
		Open: []string{"z"}, Grantable: []string{"y", "w"}, Tighten: true}}
	require.NoError(t, validatePeerRestricted(p), "grantable may overlap control")
}
