package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Every Seamless LLM call is an idempotent POST to an embeddings API, so a
// transient failure (429 throttling, 5xx, transport error) is always safe to
// replay. retryClient centralizes that policy for both providers: a small
// bounded number of attempts with exponential backoff plus jitter, honoring a
// server Retry-After hint, and aborting promptly on context cancellation.

// retryPolicy bounds the shared retry behavior.
type retryPolicy struct {
	// maxAttempts is the total number of tries, including the first.
	maxAttempts int
	// baseDelay is the pre-jitter backoff before the first retry; it doubles
	// for each subsequent retry.
	baseDelay time.Duration
	// maxDelay caps both the computed backoff and a server Retry-After hint,
	// so a single hostile or confused header cannot stall a pass.
	maxDelay time.Duration
}

// defaultRetryPolicy keeps retries cheap: at most two replays, sub-10s waits.
// The per-call timeout (embedTimeout) still bounds the total.
var defaultRetryPolicy = retryPolicy{
	maxAttempts: 3,
	baseDelay:   500 * time.Millisecond,
	maxDelay:    8 * time.Second,
}

// retryClient wraps an http.Client with the shared retry policy. The zero
// value is not usable; build one with newRetryClient.
type retryClient struct {
	hc     *http.Client
	policy retryPolicy
}

// newRetryClient's client follows no redirect: do returns the 3xx answer
// itself, and redirectError says what it means. Following one would send the
// text being embedded on to an address nobody configured (Go repeats a POST's
// body for a 307 or 308), and an embeddings API has no reason to redirect.
func newRetryClient(timeout time.Duration) retryClient {
	return retryClient{hc: &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, policy: defaultRetryPolicy}
}

// redirectError is the failure a 3xx answer is, or nil for any other status.
// setting is the config key that holds the address which answered it. It is a
// provider's bad answer (ErrUnavailable, so recall goes on with words alone),
// not ErrConfig: the request was built and sent, and a proxy in between can
// redirect for a while and then stop.
func redirectError(resp *http.Response, setting string) error {
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return nil
	}
	to := "another address"
	if loc, err := resp.Location(); err == nil {
		to = loc.Redacted()
	}
	return fmt.Errorf("%w: status %d: it redirects to %s, and the text to embed is not sent on to an address you did not set: "+
		"set %s to the address the provider answers at", ErrUnavailable, resp.StatusCode, to, setting)
}

// do sends the request built by newReq, retrying transport errors and
// retryable statuses (429 and any 5xx). A fresh request is built for every
// attempt so a consumed body reader is never replayed. The final response --
// success or terminal failure -- is returned unconsumed for the caller's
// status mapping; only intermediate retryable responses are drained and
// closed here. Context cancellation aborts promptly: nothing sleeps past
// ctx.Done(), and a cancelled context is never retried.
func (rc retryClient) do(ctx context.Context, newReq func() (*http.Request, error)) (*http.Response, error) {
	for attempt := 1; ; attempt++ {
		req, err := newReq()
		if err != nil {
			// No provider was contacted and no retry can help: this is a local
			// defect, so it must not be mistaken for an outage. Tagging it here
			// keeps do's two failure modes distinguishable to every caller.
			return nil, fmt.Errorf("%w: new request: %w", ErrConfig, err)
		}
		resp, err := rc.hc.Do(req)
		if err != nil {
			if attempt >= rc.policy.maxAttempts || ctx.Err() != nil {
				return nil, err
			}
			if serr := rc.sleep(ctx, attempt, 0); serr != nil {
				return nil, fmt.Errorf("%w; retry canceled: %w", err, serr)
			}
			continue
		}
		if attempt >= rc.policy.maxAttempts || !retryableStatus(resp.StatusCode) {
			return resp, nil
		}
		status := resp.StatusCode
		hint := retryAfterHint(resp)
		// Drain a bounded amount so the keep-alive connection stays reusable.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) //nolint:errcheck // drain is an optimization; a failure just costs the connection
		_ = resp.Body.Close()
		if serr := rc.sleep(ctx, attempt, hint); serr != nil {
			return nil, fmt.Errorf("status %d; retry canceled: %w", status, serr)
		}
	}
}

// doErr contextualizes a failure from do for the operation op, preserving the
// distinction do drew between a request that could not be built (ErrConfig) and
// a provider that could not be reached (ErrUnavailable). Callers degrade on
// ErrUnavailable -- recall drops to lexical-only -- so blanket-tagging every
// failure that way would let a misconfigured client disable semantic search
// silently for the life of the daemon.
func doErr(op string, err error) error {
	if errors.Is(err, ErrConfig) {
		return fmt.Errorf("%s: %w", op, err)
	}
	return fmt.Errorf("%s: %w: %w", op, ErrUnavailable, err)
}

// retryableStatus reports whether a response status is worth replaying:
// throttling (429) and server-side failures (5xx, the unregistered codes
// included). Every other status -- notably 4xx validation and auth errors --
// fails immediately.
func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code >= 500
}

// sleep blocks for the backoff preceding the retry after completed attempt
// number attempt (1-based), stretching to a server Retry-After hint when the
// hint exceeds the computed backoff. It returns ctx.Err() the moment the
// context ends, without finishing the wait.
func (rc retryClient) sleep(ctx context.Context, attempt int, hint time.Duration) error {
	d := rc.policy.baseDelay << (attempt - 1)
	if d <= 0 || d > rc.policy.maxDelay {
		d = rc.policy.maxDelay
	}
	// Equal jitter: keep half the backoff as a floor, randomize the rest so
	// concurrent callers do not retry in lockstep.
	d = d/2 + rand.N(d/2+1)
	if hint > d {
		d = min(hint, rc.policy.maxDelay)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// retryAfterHint parses a Retry-After header as either delta-seconds or an
// HTTP-date. It returns 0 when the header is absent, unparseable, or already
// in the past.
func retryAfterHint(resp *http.Response) time.Duration {
	v := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		if d := time.Until(at); d > 0 {
			return d
		}
	}
	return 0
}
