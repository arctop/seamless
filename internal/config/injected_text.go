package config

import (
	"errors"
	"fmt"
	"time"
)

// MinInjectedTextDays is the shortest age gardener.injected_text_days may name.
const MinInjectedTextDays = 30

// InjectedTextWait is how long a choice in the console that deletes more than
// before waits until it holds, so that a slip, or a click that was not the
// owner's, can be taken back while the text is still there.
const InjectedTextWait = 24 * time.Hour

// InjectedTextOverride is the console's choice of how long the text that
// reached agents is kept, stored as JSON in the settings table
// (store.InjectedTextOverride). A set Days, 0 (keep every text) included, wins
// over the file/env value of gardener.injected_text_days until the owner resets
// it. Days nil is a reset that has to wait: the file/env value decides, and it
// deletes more than the choice it follows.
type InjectedTextOverride struct {
	Days *int `json:"days,omitempty"`
	// Was is the age in force when the choice was made, and ChosenAt this
	// server's time then: one that deletes more than Was holds only
	// InjectedTextWait after it.
	Was      int       `json:"was"`
	ChosenAt time.Time `json:"chosen_at"`
}

// Validate refuses an age the file's key would be refused for, and a choice
// that does not say when it was made.
func (o InjectedTextOverride) Validate() error {
	if o.Days != nil {
		if err := validateInjectedTextDays(*o.Days); err != nil {
			return err
		}
	}
	if o.ChosenAt.IsZero() {
		return errors.New("config: the choice of gardener.injected_text_days does not say when it was made")
	}
	return validateInjectedTextDays(o.Was)
}

// InjectedTextDeletesMore reports whether keeping the text for days deletes
// more of it than keeping it for than does; 0 deletes none.
func InjectedTextDeletesMore(days, than int) bool {
	return days > 0 && (than <= 0 || days < than)
}

func validateInjectedTextDays(days int) error {
	if days != 0 && days < MinInjectedTextDays {
		return fmt.Errorf("config: gardener.injected_text_days must be 0 (keep every text) or at least %d", MinInjectedTextDays)
	}
	if int64(days) > maxDurationDays {
		return fmt.Errorf("config: gardener.injected_text_days must be <= %d", maxDurationDays)
	}
	return nil
}
