package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// open_read on a family-shaped restricted entry (plan dispatcher-hub, DA-T1):
// open projects the account reads and never writes. It needs family, never
// combines with only, and names no project that open, compartments or
// control also name; a relay's entries take it too. Generic names only.
func TestPeerAuth_OpenReadShape(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+`  restricted:
    - account: _example_dispatch
      family: example-co
      control: [example-ledger]
      open_read: [example-tracker, example-wiki]
      tighten: true
    - account: _example_agent
      family: example-co
      open: [example-board]
`)
	require.NoError(t, err)
	require.Equal(t, []RestrictedAccount{
		{Account: "_example_dispatch", Family: "example-co", Control: []string{"example-ledger"},
			OpenRead: []string{"example-tracker", "example-wiki"}, Tighten: true},
		{Account: "_example_agent", Family: "example-co", Open: []string{"example-board"}},
	}, cfg.PeerAuth.Restricted, "an entry without open_read loads as before")
	require.True(t, cfg.PeerAuth.Restricted[0].Shaped())
	require.Equal(t, []string{"example-board", "example-ledger", "example-tracker", "example-wiki"},
		cfg.PeerAuth.ReferencedProjects(), "open_read's slugs are the block's")

	relay := func(body string) string {
		return peerBase + "  relays:\n    example-laptop:\n      owner_uid: 501\n      restricted:\n" + body
	}
	cfg, err = loadYAML(t, relay(`        _example_dispatch:
          uid: 504
          family: example-co
          open_read: [example-tracker]
`))
	require.NoError(t, err)
	require.Equal(t, RelayRestricted{UID: 504, Family: "example-co", OpenRead: []string{"example-tracker"}},
		cfg.PeerAuth.Relays["example-laptop"].Restricted["_example_dispatch"])

	entry := func(body string) string { return peerBase + "  restricted:\n    - account: _example_dispatch\n" + body }
	for _, tc := range []struct{ name, yaml, want string }{
		{"open_read without family", entry("      open_read: [example-tracker]\n"), "sets open_read without family"},
		{"open_read beside exclude, no family", entry("      exclude: [example-web]\n      open_read: [example-tracker]\n"),
			"sets open_read without family"},
		{"open_read with only", entry("      only: [example-app]\n      open_read: [example-tracker]\n"),
			"sets both only and open_read"},
		{"open_read with family and only", entry("      family: example-co\n      only: [example-app]\n      open_read: [example-tracker]\n"),
			"sets both only and open_read"},
		{"a slug under open_read and open",
			entry("      family: example-co\n      open: [example-tracker]\n      open_read: [example-tracker]\n"),
			`lists project "example-tracker" under both open_read and open`},
		{"a slug under open_read and compartments",
			entry("      family: example-co\n      compartments: [example-vault]\n      open_read: [example-vault]\n"),
			`lists project "example-vault" under both open_read and compartments`},
		{"a slug under open_read and control",
			entry("      family: example-co\n      control: [example-ledger]\n      open_read: [example-ledger]\n"),
			`lists project "example-ledger" under both open_read and control`},
		{"a slug under open_read and grantable",
			entry("      family: example-co\n      grantable: [example-tracker]\n      open_read: [example-tracker]\n"),
			`lists project "example-tracker" under both open_read and grantable`},
		{"an empty open_read", entry("      family: example-co\n      open_read: []\n"), "open_read is empty"},
		{"open_read as a scalar", entry("      family: example-co\n      open_read: example-tracker\n"),
			"open_read is a list of project slugs"},
		{"a slug twice", entry("      family: example-co\n      open_read: [example-tracker, example-tracker]\n"),
			`open_read lists project "example-tracker" twice`},
		{"the global scope", entry("      family: example-co\n      open_read: [global]\n"), "open_read names the global scope"},
		{"a padded slug", entry("      family: example-co\n      open_read: [\" example-tracker\"]\n"), "without surrounding space"},
		{"open_read twice", entry("      family: example-co\n      open_read: [example-a]\n      open_read: [example-b]\n"),
			"sets open_read twice"},
		{"a mistyped open_read", entry("      family: example-co\n      open-read: [example-tracker]\n"),
			`unknown key "open-read"`},
		{"a relay's open_read without family", relay("        _example_dispatch:\n          uid: 504\n          open_read: [example-tracker]\n"),
			"sets open_read without family"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.yaml)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// A block built in code rather than loaded is held to the same open_read
// rules.
func TestPeerAuth_OpenReadShapeValidation(t *testing.T) {
	base := PeerAuth{Enabled: true, Owner: "_example_owner"}
	for _, tc := range []struct {
		name  string
		entry RestrictedAccount
		want  string
	}{
		{"without family", RestrictedAccount{Account: "_a", OpenRead: []string{"x"}}, "sets open_read without family"},
		{"with only", RestrictedAccount{Account: "_a", Only: []string{"y"}, OpenRead: []string{"x"}}, "both only and open_read"},
		{"overlapping open", RestrictedAccount{Account: "_a", Family: "f", Open: []string{"x"}, OpenRead: []string{"x"}},
			"under both open_read and open"},
		{"global", RestrictedAccount{Account: "_a", Family: "f", OpenRead: []string{""}}, "global scope"},
	} {
		p := base
		p.Restricted = []RestrictedAccount{tc.entry}
		err := validatePeerRestricted(p)
		require.Error(t, err, tc.name)
		require.Contains(t, err.Error(), tc.want, tc.name)
	}
	p := base
	p.Restricted = []RestrictedAccount{{Account: "_a", Family: "f", Compartments: []string{"x"}, Control: []string{"y"},
		Open: []string{"z"}, OpenRead: []string{"v"}, Exclude: []string{"v"}, Tighten: true}}
	require.NoError(t, validatePeerRestricted(p), "an excluded open_read slug is allowed: exclude wins")
}
