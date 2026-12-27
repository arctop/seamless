//go:build darwin || linux

package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// With no project locked the console reads through a read-only handle of its
// own (store.OpenReads), and its writes go to the daemon's: what an owner
// posts lands, and the next page reads it.
func TestServe_AConsoleWithItsOwnReadHandleStillWrites(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	port, release := frelayDualLoopbackPort(t)
	const key = "console-reads-key-0123456789"
	cfgPath := filepath.Join(root, "seamless.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf("addr: '127.0.0.1:%d'\ndata_dir: '%s'\nmcp:\n  api_key: '%s'\n"+
		"update:\n  check: false\ngardener:\n  enabled: false\n", port, filepath.Join(root, "data"), key)), 0o600))
	t.Setenv("SEAMLESS_CONFIG", cfgPath)

	done := make(chan error, 1)
	release() // serve binds both halves itself
	go func() { done <- runServe([]string{"--config", cfgPath}) }()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ask := func(method, path string, form url.Values) (int, string) {
		req, err := http.NewRequest(method, base+path, strings.NewReader(form.Encode()))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Accept", "application/json")
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if code, _ := ask(http.MethodGet, "/healthz", nil); code == http.StatusOK {
			break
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

	for _, level := range []string{"advanced", "basic"} {
		code, body := ask(http.MethodPost, "/console/settings/level", url.Values{"level": {level}})
		require.Less(t, code, http.StatusBadRequest, "%s: %s", level, body)
		require.Positive(t, code, body)
		code, page := ask(http.MethodGet, "/console/settings?format=json", nil)
		require.Equal(t, http.StatusOK, code, page)
		require.Contains(t, page, `"consoleLevel": "`+level+`"`, "the page after it reads what was written")
	}
}
