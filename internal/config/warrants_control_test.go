package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// An executor's control list (FF5b) takes project slugs, each once, written
// as they are: never the global scope, a family label or a path.
func TestWarrants_ExecutorControlValidation(t *testing.T) {
	ok := wcBase()
	ok.Warrants.Executors[0].Control = []string{"example-app", "example-ledger"}
	require.NoError(t, ok.validateWarrants())

	for _, tc := range []struct {
		name    string
		control []string
		want    string
	}{
		{"global", []string{"global"}, "names the global scope"},
		{"_global", []string{"_global"}, "names the global scope"},
		{"empty slug", []string{""}, "names the global scope"},
		{"family label", []string{"family:example-family"}, "is not a project slug"},
		{"path", []string{"example/app"}, "is not a project slug"},
		{"surrounding space", []string{" example-app"}, "without surrounding space"},
		{"twice", []string{"example-app", "example-app"}, "lists project \"example-app\" twice"},
	} {
		c := wcBase()
		c.Warrants.Executors[0].Control = tc.control
		err := c.validateWarrants()
		require.Error(t, err, tc.name)
		require.Contains(t, err.Error(), "warrants.executors \"example-code-host\" control", tc.name)
		require.Contains(t, err.Error(), tc.want, tc.name)
	}
}

// control loads under an executor entry, and only there: a requester entry
// has no such key, so a config that gives one control does not load. A
// restricted entry's own control (peer_auth.restricted) stays its own key,
// which needs a family, and grants an executor nothing.
func TestWarrants_ControlIsAnExecutorKeyOnly(t *testing.T) {
	cfg, err := loadYAML(t, `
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
      control: [example-app, example-ledger]
`)
	require.NoError(t, err)
	e, ok := cfg.Warrants.ExecutorNamed("example-code-host")
	require.True(t, ok)
	require.Equal(t, []string{"example-app", "example-ledger"}, e.Control)

	_, err = loadYAML(t, `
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
      control: [example-app]
  executors:
    - account: _example_executor
      name: example-code-host
      catalogs: [example-code-host]
`)
	require.Error(t, err, "a requester has no control list")
	require.Contains(t, err.Error(), "control")

	// A restricted entry's control is FF3's family-shaped key: without a
	// family it does not load, and it is never an executor's list.
	_, err = loadYAML(t, `
peer_auth:
  enabled: true
  owner: _example_owner
  socket:
    path: /tmp/example.sock
  restricted:
    - account: _example_dispatcher
      control: [example-app]
`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "control without family")
}
