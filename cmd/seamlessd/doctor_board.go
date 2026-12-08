package main

// The message board's limits and retention in doctor (the message_board
// optional feature, plan family-fences-board-warrants, MB5). While the board
// is on, one row says the limits every post is judged by and how long
// messages are kept. While it is off, a board: block that differs from the
// defaults gets a row saying so, since its retention still prunes the stored
// messages and its limits apply once the board is on; a default block prints
// nothing.

import (
	"context"
	"fmt"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

// boardDoctorChecks is the board's rows: the feature as every live surface
// resolves it (the file and env under the console's stored override).
func boardDoctorChecks(ctx context.Context, cfg config.Config, d doctorDB) []check {
	on := cfg.Features.MessageBoard
	if d.handle != nil {
		if effective, _, err := store.FeaturesConfig(ctx, d.handle, cfg.Features); err == nil {
			on = effective.MessageBoard
		}
	}
	b := cfg.Board
	switch {
	case on:
		return []check{{statusOK, "message_board", "limits: " + boardLimitsWords(b) + "; " + boardRetentionWords(b)}}
	case !b.IsDefault():
		return []check{{statusInfo, "message_board", "off; the board: block (" + boardLimitsWords(b) + "; " +
			boardRetentionWords(b) + ") applies once it is on, and its retention prunes the stored messages either way"}}
	}
	return nil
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
