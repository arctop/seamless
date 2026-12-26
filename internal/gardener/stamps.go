package gardener

import (
	"encoding/json"
	"fmt"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// Provenance stamps on what the gardener writes (plan fenced-sessions P6 and
// P7). A gardener write is the gardener's own content, so it carries no
// applying agent's label; but a write that folds stamped items -- a merge or a
// consolidation superseding stamped memories (lifecycle.UnionStamps), a digest
// summarizing stamped findings -- may contain what they may contain, and
// carries the union of their stamps.

// payloadStampsKey is the proposal payload key that records, at proposal
// time, the stamps of the items the proposal's text was written from: the
// stamps its apply writes onto what it creates. Absent when they carry none.
const payloadStampsKey = "may_contain"

// ProposalStamps is the stamps p's payload records (its may_contain field),
// for a surface that shows a caller only the ones it may be told about.
func ProposalStamps(p store.Proposal) ([]core.Stamp, error) {
	return payloadStamps(p.Payload, payloadStampsKey)
}

// payloadStamps reads the stamps a payload recorded under key: a proposal
// still in memory from CreateProposal holds []core.Stamp, one read back from
// the store the JSON objects core.Stamp marshals to. A value that does not
// decode is an error, never "no stamps": writing the item without them would
// drop the very warning they carry.
func payloadStamps(m map[string]any, key string) ([]core.Stamp, error) {
	switch v := m[key].(type) {
	case nil:
		return nil, nil
	case []core.Stamp:
		return v, nil
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("proposal %s: %w", key, err)
		}
		var out []core.Stamp
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("proposal %s does not read as provenance stamps: %w", key, err)
		}
		return out, nil
	}
}
