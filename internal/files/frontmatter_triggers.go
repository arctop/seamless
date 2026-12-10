package files

import (
	"fmt"
	"sort"

	"gopkg.in/yaml.v3"

	"github.com/arctop/seamless/internal/core"
)

// Tool-time rules in frontmatter (core.MemoryTrigger, the tool_rules
// feature): a memory's triggers key, one entry per rule:
//
//	triggers:
//	    - tool: Bash
//	      command: '(^|\s)==(\s|$)'
//	      mode: warn
//	      message: 'A bare == is an equals expansion in zsh: quote it.'
//
// Parsing is tolerant by design. A file edited by hand with a bad trigger
// must keep its memory indexed, so nothing here refuses a file:
//
//   - a list of mappings whose values are scalars parses into Triggers, every
//     entry as written: an unknown key is kept in the entry's Extra, a value is
//     read as text, and it is the indexer that judges each entry (skipping an
//     invalid one and recording why, for doctor);
//   - any other shape (a scalar, a mapping, a list holding a list) stays in
//     Extra under triggers, exactly as the release before this key treated
//     it, and the indexer records that the value is not a list.
//
// Either way a rewrite writes back what it read.

const triggersKey = "triggers"

// triggersField is the triggers key as a memory's frontmatter carries it:
// the parsed entries, or the value as written when it is not a list of them.
type triggersField struct {
	entries []core.MemoryTrigger
	// raw is the decoded value when it does not parse as entries; ParseMemory
	// moves it into Extra.
	raw    any
	hasRaw bool
}

// UnmarshalYAML never fails on the value's shape: a value that is not a list
// of entries is kept as raw.
func (f *triggersField) UnmarshalYAML(value *yaml.Node) error {
	if entries, ok := triggerEntriesOf(value); ok {
		f.entries = entries
		return nil
	}
	var raw any
	if err := value.Decode(&raw); err != nil {
		return fmt.Errorf("%s: %w", triggersKey, err)
	}
	f.raw, f.hasRaw = raw, true
	return nil
}

// triggerEntriesOf reads a list of trigger mappings. ok is false for any
// other shape; an empty list and an explicit null are no triggers.
func triggerEntriesOf(value *yaml.Node) ([]core.MemoryTrigger, bool) {
	switch {
	case value.Kind == yaml.ScalarNode && value.Tag == "!!null":
		return nil, true
	case value.Kind != yaml.SequenceNode:
		return nil, false
	}
	var out []core.MemoryTrigger
	for _, item := range value.Content {
		if item.Kind != yaml.MappingNode {
			return nil, false
		}
		var t core.MemoryTrigger
		for i := 0; i+1 < len(item.Content); i += 2 {
			k, v := item.Content[i], item.Content[i+1]
			if k.Kind != yaml.ScalarNode {
				return nil, false
			}
			switch k.Value {
			case "tool", "command", "mode", "message":
				if v.Kind != yaml.ScalarNode {
					return nil, false
				}
				text := v.Value
				if v.Tag == "!!null" {
					text = ""
				}
				switch k.Value {
				case "tool":
					t.Tool = text
				case "command":
					t.Command = text
				case "mode":
					t.Mode = text
				default:
					t.Message = text
				}
			default:
				var x any
				if err := v.Decode(&x); err != nil {
					return nil, false
				}
				if t.Extra == nil {
					t.Extra = map[string]any{}
				}
				t.Extra[k.Value] = x
			}
		}
		out = append(out, t)
	}
	return out, true
}

// putTriggers appends triggers when there is any entry: a file with none
// renders exactly as it did before the key existed. Each entry writes tool,
// command, the mode when one was written, the message when there is one,
// then its unknown keys in sorted order, so a re-render is stable. An entry
// without a message renders as it did before the message existed, which is
// what keeps such a file readable by a release before it (one that reads a
// message as an unknown key and skips that trigger).
func (b *mapBuilder) putTriggers(ts []core.MemoryTrigger) error {
	if len(ts) == 0 {
		return nil
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	for _, t := range ts {
		e := newMap()
		e.put("tool", stringNode(t.Tool))
		e.put("command", stringNode(t.Command))
		if t.Mode != "" {
			e.put("mode", stringNode(t.Mode))
		}
		if t.Message != "" {
			e.put("message", stringNode(t.Message))
		}
		keys := make([]string, 0, len(t.Extra))
		for k := range t.Extra {
			if k == "tool" || k == "command" || k == "mode" || k == "message" {
				continue
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := &yaml.Node{}
			if err := v.Encode(t.Extra[k]); err != nil {
				return fmt.Errorf("files: encode %s entry key %q: %w", triggersKey, k, err)
			}
			e.put(k, v)
		}
		seq.Content = append(seq.Content, e.n)
	}
	b.put(triggersKey, seq)
	return nil
}

// stringNode is a scalar that always reads back as a string: a pattern such
// as 123 or true is quoted rather than left to become a number or a bool.
func stringNode(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

// extraBesideTriggers is extra without a triggers key of its own while the
// parsed triggers are written: one key, one value. A caller that set
// Triggers replaces a raw value parsing kept in Extra.
func extraBesideTriggers(extra map[string]any, ts []core.MemoryTrigger) map[string]any {
	if len(ts) == 0 {
		return extra
	}
	if _, dup := extra[triggersKey]; !dup {
		return extra
	}
	out := make(map[string]any, len(extra)-1)
	for k, v := range extra {
		if k != triggersKey {
			out[k] = v
		}
	}
	return out
}

// withRawTriggers is extra with a triggers value that did not parse as
// entries put back under its key, where the release before this key kept it.
func withRawTriggers(extra map[string]any, f triggersField) map[string]any {
	if !f.hasRaw {
		return extra
	}
	if extra == nil {
		extra = make(map[string]any, 1)
	}
	extra[triggersKey] = f.raw
	return extra
}

// TriggersKeptRaw reports whether m's triggers value did not parse as a list
// of entries and was kept as written (in Extra): the indexer's report that
// the memory carries a triggers key no rule can be read from.
func TriggersKeptRaw(m core.Memory) bool {
	_, ok := m.Extra[triggersKey]
	return ok
}

// ClearTriggers removes every trigger m carries: the parsed list, and a value
// parsing kept as written (an unreadable shape held in Extra). memory_edit's
// triggers_clear.
func ClearTriggers(m *core.Memory) {
	m.Triggers = nil
	delete(m.Extra, triggersKey)
}
