package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	defaultOpenAIBaseURL    = "https://api.openai.com/v1"
	defaultFireworksBaseURL = "https://api.fireworks.ai/inference/v1"
)

// OpenAIEmbedder calls POST {baseURL}/embeddings. It is compatible with OpenAI,
// Azure OpenAI, and any OpenAI-compatible endpoint, Fireworks AI's among them.
// Ported from Seam v1 internal/ai/openai_embedder.go.
type OpenAIEmbedder struct {
	op      string // names the provider in errors: "llm.OpenAI.Embed"
	setting string // the config key baseURL came from, for a redirect's error
	baseURL string
	apiKey  string
	model   string
	dims    int // 0 = omit dimensions (model's native size)
	client  retryClient
}

// NewOpenAIEmbedder returns an OpenAI embeddings client. An empty baseURL uses
// the default endpoint. dims of 0 omits the dimensions field.
func NewOpenAIEmbedder(apiKey, baseURL, model string, dims int) *OpenAIEmbedder {
	if baseURL == "" {
		baseURL = defaultOpenAIBaseURL
	}
	return &OpenAIEmbedder{
		op:      "llm.OpenAI.Embed",
		setting: "llm.openai.base_url",
		baseURL: baseURL,
		apiKey:  apiKey,
		model:   model,
		dims:    dims,
		client:  newRetryClient(2 * time.Minute),
	}
}

// NewFireworksEmbedder returns an embeddings client for Fireworks AI, whose
// endpoint speaks OpenAI's protocol. An empty baseURL uses Fireworks's own. dims
// of 0 omits the dimensions field, which every model accepts; a model that is
// not resizable refuses any other value. Vectors come back as the model makes
// them, not always of unit length, which store.Cosine does not ask for.
func NewFireworksEmbedder(apiKey, baseURL, model string, dims int) *OpenAIEmbedder {
	if baseURL == "" {
		baseURL = defaultFireworksBaseURL
	}
	c := NewOpenAIEmbedder(apiKey, baseURL, model, dims)
	c.op, c.setting = "llm.Fireworks.Embed", "llm.fireworks.base_url"
	return c
}

// Model returns the embedding model name.
func (c *OpenAIEmbedder) Model() string { return c.model }

type openaiEmbedRequest struct {
	Input      string `json:"input"`
	Model      string `json:"model"`
	Dimensions int    `json:"dimensions,omitempty"`
}

type openaiEmbedResponse struct {
	Data []struct {
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
}

// Embed returns the embedding vector for text.
func (c *OpenAIEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, embedTimeout)
	defer cancel()

	body, err := json.Marshal(openaiEmbedRequest{Input: text, Model: c.model, Dimensions: c.dims})
	if err != nil {
		return nil, fmt.Errorf("%s: marshal: %w", c.op, err)
	}
	resp, err := c.client.do(ctx, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/embeddings", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		return req, nil
	})
	if err != nil {
		return nil, doErr(c.op, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if err := checkOpenAIStatus(resp, c.setting); err != nil {
		return nil, fmt.Errorf("%s: %w", c.op, err)
	}

	var out openaiEmbedResponse
	if err := decodeJSONResponse(resp.Body, &out); err != nil {
		return nil, fmt.Errorf("%s: decode: %w", c.op, err)
	}
	if len(out.Data) == 0 || len(out.Data[0].Embedding) == 0 {
		return nil, fmt.Errorf("%s: empty embedding", c.op)
	}
	return toFloat32(out.Data[0].Embedding), nil
}

// checkOpenAIStatus maps non-2xx responses to sentinel errors so callers can
// distinguish auth/rate-limit/unavailable conditions. setting is the config key
// that named the address, for a redirect's error.
func checkOpenAIStatus(resp *http.Response, setting string) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if err := redirectError(resp, setting); err != nil {
		return err
	}
	// Best-effort detail only: the sentinel below comes from the status code,
	// so a failed read costs the message a snippet, not its meaning.
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512)) //nolint:errcheck
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: status %d", ErrAuth, resp.StatusCode)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: status %d", ErrRateLimited, resp.StatusCode)
	default:
		return fmt.Errorf("%w: status %d: %s", ErrUnavailable, resp.StatusCode, string(snippet))
	}
}

var _ Embedder = (*OpenAIEmbedder)(nil)
