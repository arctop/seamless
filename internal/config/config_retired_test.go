package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// isolateRetiredEnv keeps the developer's shell and home out of a load.
func isolateRetiredEnv(t *testing.T) {
	t.Helper()
	clearSeamlessEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
}

// retiredKeys lists the paths of RetiredChatKeys.
func retiredKeys() []string {
	var keys []string
	for _, k := range RetiredChatKeys {
		keys = append(keys, k.Key)
	}
	return keys
}

// The seamless.yaml.example that shipped before the chat keys were retired still
// loads: it is the file an owner's own configuration was seeded from. testdata
// holds it as it was.
func TestConfigRetired_TheExampleThatOfferedThemStillLoads(t *testing.T) {
	isolateRetiredEnv(t)
	cfg, err := LoadFrom(filepath.Join("testdata", "seamless.yaml.chat-keys"))
	require.NoError(t, err)
	require.Equal(t, []string{
		"llm.openai.chat_model", "llm.ollama.chat_model",
		"llm.anthropic.api_key", "llm.anthropic.base_url", "llm.anthropic.chat_model",
		"gardener.digest_days",
	}, cfg.RetiredChatKeysSet(), "the two trigger keys are only comments in it")

	want, err := LoadFrom(filepath.Join("..", "..", "seamless.yaml.example"))
	require.NoError(t, err)
	want.sourcePath, want.retiredChat = cfg.sourcePath, cfg.retiredChat
	want.Gardener.RetiredDigestDays = cfg.Gardener.RetiredDigestDays
	want.LLM.Anthropic = cfg.LLM.Anthropic
	want.LLM.OpenAI.RetiredChatModel = cfg.LLM.OpenAI.RetiredChatModel
	want.LLM.Ollama.RetiredChatModel = cfg.LLM.Ollama.RetiredChatModel
	require.Equal(t, want, cfg, "it configures what today's example does")
}

// Every retired key and every retired variable at once, valid values and values
// the loader refused (or read as off) before: the daemon starts, the file's keys are named in
// order, and no variable reaches the configuration.
func TestConfigRetired_EveryKeyAndVariableLoads(t *testing.T) {
	for name, body := range map[string]string{
		"values that were valid": `
llm:
  openai:
    chat_model: gpt-old
  ollama:
    chat_model: llama-old
  anthropic:
    api_key: sk-old
    base_url: "http://127.0.0.1:9911"
    chat_model: claude-old
gardener:
  digest_days: 30
  trigger_mishaps: 3
  trigger_mishap_days: 14
`,
		"values that were refused, or meant off": `
llm:
  openai:
    chat_model:
  ollama:
    chat_model: ""
  anthropic:
    api_key:
    base_url: "not a url"
    chat_model: {name: claude-old, effort: high}
gardener:
  digest_days: monthly
  trigger_mishaps: -1
  trigger_mishap_days: soon
`,
	} {
		t.Run(name, func(t *testing.T) {
			isolateRetiredEnv(t)
			cfg, err := LoadFrom(writeConfig(t, body))
			require.NoError(t, err)
			require.Equal(t, retiredKeys(), cfg.RetiredChatKeysSet())

			for _, k := range RetiredChatKeys {
				t.Setenv(k.Env, "nonsense")
			}
			withEnv, err := LoadFrom(cfg.SourcePath())
			require.NoError(t, err)
			require.Equal(t, cfg, withEnv, "no retired variable is read")
		})
	}

	t.Run("variables alone", func(t *testing.T) {
		isolateRetiredEnv(t)
		for _, k := range RetiredChatKeys {
			t.Setenv(k.Env, "nonsense")
		}
		cfg, err := LoadFrom("")
		require.NoError(t, err)
		require.Empty(t, cfg.RetiredChatKeysSet(), "the file sets none")
		require.NotContains(t, dumpJSON(t, cfg), "nonsense")
	})
}

// The chat settings have no default: a configuration that sets none holds no
// model, no key and no address of a provider Seamless asks nothing.
func TestConfigRetired_NoChatSettingHasADefault(t *testing.T) {
	d := Defaults()
	require.Zero(t, d.LLM.Anthropic)
	require.Nil(t, d.LLM.OpenAI.RetiredChatModel)
	require.Nil(t, d.LLM.Ollama.RetiredChatModel)
	require.Nil(t, d.Gardener.RetiredDigestDays)
	require.Nil(t, d.Gardener.RetiredTriggerMishaps)
	require.Nil(t, d.Gardener.RetiredTriggerMishapDays)
}

func dumpJSON(t *testing.T, cfg Config) string {
	t.Helper()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	return string(raw)
}

// An owner who removes the keys doctor names, and leaves the heading they stood
// under, still has a file that loads. A null anywhere else is refused as ever.
func TestConfigRetired_ABareAnthropicHeadingLoads(t *testing.T) {
	isolateRetiredEnv(t)
	cfg, err := LoadFrom(writeConfig(t, "llm:\n  provider: openai\n  anthropic:\n"))
	require.NoError(t, err)
	require.Empty(t, cfg.RetiredChatKeysSet())
	require.Equal(t, Defaults().LLM, cfg.LLM)

	_, err = LoadFrom(writeConfig(t, "llm:\n  openai:\n"))
	require.ErrorContains(t, err, "llm.openai")
}

// provider: anthropic still loads, though Seamless has nothing to ask it for;
// an unknown provider's refusal offers the three that embed.
func TestConfigRetired_TheAnthropicProviderStillLoads(t *testing.T) {
	isolateRetiredEnv(t)
	cfg, err := LoadFrom(writeConfig(t, "llm:\n  provider: anthropic\n"))
	require.NoError(t, err)
	require.Equal(t, ProviderAnthropic, cfg.LLM.Provider)
	require.Empty(t, cfg.LLM.EmbeddingModel(), "it embeds nothing")
	require.Empty(t, cfg.RetiredChatKeysSet(), "the provider key itself is not retired")

	_, err = LoadFrom(writeConfig(t, "llm:\n  provider: other\n"))
	require.ErrorContains(t, err, "want openai, fireworks or ollama")
}

// Each retired variable is the name the loader read before: SEAMLESS_ and the
// path, without the llm block's own name.
func TestConfigRetired_TheVariablesFollowTheKeys(t *testing.T) {
	for _, k := range RetiredChatKeys {
		name := strings.ToUpper(strings.ReplaceAll(strings.TrimPrefix(k.Key, "llm."), ".", "_"))
		require.Equal(t, "SEAMLESS_"+name, k.Env)
	}
	src, err := os.ReadFile("config.go")
	require.NoError(t, err)
	for _, k := range RetiredChatKeys {
		require.False(t, strings.Contains(string(src), k.Env), "the loader reads the retired %s", k.Env)
	}
}

// Doctor's advice for a retired key is to remove it, and any heading that
// leaves with nothing under it. This is why the second half is there: a bare
// heading is null, which the loader refuses for every block but the anthropic
// one. A file that follows the whole advice configures what it did before.
func TestConfigRetired_FollowingDoctorsAdviceLeavesAFileThatLoads(t *testing.T) {
	const rest = "data_dir: /example/data\n"
	for _, tc := range []struct{ name, before, keysOnly, refusal, after string }{
		{"the gardener block", "gardener:\n  digest_days: 14\n", "gardener:\n", "config.gardener must not be null", ""},
		{"a provider's block", "llm:\n  provider: openai\n  ollama:\n    chat_model: x\n",
			"llm:\n  provider: openai\n  ollama:\n", "config.llm.ollama must not be null", "llm:\n  provider: openai\n"},
		{"the only provider block", "llm:\n  openai:\n    chat_model: x\n", "llm:\n  openai:\n", "config.llm.openai must not be null", ""},
		{"the features block", "features:\n  momentum: true\n", "features:\n", "config.features must not be null", ""},
		{"the anthropic block, bare or gone", "llm:\n  provider: openai\n  anthropic:\n    api_key: sk-old\n",
			"llm:\n  provider: openai\n  anthropic:\n", "", "llm:\n  provider: openai\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateRetiredEnv(t)
			before, err := LoadFrom(writeConfig(t, rest+tc.before))
			require.NoError(t, err)
			require.NotEmpty(t, append(before.RetiredChatKeysSet(), before.Features.RetiredKeys()...), "doctor names a key")

			_, err = LoadFrom(writeConfig(t, rest+tc.keysOnly))
			if tc.refusal == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.refusal)
			}

			after, err := LoadFrom(writeConfig(t, rest+tc.after))
			require.NoError(t, err)
			require.Empty(t, append(after.RetiredChatKeysSet(), after.Features.RetiredKeys()...), "and names none now")
			want, err := LoadFrom(writeConfig(t, rest))
			require.NoError(t, err)
			if tc.after != "" {
				want.LLM.Provider = "openai"
			}
			want.sourcePath = after.sourcePath
			require.Equal(t, want, after)
		})
	}

	// A file that held nothing but retired keys is empty once they are gone.
	isolateRetiredEnv(t)
	_, err := LoadFrom(writeConfig(t, ""))
	require.NoError(t, err)
}
