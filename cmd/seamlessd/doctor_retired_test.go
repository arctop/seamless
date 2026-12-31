package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/relay"
)

// doctor names the retired feature keys a config still carries -- in the file
// and in the environment -- as info, and says nothing when none is set.
func TestRetiredKeysCheck(t *testing.T) {
	noEnv := func(string) (string, bool) { return "", false }

	_, ok := retiredKeysCheck(config.Defaults(), noEnv)
	require.False(t, ok, "nothing retired named: no row")

	path := filepath.Join(t.TempDir(), "seamless.yaml")
	require.NoError(t, os.WriteFile(path, []byte("features:\n  momentum: true\n  gamification: false\n"), 0o600))
	cfg, err := config.LoadFrom(path)
	require.NoError(t, err)
	row, ok := retiredKeysCheck(cfg, noEnv)
	require.True(t, ok)
	require.Equal(t, statusInfo, row.status)
	require.Equal(t, "retired keys", row.name)
	require.Equal(t, "features.momentum and features.gamification in "+path+
		": momentum and gamification are always on, so these switch nothing -- remove them, and any heading this leaves "+
		"with nothing under it: the config does not load with an empty one", row.detail)

	env := func(name string) (string, bool) { return "1", name == "SEAMLESS_FEATURES_GAMIFICATION" }
	row, ok = retiredKeysCheck(config.Defaults(), env)
	require.True(t, ok)
	require.Equal(t, "SEAMLESS_FEATURES_GAMIFICATION in the environment"+
		": momentum and gamification are always on, so these switch nothing -- remove them", row.detail)
}

// doctor names each retired chat key a configuration sets, in the file and in
// the environment, once each, as info; an empty value counts, and a file that
// sets none has no row.
func TestRetiredChatKeysCheck(t *testing.T) {
	noEnv := func(string) (string, bool) { return "", false }
	const tail = ": Seamless runs no chat model, so nothing reads these -- remove them"
	const heading = ", and any heading this leaves with nothing under it: the config does not load with an empty one"

	_, ok := retiredChatKeysCheck(config.Defaults(), noEnv)
	require.False(t, ok, "the defaults name none")

	for _, k := range config.RetiredChatKeys {
		t.Setenv(k.Env, "x")
		require.NoError(t, os.Unsetenv(k.Env))
	}
	path := filepath.Join(t.TempDir(), "seamless.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`
llm:
  openai: {chat_model: gpt-old, api_key: sk-test}
  ollama: {chat_model: llama-old}
  anthropic: {api_key: "", base_url: "https://api.anthropic.com", chat_model: claude-old}
gardener: {digest_days: 0, trigger_mishaps: 3, trigger_mishap_days: soon}
`), 0o600))
	cfg, err := config.LoadFrom(path)
	require.NoError(t, err)
	row, ok := retiredChatKeysCheck(cfg, noEnv)
	require.True(t, ok)
	require.Equal(t, statusInfo, row.status)
	require.Equal(t, "retired chat keys", row.name)
	require.Equal(t, "llm.openai.chat_model, llm.ollama.chat_model, llm.anthropic.api_key, "+
		"llm.anthropic.base_url, llm.anthropic.chat_model, gardener.digest_days, gardener.trigger_mishaps, "+
		"gardener.trigger_mishap_days in "+path+tail+heading, row.detail)
	require.NotContains(t, row.detail, "sk-test")

	var all []string
	for _, k := range config.RetiredChatKeys {
		all = append(all, k.Env)
	}
	row, ok = retiredChatKeysCheck(config.Defaults(), func(name string) (string, bool) { return "", slices.Contains(all, name) })
	require.True(t, ok)
	require.Equal(t, strings.Join(all, ", ")+" in the environment"+tail, row.detail, "the environment has no heading to leave behind")

	// Both at once: one row, the file's first.
	row, ok = retiredChatKeysCheck(cfg, func(name string) (string, bool) { return "1", name == "SEAMLESS_GARDENER_DIGEST_DAYS" })
	require.True(t, ok)
	require.Contains(t, row.detail, " in "+path+"; SEAMLESS_GARDENER_DIGEST_DAYS in the environment"+tail+heading)
}

// doctor's own report carries the row, once, on a server and on a client
// computer, and it fails nothing there. The home and the PATH hold nothing and
// nothing listens on port 1, so the run reaches no client and no daemon.
func TestDoctor_NamesTheRetiredChatKeys(t *testing.T) {
	for role, body := range map[string]string{
		"server": "addr: 127.0.0.1:1\n",
		"client": "role: client\nserver_url: http://127.0.0.1:1\nmcp:\n  api_key: k\n",
	} {
		t.Run(role, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "seamless.yaml")
			body += "data_dir: " + filepath.ToSlash(filepath.Join(dir, "data")) + "\ngardener:\n  digest_days: 0\n"
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			aaClearEnv(t)
			t.Setenv("HOME", dir)
			t.Setenv("USERPROFILE", dir)
			t.Setenv("PATH", t.TempDir())
			for _, key := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
				t.Setenv(key, "")
				require.NoError(t, os.Unsetenv(key))
			}
			t.Setenv("SEAMLESS_CONFIG", path)
			t.Setenv("SEAMLESS_ANTHROPIC_API_KEY", "sk-ant")

			m := hostDoctorMachine()
			m.relay.layout = relay.Layout{DataDir: filepath.Join(dir, "relay")}
			m.setupState = nil
			out := captureStdout(t, func() error {
				_ = doctorOn(nil, m) // no daemon and no agent client: other rows may fail
				return nil
			})
			require.Contains(t, out, "[ok  ] config: loaded from "+path)
			require.Contains(t, out, "[info] retired chat keys: gardener.digest_days in "+path+
				"; SEAMLESS_ANTHROPIC_API_KEY in the environment: Seamless runs no chat model")
			require.Equal(t, 1, strings.Count(out, "retired chat keys"))
			require.NotContains(t, out, "sk-ant")
		})
	}
}

// With no provider that embeds, doctor says what that means and what to set.
// anthropic still loads; it means embeddings are off, key or no key.
func TestLLMCheck_NamesWhatEmbeddingsDo(t *testing.T) {
	cfg := config.Defaults()
	cfg.LLM.Provider = config.ProviderAnthropic
	cfg.LLM.Anthropic.APIKey = "sk-ant"
	row := llmCheck(cfg)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "turns embeddings off")
	require.Contains(t, row.detail, "set llm.provider to openai, fireworks or ollama")
	require.Equal(t, statusWarn, embedderCheck(cfg).status, "the embedder's row agrees")

	cfg.LLM.Provider = config.ProviderOpenAI
	row = llmCheck(cfg)
	require.Equal(t, statusWarn, row.status)
	require.Equal(t, "provider=openai but openai.api_key empty (embeddings will fail)", row.detail)

	cfg.LLM.OpenAI.APIKey = "sk-test"
	require.Equal(t, check{statusOK, "llm", "provider=openai"}, llmCheck(cfg))

	cfg.LLM.Provider = config.ProviderFireworks
	require.Equal(t, check{statusWarn, "llm", "provider=fireworks but fireworks.api_key empty (embeddings will fail)"}, llmCheck(cfg))
	require.Equal(t, check{statusWarn, "embedder", "provider=fireworks but fireworks.api_key is empty (recall degrades to FTS)"}, embedderCheck(cfg))
	cfg.LLM.Fireworks.APIKey = "fw-x"
	require.Equal(t, check{statusOK, "llm", "provider=fireworks"}, llmCheck(cfg))
}
