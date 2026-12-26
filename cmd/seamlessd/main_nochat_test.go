package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The daemon builds no chat client: a provider key means embeddings and
// nothing else. No file of this command names the client's constructor or its
// type.
func TestNochat_ServeNamesNoChatClient(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		require.NoError(t, err)
		for _, word := range []string{"NewChatClient", "llm.Chat"} {
			require.NotContains(t, string(src), word, "%s names the chat client", name)
		}
	}
}

// Nothing the daemon links builds a chat client either. The constructor has
// its definition (internal/llm, which goes with the client's code) and one
// caller left: the benchmark's optional judge, a developer tool the daemon
// does not link.
func TestNochat_OnlyTheBenchmarkJudgeBuildsAChatClient(t *testing.T) {
	root := filepath.Join("..", "..")
	var callers []string
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(src), "NewChatClient(") {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				callers = append(callers, filepath.ToSlash(rel))
			}
			return nil
		})
		require.NoError(t, err)
	}
	require.ElementsMatch(t, []string{"internal/llm/chat.go", "internal/bench/judge.go"}, callers)

	// And this command does not import the benchmark.
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, parser.ImportsOnly)
		require.NoError(t, err)
		for _, imp := range file.Imports {
			require.NotEqual(t, `"github.com/arctop/seamless/internal/bench"`, imp.Path.Value, e.Name())
		}
	}
}
