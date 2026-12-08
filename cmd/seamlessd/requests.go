package main

import (
	"context"
	"database/sql"
	"io"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// requestsOn is the effective isolation.requests (owner decision F10): the
// config's switch, or the family_fences feature on under the console's stored
// override (features.RequestsOn), read now. serve's socket edge asks it per
// request, and doctor and the one-shot commands as they run, so the console's
// toggle needs no restart. A nil db, or an override that cannot be read,
// leaves the file/env features, as the MCP server's reading does.
func requestsOn(ctx context.Context, cfg config.Config, db *sql.DB) bool {
	feats := cfg.Features
	if db != nil {
		if f, _, err := store.FeaturesConfig(ctx, db, cfg.Features); err == nil {
			feats = f
		}
	}
	return features.RequestsOn(cfg.Isolation.Requests, feats)
}

// requestsOnServed is requestsOn for a command that has not opened the
// database: it opens the one the daemon serves, best effort (openServedDB),
// and reads the config's switch alone when that fails.
func requestsOnServed(ctx context.Context, cfg config.Config) bool {
	if cfg.Isolation.Requests {
		return true
	}
	db, err := openServedDB(cfg, io.Discard)
	if err != nil {
		return false
	}
	defer func() { _ = db.Close() }()
	return requestsOn(ctx, cfg, db)
}

// requestsChains is serve's peerLeases.chains: walk the owner's process chain,
// which read grants are keyed on under peer_auth, while access requests are on
// (requestsOn), asked per request. While they are off, and nothing is locked,
// no chain is walked.
func requestsChains(cfg config.Config, db *sql.DB) func(context.Context) bool {
	return func(ctx context.Context) bool { return requestsOn(ctx, cfg, db) }
}
