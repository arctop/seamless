package core

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tool-time rules (the tool_rules optional feature): a memory may carry
// triggers, each a pattern over one agent tool's input. When an agent's call
// matches one, the PreToolUse hook puts the memory in front of the agent at
// that moment, rather than only at session start:
//
//	triggers:
//	    - tool: Bash
//	      command: '(^|\s)==(\s|$)'
//	      mode: warn
//	      message: 'A bare == is an equals expansion in zsh: quote it.'
//
// The optional message is the one line the agent is shown when that trigger
// matches, in place of the memory's description: what is wrong with the
// command and what to do instead. This release matches shell lines only (tool
// Bash, an RE2 regular expression over tool_input.command, whichever of Claude
// Code's own tools runs it). The tool field stays so path triggers
// for the file tools can follow.

// The trigger tools, modes and bounds.
const (
	// TriggerToolBash is Claude Code's shell tool; its trigger matches the
	// command, and that of every other tool of Claude Code's that runs one
	// (Monitor).
	TriggerToolBash = "Bash"

	// TriggerModeWarn puts the memory in front of the agent with what came
	// of the command: its result when it ran (a warn never stops it), or
	// another PreToolUse hook's refusal when one blocked it.
	TriggerModeWarn = "warn"
	// TriggerModeRefuse refuses the command before it runs. It takes effect
	// only on a memory the owner confirmed as it reads now; on any other it
	// acts as warn.
	TriggerModeRefuse = "refuse"

	// MaxMemoryTriggers is the most triggers one memory may carry.
	MaxMemoryTriggers = 8
	// MaxTriggerPatternBytes is the longest pattern a trigger may carry.
	MaxTriggerPatternBytes = 512
	// MaxTriggerMessageBytes is the longest message a trigger may carry.
	MaxTriggerMessageBytes = 200
)

// TriggerTools are the tools a trigger may name, in this release.
var TriggerTools = []string{TriggerToolBash}

// TriggerModes are the modes a trigger may name; an empty mode is warn.
var TriggerModes = []string{TriggerModeWarn, TriggerModeRefuse}

// triggerKeys are the keys a trigger entry may carry.
var triggerKeys = []string{"tool", "command", "mode", "message"}

// MemoryTrigger is one entry of a memory's triggers list.
type MemoryTrigger struct {
	// Tool is the agent tool the trigger watches (TriggerTools).
	Tool string `json:"tool"`
	// Command is the RE2 regular expression matched against a Bash call's
	// command.
	Command string `json:"command"`
	// Mode is warn or refuse as written; "" is warn (EffectiveMode).
	Mode string `json:"mode,omitempty"`
	// Message is the one line the agent is shown when this trigger matches,
	// in place of the memory's description; "" shows the description.
	Message string `json:"message,omitempty"`
	// Extra keeps the keys of an entry this release does not know, so a
	// rewrite loses none of them. An entry carrying any is invalid: the
	// indexer skips it, and a write naming one is refused.
	Extra map[string]any `json:"-"`
}

// EffectiveMode is the trigger's mode, warn when none is written.
func (t MemoryTrigger) EffectiveMode() string {
	if t.Mode == "" {
		return TriggerModeWarn
	}
	return t.Mode
}

// TriggerError is a trigger refused at a write, or skipped by the indexer:
// Field names the frontmatter field ("triggers[1].command"), and Reason what
// is wrong with it.
type TriggerError struct {
	Field  string
	Reason string
}

func (e *TriggerError) Error() string { return e.Field + ": " + e.Reason }

// triggerField names entry i's field, or the entry itself when key is "".
func triggerField(i int, key string) string {
	f := "triggers[" + strconv.Itoa(i) + "]"
	if key != "" {
		f += "." + key
	}
	return f
}

// ValidateTrigger checks entry i of a memory's triggers: a known tool, a
// pattern that compiles as RE2 and fits MaxTriggerPatternBytes, a known mode,
// a message of one line within MaxTriggerMessageBytes (or none), and no
// unknown key. It returns the compiled pattern.
func ValidateTrigger(i int, t MemoryTrigger) (*regexp.Regexp, error) {
	if len(t.Extra) > 0 {
		keys := make([]string, 0, len(t.Extra))
		for k := range t.Extra {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return nil, &TriggerError{triggerField(i, ""), fmt.Sprintf("unknown key %q: a trigger takes %s",
			keys[0], strings.Join(triggerKeys, ", "))}
	}
	switch {
	case t.Tool == "":
		return nil, &TriggerError{triggerField(i, "tool"), "required: this release matches " + strings.Join(TriggerTools, ", ")}
	case !slices.Contains(TriggerTools, t.Tool):
		return nil, &TriggerError{triggerField(i, "tool"), fmt.Sprintf("unknown tool %q: this release matches %s only",
			t.Tool, strings.Join(TriggerTools, ", "))}
	}
	if t.Mode != "" && !slices.Contains(TriggerModes, t.Mode) {
		return nil, &TriggerError{triggerField(i, "mode"), fmt.Sprintf("unknown mode %q: valid values are %s",
			t.Mode, strings.Join(TriggerModes, ", "))}
	}
	if strings.TrimSpace(t.Command) == "" {
		return nil, &TriggerError{triggerField(i, "command"), "required: an RE2 regular expression over the Bash command"}
	}
	if n := len(t.Command); n > MaxTriggerPatternBytes {
		return nil, &TriggerError{triggerField(i, "command"), fmt.Sprintf("the pattern is %d bytes; at most %d",
			n, MaxTriggerPatternBytes)}
	}
	re, err := regexp.Compile(t.Command)
	if err != nil {
		return nil, &TriggerError{triggerField(i, "command"), "not a valid RE2 regular expression: " + err.Error()}
	}
	if err := validateTriggerMessage(i, t.Message); err != nil {
		return nil, err
	}
	return re, nil
}

// validateTriggerMessage checks entry i's message: one line of text, no
// longer than MaxTriggerMessageBytes. An empty message is none.
func validateTriggerMessage(i int, msg string) error {
	switch {
	case msg == "":
		return nil
	case len(msg) > MaxTriggerMessageBytes:
		return &TriggerError{triggerField(i, "message"), fmt.Sprintf("the message is %d bytes; at most %d",
			len(msg), MaxTriggerMessageBytes)}
	case strings.ContainsAny(msg, "\r\n"):
		return &TriggerError{triggerField(i, "message"), "one line: no line break"}
	case !utf8.ValidString(msg):
		return &TriggerError{triggerField(i, "message"), "not valid UTF-8"}
	case strings.ContainsFunc(msg, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }):
		return &TriggerError{triggerField(i, "message"), "no control characters"}
	}
	return nil
}

// ValidateTriggers checks a whole triggers list as a write must: at most
// MaxMemoryTriggers entries, each valid. The first problem is the error.
func ValidateTriggers(ts []MemoryTrigger) error {
	if len(ts) > MaxMemoryTriggers {
		return &TriggerError{"triggers", fmt.Sprintf("%d triggers; at most %d", len(ts), MaxMemoryTriggers)}
	}
	for i, t := range ts {
		if _, err := ValidateTrigger(i, t); err != nil {
			return err
		}
	}
	return nil
}

// HasRefuseTrigger reports whether any trigger is written as refuse.
func HasRefuseTrigger(ts []MemoryTrigger) bool {
	return slices.ContainsFunc(ts, func(t MemoryTrigger) bool { return t.Mode == TriggerModeRefuse })
}

// triggersDigest is the triggers' part of MemoryDigest: each entry's tool,
// pattern and effective mode, length-prefixed like every other field, so a
// changed rule lapses an owner's confirmation the way a changed body does.
// An entry's message is text the agent is shown, so it is part of what the
// owner confirmed too: it follows the entry's other fields marked with an m
// ("m<len>:<text>|"), a mark no length prefix starts with, so no shift of text
// between entries can make two lists digest alike. An entry without a
// message digests exactly as it did before messages existed, so no
// confirmation stamped then lapses. The unknown keys of an entry (Extra) take
// no part: such an entry is never applied.
func triggersDigest(ts []MemoryTrigger) string {
	var b strings.Builder
	b.WriteString("triggers")
	b.WriteString(strconv.Itoa(len(ts)))
	b.WriteByte('|')
	for _, t := range ts {
		for _, field := range []string{t.Tool, t.Command, t.EffectiveMode()} {
			b.WriteString(strconv.Itoa(len(field)))
			b.WriteByte(':')
			b.WriteString(field)
			b.WriteByte('|')
		}
		if t.Message != "" {
			b.WriteByte('m')
			b.WriteString(strconv.Itoa(len(t.Message)))
			b.WriteByte(':')
			b.WriteString(t.Message)
			b.WriteByte('|')
		}
	}
	return b.String()
}
