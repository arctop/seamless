package push

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// Store is where the phones' registrations are kept, beside the paired
// devices. What it promises:
//
//   - A registration belongs to one phone and goes with it: a phone that is
//     revoked, by any process, is in no later list.
//   - A phone has at most one. Registering again replaces it with a new ID and
//     keeps the cursor, so what began to wait meanwhile is still told.
//   - Every write names a registration by its ID and does nothing, with no
//     error, when that one is gone: an answer about an endpoint the phone has
//     since replaced changes nothing about the new one.
type Store interface {
	// PushSubscriptions lists the registration of every active phone.
	PushSubscriptions(ctx context.Context) ([]Subscription, error)
	// AdvancePush sets the cursor of registration id.
	AdvancePush(ctx context.Context, id, cursor string) error
	// DeletePush removes registration id: its endpoint is gone.
	DeletePush(ctx context.Context, id string) error
	// RecordPush keeps the newest attempt's result for registration id, for the
	// owner's page about the phone.
	RecordPush(ctx context.Context, id string, res Result) error
}

// MemoryStore is a Store in memory, for tests.
type MemoryStore struct {
	mu      sync.Mutex
	phones  map[string]Subscription // by Device
	results map[string]Result       // by registration
	reads   int
}

// NewMemoryStore returns a MemoryStore with subs registered.
func NewMemoryStore(subs ...Subscription) *MemoryStore {
	m := &MemoryStore{phones: map[string]Subscription{}, results: map[string]Result{}}
	for _, s := range subs {
		m.phones[s.Device] = s
	}
	return m
}

// Register registers sub, replacing its phone's registration and keeping that
// one's cursor.
func (m *MemoryStore) Register(sub Subscription) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.phones[sub.Device]; ok {
		sub.Cursor = old.Cursor
	}
	m.phones[sub.Device] = sub
}

// Revoke removes a phone's registration, as revoking the phone does.
func (m *MemoryStore) Revoke(device string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.phones, device)
}

// Phone returns device's registration and the result of its newest attempt.
func (m *MemoryStore) Phone(device string) (sub Subscription, last Result, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sub, ok = m.phones[device]
	return sub, m.results[sub.ID], ok
}

// Reads counts the PushSubscriptions calls.
func (m *MemoryStore) Reads() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reads
}

// PushSubscriptions implements Store.
func (m *MemoryStore) PushSubscriptions(context.Context) ([]Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads++
	out := make([]Subscription, 0, len(m.phones))
	for _, s := range m.phones {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b Subscription) int { return strings.Compare(a.Device, b.Device) })
	return out, nil
}

// AdvancePush implements Store.
func (m *MemoryStore) AdvancePush(_ context.Context, id, cursor string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for device, s := range m.phones {
		if s.ID == id {
			s.Cursor = cursor
			m.phones[device] = s
		}
	}
	return nil
}

// DeletePush implements Store.
func (m *MemoryStore) DeletePush(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for device, s := range m.phones {
		if s.ID == id {
			delete(m.phones, device)
		}
	}
	return nil
}

// RecordPush implements Store.
func (m *MemoryStore) RecordPush(_ context.Context, id string, res Result) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.phones {
		if s.ID == id {
			m.results[id] = res
		}
	}
	return nil
}
