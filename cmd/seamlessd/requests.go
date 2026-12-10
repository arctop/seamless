package main

import (
	"context"
	"database/sql"
	"io"
	"log/slog"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// liveFeatures is the optional features as serve's live callers read them,
// per request or per sweep: cfg's file/env features under the console's stored
// override. A read that fails keeps db's last good override
// (store.LiveFeaturesConfig), as the hooks, the MCP server, the briefing and
// the gardener do over the same handle, so a feature the owner turned on only
// in the console stays on for that request; with nothing read or saved yet,
// and with a nil db, the file/env features. logger, when set, records the
// failed read.
//
// One live caller does not use it: peer_auth's family_fences check
// (storeLeasesWith) reads store.FeaturesConfig and takes a failed read as off.
// There the feature on is what lets a family-shaped restricted account reach
// any project, and a read error must never open a fence on a remembered on.
func liveFeatures(ctx context.Context, cfg config.Config, db *sql.DB, logger *slog.Logger) config.Features {
	if db == nil {
		return cfg.Features
	}
	f, _, err := store.LiveFeaturesConfig(ctx, db, cfg.Features)
	if err != nil && logger != nil {
		logger.Warn("features override unreadable", "error", err)
	}
	return f
}

// requestsOn is the effective isolation.requests (owner decision F10): the
// config's switch, or the family_fences feature on under the console's stored
// override (features.RequestsOn), read now (liveFeatures). serve's socket edge
// asks it per request, and doctor and the one-shot commands as they run, so the
// console's toggle needs no restart. An override that cannot be read keeps the
// last good one, as the MCP server's and the hooks' reading does: the three
// agree on whether requests are on. A one-shot command has read nothing
// before, so it gets the file/env features.
func requestsOn(ctx context.Context, cfg config.Config, db *sql.DB) bool {
	return features.RequestsOn(cfg.Isolation.Requests, liveFeatures(ctx, cfg, db, nil))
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
