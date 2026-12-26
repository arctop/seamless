package main

import (
	"maps"
	"os/user"
	"slices"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/console"
)

// consoleDeployment describes how this daemon runs for the console's System
// and Privacy screens: facts the console cannot read from a request. bind is
// the address the listener took, and tools the MCP tools the owner is offered.
func consoleDeployment(cfg config.Config, bind string, tools int) console.Deployment {
	d := console.Deployment{
		Addr:          bind,
		PeerAuth:      cfg.PeerAuth.Enabled,
		MCPTools:      tools,
		CommitsRecord: cfg.Commits.Record,
		FeedSocket:    cfg.Screening.FeedSocket != "",
	}
	if u, err := user.Current(); err == nil {
		d.DaemonUser = u.Username
	}
	d.Owner = d.DaemonUser
	if cfg.PeerAuth.Enabled {
		d.SocketPath = cfg.PeerAuth.Socket.Path
		if cfg.PeerAuth.Owner != "" {
			d.Owner = cfg.PeerAuth.Owner
		}
		d.Restricted = config.RestrictedNames(cfg.PeerAuth.Restricted)
		for _, relay := range slices.Sorted(maps.Keys(cfg.PeerAuth.Relays)) {
			for _, name := range slices.Sorted(maps.Keys(cfg.PeerAuth.Relays[relay].Restricted)) {
				d.Restricted = append(d.Restricted, access.RelayAccountLabel(name, relay))
			}
		}
	}
	return d
}
