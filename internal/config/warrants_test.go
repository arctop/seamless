package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// wcBase is a valid warrants deployment under peer_auth: a dispatcher
// account and the owner's agents request from one executor's catalog.
func wcBase() Config {
	c := Defaults()
	c.PeerAuth = PeerAuth{Enabled: true, Owner: "_example_owner", Restricted: BareRestricted("_example_dispatcher")}
	c.Warrants.Requesters = []WarrantRequester{
		{Account: "_example_dispatcher", Catalogs: []string{"example-code-host"}},
		{Account: WarrantOwnerRequester, Catalogs: []string{"example-code-host"}, Actions: []string{"example-code-host/create_change"}},
	}
	c.Warrants.Executors = []WarrantExecutor{{Account: "_example_executor", Name: "example-code-host",
		Catalogs: []string{"example-code-host"}, ClearedFor: []string{"example-app", "family:example-family"}}}
	c.Warrants.Tiers = map[string]string{"example-code-host/create_change": WarrantTierAutomatic}
	return c
}

func TestWarrants_ValidDeploymentLoads(t *testing.T) {
	require.NoError(t, wcBase().validateWarrants())
	// The defaults alone, with nothing configured, need no peer_auth.
	require.NoError(t, Defaults().validateWarrants())
	require.False(t, Defaults().Warrants.Configured())
	require.Equal(t, WarrantTierSigned, wcBase().Warrants.Tier("example-code-host", "merge_change"))
	require.Equal(t, WarrantTierAutomatic, wcBase().Warrants.Tier("example-code-host", "create_change"))

	slow := wcBase()
	slow.Warrants.SlowPrechecks = map[string]Duration{"example-code-host/release": Duration(time.Minute)}
	require.NoError(t, slow.validateWarrants())
	require.Equal(t, time.Minute, slow.Warrants.SlowPrecheck("example-code-host", "release"))
	require.Zero(t, slow.Warrants.SlowPrecheck("example-code-host", "merge_change"))
	require.True(t, Warrants{SlowPrechecks: slow.Warrants.SlowPrechecks}.Configured(), "alone, it is still judged at load")
}

// Every rule validateWarrants holds, each refused in its own words.
func TestWarrants_ConfigRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"peer_auth off", func(c *Config) { c.PeerAuth.Enabled = false }, "peer_auth is disabled"},
		{"executor is a requester", func(c *Config) {
			c.PeerAuth.Restricted = BareRestricted("_example_dispatcher", "_example_executor")
			c.Warrants.Requesters = append(c.Warrants.Requesters, WarrantRequester{Account: "_example_executor", Catalogs: []string{"example-code-host"}})
		}, "restricted account"},
		{"executor is the owner", func(c *Config) { c.Warrants.Executors[0].Account = "_example_owner" }, "the owner's"},
		{"executor named owner", func(c *Config) { c.Warrants.Executors[0].Account = WarrantOwnerRequester }, "the owner's"},
		{"executor is restricted", func(c *Config) { c.Warrants.Executors[0].Account = "_example_dispatcher" }, "restricted account"},
		{"relayed executor", func(c *Config) { c.Warrants.Executors[0].Account = "_example_executor@example-relay" }, "relayed executors"},
		{"bad executor name", func(c *Config) { c.Warrants.Executors[0].Name = "Code Host" }, "not an executor's name"},
		{"no catalogs", func(c *Config) { c.Warrants.Executors[0].Catalogs = nil }, "lists no catalogs"},
		{"shared catalog", func(c *Config) {
			c.Warrants.Executors = append(c.Warrants.Executors, WarrantExecutor{Account: "_example_other", Name: "example-other",
				Catalogs: []string{"example-code-host"}})
		}, "belongs to one executor"},
		{"duplicate executor name", func(c *Config) {
			c.Warrants.Executors = append(c.Warrants.Executors, WarrantExecutor{Account: "_example_other", Name: "example-code-host",
				Catalogs: []string{"example-chat"}})
		}, "names \"example-code-host\" twice"},
		{"bad cleared_for", func(c *Config) { c.Warrants.Executors[0].ClearedFor = []string{"global"} }, "cleared_for"},
		{"unknown requester", func(c *Config) { c.Warrants.Requesters[0].Account = "_example_stranger" }, "neither owner"},
		{"unmapped relay requester", func(c *Config) { c.Warrants.Requesters[0].Account = "_example_dispatcher@example-relay" }, "not in peer_auth.relays"},
		{"requester twice", func(c *Config) { c.Warrants.Requesters = append(c.Warrants.Requesters, c.Warrants.Requesters[0]) }, "twice"},
		{"requester catalog no executor's", func(c *Config) { c.Warrants.Requesters[0].Catalogs = []string{"example-chat"} }, "no executor's"},
		{"requester action outside its catalogs", func(c *Config) { c.Warrants.Requesters[1].Actions = []string{"example-chat/post"} }, "does not list"},
		{"tier value", func(c *Config) { c.Warrants.Tiers["example-code-host/create_change"] = "always" }, "valid values"},
		{"tier key", func(c *Config) { c.Warrants.Tiers = map[string]string{"create_change": WarrantTierSigned} }, "want catalog/action"},
		{"tier catalog no executor's", func(c *Config) { c.Warrants.Tiers = map[string]string{"example-chat/post": WarrantTierSigned} }, "no executor's"},
		{"slow precheck key", func(c *Config) { c.Warrants.SlowPrechecks = map[string]Duration{"release": Duration(time.Minute)} }, "want catalog/action"},
		{"slow precheck catalog no executor's", func(c *Config) {
			c.Warrants.SlowPrechecks = map[string]Duration{"example-chat/post": Duration(time.Minute)}
		}, "no executor's"},
		{"slow precheck too short", func(c *Config) {
			c.Warrants.SlowPrechecks = map[string]Duration{"example-code-host/release": Duration(MinWarrantSlowPrecheck - time.Second)}
		}, "from 10s to 10m0s"},
		{"slow precheck too long", func(c *Config) {
			c.Warrants.SlowPrechecks = map[string]Duration{"example-code-host/release": Duration(MaxWarrantSlowPrecheck + time.Second)}
		}, "from 10s to 10m0s"},
		{"slow precheck part of a second", func(c *Config) {
			c.Warrants.SlowPrechecks = map[string]Duration{"example-code-host/release": Duration(time.Minute + time.Millisecond)}
		}, "whole number of seconds"},
		{"max_batch", func(c *Config) { c.Warrants.MaxBatch = MaxWarrantBatch + 1 }, "max_batch"},
		{"pending", func(c *Config) { c.Warrants.PendingPerRequester = 0 }, "pending_per_requester"},
		{"rate", func(c *Config) { c.Warrants.RequestsPerHour = 0 }, "requests_per_hour"},
		{"ttl too long", func(c *Config) { c.Warrants.DefaultTTL = Duration(8 * 24 * time.Hour) }, "default_ttl"},
		{"ttl fractional", func(c *Config) { c.Warrants.DefaultTTL = Duration(90*time.Second + time.Millisecond) }, "default_ttl"},
		{"lead", func(c *Config) { c.Warrants.ExpiringLead = Duration(-time.Second) }, "expiring_lead"},
	} {
		c := wcBase()
		c.Warrants.Tiers = map[string]string{"example-code-host/create_change": WarrantTierAutomatic}
		tc.mutate(&c)
		err := c.validateWarrants()
		require.Error(t, err, tc.name)
		require.Contains(t, err.Error(), tc.want, tc.name)
	}
}

// The block loads from YAML under peer_auth, and is refused at load
// without it.
func TestWarrants_LoadFromYAML(t *testing.T) {
	body := `
peer_auth:
  enabled: true
  owner: _example_owner
  socket:
    path: /tmp/example.sock
  restricted: [_example_dispatcher]
warrants:
  requesters:
    - account: _example_dispatcher
      catalogs: [example-code-host]
  executors:
    - account: _example_executor
      name: example-code-host
      catalogs: [example-code-host]
      cleared_for: [example-app]
  tiers:
    example-code-host/create_change: automatic
  default_ttl: 2h
`
	cfg, err := loadYAML(t, body)
	require.NoError(t, err)
	require.Equal(t, Duration(2*time.Hour), cfg.Warrants.DefaultTTL)
	require.Equal(t, DefaultWarrantMaxBatch, cfg.Warrants.MaxBatch, "unset limits keep their defaults")
	e, ok := cfg.Warrants.ExecutorFor("example-code-host")
	require.True(t, ok)
	require.Equal(t, "example-code-host", e.Name)

	_, err = loadYAML(t, `
warrants:
  requesters:
    - account: owner
      catalogs: [example-code-host]
`)
	require.Error(t, err)
}
