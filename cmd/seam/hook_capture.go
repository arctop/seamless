package main

// Client-side captures under peer_auth. With peer_auth on, the daemon runs as
// its own OS account and opens no path a hook names, so the captures that read
// the agent's files -- the session-end findings and token totals, the model
// sniff, plan and subagent capture, the git stamp -- are made here instead:
// `seam hook` runs as the owner, a child of the agent, and reads the same files
// with the same parsers the daemon uses when it may (internal/harvest). What it
// found rides in the hook body under harvest.Field, and the daemon applies it
// through the fences every hook write meets (internal/hooks pushed.go).
//
// It pushes only when server_url names the peer_auth Unix socket. That is the
// one transport whose daemon is certain to want the push: the socket exists
// only under peer_auth (config.PeerSocket), so a unix:// server_url means the
// daemon reads no agent files, and the request it lands on always carries a
// View, which is when the daemon reads the field at all. Learning it any other
// way would cost something the opt-in rule forbids: a probe request per hook,
// a field in the daemon's default responses, or state kept between hooks. On
// an http(s) server_url nothing here runs, and the payload forwarded is the
// agent client's own, byte for byte. (An owner agent on the TCP key under
// peer_auth makes none of these captures, as before; the TCP key never
// reaches a locked project either, and the guide sends such agents to the
// socket.)
//
// One capture rides a request of its own: a flagged session's transcript
// (transcriptJobs), which runs past every hook body's cap. The same rule
// holds for it: it is sent only to the peer_auth socket, and only when the
// daemon's answer names it in a header -- the session's end signal's
// (harvest.TranscriptWantedHeader), carried only for a flagged session, or a
// later hook's (harvest.TranscriptPendingHeader), carried only while this
// caller has a flagged session whose end signal never sent it -- so no probe,
// no default-answer field and no state between hooks is needed. The headers
// are never printed: the agent client reads the reply's body alone. The
// upload itself runs in a detached process (hook_transcript.go), so the hook
// returns at once whatever the transcript's size.
//
// A live Claude Code session's usage rides one too (usageJobs): while the
// Diary is on, the daemon's answer to a prompt or a turn's end -- or to a
// subagent's start or stop, or an edit's usage nudge (hook_nudge.go) -- asks
// for it in a header (harvest.UsageWantedHeader) at most once per its own
// throttle, and a detached `seam hook-usage` reads the transcript and sends
// the rows (hook_usage.go), so the hook waits for none of it. So does the owed usage
// of this caller's conversations that ended without a SessionEnd harvest
// (harvest.UsageOwedHeader, carried only while one is owed), read only inside
// the client's own transcript folder (--owed).

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strconv"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/gitread"
	"github.com/arctop/seamless/internal/harvest"
)

// pushesCaptures reports whether this install's hooks push their captures:
// only when server_url names the peer_auth Unix socket (see the file header).
func pushesCaptures(cfg config.Config) bool {
	return cfg.SocketPath() != ""
}

// captureInput is the tolerant shape of every hook-body field a capture
// reads, across events and both clients. Unknown and absent fields are fine:
// a capture that finds nothing pushes nothing.
type captureInput struct {
	TranscriptPath       string          `json:"transcript_path"`
	CWD                  string          `json:"cwd"`
	Model                string          `json:"model"`
	ToolName             string          `json:"tool_name"`
	ToolInput            json.RawMessage `json:"tool_input"`
	ToolResponse         json.RawMessage `json:"tool_response"`
	AgentID              string          `json:"agent_id"`
	AgentTranscriptPath  string          `json:"agent_transcript_path"`
	LastAssistantMessage string          `json:"last_assistant_message"`
}

// withCapture returns payload with the capture for event added under
// harvest.Field, or payload unchanged when there is nothing to push (the
// event reads no files, they held nothing, or the payload is not a JSON
// object). It never fails the hook: any problem pushes nothing, and the daemon
// then records what it always recorded under peer_auth -- no capture.
func withCapture(ctx context.Context, event, client string, payload []byte, plansDir string) []byte {
	push, ok := buildCapture(ctx, event, client, payload, plansDir)
	if !ok || push.Validate() != nil {
		// A file that parsed into something the daemon would refuse (a negative
		// token count in a malformed transcript): pushing it would only be
		// refused whole there.
		return payload
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(payload, &body); err != nil || body == nil {
		return payload
	}
	raw, err := json.Marshal(push)
	if err != nil {
		return payload
	}
	body[harvest.Field] = raw // replaces anything the agent client sent under the name
	out, err := json.Marshal(body)
	if err != nil {
		return payload
	}
	return out
}

// buildCapture reads what event's capture needs from the agent's own files.
// ok is false when there is nothing to push. An absent --client is Claude
// Code, as it is to the daemon.
func buildCapture(ctx context.Context, event, client string, payload []byte, plansDir string) (harvest.Push, bool) {
	var in captureInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return harvest.Push{}, false
	}
	claude := client == "" || client == hookClientClaudeCode
	push := harvest.Push{Version: harvest.PushVersion}
	switch event {
	case "session-start", "user-prompt-submit":
		// Codex states its model in every payload; Claude Code's is sniffed.
		if !claude || in.Model != "" {
			return harvest.Push{}, false
		}
		push.Model = sniffModel(in.TranscriptPath)
		return push, push.Model != ""
	case "session-end":
		if !claude {
			return harvest.Push{}, false // Codex has no SessionEnd
		}
		push.Findings = harvest.Findings(in.TranscriptPath)
		if h, ok := harvest.ClaudeHarvest(in.TranscriptPath); ok {
			push.Tokens = &h.Totals
			// The usage ledger's rows ride beside the totals they sum to, and
			// the run time beside them. A transcript past the cap pushes its
			// totals alone, which the daemon credits as a client that names
			// no buckets.
			if len(h.Rows) <= harvest.MaxUsageRows {
				push.Usage, push.Run = h.Rows, h.RunWithinCap()
			}
		}
		push.Model = sniffModel(in.TranscriptPath)
		return push, true
	case "stop":
		if claude {
			// Claude Code's turn end pushes nothing: its usage rides the
			// answer's ask (usageJobs), and its findings its SessionEnd.
			return harvest.Push{}, false
		}
		push.Findings = harvest.CodexStopFindings(in.LastAssistantMessage, in.TranscriptPath)
		if usage, ok := harvest.CodexTokens(in.TranscriptPath); ok {
			push.Tokens = &usage
		}
		return push, push.Findings != "" || push.Tokens != nil
	case "post-tool-use":
		if !claude {
			return harvest.Push{}, false
		}
		return planCapture(in, plansDir, push)
	case "permission-request":
		// Presenting reads no file, but the daemon under peer_auth acts only on
		// a push: the bare version says this client makes the captures.
		return push, claude && in.ToolName == "ExitPlanMode"
	case "subagent-start":
		if claude {
			push.Prompt, _, _ = harvest.SubagentTranscript(
				harvest.SubagentTranscriptPath(in.AgentTranscriptPath, in.TranscriptPath, in.AgentID))
		} else {
			push.Prompt = harvest.CodexFirstUserMessage(in.TranscriptPath)
		}
		return push, push.Prompt != ""
	case "subagent-stop":
		if !claude {
			return harvest.Push{}, false // Codex's SubagentStop only heartbeats the parent
		}
		path := harvest.SubagentTranscriptPath(in.AgentTranscriptPath, in.TranscriptPath, in.AgentID)
		if _, err := os.Stat(path); path == "" || err != nil {
			return harvest.Push{}, false // no transcript: nothing to wait for or push
		}
		push.Prompt, push.Report, _ = harvest.AwaitSubagentReport(ctx, path)
		if push.Prompt == "" && push.Report == "" {
			return harvest.Push{}, false
		}
		push.GitHead = gitHead(in.CWD)
		return push, true
	}
	return harvest.Push{}, false
}

// planCapture is the post-tool-use capture: the plan file a Write, Edit or
// MultiEdit wrote, or the one an ExitPlanMode approval names, read under this
// account's own plans dir, with the commit it was written at. An approval
// always pushes (the daemon falls back to the plan text in the payload, or the
// session's draft); an iteration whose file cannot be read pushes nothing.
func planCapture(in captureInput, plansDir string, push harvest.Push) (harvest.Push, bool) {
	var raw string
	switch in.ToolName {
	case "Write", "Edit", "MultiEdit":
		var ti struct {
			FilePath string `json:"file_path"`
		}
		if err := json.Unmarshal(in.ToolInput, &ti); err != nil {
			return harvest.Push{}, false
		}
		raw = ti.FilePath
	case "ExitPlanMode":
		var resp struct {
			FilePath string `json:"filePath"`
		}
		if len(in.ToolResponse) > 0 {
			if err := json.Unmarshal(in.ToolResponse, &resp); err != nil {
				resp.FilePath = ""
			}
		}
		raw = resp.FilePath
	default:
		return harvest.Push{}, false
	}
	push.GitHead = gitHead(in.CWD)
	if path, ok := harvest.PlanFilePath(plansDir, raw); ok {
		push.Plan = &harvest.PlanFile{Basename: harvest.PlanBasename(path)}
		if b, err := os.ReadFile(path); err == nil {
			push.Plan.Content = string(b)
		}
	}
	if in.ToolName == "ExitPlanMode" {
		return push, true
	}
	return push, push.Plan != nil && push.Plan.Content != ""
}

// sniffModel is a Claude Code transcript's last main-thread model, or "" when
// it holds none the daemon would accept.
func sniffModel(transcriptPath string) string {
	if m := harvest.TranscriptModel(transcriptPath); harvest.ValidModel(m) {
		return m
	}
	return ""
}

// gitHead is the commit checked out at cwd, or "" when it is not a full
// commit id (the daemon refuses a push carrying anything else).
func gitHead(cwd string) string {
	if cwd == "" {
		return ""
	}
	if head := gitread.Head(cwd); harvest.ValidGitHead(head) {
		return head
	}
	return ""
}

// transcriptJobs are the `seam hook-transcript` command lines for the
// transcripts the daemon's answer to event asked for: the session's own at its
// end signal (wanted, the payload's transcript_path, when larger than wanted
// bytes), and each pending session a pending header value names (at most
// harvest.MaxPendingPerAnswer, read only inside the client's own transcript
// folder: --named). A value that does not parse is skipped.
func transcriptJobs(o *hookOpts, event string, payload []byte, wanted string, pending []string) [][]string {
	base := []string{"hook-transcript"}
	if o.config != "" {
		base = append(base, "--config", o.config)
	}
	if o.client != "" {
		base = append(base, "--client", o.client)
	}
	job := func(extra ...string) []string { return append(slices.Clone(base), extra...) }
	var jobs [][]string
	if least, err := strconv.ParseInt(wanted, 10, 64); err == nil && least >= 0 && (event == "session-end" || event == "stop") {
		var in struct {
			SessionID      string `json:"session_id"`
			TranscriptPath string `json:"transcript_path"`
		}
		if err := json.Unmarshal(payload, &in); err == nil && in.SessionID != "" && in.TranscriptPath != "" {
			jobs = append(jobs, job("--session-id", in.SessionID, "--path", in.TranscriptPath,
				"--wanted", strconv.FormatInt(least, 10)))
		}
	}
	for _, raw := range pending[:min(len(pending), harvest.MaxPendingPerAnswer)] {
		q, err := url.ParseQuery(raw)
		if err != nil {
			continue
		}
		id, path := q.Get(harvest.TranscriptSessionParam), q.Get(harvest.TranscriptPathParam)
		if id == "" || path == "" {
			continue
		}
		jobs = append(jobs, job("--named", "--session-id", id, "--path", path))
	}
	return jobs
}

// usageAskEvents are the hooks whose answer may ask for the session's usage:
// a prompt, a turn's end, and the hooks that fire inside a turn -- a
// subagent's start or stop, an edit's usage nudge (hook_nudge.go). Each
// payload names the session's id and its main transcript's path. A Codex Stop
// names both too, but usageJobs asks nothing of a Codex session.
var usageAskEvents = []string{"user-prompt-submit", "stop", "subagent-start", "subagent-stop", "post-tool-use"}

// usageJobs are the `seam hook-usage` command lines for the usage the
// daemon's answer asked for, a Claude Code session's only: the session a
// usageAskEvents payload names, read from the transcript it names, when the
// answer to that hook asked (wanted, the harvest.UsageWantedHeader value);
// and each owed conversation an owed header value names (at most
// harvest.MaxPendingPerAnswer, read only inside the client's own transcript
// folder: --owed). A payload naming no session or transcript asks nothing,
// and a value that does not parse is skipped.
func usageJobs(o *hookOpts, event string, payload []byte, wanted string, owed []string) [][]string {
	if o.client != "" && o.client != hookClientClaudeCode {
		return nil
	}
	base := []string{"hook-usage"}
	if o.config != "" {
		base = append(base, "--config", o.config)
	}
	if o.client != "" {
		base = append(base, "--client", o.client)
	}
	job := func(extra ...string) []string { return append(slices.Clone(base), extra...) }
	var jobs [][]string
	if slices.Contains(usageAskEvents, event) && wanted == harvest.UsageWanted {
		var in struct {
			SessionID      string `json:"session_id"`
			TranscriptPath string `json:"transcript_path"`
		}
		if err := json.Unmarshal(payload, &in); err == nil && in.SessionID != "" && in.TranscriptPath != "" {
			jobs = append(jobs, job("--session-id", in.SessionID, "--path", in.TranscriptPath))
		}
	}
	for _, raw := range owed[:min(len(owed), harvest.MaxPendingPerAnswer)] {
		q, err := url.ParseQuery(raw)
		if err != nil {
			continue
		}
		id, path := q.Get(harvest.TranscriptSessionParam), q.Get(harvest.TranscriptPathParam)
		if id == "" || path == "" {
			continue
		}
		jobs = append(jobs, job("--owed", "--session-id", id, "--path", path))
	}
	return jobs
}
