//go:build darwin || linux

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/mcp/mcpversion"
	"github.com/arctop/seamless/internal/store"
)

const crKey = "console-reads-key-0123456789"

// crServe runs serve, as the binary does, on a data dir of its own, and
// returns its address and database once it answers. stop sends it the stop
// signal and waits for it to end; it is also run at cleanup.
func crServe(t *testing.T) (base, dbPath string, stop func()) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	port, release := frelayDualLoopbackPort(t)
	cfgPath := filepath.Join(root, "seamless.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf("addr: '127.0.0.1:%d'\ndata_dir: '%s'\nmcp:\n  api_key: '%s'\n"+
		"update:\n  check: false\ngardener:\n  enabled: false\n", port, filepath.Join(root, "data"), crKey)), 0o600))
	t.Setenv("SEAMLESS_CONFIG", cfgPath)

	done := make(chan error, 1)
	release() // serve binds both halves itself
	go func() { done <- runServe([]string{"--config", cfgPath}) }()
	base = fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if resp, err := client.Get(base + "/healthz"); err == nil {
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
	stop = sync.OnceFunc(func() {
		require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGTERM))
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(20 * time.Second):
			t.Error("serve did not stop")
		}
	})
	t.Cleanup(stop)
	return base, filepath.Join(root, "data", "seam.db"), stop
}

// With no project locked the console reads through a read-only handle of its
// own (store.OpenReads), and its writes go to the daemon's: what an owner
// posts lands, and the next page reads it.
func TestServe_AConsoleWithItsOwnReadHandleStillWrites(t *testing.T) {
	base, _, _ := crServe(t)
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ask := func(method, path string, form url.Values) (int, string) {
		req, err := http.NewRequest(method, base+path, strings.NewReader(form.Encode()))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+crKey)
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

	for _, level := range []string{"advanced", "basic"} {
		code, body := ask(http.MethodPost, "/console/settings/level", url.Values{"level": {level}})
		require.Less(t, code, http.StatusBadRequest, "%s: %s", level, body)
		require.Positive(t, code, body)
		code, page := ask(http.MethodGet, "/console/settings?format=json", nil)
		require.Equal(t, http.StatusOK, code, page)
		require.Contains(t, page, `"consoleLevel": "`+level+`"`, "the page after it reads what was written")
	}
}

// The calls serve counted as repeats and has not written yet are written as it
// stops, before its database closes.
func TestServe_WritesTheRepeatsItCountedAsItStops(t *testing.T) {
	base, dbPath, stop := crServe(t)
	ctx := context.Background()
	trans, err := transport.NewStreamableHTTP(base+"/api/mcp", transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer " + crKey}))
	require.NoError(t, err)
	cli := mcpclient.NewClient(trans)
	t.Cleanup(func() { _ = cli.Close() })
	require.NoError(t, cli.Start(ctx))
	var initReq mcpgo.InitializeRequest
	initReq.Params.ProtocolVersion = mcpversion.Client
	initReq.Params.ClientInfo = mcpgo.Implementation{Name: "repeats", Version: "0"}
	_, err = cli.Initialize(ctx, initReq)
	require.NoError(t, err)
	for range 4 {
		var call mcpgo.CallToolRequest
		call.Params.Name = "project_list"
		res, err := cli.CallTool(ctx, call)
		require.NoError(t, err)
		require.False(t, res.IsError, "%v", res.Content)
	}
	require.NoError(t, cli.Close())
	stop()

	db, err := store.OpenReads(dbPath)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	count := func(q string) (n int) {
		require.NoError(t, db.QueryRow(q).Scan(&n))
		return n
	}
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM events WHERE kind = 'tool.call'`))
	require.Equal(t, 3, count(`SELECT COALESCE(SUM(json_extract(payload, '$.repeats')), 0) FROM events WHERE kind = 'tool.repeated'`))
}
