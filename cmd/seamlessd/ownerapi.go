package main

import (
	"fmt"
	"log/slog"

	"github.com/arctop/seamless/internal/console"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/ownerapi"
)

// ownerAPIRoutes builds the owner API (internal/ownerapi; the phones
// feature): what a paired phone reads and decides under
// devices.OwnerAPIPrefix, behind the edge that marks a phone's session there
// and nowhere else. Its backend is the console, so a phone's list, count and
// order are the desk's.
//
// With the feature off -- a default install -- pushes is nil and so are the
// routes: daemonRoutes registers nothing under the prefix, and a request there
// is answered as any unknown path is.
//
// The daemon has one watch of the wake signals (notify.Watch), which pushes
// holds: the API's stream and its wake rows follow that one, never a second.
func ownerAPIRoutes(pushes *phonePush, backend *console.Service, pairing *devices.Service, logger *slog.Logger) (routeRegistrar, error) {
	if pushes == nil {
		return nil, nil
	}
	c := ownerapi.Config{Backend: backend, Watch: pushes.wakes, Push: pushes.handler, Logger: logger}
	if pairing != nil {
		// A stream asks the edge again as it goes: the terminal revokes from
		// another process.
		c.Paired = pairing.PhonePaired
	}
	api, err := ownerapi.New(c)
	if err != nil {
		return nil, fmt.Errorf("owner API: %w", err)
	}
	return api, nil
}
