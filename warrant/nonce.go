package warrant

import (
	"context"
	"sync"
	"time"
)

// NonceStore is an executor's record of the nonces of warrants it has
// claimed. The executor owns it and must keep it across restarts: it is
// what stops a captured warrant and proof from running twice (Seamless's
// single claim is a second layer, not to be relied on).
//
// The order is Verify (which calls Spent), then the claim in Seamless, then
// Spend, then the action. Spend must be atomic: of two concurrent Spend
// calls for one nonce, exactly one succeeds.
type NonceStore interface {
	// Spent reports whether nonce is recorded.
	Spent(ctx context.Context, nonce string) (bool, error)
	// Spend records nonce until keepUntil (Verified.KeepNonceUntil). A nonce
	// already recorded is a *Refusal with CodeReplayed: do not act.
	Spend(ctx context.Context, nonce string, keepUntil time.Time) error
}

// MemoryNonces is a NonceStore in memory, for tests and for an executor
// that persists the set itself. Its contents are lost when the process
// exits, so on its own it does not stop a replay across a restart. The
// zero value is ready to use.
type MemoryNonces struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// Spent reports whether nonce is recorded.
func (m *MemoryNonces) Spent(_ context.Context, nonce string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.until[nonce]
	return ok, nil
}

// Spend records nonce until keepUntil, or refuses it as replayed.
func (m *MemoryNonces) Spend(_ context.Context, nonce string, keepUntil time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.until[nonce]; ok {
		return refuse(CodeReplayed, "the nonce %s is already spent", nonce)
	}
	if m.until == nil {
		m.until = map[string]time.Time{}
	}
	m.until[nonce] = keepUntil
	return nil
}

// Prune forgets the nonces kept until before now: their warrants can no
// longer verify.
func (m *MemoryNonces) Prune(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for n, until := range m.until {
		if until.Before(now) {
			delete(m.until, n)
		}
	}
}
