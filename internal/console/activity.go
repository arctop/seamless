package console

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// eventRow is a display-ready projection of one event-log entry.
type eventRow struct {
	ID        string    `json:"id"`
	When      time.Time `json:"ts"`
	Kind      string    `json:"kind"`
	Project   string    `json:"project,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
	ItemID    string    `json:"itemId,omitempty"`
	// ItemIDs are the memories an injection surfaced (capped), so a live client
	// can point at exactly what reached an agent -- the Knowledge sky flares
	// those stars. Only injections carry them.
	ItemIDs []string `json:"itemIds,omitempty"`
	Summary string   `json:"summary"`
	// Times is how many times the feed said the same (collapseRepeats), 0 for
	// once: the row is the newest of them, and Since the time of the oldest.
	Times int       `json:"times,omitempty"`
	Since time.Time `json:"since,omitzero"`
	// Face is the face of the session the row speaks for (agent_face.go), on
	// the feeds that say whose event each is (eventFaces): Now's wire and a
	// project's recent activity.
	Face *bdFace `json:"-"`
}

// eventFaces gives each row of a feed the face of its session, read through
// the request's handle, each session once. A row of no session, or of one
// the handle does not show, keeps none.
func (s *Service) eventFaces(ctx context.Context, rows []eventRow) {
	namer := s.sessionNamer(ctx)
	for i := range rows {
		rows[i].Face = faceIn(namer(rows[i].SessionID))
	}
}

// source is who a feed's row speaks for: its session, else its project's
// part of the server (the gardener, a hook).
func (r eventRow) source() string { return cmp.Or(r.SessionID, "\x00"+r.Project) }

// collapseRepeats folds the rows of a feed, newest first, that say the same
// sentence from the same source into the newest of them, with how many there
// were: one gardener pass over five plans is one line, not five. The rows
// that say something else keep their places.
func collapseRepeats(rows []eventRow) []eventRow {
	type saying struct{ source, kind, summary string }
	at := make(map[saying]int, len(rows))
	out := rows[:0:0]
	for _, r := range rows {
		key := saying{r.source(), r.Kind, r.Summary}
		i, said := at[key]
		if !said {
			at[key] = len(out)
			out = append(out, r)
			continue
		}
		out[i].Times = max(out[i].Times, 1) + 1
		out[i].Since = r.When
	}
	return out
}

// maxRowItemIDs caps the ids an event row carries: a briefing can surface
// dozens of memories, and the sky only needs enough to light a burst.
const maxRowItemIDs = 48

// recentEvents returns the most recent events as display rows.
func (s *Service) recentEvents(ctx context.Context, limit int) ([]eventRow, error) {
	if s.cfg.Events == nil {
		return nil, nil
	}
	evs, err := s.eventLog(ctx).RecentExcluding(ctx, limit, ledgerExcludedKinds...)
	if err != nil {
		return nil, err
	}
	out := make([]eventRow, 0, len(evs))
	for _, e := range evs {
		out = append(out, toEventRow(e))
	}
	return out, nil
}

// recentMishaps returns the latest agent-reported mishaps as recurrence-review
// rows, newest first. Each row is attributed to the
// reporting session's harness and model so the report traces to the exact task.
func (s *Service) recentMishaps(ctx context.Context, limit int) ([]mishapRow, error) {
	if s.cfg.Events == nil {
		return nil, nil
	}
	evs, err := s.eventLog(ctx).ByKinds(ctx, []core.EventKind{core.EventAgentMishap}, "", "", limit)
	if err != nil {
		return nil, err
	}
	sessOf := s.sourceSessionResolver(ctx)
	out := make([]mishapRow, 0, len(evs))
	for _, e := range evs {
		row := mishapRow{
			ID:          e.ID,
			When:        e.TS,
			Project:     e.ProjectSlug,
			SessionID:   e.SessionID,
			Type:        string(mishapTypeOf(e.Payload)),
			Description: snippet(payloadStr(e.Payload, "description"), 160),
		}
		if e.SessionID != "" {
			sess := sessOf(e.SessionID)
			row.Harness, row.Model = harnessOf(sess), sess.Model
		}
		out = append(out, row)
	}
	return out, nil
}

// mishapTypeOf is an agent.mishap payload's recorded type, "" for a report
// that named none (or a value outside core.MishapTypes).
func mishapTypeOf(p map[string]any) core.MishapType {
	if typ := core.MishapType(payloadStr(p, "type")); typ.Valid() {
		return typ
	}
	return ""
}

// ledgerExcludedKinds is the exclusion set for the business ledgers (the Now
// wire, the project workspace's recent list):
// transport-level Interactions noise -- tool.call and hook.prompt live on the
// Interactions screen instead -- and memory.screened, which rides beside every
// write while write screening is on: telemetry for a monitor, not news for
// the owner. What the owner acts on -- a hold, a release, a discard, a marked
// session -- stays in the ledger. The audit surfaces (the Interactions stream,
// the event detail page) keep every kind.
var ledgerExcludedKinds = []core.EventKind{core.EventToolCall, core.EventToolRepeated, core.EventHookPrompt, core.EventMemoryScreened}

func toEventRow(e core.Event) eventRow {
	return eventRow{
		ID:        e.ID,
		When:      e.TS,
		Kind:      string(e.Kind),
		Project:   e.ProjectSlug,
		SessionID: e.SessionID,
		ItemID:    e.ItemID,
		ItemIDs:   rowItemIDs(e),
		Summary:   eventSummary(e),
	}
}

// rowItemIDs lists an injection's surfaced memory ids for the live row.
func rowItemIDs(e core.Event) []string {
	if e.Kind != core.EventInjected {
		return nil
	}
	ids := injectedEventItemIDs(e)
	if len(ids) > maxRowItemIDs {
		ids = ids[:maxRowItemIDs]
	}
	return ids
}

// eventSummary renders a one-line human description of an event from its payload.
func eventSummary(e core.Event) string {
	p := e.Payload
	switch e.Kind {
	case core.EventSessionStarted:
		if ambient, _ := p["ambient"].(bool); ambient {
			return "ambient session started"
		}
		return "session started"
	case core.EventSessionEnded:
		return "session ended"
	case core.EventMemoryWritten:
		// A gardener trigger's apply and undo (add_trigger) say what changed:
		// the undo is a "restored" write, but the memory was never retired.
		if added, _ := p["trigger_added"].(bool); added {
			return "added a trigger to memory " + payloadStr(p, "name")
		}
		if removed, _ := p["trigger_removed"].(bool); removed {
			return "removed a trigger from memory " + payloadStr(p, "name")
		}
		if payloadStr(p, "restored") != "" {
			return "restored memory " + payloadStr(p, "name")
		}
		return "wrote memory " + payloadStr(p, "name")
	case core.EventMemoryRead:
		return "read memory " + payloadStr(p, "name")
	case core.EventMemorySuperseded:
		return "superseded " + payloadStr(p, "name")
	case core.EventMemoryArchived:
		return "archived " + payloadStr(p, "name")
	case core.EventMemoryScreened:
		return screenedSummary(p)
	case core.EventMemoryHeld:
		return "held " + heldWhat(p) + " for review" + codesSuffix(p, "reasons")
	case core.EventMemoryReleased:
		return "released held " + heldWhat(p)
	case core.EventMemoryDiscarded:
		return "discarded held " + heldWhat(p)
	case core.EventSessionTainted:
		if reason := payloadStr(p, "reason"); reason != "" {
			return "session read outside text (" + reason + ")"
		}
		return "session read outside text"
	case core.EventSessionCleared:
		return "outside-text mark cleared by the owner"
	case core.EventSessionFlagged:
		if reason := payloadStr(p, "reason"); reason != "" {
			return "session flagged " + payloadStr(p, "verdict") + ": " + reason
		}
		return "session flagged " + payloadStr(p, "verdict")
	case core.EventSessionUnflagged:
		return "session flag cleared"
	case core.EventSessionTranscript:
		return "transcript " + core.TranscriptCopy(payloadStr(p, "copy")).Explain()
	case core.EventAccessRefused:
		line := "access refused (" + payloadStr(p, "reason") + ")"
		if tool := payloadStr(p, "tool"); tool != "" {
			line += " on " + tool
		}
		return line
	case core.EventCorpusDrift:
		switch payloadStr(p, "change") {
		case store.DriftMissing:
			return payloadStr(p, "item_kind") + " file went missing outside Seamless"
		case store.DriftUnknown:
			return payloadStr(p, "item_kind") + " file appeared outside Seamless; quarantined" + codesSuffix(p, "verdicts")
		}
		return payloadStr(p, "item_kind") + " file changed outside Seamless; quarantined" + codesSuffix(p, "verdicts")
	case core.EventCorpusReviewed:
		return fmt.Sprintf("reviewed the corpus: %d safe, %d flagged", payloadInt(p, "safe"), payloadInt(p, "flagged"))
	case core.EventCorpusConfirmed:
		if payloadStr(p, "via") == "drift" {
			return "owner accepted a " + payloadStr(p, "item_kind") + " changed outside Seamless"
		}
		return "owner marked a flagged " + payloadStr(p, "item_kind") + " safe"
	case core.EventLockdownChanged:
		if on, _ := p["on"].(bool); on {
			return "lockdown on (" + payloadStr(p, "source") + ")"
		}
		return "lockdown off (" + payloadStr(p, "source") + ")"
	case core.EventConsoleLockChanged:
		return lockChangedSummary(p)
	case core.EventConsoleLockFailed:
		return lockFailedSummary(p)
	case core.EventAccessRevoked:
		return accessRevokedSummary(p)
	case core.EventAccessExpired:
		line := "an agent tab's grant ran its length"
		if account := payloadStr(p, "account"); account != "" {
			line += " (" + account + ")"
		}
		return line
	case core.EventAccessUnanchored:
		return "text answered to process " + payloadStr(p, "process") + " with no agent program above it (" + payloadStr(p, "tool") + ")"
	case core.EventAccessReachChanged:
		return reachChangedSummary(p)
	case core.EventProjectIsolationChanged:
		line := "isolation " + payloadStr(p, "from") + " -> " + payloadStr(p, "to")
		if parent := payloadStr(p, "parent"); parent != "" {
			line += "; detached from " + parent
		}
		return line
	case core.EventFamilyChanged:
		// Ids and hashes only, as the event holds: the change's kind, never
		// the family or its members.
		line := "family change: " + payloadStr(p, "kind")
		if release, _ := p["release"].(bool); release {
			line += " (a release)"
		}
		if proof := payloadStr(p, "proof"); proof != "" {
			line += ", " + proof
		}
		return line
	case core.EventTaskApproved:
		return "approved task " + shortID(e.ItemID) + " at " + shortHash(payloadStr(p, "hash"))
	case core.EventRepoMoved:
		if path := payloadStr(p, "new_path"); path != "" {
			return "repo moved to " + path + "; project adopted"
		}
		return "repo moved; project adopted"
	case core.EventNoteWritten:
		if deleted, _ := p["deleted"].(bool); deleted {
			return "deleted note " + payloadStr(p, "slug")
		}
		return "wrote note " + shownTitle(payloadStr(p, "title"))
	case core.EventNoteRead:
		// A read names its note by slug rather than the title the write side
		// records: the tool takes an id or a slug, so the title is not
		// necessarily in hand when the event is written.
		if slug := payloadStr(p, "slug"); slug != "" {
			return "read note " + slug
		}
		return "read note"
	case core.EventFavoriteChanged:
		verb := "starred"
		if fav, _ := p["favorite"].(bool); !fav {
			verb = "unstarred"
		}
		return verb + " " + payloadStr(p, "kind") + " " + payloadStr(p, "id")
	case core.EventTrialRecorded:
		return "recorded trial " + shownTitle(payloadStr(p, "title"))
	case core.EventMemoryFirstReuse:
		// The momentum payoff line: the ideation copy, verbatim shape.
		line := strings.TrimSpace(payloadStr(p, "kind") + " " + payloadStr(p, "name"))
		if line == "" {
			line = "a memory"
		}
		return line + " just paid off for the first time"
	case core.EventProjectStage:
		if stage := payloadStr(p, "stage"); stage != "" {
			return "matured to " + stage
		}
		return "maturity stage reached"
	case store.EventMishapsReviewed:
		if n := payloadInt(p, "reports"); n > 0 {
			return "marked " + plural(n, "mishap report", "mishap reports") + " reviewed"
		}
		return "marked the mishaps reviewed"
	case store.EventMilestoneReached:
		// The milestone line is the payload's claim, verbatim: the mint wrote
		// the exact judged sentence ("100 memories written in seamless") and
		// the real count behind it, so rephrasing here would un-judge it.
		if claim := payloadStr(p, "claim"); claim != "" {
			return claim
		}
		return "milestone reached"
	case core.EventRecordBroken:
		if label := payloadStr(p, "label"); label != "" {
			if n := payloadInt(p, "n"); n != 0 {
				return fmt.Sprintf("new record: %s (%d)", label, n)
			}
			return "new record: " + label
		}
		return "personal record broken"
	case eventFeaturesChanged:
		if reset, _ := p["reset"].(bool); reset {
			return "optional features reset to the file configuration"
		}
		return "optional features changed" + featureStateSuffix(p)
	case core.EventInjectedTextDays:
		return "text given to agents kept " + injectedTextFor(payloadInt(p, "days")) + ", before " + injectedTextFor(payloadInt(p, "was_days"))
	case eventLevelChanged:
		return levelChangeSummary(p)
	case core.EventUpdateAvailable:
		return updateAvailableSummary(p)
	case core.EventUpdateApplied:
		return updateAppliedSummary(p)
	case core.EventUpdateStarted:
		return updateStartedSummary(p)
	case core.EventUpdateFailed:
		return updateFailedSummary(p)
	case core.EventBackupCreated, core.EventBackupFailed, core.EventBackupDeleted,
		core.EventBackupRestored, core.EventBackupRestoreFailed:
		return backupEventSummary(e)
	case core.EventTaskTransition:
		switch {
		case blockersRemovedOnly(p):
			return "task: removed " + plural(len(payloadStrList(p, "removed_depends_on")), "blocker", "blockers")
		case statusUnmoved(p):
			return "task updated"
		}
		// The status it moved to, in the one task vocabulary (taskwords.go):
		// the event knows the status and nothing else, so "in progress",
		// never the stored "in_progress".
		if to := payloadStr(p, "to"); to != "" {
			return "task -> " + statusWord(to).Text
		}
		return "task transition"
	case core.EventRuleMatched:
		return ruleMatchedSummary(p)
	case core.EventInjected:
		if hook := payloadStr(p, "hook"); hook != "" {
			return hook + ": context reached the agent"
		}
		return "context reached the agent"
	case core.EventGardenerAction:
		return gardenerSummary(p)
	case core.EventToolCall:
		label := "tool " + payloadStr(p, "tool")
		if isErr, _ := p["is_error"].(bool); isErr {
			label += " failed"
		}
		return label
	case core.EventToolRepeated:
		return "tool " + payloadStr(p, "tool") + " " + repeatedWords(p)
	case core.EventHookPrompt:
		return "prompt (no recall match)"
	case core.EventAgentMishap:
		desc := payloadStr(p, "description")
		if typ := mishapTypeOf(p); typ != "" {
			// A report relayed for a subagent keeps who it is about, which
			// MishapText takes off with the prefix.
			if who := payloadStr(p, "attribution"); who != "" {
				return "mishap (" + string(typ) + ", for " + who + "): " + snippet(core.MishapText(desc, typ), 120)
			}
			return "mishap (" + string(typ) + "): " + snippet(core.MishapText(desc, typ), 120)
		}
		return "mishap: " + snippet(desc, 120)
	case core.EventPlanCaptured:
		s := "captured plan " + payloadStr(p, "basename")
		if it := payloadInt(p, "iteration"); it != 0 {
			s += fmt.Sprintf(" (iter %d)", it)
		}
		return s
	case core.EventPlanPresented:
		return "presented plan " + payloadStr(p, "basename")
	case core.EventPlanApproved:
		return "approved plan " + payloadStr(p, "basename")
	case core.EventPlanShipped:
		line := "shipped plan " + payloadStr(p, "plan")
		if n := payloadInt(p, "steps"); n > 0 {
			line += " (" + plural(n, "step", "steps") + ")"
		}
		return line
	case core.EventSubagentCaptured:
		if at := payloadStr(p, "agent_type"); at != "" {
			return "cached subagent (" + at + ")"
		}
		return "cached subagent"
	default:
		// The name a reader sees, never the code's: a row that draws the
		// label beside it then leaves the sentence out.
		return strings.ToLower(evtLabel(string(e.Kind)))
	}
}

// lockChangedSummary is a console lock change's line: which way it went, how
// it was proven, and the access a new lock ended.
func lockChangedSummary(p map[string]any) string {
	line := "project locked"
	if payloadStr(p, "action") == string(approval.LockActionRemove) {
		line = "console lock removed"
	}
	switch payloadStr(p, "proof") {
	case approval.ProofPasskey:
		line += " with a passkey"
	case lockProofImport:
		line += " by an import"
	}
	if ended := endedAccess(p); ended != "" {
		line += "; ended " + ended
	}
	return line
}

// lockProofImport is the proof an archive import records for a lock it
// carried in or took out (internal/archive).
const lockProofImport = "import"

// lockFailReasons say why a console lock change failed, by the reason it
// records (approval.FinishLockChange).
var lockFailReasons = map[string]string{
	approval.LockFailMismatch:   "its approval was sent for another project or direction",
	approval.LockFailAssertion:  "the passkey's answer did not verify",
	approval.LockFailCredential: "a passkey that is not enrolled answered",
	approval.LockFailCounter:    "the passkey's counter did not move on, as a cloned key's does not",
	approval.LockFailRace:       "another use of the same passkey was recorded first",
	approval.LockFailState:      "the project changed after it began",
	approval.LockFailError:      "the daemon could not finish it",
}

// lockFailedSummary is a failed console lock change's line.
func lockFailedSummary(p map[string]any) string {
	what := "lock"
	if payloadStr(p, "action") == string(approval.LockActionRemove) {
		what = "lock removal"
	}
	reason := payloadStr(p, "reason")
	why, ok := lockFailReasons[reason]
	if !ok {
		why = reason
	}
	return "console " + what + " failed: " + why
}

// accessRevokedSummary is the line for agents' or browsers' access ended
// early, and why.
func accessRevokedSummary(p map[string]any) string {
	ended := endedAccess(p)
	if ended == "" {
		ended = "access"
	}
	line := "ended " + ended + " early"
	switch reason := payloadStr(p, "reason"); reason {
	case store.LeaseRevokedLocked:
		line += ": the project was locked"
	case store.LeaseRevokedSessionEnded:
		line += ": its session ended"
	case store.LeaseRevokedOwner:
		line += ": the owner revoked it"
	case store.LeaseRevokedDevice:
		line += ": its device was revoked"
	case "":
	default:
		line += " (" + reason + ")"
	}
	return line
}

// endedAccess lists the access counts a payload carries, as words.
func endedAccess(p map[string]any) string {
	var parts []string
	for _, c := range []struct{ key, one, many string }{
		{"leases", "agent lease", "agent leases"},
		{"grants", "read grant", "read grants"},
		{"unlocks", "browser unlock", "browser unlocks"},
	} {
		if n := payloadInt(p, c.key); n > 0 {
			parts = append(parts, plural(n, c.one, c.many))
		}
	}
	return strings.Join(parts, ", ")
}

func payloadStr(p map[string]any, key string) string {
	if p == nil {
		return ""
	}
	if v, ok := p[key].(string); ok {
		return v
	}
	return ""
}

// payloadInt reads a numeric payload field as an int, 0 when absent: a live
// SSE event carries the in-process int, a row read back from the DB carries
// JSON's float64.
func payloadInt(p map[string]any, key string) int {
	switch v := p[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// levelChangeSummary renders a level_changed payload as one ledger line. A
// payload missing its levels says less rather than inventing one.
func levelChangeSummary(p map[string]any) string {
	from, to := payloadStr(p, "from"), payloadStr(p, "to")
	if reset, _ := p["reset"].(bool); reset {
		if to != "" {
			return "console level reset to the file configuration (" + to + ")"
		}
		return "console level reset to the file configuration"
	}
	switch {
	case from != "" && to != "":
		return "console level " + from + " -> " + to
	case to != "":
		return "console level set to " + to
	default:
		return "console level changed"
	}
}

// featureStateSuffix renders a features_changed payload's per-feature state as
// " (research on, ... off)", in registry order so the line reads the same way
// every time. An empty or unreadable map contributes nothing rather than an
// invented state.
func featureStateSuffix(p map[string]any) string {
	state := payloadMap(p, "features")
	if len(state) == 0 {
		return ""
	}
	var parts []string
	for _, f := range features.Registry() {
		on, ok := state[string(f.Key)].(bool)
		if !ok {
			continue
		}
		word := "off"
		if on {
			word = "on"
		}
		parts = append(parts, string(f.Key)+" "+word)
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// payloadMap reads a nested object field from a payload map (nil if absent).
func payloadMap(p map[string]any, key string) map[string]any {
	if p == nil {
		return nil
	}
	if v, ok := p[key].(map[string]any); ok {
		return v
	}
	return nil
}

// payloadList reads an array-of-objects field from a payload map (nil if absent),
// e.g. a consolidate proposal's "sources".
func payloadList(p map[string]any, key string) []map[string]any {
	if p == nil {
		return nil
	}
	raw, ok := p[key].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		if obj, ok := v.(map[string]any); ok {
			out = append(out, obj)
		}
	}
	return out
}

// proposalWork names what a gardener proposal kind would do, as the object of
// "proposed" / "applied" (store.ProposalKinds). An unlisted kind is spelled out.
var proposalWork = map[string]string{
	store.ProposalMerge:        "merging duplicate memories",
	store.ProposalArchive:      "archiving a memory",
	store.ProposalDigest:       "a digest",
	store.ProposalConsolidate:  "consolidating memories",
	store.ProposalReproject:    "moving a memory to another project",
	store.ProposalSplit:        "splitting a project",
	store.ProposalAbandonPlan:  "settling a stale plan as abandoned",
	store.ProposalMemoryWanted: "filling a knowledge gap",
	store.ProposalToolError:    "fixing a recurring tool error",
	store.ProposalRekind:       "re-kinding a memory",
	store.ProposalShipPlan:     "settling a plan as shipped",
	store.ProposalRelocate:     "relocating a memory",
	store.ProposalMergePlans:   "merging duplicate plans",

	// The work record's kinds.
	store.ProposalStaleTask:  "settling a stale task",
	store.ProposalSettlePlan: "settling a stalled plan",

	// Tool-time rules.
	store.ProposalAddTrigger: "adding a trigger to a memory",
}

// proposalDone says what applying a gardener proposal kind did, as a past
// tense phrase of its own: "applied archiving a memory" read badly, so an
// applied proposal reads "archived a memory". An unlisted kind reads
// "applied a <kind> proposal".
var proposalDone = map[string]string{
	store.ProposalMerge:        "merged duplicate memories",
	store.ProposalArchive:      "archived a memory",
	store.ProposalDigest:       "wrote a digest",
	store.ProposalConsolidate:  "consolidated memories",
	store.ProposalReproject:    "moved a memory to another project",
	store.ProposalSplit:        "split a project",
	store.ProposalAbandonPlan:  "settled a stale plan as abandoned",
	store.ProposalMemoryWanted: "filled a knowledge gap",
	store.ProposalToolError:    "fixed a recurring tool error",
	store.ProposalRekind:       "re-kinded a memory",
	store.ProposalShipPlan:     "settled a plan as shipped",
	store.ProposalRelocate:     "relocated a memory",
	store.ProposalMergePlans:   "merged duplicate plans",

	// The work record's kinds.
	store.ProposalStaleTask:  "settled a stale task",
	store.ProposalSettlePlan: "settled a stalled plan",

	// Tool-time rules.
	store.ProposalAddTrigger: "added a trigger to a memory",
}

// gardenerSummary says what the gardener did, in words: the ledger reads
// "proposed archiving a memory", not "gardener propose (archive)".
func gardenerSummary(p map[string]any) string {
	kind := payloadStr(p, "kind")
	work, ok := proposalWork[kind]
	if !ok {
		work = "a proposal"
		if kind != "" {
			work = "a " + strings.ReplaceAll(kind, "_", " ") + " proposal"
		}
	}
	switch action := payloadStr(p, "action"); action {
	case "propose":
		return "proposed " + work
	case "apply":
		if done, ok := proposalDone[kind]; ok {
			return done
		}
		return "applied " + work
	case "dismiss":
		return "dismissed a proposal"
	case "settle":
		return "settled a moot proposal: " + payloadStr(p, "reason")
	case "hide":
		return "hid a proposal forever"
	case "unhide":
		return "lifted a hidden proposal pattern"
	case "undo_apply":
		return "undid " + work
	case "undo_reject":
		return "reopened a decided proposal"
	case "request":
		if text := payloadStr(p, "text"); text != "" {
			return "took a request: " + text
		}
		return "took a cleanup request"
	case "split":
		if src := payloadStr(p, "source"); src != "" {
			return "planned a split of " + src
		}
		return "planned a project split"
	case "retarget":
		if to := payloadStr(p, "to"); to != "" {
			return "retargeted a move to " + to
		}
		return "retargeted a move"
	case "swap":
		return "swapped which memory a merge keeps"
	case gardener.ActionTrimInjectedText:
		return "removed the text of " + plural(payloadInt(p, "deliveries"), "old delivery", "old deliveries") + " to agents"
	case "utility_armed":
		if proj := payloadStr(p, "project"); proj != "" {
			return "armed ranking by use for " + proj
		}
		return "armed ranking by use"
	case "digest_note":
		return "wrote digest " + shownTitle(payloadStr(p, "title"))
	case "undo_digest_note":
		return "withdrew digest " + shownTitle(payloadStr(p, "title"))
	case "":
		return "gardener activity"
	default:
		return "gardener " + strings.ReplaceAll(action, "_", " ")
	}
}

// screenedSummary renders a memory.screened event: the verdict codes, never
// the text they matched (the event carries none).
func screenedSummary(p map[string]any) string {
	what := heldWhat(p)
	if held, _ := p["held"].(bool); held {
		return "screened " + what + ": held" + codesSuffix(p, "verdicts")
	}
	if codes := codesSuffix(p, "verdicts"); codes != "" {
		return "screened " + what + ": recorded" + codes
	}
	return "screened " + what + ": clean"
}

// heldWhat names the item a screening event is about by its kinds alone.
func heldWhat(p map[string]any) string {
	what := payloadStr(p, "item_kind")
	if kind := payloadStr(p, "kind"); kind != "" {
		what = kind + " " + what
	}
	if op := payloadStr(p, "op"); op == "delete" {
		what += " delete"
	} else if op == "gardener" {
		what += " gardener apply"
	}
	if what == "" {
		return "write"
	}
	return what
}

// codesSuffix renders a payload's code list as " (a, b)", or "".
func codesSuffix(p map[string]any, key string) string {
	raw, _ := p[key].([]any)
	codes := make([]string, 0, len(raw))
	for _, c := range raw {
		if s, ok := c.(string); ok && s != "" {
			codes = append(codes, s)
		}
	}
	if len(codes) == 0 {
		return ""
	}
	return " (" + strings.Join(codes, ", ") + ")"
}

// reachChangedSummary is an access.reach_changed line: the entry's account,
// the list and how many projects it names now, never the slugs (a list names
// fenced projects, and the activity stream is shown whole).
func reachChangedSummary(p map[string]any) string {
	line := "restricted " + payloadStr(p, "entry_account") + ": " + payloadStr(p, "list") + " list "
	old, nw := payloadStrList(p, "old"), payloadStrList(p, "new")
	widened := slices.ContainsFunc(nw, func(s string) bool { return !slices.Contains(old, s) })
	switch {
	case payloadBool(p, "baseline"):
		line += "recorded"
	case widened:
		line += "widened"
	default:
		line += "narrowed"
	}
	return line + fmt.Sprintf(" (%d -> %d projects)", len(old), len(nw))
}
