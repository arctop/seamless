package main

// The message board's limits and retention in doctor (the message_board
// optional feature, plan family-fences-board-warrants, MB5). While the board
// is on, one row says the limits every post is judged by and how long
// messages are kept. While it is off, a board: block that differs from the
// defaults gets a row saying so, since its retention still prunes the stored
// messages and its limits apply once the board is on; a default block prints
// nothing.
//
// The board replaced tells (MB6): a config that still turns the tell feature
// on -- features.tell in the file, SEAMLESS_FEATURES_TELL in the environment,
// or a console override stored before the upgrade -- loads, switches nothing,
// and gets a warning that points at message_board.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

// boardDoctorChecks is the board's rows: the feature as every live surface
// resolves it (the file and env under the console's stored override), and
// the retired tell switch wherever it is still set.
func boardDoctorChecks(ctx context.Context, cfg config.Config, d doctorDB) []check {
	return boardDoctorChecksEnv(ctx, cfg, d, os.LookupEnv)
}

// boardDoctorChecksEnv is boardDoctorChecks reading the environment through
// lookupEnv.
func boardDoctorChecksEnv(ctx context.Context, cfg config.Config, d doctorDB, lookupEnv func(string) (string, bool)) []check {
	on := cfg.Features.MessageBoard
	if d.handle != nil {
		if effective, _, err := store.FeaturesConfig(ctx, d.handle, cfg.Features); err == nil {
			on = effective.MessageBoard
		}
	}
	var out []check
	if row, ok := retiredTellCheck(ctx, cfg, d, lookupEnv, on); ok {
		out = append(out, row)
	}
	b := cfg.Board
	switch {
	case on:
		out = append(out, check{statusOK, "message_board", "limits: " + boardLimitsWords(b) + "; " + boardRetentionWords(b)})
	case !b.IsDefault():
		out = append(out, check{statusInfo, "message_board", "off; the board: block (" + boardLimitsWords(b) + "; " +
			boardRetentionWords(b) + ") applies once it is on, and its retention prunes the stored messages either way"})
	}
	return out
}

// retiredTellCheck is the warning for a config that still names the tell
// feature, retired when the message board replaced it: each place that sets
// it, and what to do instead (boardOn: whether the board is on already). A
// tell key set to false still names a switch that is gone, so it is named
// too; a stored console override counts only when it turned tells on, since
// the console wrote every feature's state into it. ok is false when nothing
// names it: no row.
func retiredTellCheck(ctx context.Context, cfg config.Config, d doctorDB, lookupEnv func(string) (string, bool),
	boardOn bool) (check, bool) {
	var named []string
	if cfg.Features.RetiredTell != nil {
		where := "the config file"
		if path := cfg.SourcePath(); path != "" {
			where = path
		}
		named = append(named, "features.tell in "+where)
	}
	if _, set := lookupEnv(config.RetiredTellEnv); set {
		named = append(named, config.RetiredTellEnv+" in the environment")
	}
	if storedTellOn(ctx, d) {
		named = append(named, "the console's stored feature settings")
	}
	if len(named) == 0 {
		return check{}, false
	}
	next := "turn on message_board instead (Settings -> Features, or features.message_board: true), which carries " +
		"messages between agents' sessions, and remove the tell key"
	if boardOn {
		next = "the message board, which is on, carries messages between agents' sessions now: remove the tell key"
	}
	return check{statusWarn, "tell", strings.Join(named, "; ") +
		": tells (session_tell, seam tell) are retired, so this switches nothing -- " + next}, true
}

// storedTellOn reports whether the console's stored feature override, written
// before tells were retired, turned them on. The store decodes the row with
// the key ignored; this reads it raw. A missing or unreadable row is no.
func storedTellOn(ctx context.Context, d doctorDB) bool {
	if d.handle == nil {
		return false
	}
	raw, found, err := store.GetSetting(ctx, d.handle, store.SettingFeaturesConfig)
	if err != nil || !found {
		return false
	}
	var row struct {
		Tell bool `json:"tell"`
	}
	return json.Unmarshal([]byte(raw), &row) == nil && row.Tell
}

// boardLimitsWords says the board's limits in one clause.
func boardLimitsWords(b config.Board) string {
	return fmt.Sprintf("%d posts per session and %d per account in %s; text %d bytes, typed %d bytes, %d refs; "+
		"%d messages waiting per session; %d members per channel", b.RatePerSession, b.RatePerAccount, b.RateWindow,
		b.MaxTextBytes, b.MaxTypedBytes, b.MaxRefs, b.MaxPending, b.MaxChannelMembers)
}

// boardRetentionWords says how long messages are kept.
func boardRetentionWords(b config.Board) string {
	if b.Retention == 0 {
		return "retention: every message is kept"
	}
	return fmt.Sprintf("retention %s: older messages that wait for nobody are deleted", b.Retention)
}
