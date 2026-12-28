//go:build darwin || linux

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The daemon hands the console why phones did not start: a config that asks
// for them on a server without TLS starts none, and Settings says so with
// doctor's own words. Without that the page would call them on.
func TestServe_SettingsSaysWhyPhonesDidNotStart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	port, release := frelayDualLoopbackPort(t)
	const key = "phones-row-serve-key-0123456789"
	cfgPath := filepath.Join(root, "seamless.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf("addr: '127.0.0.1:%d'\ndata_dir: '%s'\nmcp:\n  api_key: '%s'\n"+
		"update:\n  check: false\ngardener:\n  enabled: false\nfeatures:\n  phones: true\n", port, filepath.Join(root, "data"), key)), 0o600))
	t.Setenv("SEAMLESS_CONFIG", cfgPath)

	done := make(chan error, 1)
	release() // serve binds both halves itself
	go func() { done <- runServe([]string{"--config", cfgPath}) }()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(20 * time.Second)
	for {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		select {
		case err := <-done:
			t.Fatalf("serve stopped before it answered: %v", err)
		default:
		}
		require.True(t, time.Now().Before(deadline), "serve never answered /healthz")
		<-time.After(50 * time.Millisecond)
	}
	t.Cleanup(func() {
		require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGTERM))
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(20 * time.Second):
			t.Error("serve did not stop")
		}
	})

	req, err := http.NewRequest(http.MethodGet, base+"/console/settings?format=json", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var page struct {
		Phones struct{ State, Why string } `json:"phones"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&page))
	require.Equal(t, "stopped", page.Phones.State)
	require.Contains(t, page.Phones.Why, "tls.cert_file")
}
