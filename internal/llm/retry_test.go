package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fastRetry keeps the retry tests quick while preserving the attempt bound.
var fastRetry = retryPolicy{maxAttempts: 3, baseDelay: time.Millisecond, maxDelay: 5 * time.Millisecond}

// flakyServer fails the first failures requests with failStatus, then serves
// okBody with 200. The returned counter records total requests received.
func flakyServer(t *testing.T, failures int, failStatus int, okBody string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if int(calls.Add(1)) <= failures {
			w.WriteHeader(failStatus)
			_, _ = w.Write([]byte(`{"error":"transient"}`))
			return
		}
		_, _ = w.Write([]byte(okBody))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// Transient statuses (429, 5xx) are retried to eventual success on both
// providers, a 5xx no registry lists (529, overloaded) included.
func TestEmbedRetriesTransientThenSucceeds(t *testing.T) {
	const openaiBody, ollamaBody = `{"data":[{"embedding":[0.5]}]}`, `{"embeddings":[[0.5]]}`
	openai := func(u string) Embedder {
		e := NewOpenAIEmbedder("k", u, "m", 0)
		e.client.policy = fastRetry
		return e
	}
	ollama := func(u string) Embedder {
		e := NewOllamaEmbedder(u, "m")
		e.client.policy = fastRetry
		return e
	}
	for _, tc := range []struct {
		name     string
		failures int
		status   int
		okBody   string
		mk       func(u string) Embedder
	}{
		{"openai 503", 1, http.StatusServiceUnavailable, openaiBody, openai},
		{"openai 429", 2, http.StatusTooManyRequests, openaiBody, openai},
		{"openai 529", 2, 529, openaiBody, openai},
		{"ollama 429", 1, http.StatusTooManyRequests, ollamaBody, ollama},
		{"ollama 500", 2, http.StatusInternalServerError, ollamaBody, ollama},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := flakyServer(t, tc.failures, tc.status, tc.okBody)
			vec, err := tc.mk(srv.URL).Embed(context.Background(), "x")
			require.NoError(t, err)
			require.Equal(t, []float32{0.5}, vec)
			require.Equal(t, int32(tc.failures+1), calls.Load(), "the failures, then success")
		})
	}
}

// A transport-level failure (connection killed mid-request) is retried too.
func TestRetryTransportErrorThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			hj, ok := w.(http.Hijacker)
			require.True(t, ok)
			conn, _, err := hj.Hijack()
			require.NoError(t, err)
			_ = conn.Close() // client sees an abrupt EOF
			return
		}
		_, _ = w.Write([]byte(`{"embeddings":[[0.2]]}`))
	}))
	t.Cleanup(srv.Close)

	e := NewOllamaEmbedder(srv.URL, "m")
	e.client.policy = fastRetry
	vec, err := e.Embed(context.Background(), "x")
	require.NoError(t, err)
	require.Equal(t, []float32{0.2}, vec)
	require.Equal(t, int32(2), calls.Load())
}

// Non-retryable statuses fail on the first attempt with the mapped sentinel.
func TestRetryNonRetryableFailsImmediately(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   error
	}{
		{"400 bad request", http.StatusBadRequest, ErrUnavailable},
		{"401 unauthorized", http.StatusUnauthorized, ErrAuth},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := flakyServer(t, 1000, tc.status, "")
			e := NewOpenAIEmbedder("k", srv.URL, "m", 0)
			e.client.policy = fastRetry
			_, err := e.Embed(context.Background(), "x")
			require.Error(t, err)
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, int32(1), calls.Load(), "must not retry a %d", tc.status)
		})
	}
}

// A persistent 429 is retried exactly maxAttempts times, then surfaces
// ErrRateLimited from the final response.
func TestRetryExhaustsAttempts(t *testing.T) {
	srv, calls := flakyServer(t, 1000, http.StatusTooManyRequests, "")
	e := NewOpenAIEmbedder("k", srv.URL, "m", 0)
	e.client.policy = fastRetry
	_, err := e.Embed(context.Background(), "x")
	require.Error(t, err)
	require.ErrorIs(t, err, ErrRateLimited)
	require.Equal(t, int32(3), calls.Load())
}

// A Retry-After hint stretches the backoff: with a millisecond base delay the
// only way the second attempt lands a second later is the header being honored.
func TestRetryHonorsRetryAfter(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.5]}]}`))
	}))
	t.Cleanup(srv.Close)

	e := NewOpenAIEmbedder("k", srv.URL, "m", 0)
	e.client.policy = retryPolicy{maxAttempts: 2, baseDelay: time.Millisecond, maxDelay: 2 * time.Second}
	start := time.Now()
	vec, err := e.Embed(context.Background(), "x")
	require.NoError(t, err)
	require.Equal(t, []float32{0.5}, vec)
	require.Equal(t, int32(2), calls.Load())
	require.GreaterOrEqual(t, time.Since(start), 900*time.Millisecond)
}

func TestRetryAfterHint(t *testing.T) {
	mk := func(v string) *http.Response {
		resp := &http.Response{Header: http.Header{}}
		if v != "" {
			resp.Header.Set("Retry-After", v)
		}
		return resp
	}

	require.Equal(t, time.Duration(0), retryAfterHint(mk("")))
	require.Equal(t, 3*time.Second, retryAfterHint(mk("3")))
	require.Equal(t, time.Duration(0), retryAfterHint(mk("0")))
	require.Equal(t, time.Duration(0), retryAfterHint(mk("-5")))
	require.Equal(t, time.Duration(0), retryAfterHint(mk("soon")))

	future := time.Now().Add(2 * time.Second).UTC().Format(http.TimeFormat)
	d := retryAfterHint(mk(future))
	require.Greater(t, d, time.Duration(0))
	require.LessOrEqual(t, d, 2*time.Second)

	past := time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat)
	require.Equal(t, time.Duration(0), retryAfterHint(mk(past)))
}

// Cancelling the context aborts the backoff wait immediately; no further
// attempt is made and the cancellation is visible in the error chain.
func TestRetryContextCancellationStopsRetries(t *testing.T) {
	srv, calls := flakyServer(t, 1000, http.StatusInternalServerError, "")
	e := NewOpenAIEmbedder("k", srv.URL, "m", 0)
	e.client.policy = retryPolicy{maxAttempts: 3, baseDelay: 10 * time.Second, maxDelay: 10 * time.Second}

	// Cancel once the first attempt has reached the server, so the cancel
	// lands in the backoff wait. A fixed 50 ms sleep raced the first request
	// under a loaded -race run: the cancel came first and no attempt was made.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for deadline := time.Now().Add(4 * time.Second); calls.Load() == 0 && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()

	start := time.Now()
	_, err := e.Embed(ctx, "x")
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), 5*time.Second, "must not sit out the 10s backoff")
	require.Equal(t, int32(1), calls.Load(), "no attempt after cancellation")
}

// A redirect is not followed: the text to embed goes to the configured
// address alone, and the error names the setting to correct.
func TestEmbed_FollowsNoRedirect(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		for _, tc := range []struct {
			name, setting string
			embedder      func(base string) Embedder
		}{
			{"openai", "llm.openai.base_url", func(base string) Embedder { return NewOpenAIEmbedder("key", base, "m", 0) }},
			{"fireworks", "llm.fireworks.base_url", func(base string) Embedder { return NewFireworksEmbedder("key", base, "m", 0) }},
			{"ollama", "llm.ollama.base_url", func(base string) Embedder { return NewOllamaEmbedder(base, "m") }},
		} {
			t.Run(fmt.Sprintf("%s %d", tc.name, status), func(t *testing.T) {
				var elsewhere, configured atomic.Int32
				target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
				defer target.Close()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					configured.Add(1)
					http.Redirect(w, r, target.URL+"/v2", status)
				}))
				defer srv.Close()

				_, err := tc.embedder(srv.URL).Embed(context.Background(), "a private sentence")
				require.ErrorIs(t, err, ErrUnavailable, "recall goes on with words alone")
				require.NotErrorIs(t, err, ErrConfig)
				require.ErrorContains(t, err, tc.setting)
				require.ErrorContains(t, err, target.URL+"/v2")
				require.Zero(t, elsewhere.Load(), "the text is not sent on")
				require.EqualValues(t, 1, configured.Load(), "and a redirect is not retried")
			})
		}
	}
}
