package gardener

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/lifecycle"
	"github.com/arctop/seamless/internal/store"
)

// The add_trigger proposal: give a memory one warn trigger (tool-time rules,
// the tool_rules optional feature), whose pattern and message the payload
// carries. Nothing raises one any more: the pass that did had a chat model
// draft the pattern, and Seamless runs none. A proposal filed before then
// still applies, undoes and goes moot as it always did, since everything it
// needs is in its payload. The applied trigger is always a warn, whatever the
// payload says: a refuse takes effect only on a memory the owner confirmed,
// and is the owner's to write.
//
// What was computed in that pass, which memories mishap reports keep naming
// while they carry no trigger, is mishap_unruled.go.

// toolRulesOn reports whether tool-time rules are on, read live: the stored
// console override over the file/env base. A failed read keeps the handle's
// last good override, as every live feature read does
// (store.LiveFeaturesConfig).
func (s *Service) toolRulesOn(ctx context.Context) bool {
	cfg := s.cfg.Features
	if s.db != nil {
		got, _, err := store.LiveFeaturesConfig(ctx, s.db, cfg)
		if err != nil {
			s.logger.Warn("gardener: features override unreadable", "error", err)
		}
		cfg = got
	}
	return features.Enabled(cfg, features.ToolRules)
}

// hasAnyTrigger reports whether m carries a trigger, as its file holds it:
// any entry, or a triggers value that is not a list at all.
func hasAnyTrigger(m core.Memory) bool {
	return len(m.Triggers) > 0 || files.TriggersKeptRaw(m)
}

// clipBytes bounds s to n bytes, never splitting a rune, ending a cut text
// with an ellipsis (within n).
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := max(n-len(core.Ellipsis), 0)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRightFunc(s[:cut], unicode.IsSpace) + core.Ellipsis
}

// errToolRulesOff refuses an add_trigger apply while tool-time rules are off:
// the proposal stays pending, to apply once they are on.
var errToolRulesOff = errors.New("tool-time rules are off; turn them on in Settings to apply this")

// applyAddTrigger adds the proposal's trigger to the memory, always as warn:
// a refuse is the owner's to write, on a memory the owner confirmed. The
// proposal's why becomes the trigger's message (triggerMessage), the line the
// agent is shown in place of the memory's description. A memory
// that gained a trigger by another route since the proposal was raised makes
// it moot. Applied by the owner, a confirmation the memory still read as
// carries over to the memory with the trigger (store.ConfirmedViaGardener):
// the owner approved exactly this change. Any other decider's apply lets it
// lapse, as any change does, and the result says so (rewriteMemory).
func (s *Service) applyAddTrigger(ctx context.Context, p store.Proposal, now time.Time) (map[string]any, error) {
	if !s.toolRulesOn(ctx) {
		return nil, errToolRulesOff
	}
	trigger := core.MemoryTrigger{
		Tool:    core.TriggerToolBash,
		Command: payloadString(payloadMap(p.Payload, "trigger"), "command"),
		Mode:    core.TriggerModeWarn,
		Message: triggerMessage(payloadString(p.Payload, "why")),
	}
	if _, err := core.ValidateTrigger(0, trigger); err != nil {
		return nil, fmt.Errorf("add_trigger proposal carries no usable pattern: %w", err)
	}
	stamps, err := payloadStamps(p.Payload, payloadStampsKey)
	if err != nil {
		return nil, err
	}
	var written core.Memory
	var confirmation string
	if err := s.mutateActiveMemory(ctx, payloadString(p.Payload, "id"), func(ctx context.Context, mem core.Memory) error {
		if hasAnyTrigger(mem) {
			return errWentMoot{reason: fmt.Sprintf("memory %s has a trigger now", lifecycle.MemoryRef(mem.Project, mem.Name))}
		}
		w, c, err := s.rewriteMemory(ctx, mem, now, func(mem core.Memory) (core.Memory, error) {
			mem.Triggers = []core.MemoryTrigger{trigger}
			if err := core.ValidateTriggers(mem.Triggers); err != nil {
				return core.Memory{}, err
			}
			mem.MayContain, _ = core.MergeStamps(mem.MayContain, stamps, mem.Project)
			mem.Updated = now
			return s.files.WriteMemory(ctx, mem)
		})
		if err != nil {
			return err
		}
		written, confirmation = w, c
		return nil
	}); err != nil {
		return nil, err
	}
	s.recordMemory(ctx, core.EventMemoryWritten, written, map[string]any{
		"name": written.Name, "trigger_added": true, "by": "gardener",
	})
	added := map[string]any{"tool": trigger.Tool, "command": trigger.Command, "mode": trigger.Mode}
	if trigger.Message != "" {
		added["message"] = trigger.Message
	}
	out := map[string]any{
		"memory":  lifecycle.MemoryRef(written.Project, written.Name),
		"trigger": added,
	}
	noteConfirmation(out, confirmation)
	return out, nil
}

// undoAddTrigger removes the trigger the apply added, when the memory still
// carries it exactly (tool, pattern, warn; its message may have been reworded
// since, and goes with it); every other trigger stays. A
// trigger removed or changed since (by hand, or by an agent) is the world
// having moved on: the undo refuses and the proposal stays applied, as every
// inverse does (Undo). The owner's undo carries a confirmation over as the
// owner's apply does.
func (s *Service) undoAddTrigger(ctx context.Context, p store.Proposal, now time.Time) error {
	command := payloadString(payloadMap(p.Result, "trigger"), "command")
	if command == "" {
		command = payloadString(payloadMap(p.Payload, "trigger"), "command")
	}
	if command == "" {
		return errors.New("this trigger proposal recorded no pattern -- remove the trigger by hand")
	}
	var written core.Memory
	if err := s.mutateActiveMemory(ctx, payloadString(p.Payload, "id"), func(ctx context.Context, mem core.Memory) error {
		i := slices.IndexFunc(mem.Triggers, func(t core.MemoryTrigger) bool {
			return t.Tool == core.TriggerToolBash && t.Command == command &&
				t.EffectiveMode() == core.TriggerModeWarn && len(t.Extra) == 0
		})
		if i < 0 {
			return fmt.Errorf("memory %s no longer carries the trigger this proposal added -- change its triggers by hand",
				lifecycle.MemoryRef(mem.Project, mem.Name))
		}
		w, _, err := s.rewriteMemory(ctx, mem, now, func(mem core.Memory) (core.Memory, error) {
			mem.Triggers = slices.Delete(slices.Clone(mem.Triggers), i, i+1)
			mem.Updated = now
			return s.files.WriteMemory(ctx, mem)
		})
		if err != nil {
			return err
		}
		written = w
		return nil
	}); err != nil {
		return err
	}
	s.recordMemory(ctx, core.EventMemoryWritten, written, map[string]any{
		"name": written.Name, store.PayloadTriggerRemoved: true, "restored": store.ProposalAddTrigger, "by": "gardener",
	})
	return nil
}

// triggerMessage is a proposal's why as a trigger's message: its first line,
// control characters read as spaces, runs of space as one, cut to
// core.MaxTriggerMessageBytes. A draft's why already fits; this also holds a
// payload from before messages, whose why could run to 300 bytes, and one
// edited by hand.
func triggerMessage(why string) string {
	line, _, _ := strings.Cut(why, "\n")
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(line, ""))
	return clipBytes(strings.Join(strings.Fields(line), " "), core.MaxTriggerMessageBytes)
}

// addTriggerMoot is an add_trigger proposal's moot reason past the shared
// inactivity check: its memory carries a trigger now, written by another
// route (the mirror holds every entry, valid or not).
func (s *Service) addTriggerMoot(ctx context.Context, p store.Proposal) (string, error) {
	id := payloadString(p.Payload, "id")
	if id == "" {
		return "", nil
	}
	rows, err := store.MemoryTriggerRows(ctx, s.db, id)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	m, ok, err := store.MemoryByID(ctx, s.db, id)
	if err != nil || !ok {
		return "", err
	}
	return fmt.Sprintf("memory %s has a trigger now", lifecycle.MemoryRef(m.Project, m.Name)), nil
}
