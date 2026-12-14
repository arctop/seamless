package config

import (
	"fmt"
	"time"
)

// Board is the message board's limits and retention (the message_board
// optional feature, plan family-fences-board-warrants, MB5), file and env
// only. The limits apply to every post while the board is on; retention
// applies to the stored messages whatever the feature's state. A config that
// carries the block does not load in a release that predates it
// (KnownFields), which is why the shipped example leaves it commented out.
type Board struct {
	// RatePerSession is the most messages one sender session may post within
	// RateWindow; a channel post counts once whatever its members.
	RatePerSession int `yaml:"rate_per_session"`
	// RatePerAccount is the most messages one principal may post within
	// RateWindow: a restricted account's sessions together, or every session
	// of the owner's account together.
	RatePerAccount int `yaml:"rate_per_account"`
	// RateWindow is the window both rates count in.
	RateWindow Duration `yaml:"rate_window"`
	// MaxTextBytes is the most bytes a text message holds.
	MaxTextBytes int `yaml:"max_text_bytes"`
	// MaxTypedBytes is the most bytes a typed message's canonical form holds.
	MaxTypedBytes int `yaml:"max_typed_bytes"`
	// MaxRefs is the most task and note ids one message points at.
	MaxRefs int `yaml:"max_refs"`
	// MaxPending is the most messages that may wait for one recipient
	// session: a direct post past it is refused, and a channel post skips a
	// member past it, which is told once how many posts it missed.
	MaxPending int `yaml:"max_pending"`
	// MaxChannelMembers is the most members a channel holds: a join past it
	// is refused.
	MaxChannelMembers int `yaml:"max_channel_members"`
	// Retention is how long a message is kept: the gardener's upkeep deletes
	// older ones that wait for nobody. 0 -- the default -- keeps every
	// message.
	Retention Duration `yaml:"retention"`
	// ConversationMaxMessages is the most messages one board conversation
	// carries, both ways together (plan dispatcher-hub, DA-T4): a post past
	// it is refused (conversation_limit). Fixed for a conversation when the
	// owner opens it.
	ConversationMaxMessages int `yaml:"conversation_max_messages"`
	// ConversationMaxBytes is the most bytes of message bodies one board
	// conversation carries, both ways together.
	ConversationMaxBytes int `yaml:"conversation_max_bytes"`
}

// The board block's defaults (the owner's G1 answer M7).
const (
	DefaultBoardRatePerSession    = 60
	DefaultBoardRatePerAccount    = 300
	DefaultBoardRateWindow        = Duration(10 * time.Minute)
	DefaultBoardMaxTextBytes      = 4096
	DefaultBoardMaxTypedBytes     = 1024
	DefaultBoardMaxRefs           = 16
	DefaultBoardMaxPending        = 50
	DefaultBoardMaxChannelMembers = 64
	// DefaultBoardConversationMaxMessages and DefaultBoardConversationMaxBytes
	// are a board conversation's limits (DA-T4).
	DefaultBoardConversationMaxMessages = 200
	DefaultBoardConversationMaxBytes    = 256 << 10
)

// The board block's ceilings: what any value may reach. BoardMaxTextCeiling
// is the store's body ceiling (store.BoardBodyCeiling), BoardMaxTypedCeiling
// the typed schemas' (board.MaxBytes), and BoardMaxRefsCeiling the store's
// (store.BoardMaxRefs); a test holds each pair equal.
const (
	BoardMaxTextCeiling          = 16 << 10
	BoardMaxTypedCeiling         = 1024
	BoardMaxRefsCeiling          = 16
	maxBoardRate                 = 100000
	maxBoardPending              = 10000
	maxBoardChannelMembers       = 4096
	minBoardRateWindow           = Duration(time.Minute)
	maxBoardRateWindow           = Duration(24 * time.Hour)
	minBoardRetention            = Duration(24 * time.Hour)
	maxBoardConversationMessages = 100000
	maxBoardConversationBytes    = 64 << 20
)

// DefaultBoard is the board block at its defaults.
func DefaultBoard() Board {
	return Board{
		RatePerSession: DefaultBoardRatePerSession, RatePerAccount: DefaultBoardRatePerAccount,
		RateWindow: DefaultBoardRateWindow, MaxTextBytes: DefaultBoardMaxTextBytes,
		MaxTypedBytes: DefaultBoardMaxTypedBytes, MaxRefs: DefaultBoardMaxRefs, MaxPending: DefaultBoardMaxPending,
		MaxChannelMembers:       DefaultBoardMaxChannelMembers,
		ConversationMaxMessages: DefaultBoardConversationMaxMessages,
		ConversationMaxBytes:    DefaultBoardConversationMaxBytes,
	}
}

// Resolved is b with every zero limit at its default, for a caller that was
// handed a Board it did not load (a test's zero Config). Retention stays as
// it is: zero is its default.
func (b Board) Resolved() Board {
	d := DefaultBoard()
	if b.RatePerSession <= 0 {
		b.RatePerSession = d.RatePerSession
	}
	if b.RatePerAccount <= 0 {
		b.RatePerAccount = d.RatePerAccount
	}
	if b.RateWindow <= 0 {
		b.RateWindow = d.RateWindow
	}
	if b.MaxTextBytes <= 0 {
		b.MaxTextBytes = d.MaxTextBytes
	}
	if b.MaxTypedBytes <= 0 {
		b.MaxTypedBytes = d.MaxTypedBytes
	}
	if b.MaxRefs <= 0 {
		b.MaxRefs = d.MaxRefs
	}
	if b.MaxPending <= 0 {
		b.MaxPending = d.MaxPending
	}
	if b.MaxChannelMembers <= 0 {
		b.MaxChannelMembers = d.MaxChannelMembers
	}
	if b.ConversationMaxMessages <= 0 {
		b.ConversationMaxMessages = d.ConversationMaxMessages
	}
	if b.ConversationMaxBytes <= 0 {
		b.ConversationMaxBytes = d.ConversationMaxBytes
	}
	return b
}

// IsDefault reports whether b is the board block at its defaults.
func (b Board) IsDefault() bool { return b == DefaultBoard() }

// Validate rejects a present-but-unusable board block: a limit outside its
// bounds (0 included: the limits have no off switch, a large value is the way
// to loosen one), a window outside a minute to a day, or a retention shorter
// than a day (0 keeps everything).
func (b Board) Validate() error {
	for _, l := range []struct {
		key       string
		v, lo, hi int
	}{
		{"rate_per_session", b.RatePerSession, 1, maxBoardRate},
		{"rate_per_account", b.RatePerAccount, 1, maxBoardRate},
		{"max_text_bytes", b.MaxTextBytes, 1, BoardMaxTextCeiling},
		{"max_typed_bytes", b.MaxTypedBytes, 1, BoardMaxTypedCeiling},
		{"max_refs", b.MaxRefs, 1, BoardMaxRefsCeiling},
		{"max_pending", b.MaxPending, 1, maxBoardPending},
		{"max_channel_members", b.MaxChannelMembers, 2, maxBoardChannelMembers},
		{"conversation_max_messages", b.ConversationMaxMessages, 1, maxBoardConversationMessages},
		{"conversation_max_bytes", b.ConversationMaxBytes, 1, maxBoardConversationBytes},
	} {
		if l.v < l.lo || l.v > l.hi {
			return fmt.Errorf("config: board.%s must be in [%d, %d], got %d", l.key, l.lo, l.hi, l.v)
		}
	}
	if b.RateWindow < minBoardRateWindow || b.RateWindow > maxBoardRateWindow {
		return fmt.Errorf("config: board.rate_window must be in [%s, %s]", minBoardRateWindow, maxBoardRateWindow)
	}
	if b.Retention != 0 && b.Retention < minBoardRetention {
		return fmt.Errorf("config: board.retention must be 0 (keep every message) or at least %s", minBoardRetention)
	}
	return nil
}
