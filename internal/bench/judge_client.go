// The judge's own chat client: one request, one answer, no retry. A failed
// request costs one advisory line, which says so (judge.go).
//
// It lives here because the product has none: internal/llm only embeds, and
// nothing the daemon or seam links may name a chat endpoint (TestNochat_*,
// cmd/seamlessd). It runs only under `seambench report --judge`.

package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
)

const (
	// judgeTimeout bounds one request, its answer read whole.
	judgeTimeout = 60 * time.Second
	// judgeMaxTokens caps one answer. A verdict is two sentences, but a
	// reasoning model spends this budget on its reasoning too, and too low a
	// cap returns empty text.
	judgeMaxTokens = 4096
	// judgeMaxResponse caps what is read of one answer.
	judgeMaxResponse = 4 << 20
)

// errJudgeConfig marks a failure on this side: no provider was contacted, and
// no retry helps. judgeLine reports it apart from an outage.
var errJudgeConfig = errors.New("judge misconfigured")

// JudgeConfig says which model grades and how to reach it.
type JudgeConfig struct {
	Provider string // config.ProviderOpenAI, ProviderOllama or ProviderAnthropic
	Model    string // empty = the provider's default (judgeProviders)
	BaseURL  string // empty = the provider's own address
	APIKey   string // Ollama takes none
}

// judgeProviders holds each provider's defaults and the path a request goes to.
var judgeProviders = map[string]struct{ model, baseURL, path string }{
	config.ProviderOpenAI:    {"gpt-4o", "https://api.openai.com/v1", "/chat/completions"},
	config.ProviderOllama:    {"llama3.3:latest", "http://127.0.0.1:11434", "/api/chat"},
	config.ProviderAnthropic: {"claude-sonnet-5", "https://api.anthropic.com", "/v1/messages"},
}

// judgeClient sends one prompt to one model.
type judgeClient struct {
	cfg JudgeConfig // Model filled in
	url string
	hc  *http.Client
}

// newJudgeClient fills in the defaults and refuses a configuration that cannot
// reach a provider, so a typo fails before the first run is graded: a base URL
// without a scheme parses, and would only fail at the request, as an outage.
func newJudgeClient(cfg JudgeConfig) (*judgeClient, error) {
	p, ok := judgeProviders[cfg.Provider]
	if !ok {
		return nil, fmt.Errorf("%w: unknown provider %q", errJudgeConfig, cfg.Provider)
	}
	if cfg.APIKey == "" && cfg.Provider != config.ProviderOllama {
		return nil, fmt.Errorf("%w: %s needs an API key", errJudgeConfig, cfg.Provider)
	}
	if cfg.Model == "" {
		cfg.Model = p.model
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = p.baseURL
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		// The value is left out: a URL can carry a credential.
		return nil, fmt.Errorf("%w: the %s base URL is not an http(s) URL with a host", errJudgeConfig, cfg.Provider)
	}
	return &judgeClient{
		cfg: cfg,
		url: strings.TrimRight(cfg.BaseURL, "/") + p.path,
		hc: &http.Client{
			Timeout: judgeTimeout,
			// A redirect is an answer, not a new address: following one would
			// carry the key's header and the transcript to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

type judgeMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// complete returns the model's text answer to one system and one user prompt.
// An empty answer is an error, never a verdict.
func (c *judgeClient) complete(ctx context.Context, system, user string) (string, error) {
	messages := []judgeMessage{{"system", system}, {"user", user}}
	ask := map[string]any{"model": c.cfg.Model, "messages": messages}
	header := http.Header{"Content-Type": {"application/json"}}
	switch c.cfg.Provider {
	case config.ProviderOpenAI:
		// Not max_tokens, which reasoning models refuse.
		ask["max_completion_tokens"] = judgeMaxTokens
		header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	case config.ProviderOllama:
		ask["stream"] = false
	case config.ProviderAnthropic:
		ask["system"], ask["messages"] = system, messages[1:]
		ask["max_tokens"] = judgeMaxTokens
		header.Set("X-Api-Key", c.cfg.APIKey)
		header.Set("Anthropic-Version", "2023-06-01")
	}
	body, err := json.Marshal(ask)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errJudgeConfig, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%w: %w", errJudgeConfig, err)
	}
	req.Header = header
	resp, err := c.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	answer := io.LimitReader(resp.Body, judgeMaxResponse)
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		// The body is left out: a provider may quote the key in it.
		return "", fmt.Errorf("%s refused the API key: status %d", c.cfg.Provider, resp.StatusCode)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		// Best effort: the status is the error, the body only says more.
		said, _ := io.ReadAll(io.LimitReader(answer, 512)) //nolint:errcheck
		return "", fmt.Errorf("%s answered status %d: %s", c.cfg.Provider, resp.StatusCode, strings.Join(strings.Fields(string(said)), " "))
	}

	// One shape reads all three: each provider fills its own field.
	var out struct {
		Choices []struct {
			Message judgeMessage `json:"message"`
		} `json:"choices"` // OpenAI
		Message judgeMessage `json:"message"` // Ollama
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"` // Anthropic
	}
	if err := json.NewDecoder(answer).Decode(&out); err != nil {
		return "", fmt.Errorf("decode %s's answer: %w", c.cfg.Provider, err)
	}
	text := out.Message.Content
	if len(out.Choices) > 0 {
		text = out.Choices[0].Message.Content
	}
	for _, block := range out.Content {
		if text == "" && block.Type == "text" {
			text = block.Text
		}
	}
	if text == "" {
		return "", fmt.Errorf("%s returned an empty answer", c.cfg.Provider)
	}
	return text, nil
}
