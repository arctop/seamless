package push

import (
	"fmt"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/jcs"
)

// payloadVersion is the message's "v". Another member, or another meaning of
// one, is a new version: a phone refuses a message with a member it does not
// know.
const payloadVersion = 1

// payload is the message about sig, before encryption: four members, the
// signal's own id among them and never its item's.
func payload(sig notify.Signal) ([]byte, error) {
	out, err := jcs.Encode(map[string]any{
		"id":   sig.ID,
		"kind": sig.Kind,
		"ts":   core.FormatTime(sig.Time),
		"v":    payloadVersion,
	})
	if err != nil {
		return nil, fmt.Errorf("push: payload: %w", err)
	}
	return out, nil
}
