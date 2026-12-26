package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// judgeAnswers is a completion in each provider's own shape, %s its text as a
// JSON string.
var judgeAnswers = map[string]string{
	config.ProviderOpenAI:    `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":%s},"finish_reason":"stop"}]}`,
	config.ProviderOllama:    `{"model":"m","message":{"role":"assistant","content":%s},"done":true}`,
	config.ProviderAnthropic: `{"type":"message","content":[{"type":"thinking","thinking":"hm"},{"type":"text","text":%s}]}`,
}

// judgeServer is a fake provider that gives every request one answer and
// counts them. No test here reaches a real one.
func judgeServer(t *testing.T, status int, body string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// The judge asks each provider in that provider's own words, and reads the
// verdict out of its answer.
func TestLLMJudge_AsksEachProvider(t *testing.T) {
	for _, tc := range []struct {
		provider, path string
		header         map[string]string
		body           map[string]any // beside model and messages
		roles          []any
	}{
		{config.ProviderOpenAI, "/chat/completions",
			map[string]string{"Authorization": "Bearer test-key"},
			map[string]any{"max_completion_tokens": float64(judgeMaxTokens)},
			[]any{"system", "user"}},
		{config.ProviderOllama, "/api/chat", nil,
			map[string]any{"stream": false},
			[]any{"system", "user"}},
		{config.ProviderAnthropic, "/v1/messages",
			map[string]string{"X-Api-Key": "test-key", "Anthropic-Version": "2023-06-01"},
			map[string]any{"max_tokens": float64(judgeMaxTokens), "system": judgeSystemPrompt},
			[]any{"user"}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			var got *http.Request
			var raw []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r
				raw, _ = io.ReadAll(r.Body) //nolint:errcheck // an unread body fails the assertions on it
				_, _ = fmt.Fprintf(w, judgeAnswers[tc.provider], `"{\"pass\": true, \"reason\": \"cited the incident\"}"`)
			}))
			defer srv.Close()

			j, err := NewLLMJudge(JudgeConfig{
				Provider: tc.provider, Model: "example-model", BaseURL: srv.URL + "/", APIKey: "test-key",
			})
			require.NoError(t, err)
			require.Equal(t, tc.provider+" example-model", fmt.Sprint(j))
			v, err := j.Judge(context.Background(), JudgeRequest{
				Scenario: "s", Condition: "c", Prompt: "p", Rubric: "the rubric", Transcript: "the transcript",
			})
			require.NoError(t, err)
			require.Equal(t, JudgeVerdict{Pass: true, Reason: "cited the incident"}, v)

			require.Equal(t, http.MethodPost, got.Method)
			require.Equal(t, tc.path, got.URL.Path)
			require.Equal(t, "application/json", got.Header.Get("Content-Type"))
			for _, name := range []string{"Authorization", "X-Api-Key", "Anthropic-Version"} {
				require.Equal(t, tc.header[name], got.Header.Get(name), name)
			}
			var ask map[string]any
			require.NoError(t, json.Unmarshal(raw, &ask))
			require.Equal(t, "example-model", ask["model"])
			var roles []any
			messages, ok := ask["messages"].([]any)
			require.True(t, ok)
			for _, m := range messages {
				msg, ok := m.(map[string]any)
				require.True(t, ok)
				roles = append(roles, msg["role"])
			}
			require.Equal(t, tc.roles, roles)
			require.Contains(t, string(raw), "the rubric")
			require.Contains(t, string(raw), "the transcript")
			delete(ask, "model")
			delete(ask, "messages")
			require.Equal(t, tc.body, ask, "nothing else is asked for")
		})
	}
}

func TestJudgeClient_Defaults(t *testing.T) {
	for provider, want := range map[string][2]string{
		config.ProviderOpenAI:    {"gpt-4o", "https://api.openai.com/v1/chat/completions"},
		config.ProviderOllama:    {"llama3.3:latest", "http://127.0.0.1:11434/api/chat"},
		config.ProviderAnthropic: {"claude-sonnet-5", "https://api.anthropic.com/v1/messages"},
	} {
		c, err := newJudgeClient(JudgeConfig{Provider: provider, APIKey: "k"})
		require.NoError(t, err)
		require.Equal(t, want, [2]string{c.cfg.Model, c.url})
	}
}

// What cannot reach a provider is refused at construction, as a local
// misconfiguration, and the refusal quotes neither the key nor the address.
func TestNewLLMJudge_RefusesWhatCannotReachAProvider(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  JudgeConfig
		want string
	}{
		"unknown provider":   {JudgeConfig{Provider: "other", APIKey: "k"}, `unknown provider "other"`},
		"openai, no key":     {JudgeConfig{Provider: config.ProviderOpenAI}, "openai needs an API key"},
		"anthropic, no key":  {JudgeConfig{Provider: config.ProviderAnthropic}, "anthropic needs an API key"},
		"no scheme":          {JudgeConfig{Provider: config.ProviderOpenAI, APIKey: "sk-secret", BaseURL: "api.example.com/v1"}, "openai base URL"},
		"misspelled scheme":  {JudgeConfig{Provider: config.ProviderOllama, BaseURL: "htp://user:sk-secret@host"}, "ollama base URL"},
		"no host":            {JudgeConfig{Provider: config.ProviderOllama, BaseURL: "http://"}, "ollama base URL"},
		"not a URL":          {JudgeConfig{Provider: config.ProviderAnthropic, APIKey: "k", BaseURL: "http://[::1"}, "anthropic base URL"},
		"a scheme, no slash": {JudgeConfig{Provider: config.ProviderOllama, BaseURL: "localhost:11434"}, "ollama base URL"},
	} {
		t.Run(name, func(t *testing.T) {
			j, err := NewLLMJudge(tc.cfg)
			require.Nil(t, j)
			require.ErrorIs(t, err, errJudgeConfig)
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), "sk-secret")
		})
	}
}

// A provider that answers badly is asked once, and never yields a verdict or
// passes for a local misconfiguration.
func TestJudgeClient_ABadAnswerIsAnErrorAfterOneAttempt(t *testing.T) {
	empty := func(provider, text string) string { return fmt.Sprintf(judgeAnswers[provider], text) }
	for name, tc := range map[string]struct {
		provider string
		status   int
		body     string
		want     string
	}{
		"overloaded":         {config.ProviderOpenAI, http.StatusServiceUnavailable, "over\n  loaded", "openai answered status 503: over loaded"},
		"throttled":          {config.ProviderAnthropic, http.StatusTooManyRequests, "", "anthropic answered status 429"},
		"no such model":      {config.ProviderOllama, http.StatusNotFound, `{"error":"model 'm' not found"}`, "model 'm' not found"},
		"key refused":        {config.ProviderOpenAI, http.StatusUnauthorized, "bad key: test-key", "openai refused the API key: status 401"},
		"key not allowed":    {config.ProviderAnthropic, http.StatusForbidden, "bad key: test-key", "anthropic refused the API key: status 403"},
		"not JSON":           {config.ProviderOpenAI, http.StatusOK, "<html>", "decode openai's answer"},
		"too large":          {config.ProviderOllama, http.StatusOK, empty(config.ProviderOllama, `"`+strings.Repeat("x", judgeMaxResponse)+`"`), "decode ollama's answer"},
		"openai, no choice":  {config.ProviderOpenAI, http.StatusOK, `{"choices":[]}`, "empty answer"},
		"openai, empty":      {config.ProviderOpenAI, http.StatusOK, empty(config.ProviderOpenAI, `""`), "empty answer"},
		"openai, null":       {config.ProviderOpenAI, http.StatusOK, empty(config.ProviderOpenAI, "null"), "empty answer"},
		"ollama, empty":      {config.ProviderOllama, http.StatusOK, empty(config.ProviderOllama, `""`), "empty answer"},
		"anthropic, empty":   {config.ProviderAnthropic, http.StatusOK, empty(config.ProviderAnthropic, `""`), "empty answer"},
		"anthropic, no text": {config.ProviderAnthropic, http.StatusOK, `{"content":[{"type":"thinking","text":"hm"}]}`, "empty answer"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, calls := judgeServer(t, tc.status, tc.body)
			c, err := newJudgeClient(JudgeConfig{Provider: tc.provider, BaseURL: srv.URL, APIKey: "test-key"})
			require.NoError(t, err)
			out, err := c.complete(context.Background(), "sys", "user")
			require.ErrorContains(t, err, tc.want)
			require.NotErrorIs(t, err, errJudgeConfig)
			require.NotContains(t, err.Error(), "test-key")
			require.Empty(t, out)
			require.Equal(t, int32(1), calls.Load(), "one attempt")
		})
	}
}

// A redirect is not followed: the key and the transcript go to the configured
// address and nowhere else.
func TestJudgeClient_FollowsNoRedirect(t *testing.T) {
	other, reached := judgeServer(t, http.StatusOK, fmt.Sprintf(judgeAnswers[config.ProviderAnthropic], `"yes"`))
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer srv.Close()

	c, err := newJudgeClient(JudgeConfig{Provider: config.ProviderAnthropic, BaseURL: srv.URL, APIKey: "k"})
	require.NoError(t, err)
	_, err = c.complete(context.Background(), "sys", "user")
	require.ErrorContains(t, err, "anthropic answered status 307")
	require.Zero(t, reached.Load())
}

// A canceled report stops at once, whatever the provider does.
func TestJudgeClient_StopsWithItsContext(t *testing.T) {
	srv, calls := judgeServer(t, http.StatusOK, "")
	c, err := newJudgeClient(JudgeConfig{Provider: config.ProviderOllama, BaseURL: srv.URL})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.complete(ctx, "sys", "user")
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, calls.Load())
}
