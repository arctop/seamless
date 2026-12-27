package push

import (
	"context"
	"database/sql"

	"github.com/arctop/seamless/internal/store"
)

// NewStore returns the Store in the daemon's own database: the phone_push rows
// beside the paired devices. Each of its writes is one statement about one
// registration, so what a push service answers races a revocation or another
// registration to no harm.
func NewStore(db *sql.DB) Store { return dbStore{db} }

type dbStore struct{ db *sql.DB }

func (s dbStore) PushSubscriptions(ctx context.Context) ([]Subscription, error) {
	rows, err := store.PhonePushes(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := make([]Subscription, 0, len(rows))
	for _, r := range rows {
		out = append(out, Subscription{ID: r.ID, Device: r.DeviceID, Registration: registrationOf(r), Cursor: r.Cursor})
	}
	return out, nil
}

func registrationOf(r store.PhonePush) Registration {
	return Registration{Kind: r.Kind, Endpoint: r.Endpoint, P256dh: r.P256dh, Auth: r.Auth}
}

func (s dbStore) AdvancePush(ctx context.Context, id, cursor string) error {
	return store.AdvancePhonePush(ctx, s.db, id, cursor)
}

func (s dbStore) DeletePush(ctx context.Context, id string) error {
	return store.DeletePhonePush(ctx, s.db, id)
}

func (s dbStore) RecordPush(ctx context.Context, id string, res Result) error {
	return store.RecordPhonePush(ctx, s.db, id,
		store.PhonePushResult{At: res.At, Outcome: string(res.Outcome), Status: res.Status, Why: res.Why})
}

// State is what may be shown of one phone's registration: nothing a push can
// be sent with.
type State struct {
	// Device is the phone's device id.
	Device, Kind, Host string
	// Last is the newest push, zero before the first.
	Last Result
}

// Failed reports whether the newest push did not reach its push service.
func (s State) Failed() bool { return !s.Last.At.IsZero() && s.Last.Outcome != Sent }

func stateOf(r store.PhonePush) State {
	return State{Device: r.DeviceID, Kind: r.Kind, Host: registrationOf(r).Host(),
		Last: Result{At: r.Last.At, Outcome: Outcome(r.Last.Outcome), Status: r.Last.Status, Why: r.Last.Why}}
}

// States lists what may be shown of every active phone's registration, for the
// owner's own pages.
func States(ctx context.Context, db *sql.DB) ([]State, error) {
	rows, err := store.PhonePushes(ctx, db)
	if err != nil {
		return nil, err
	}
	out := make([]State, 0, len(rows))
	for _, r := range rows {
		out = append(out, stateOf(r))
	}
	return out, nil
}
