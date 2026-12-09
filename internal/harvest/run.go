package harvest

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// Run time: how long a Claude Code session was working, read from the same
// pass over its transcripts as its token usage (ClaudeHarvest). A session is
// working while its model or one of its tools runs for it; it is not while it
// waits on a person or on nothing.
//
// A transcript is a stream of timestamped lines, and the time between two of
// them counts when a turn is open at the first and the second is evidence
// that work went on until it: a model message, a tool's result, a compaction.
// So a long tool run counts (its result is the evidence), and idle never does:
// the gap before a prompt ends at the prompt, which is no evidence of work.
// Neither do the hooks a turn ends with: a Stop hook may wait on anything.
//
//   - A turn opens at a user line -- a prompt, a background task's
//     notification, a message from another agent -- or at a tool's result,
//     and closes at a model message that ends the turn (any stop reason but
//     tool_use or pause_turn), at the stop hooks' summary or the turn's
//     duration line, at a synthetic message (an API error, a reply to an
//     interruption), and at "[Request interrupted by user".
//   - A wait on a person inside a turn does not count: the time before a
//     tool's result when a person decided its permission (its
//     permissionDecision's source starts with "user"), and before the answer
//     to a tool that asks the person (AskUserQuestion, ExitPlanMode). Nothing
//     records when the person answered, so the tool's own run after that is
//     left out with the wait.
//   - Each subagent's transcript is read the same way, and its time joins the
//     session's: the union, so a subagent at work during the agent's own turn
//     adds nothing, and one working in the background adds its time.
//   - A background command (a result carrying toolUseResult.backgroundTaskId)
//     counts from its launch to the task notification that says it completed
//     or failed. One that was killed or stopped never reports an end of its
//     own, so it never counts: a dev server left running is no work. The
//     time only background commands account for is kept apart
//     (core.RunBucket.Background), and the Diary's busy time leaves it out:
//     one that ends on its own is as often a wait (a poll for a deploy,
//     `seam task wait`) as work, and nothing here tells them apart.
//
// Claude Code's own turn_duration lines are not used: a turn that a task
// notification or another agent's message opened can report a duration
// reaching back over earlier turns and the idle between them.

// waitTools are the tools whose result is a person's answer: the time before
// it is a wait on that person.
var waitTools = []string{"AskUserQuestion", "ExitPlanMode"}

// interruptMarker opens the user line Claude Code writes when the person
// interrupts a turn.
var interruptMarker = []byte("[Request interrupted by user")

// taskNotification matches each task in a background task's notification:
// the tool use that launched it and the status it ended with.
var taskNotification = regexp.MustCompile(`(?s)<tool-use-id>([^<]+)</tool-use-id>.*?<status>([^<]+)</status>`)

// runEnded are the statuses a background command reports when it ended on its
// own: its run counts.
var runEnded = []string{"completed", "failed"}

// span is one stretch of run time.
type span struct{ from, to time.Time }

// runFold is one session's run time as ClaudeHarvest reads it, across every
// file it folds in: the spans of the turns and subagents (work), and of the
// background commands (background).
type runFold struct {
	work, background []span
}

// runFile is one transcript file's reading: the session's own (main, whose
// sidechain lines -- a subagent's turns, in the releases that kept them there
// -- are passed over: the agent's own wait on the subagent counts them) or
// one subagent's.
type runFile struct {
	fold *runFold
	main bool
	// open is set while a turn is open; prev is the latest time a line
	// carried (has once one did); last is the id of the latest model message.
	open bool
	prev time.Time
	has  bool
	last string
	// waits are the tool uses whose result is a person's answer; launched,
	// each background command's launch, by the tool use that started it.
	waits    map[string]bool
	launched map[string]time.Time
}

func newRunFile(fold *runFold, main bool) *runFile {
	return &runFile{fold: fold, main: main, waits: map[string]bool{}, launched: map[string]time.Time{}}
}

// runBlock is one block of a line's message content, as the run reading takes
// it: decoded only when a line needs its blocks.
type runBlock struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	ToolUseID string `json:"tool_use_id"`
	Text      string `json:"text"`
}

// line reads one decoded line (e) of the file, its raw bytes beside it.
func (r *runFile) line(e *usageEntry, raw []byte) {
	if r.main && e.IsSidechain {
		return
	}
	at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	if err != nil {
		return
	}
	switch e.Type {
	case "assistant":
		r.assistant(e, raw, at)
	case "user":
		r.user(e, raw, at)
	case "system":
		switch e.Subtype {
		case "compact_boundary":
			r.count(at)
		case "stop_hook_summary", "turn_duration":
			r.open = false
		}
	}
	if !r.has || at.After(r.prev) {
		r.prev, r.has = at, true
	}
}

// count counts the time since the previous line as work, when a turn is open.
func (r *runFile) count(at time.Time) {
	if r.open && r.has && at.After(r.prev) {
		r.fold.work = append(r.fold.work, span{r.prev, at})
	}
}

func (r *runFile) assistant(e *usageEntry, raw []byte, at time.Time) {
	if e.Message.Model == syntheticModel {
		r.open = false
		return
	}
	// One model message is written as several lines: its later lines count
	// whatever its first one's stop reason closed.
	if e.Message.ID != "" && e.Message.ID == r.last {
		r.open = true
	}
	r.count(at)
	r.last = e.Message.ID
	if bytes.Contains(raw, []byte(`"AskUserQuestion"`)) || bytes.Contains(raw, []byte(`"ExitPlanMode"`)) {
		for _, b := range contentBlocks(raw) {
			if b.Type == "tool_use" && b.ID != "" && slices.Contains(waitTools, b.Name) {
				r.waits[b.ID] = true
			}
		}
	}
	stop := ""
	if e.Message.StopReason != nil {
		stop = *e.Message.StopReason
	}
	r.open = stop == "" || stop == "tool_use" || stop == "pause_turn"
}

func (r *runFile) user(e *usageEntry, raw []byte, at time.Time) {
	if bytes.Contains(raw, []byte(`"type":"tool_result"`)) {
		wait := e.PermissionDecision != nil && strings.HasPrefix(e.PermissionDecision.Source, "user")
		background := bytes.Contains(raw, []byte(`"backgroundTaskId"`))
		var blocks []runBlock
		if len(r.waits) > 0 || background {
			blocks = contentBlocks(raw)
		}
		for _, b := range blocks {
			if b.Type == "tool_result" && r.waits[b.ToolUseID] {
				wait = true
				delete(r.waits, b.ToolUseID)
			}
		}
		if !wait {
			r.count(at)
		}
		if background && backgroundTaskID(raw) != "" {
			for _, b := range blocks {
				if b.Type == "tool_result" && b.ToolUseID != "" {
					r.launched[b.ToolUseID] = at
				}
			}
		}
		r.open = true
		return
	}
	r.open = !bytes.Contains(raw, interruptMarker)
	if len(r.launched) > 0 && bytes.Contains(raw, []byte("<task-notification>")) {
		for _, m := range taskNotification.FindAllStringSubmatch(promptText(raw), -1) {
			id, status := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
			from, ok := r.launched[id]
			if !ok {
				continue
			}
			delete(r.launched, id)
			if slices.Contains(runEnded, status) && at.After(from) {
				r.fold.background = append(r.fold.background, span{from, at})
			}
		}
	}
}

// contentBlocks decodes a line's message content as blocks; a content that is
// a string, or does not decode, has none.
func contentBlocks(raw []byte) []runBlock {
	var l struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &l); err != nil || len(l.Message.Content) == 0 || l.Message.Content[0] != '[' {
		return nil
	}
	var blocks []runBlock
	if err := json.Unmarshal(l.Message.Content, &blocks); err != nil {
		return nil
	}
	return blocks
}

// promptText is a user line's text: its content when that is a string, else
// its text blocks joined.
func promptText(raw []byte) string {
	var l struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &l); err != nil || len(l.Message.Content) == 0 {
		return ""
	}
	if l.Message.Content[0] == '"' {
		var s string
		if err := json.Unmarshal(l.Message.Content, &s); err != nil {
			return ""
		}
		return s
	}
	var b strings.Builder
	for _, blk := range contentBlocks(raw) {
		if blk.Type == "text" {
			b.WriteString(blk.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// backgroundTaskID is a tool result's background task id, "" when it names
// none.
func backgroundTaskID(raw []byte) string {
	var l struct {
		ToolUseResult json.RawMessage `json:"toolUseResult"`
	}
	if err := json.Unmarshal(raw, &l); err != nil || len(l.ToolUseResult) == 0 || l.ToolUseResult[0] != '{' {
		return ""
	}
	var r struct {
		BackgroundTaskID string `json:"backgroundTaskId"`
	}
	if err := json.Unmarshal(l.ToolUseResult, &r); err != nil {
		return ""
	}
	return strings.TrimSpace(r.BackgroundTaskID)
}

// buckets is the session's run time by quarter-hour: the union of every span,
// and the part of it the work spans leave to background commands alone,
// rounded to whole seconds. A bucket with under half a second is left out.
func (f *runFold) buckets() []core.RunBucket {
	work := mergeSpans(f.work)
	all := mergeSpans(append(slices.Clone(f.work), f.background...))
	allMS, workMS := bucketMillis(all), bucketMillis(work)
	out := make([]core.RunBucket, 0, len(allMS))
	for b, ms := range allMS {
		secs := int((ms + 500) / 1000)
		if secs <= 0 {
			continue
		}
		bg := int((ms - workMS[b] + 500) / 1000)
		out = append(out, core.RunBucket{
			Bucket:     time.Unix(b, 0).UTC(),
			Seconds:    min(secs, core.RunBucketSeconds),
			Background: max(0, min(bg, secs, core.RunBucketSeconds)),
		})
	}
	slices.SortFunc(out, func(a, b core.RunBucket) int { return a.Bucket.Compare(b.Bucket) })
	return out
}

// mergeSpans is spans' union: sorted, each overlap or touch merged.
func mergeSpans(spans []span) []span {
	s := slices.Clone(spans)
	slices.SortFunc(s, func(a, b span) int { return a.from.Compare(b.from) })
	var out []span
	for _, x := range s {
		if !x.to.After(x.from) {
			continue
		}
		if n := len(out); n > 0 && !x.from.After(out[n-1].to) {
			if x.to.After(out[n-1].to) {
				out[n-1].to = x.to
			}
			continue
		}
		out = append(out, x)
	}
	return out
}

// bucketMillis splits disjoint spans at the quarter-hours and sums each
// bucket's milliseconds, keyed by the bucket's start (Unix seconds).
func bucketMillis(spans []span) map[int64]int64 {
	out := map[int64]int64{}
	for _, s := range spans {
		for from := s.from; from.Before(s.to); {
			start := core.UsageBucketStart(from)
			end := start.Add(core.UsageBucketWidth)
			to := s.to
			if end.Before(to) {
				to = end
			}
			out[start.Unix()] += to.Sub(from).Milliseconds()
			from = to
		}
	}
	return out
}
