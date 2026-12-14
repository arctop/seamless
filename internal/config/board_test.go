package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The board's limits ship at the owner's numbers (G1 answer M7), and
// retention keeps everything.
func TestLoadFrom_BoardDefaults(t *testing.T) {
	clearSeamlessEnv(t)
	cfg, err := LoadFrom("")
	require.NoError(t, err)
	b := cfg.Board
	require.Equal(t, 60, b.RatePerSession)
	require.Equal(t, 300, b.RatePerAccount)
	require.Equal(t, Duration(10*time.Minute), b.RateWindow)
	require.Equal(t, 4096, b.MaxTextBytes)
	require.Equal(t, 1024, b.MaxTypedBytes)
	require.Equal(t, 16, b.MaxRefs)
	require.Equal(t, 50, b.MaxPending)
	require.Equal(t, 64, b.MaxChannelMembers)
	require.Equal(t, 200, b.ConversationMaxMessages)
	require.Equal(t, 262144, b.ConversationMaxBytes)
	require.Zero(t, b.Retention, "keep every message")
	require.True(t, b.IsDefault())
	require.Equal(t, b, Board{}.Resolved(), "a zero block resolves to the defaults")
}

func TestLoadFrom_BoardFileAndEnv(t *testing.T) {
	clearSeamlessEnv(t)
	path := writeConfig(t, `
board:
  rate_per_session: 5
  rate_per_account: 20
  rate_window: 1m
  max_text_bytes: 512
  max_typed_bytes: 256
  max_refs: 4
  max_pending: 3
  max_channel_members: 8
  retention: 720h
  conversation_max_messages: 40
  conversation_max_bytes: 8192
`)
	cfg, err := LoadFrom(path)
	require.NoError(t, err)
	require.Equal(t, Board{RatePerSession: 5, RatePerAccount: 20, RateWindow: Duration(time.Minute), MaxTextBytes: 512,
		MaxTypedBytes: 256, MaxRefs: 4, MaxPending: 3, MaxChannelMembers: 8, Retention: Duration(720 * time.Hour),
		ConversationMaxMessages: 40, ConversationMaxBytes: 8192}, cfg.Board)
	require.Equal(t, cfg.Board, cfg.Board.Resolved(), "a loaded block resolves to itself")

	for k, v := range map[string]string{
		"SEAMLESS_BOARD_RATE_PER_SESSION": "6", "SEAMLESS_BOARD_RATE_PER_ACCOUNT": "21",
		"SEAMLESS_BOARD_RATE_WINDOW": "2m", "SEAMLESS_BOARD_MAX_TEXT_BYTES": "513", "SEAMLESS_BOARD_MAX_TYPED_BYTES": "257",
		"SEAMLESS_BOARD_MAX_REFS": "5", "SEAMLESS_BOARD_MAX_PENDING": "4", "SEAMLESS_BOARD_MAX_CHANNEL_MEMBERS": "9",
		"SEAMLESS_BOARD_RETENTION": "0", "SEAMLESS_BOARD_CONVERSATION_MAX_MESSAGES": "41",
		"SEAMLESS_BOARD_CONVERSATION_MAX_BYTES": "8193",
	} {
		t.Setenv(k, v)
	}
	cfg, err = LoadFrom(path)
	require.NoError(t, err)
	require.Equal(t, Board{RatePerSession: 6, RatePerAccount: 21, RateWindow: Duration(2 * time.Minute), MaxTextBytes: 513,
		MaxTypedBytes: 257, MaxRefs: 5, MaxPending: 4, MaxChannelMembers: 9, ConversationMaxMessages: 41,
		ConversationMaxBytes: 8193}, cfg.Board, "env wins over file")

	t.Setenv("SEAMLESS_BOARD_MAX_PENDING", "lots")
	_, err = LoadFrom(path)
	require.ErrorContains(t, err, "SEAMLESS_BOARD_MAX_PENDING")
}

// Every limit has bounds, and a present-but-unusable value is refused at load,
// never quietly replaced.
func TestLoadFrom_BoardRefusesOutOfBounds(t *testing.T) {
	clearSeamlessEnv(t)
	for _, tc := range []struct{ yaml, want string }{
		{"rate_per_session: 0", "board.rate_per_session"},
		{"rate_per_account: -1", "board.rate_per_account"},
		{"rate_window: 30s", "board.rate_window"},
		{"rate_window: 48h", "board.rate_window"},
		{"max_text_bytes: 16385", "board.max_text_bytes"},
		{"max_typed_bytes: 1025", "board.max_typed_bytes"},
		{"max_refs: 17", "board.max_refs"},
		{"max_pending: 0", "board.max_pending"},
		{"max_channel_members: 1", "board.max_channel_members"},
		{"retention: 1h", "board.retention"},
		{"conversation_max_messages: 0", "board.conversation_max_messages"},
		{"conversation_max_messages: 100001", "board.conversation_max_messages"},
		{"conversation_max_bytes: 0", "board.conversation_max_bytes"},
		{"conversation_max_bytes: 67108865", "board.conversation_max_bytes"},
	} {
		path := writeConfig(t, "board:\n  "+tc.yaml+"\n")
		_, err := LoadFrom(path)
		require.ErrorContains(t, err, tc.want, tc.yaml)
	}
}

// The example documents the block, every key at its default with its env
// override, commented out: a release older than it would refuse the keys.
func TestExampleConfig_BoardBlock(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "seamless.yaml.example"))
	require.NoError(t, err)
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	require.NotContains(t, "\n"+text, "\nboard:", "the block stays commented out")
	d := DefaultBoard()
	for _, line := range []string{
		"# board:\n",
		"#   rate_per_session: " + itoa(d.RatePerSession) + "\n", "#   # env: SEAMLESS_BOARD_RATE_PER_SESSION\n",
		"#   rate_per_account: " + itoa(d.RatePerAccount) + "\n", "#   # env: SEAMLESS_BOARD_RATE_PER_ACCOUNT\n",
		"#   rate_window: " + d.RateWindow.String() + "\n", "#   # env: SEAMLESS_BOARD_RATE_WINDOW\n",
		"#   max_text_bytes: " + itoa(d.MaxTextBytes) + "\n", "#   # env: SEAMLESS_BOARD_MAX_TEXT_BYTES\n",
		"#   max_typed_bytes: " + itoa(d.MaxTypedBytes) + "\n", "#   # env: SEAMLESS_BOARD_MAX_TYPED_BYTES\n",
		"#   max_refs: " + itoa(d.MaxRefs) + "\n", "#   # env: SEAMLESS_BOARD_MAX_REFS\n",
		"#   max_pending: " + itoa(d.MaxPending) + "\n", "#   # env: SEAMLESS_BOARD_MAX_PENDING\n",
		"#   max_channel_members: " + itoa(d.MaxChannelMembers) + "\n", "#   # env: SEAMLESS_BOARD_MAX_CHANNEL_MEMBERS\n",
		"#   retention: 0\n", "#   # env: SEAMLESS_BOARD_RETENTION\n",
		"#   conversation_max_messages: " + itoa(d.ConversationMaxMessages) + "\n",
		"#   # env: SEAMLESS_BOARD_CONVERSATION_MAX_MESSAGES\n",
		"#   conversation_max_bytes: " + itoa(d.ConversationMaxBytes) + "\n",
		"#   # env: SEAMLESS_BOARD_CONVERSATION_MAX_BYTES\n",
	} {
		require.Contains(t, text, line)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
