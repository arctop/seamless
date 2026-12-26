package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Seamless runs no chat model: a provider key means embeddings and nothing
// else. One chat client is left in the repository, the benchmark's optional
// judge (internal/bench, `seambench report --judge`), a developer tool. This
// test keeps it out of what an owner installs: seamlessd and seam do not link
// it, on any platform, and no package they link names a chat endpoint.
func TestNochat_TheBinariesHoldNoChatClient(t *testing.T) {
	endpoints := []string{"/chat/completions", "/v1/responses", "/api/chat", "/api/generate", "/v1/messages", "api.anthropic.com"}
	for pkg, dir := range nochatPackages(t) {
		require.False(t, strings.HasSuffix(pkg, "internal/bench") || strings.HasSuffix(pkg, "cmd/seambench"),
			"seamlessd or seam links %s, which holds the judge's chat client", pkg)
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files, pkg)
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			src, err := os.ReadFile(name)
			require.NoError(t, err)
			for _, endpoint := range endpoints {
				require.NotContains(t, string(src), endpoint, "%s names a chat endpoint", name)
			}
		}
	}

	// The words are the ones a chat client is written with: the judge's holds them.
	judge, err := os.ReadFile(filepath.Join("..", "..", "internal", "bench", "judge_client.go"))
	require.NoError(t, err)
	for _, endpoint := range []string{"/chat/completions", "/api/chat", "/v1/messages", "api.anthropic.com"} {
		require.Contains(t, string(judge), endpoint)
	}
}

// nochatPackages lists this module's packages that seamlessd and seam link on
// any platform they are built for, each with its folder.
func nochatPackages(t *testing.T) map[string]string {
	t.Helper()
	dirs := map[string]string{}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		list := exec.Command("go", "list", "-deps", "-f", `{{with .Module}}{{if .Main}}{{$.ImportPath}}|{{$.Dir}}{{end}}{{end}}`,
			"./cmd/seamlessd", "./cmd/seam")
		list.Dir = filepath.Join("..", "..")
		list.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
		out, err := list.Output()
		require.NoError(t, err, "go list for %s", goos)
		for line := range strings.Lines(string(out)) {
			if pkg, dir, ok := strings.Cut(strings.TrimSpace(line), "|"); ok {
				dirs[pkg] = dir
			}
		}
	}
	const module = "github.com/arctop/seamless/"
	for _, want := range []string{"cmd/seamlessd", "cmd/seam", "internal/llm", "internal/gardener"} {
		require.Contains(t, dirs, module+want, "the list is not the one this test means to read")
	}
	return dirs
}
