package main

// The edit's usage nudge (harvest.UsageLiveHeader). Claude Code fires
// PostToolUse on every Write, Edit and MultiEdit, and the hook sends none of
// them on unless it is a plan capture (shouldForwardPostToolUse). A turn can
// run for hours on one prompt, though, and while the Diary is on the daemon
// keeps a conversation's usage current only when a hook reaches it. So at
// most once per harvest.UsageNudgeInterval for a session, an edit sends a
// nudge instead: a post-tool-use body holding only the session's id, its
// transcript's path and the event's name. No tool name, no file path, no
// content: what the agent edited never leaves the computer.
//
// The interval is kept here, one marker file a session in seam's cache folder
// (usage-nudge/<session id>), whose modification time is when the session's
// next nudge may go. A nudge moves it on by the interval before it is sent,
// and an answer that says the daemon keeps none of this conversation's usage
// (harvest.UsageLiveOff: the Diary is off, or nothing can read it) moves it on
// by harvest.UsageNudgeOffInterval. A marker that cannot be read or written
// sends nothing: without the interval every edit would reach the daemon.
// Markers a day past their time are removed when a session's first one is
// made.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/arctop/seamless/internal/harvest"
)

// usageNudgeDirName is the markers' folder in seam's cache folder
// (seamCacheDir). cmd/seamlessd's uninstall --purge removes it, by a copy of
// the name a test keeps the same.
const usageNudgeDirName = "usage-nudge"

// usageNudgeStale is how long past its time a marker is kept: a session quiet
// that long is over, or nudges again as if new.
const usageNudgeStale = 24 * time.Hour

// usageNudgeSession is the shape of a session id a marker may be named by:
// Claude Code's are UUIDs. Anything else sends no nudge.
var usageNudgeSession = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// usageNudge is a nudge the hook may send: its body, and the marker that
// keeps its session's interval.
type usageNudge struct {
	body   []byte
	marker string
}

// usageNudgeFor decides whether this post-tool-use payload, which the plan
// pre-filter dropped, sends a nudge at now, and claims the session's interval
// when it does. dir is the markers' folder ("" sends none). Only Claude
// Code's Write, Edit and MultiEdit nudge (an absent --client is Claude Code),
// and only for a payload naming a session and its transcript.
func usageNudgeFor(client string, payload []byte, dir string, now time.Time) (usageNudge, bool) {
	if (client != "" && client != hookClientClaudeCode) || dir == "" {
		return usageNudge{}, false
	}
	var in struct {
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
		ToolName       string `json:"tool_name"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || in.TranscriptPath == "" || !usageNudgeSession.MatchString(in.SessionID) {
		return usageNudge{}, false
	}
	switch in.ToolName {
	case "Write", "Edit", "MultiEdit":
	default:
		return usageNudge{}, false
	}
	marker := filepath.Join(dir, in.SessionID)
	if !claimUsageNudge(dir, marker, now) {
		return usageNudge{}, false
	}
	body, err := json.Marshal(map[string]string{
		"session_id":      in.SessionID,
		"transcript_path": in.TranscriptPath,
		"hook_event_name": "PostToolUse",
	})
	if err != nil {
		return usageNudge{}, false
	}
	return usageNudge{body: body, marker: marker}, true
}

// claimUsageNudge reports whether the session's marker lets a nudge go at
// now, and moves the marker on by harvest.UsageNudgeInterval when it does. A
// marker it cannot read or write lets none go.
func claimUsageNudge(dir, marker string, now time.Time) bool {
	st, err := os.Lstat(marker)
	switch {
	case err == nil && !st.Mode().IsRegular():
		return false
	case err == nil && now.Before(st.ModTime()):
		return false
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return false
	case err != nil:
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return false
		}
		pruneUsageNudges(dir, now)
		f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return false // another of this session's hooks made it first
		}
		if err := f.Close(); err != nil {
			return false
		}
	}
	return holdUsageNudge(marker, now.Add(harvest.UsageNudgeInterval))
}

// holdUsageNudge sets when the session's next nudge may go.
func holdUsageNudge(marker string, until time.Time) bool {
	return os.Chtimes(marker, until, until) == nil
}

// pruneUsageNudges removes the markers more than usageNudgeStale past their
// time. A marker it cannot remove stays; nothing else in dir is touched.
func pruneUsageNudges(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !usageNudgeSession.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < usageNudgeStale {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name())) //nolint:errcheck // best effort: a marker left behind costs a few bytes
	}
}

// defaultUsageNudgeDir is the markers' folder when hookOpts names none: seam's
// cache folder's. A variable so the package's tests can make sure no test
// ever writes the real one (TestMain).
var defaultUsageNudgeDir = usageNudgeDir

// usageNudgeDir is the markers' folder, "" when there is no cache folder.
func usageNudgeDir() string {
	dir, err := seamCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, usageNudgeDirName)
}

// answered reads the daemon's answer to the nudge: one that says it keeps
// none of this conversation's usage holds the session's next nudge back for
// harvest.UsageNudgeOffInterval.
func (n usageNudge) answered(live string, now time.Time) {
	if live == harvest.UsageLiveOff {
		holdUsageNudge(n.marker, now.Add(harvest.UsageNudgeOffInterval))
	}
}
