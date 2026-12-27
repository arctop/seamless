package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/arctop/seamless/internal/console"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/ownerapi"
)

// ownerAPIRoutes builds the owner API (internal/ownerapi; the phones
// feature): what a paired phone reads and decides under
// devices.OwnerAPIPrefix, behind the edge that marks a phone's session there
// and nowhere else. Its backend is the console, so a phone's list, count and
// order are the desk's.
//
// With the feature off -- a default install -- routes is nil: daemonRoutes
// registers nothing under the prefix, a request there is answered as any
// unknown path is, and no watch of the wake signals exists. done waits for
// what this started, after the daemon's context has ended.
//
// The daemon has one watch of the wake signals (notify.Watch): the stream
// and the list's wake rows follow the one made here, and whatever else
// consumes the signals takes this one, never a second.
func ownerAPIRoutes(ctx context.Context, pairing *devices.Service, db *sql.DB, rec *events.Recorder, backend *console.Service,
	logger *slog.Logger) (routes routeRegistrar, done func(), err error) {
	if pairing == nil || !pairing.PhonesOn() {
		return nil, func() {}, nil
	}
	wakes := notify.New(ctx, notify.Config{DB: db, Events: rec, Sources: backend.PhoneSources, Logger: logger})
	api, err := ownerapi.New(ownerapi.Config{Backend: backend, Watch: wakes, Logger: logger})
	if err != nil {
		return nil, func() {}, fmt.Errorf("owner API: %w", err)
	}
	return api, wakes.Wait, nil
}
