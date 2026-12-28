package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
)

// SettingInjectedTextConfig is the settings key holding the console's choice of
// how long the text that reached agents is kept: a JSON-encoded
// config.InjectedTextOverride. It wins over the file/env value until the owner
// resets it. A restore keeps today's, as it keeps the backup settings: a backup
// from before the choice must not undo it. It then waits once more
// (RestartInjectedTextWait).
const SettingInjectedTextConfig = "injected_text_config"

// SettingInjectedTextAnnounced is the settings key holding the age the event log
// last named as how long that text is kept (settings.injected_text_changed), in
// days, written once the event is in the log. The upkeep compares it with the age
// it is about to go by, so one that comes from the config file is on record too.
// It is true of the log beside it: a restore drops it (RestartInjectedTextWait).
const SettingInjectedTextAnnounced = "injected_text_announced"

// InjectedTextOverride returns the stored choice and whether a row exists. A
// missing or blank row is (zero, false, nil). A row that does not decode or
// validate is an error, and what it governs deletes, so a caller that cannot
// read it deletes nothing.
func InjectedTextOverride(ctx context.Context, db *sql.DB) (config.InjectedTextOverride, bool, error) {
	const op = "store.InjectedTextOverride"
	var o config.InjectedTextOverride
	raw, found, err := GetSetting(ctx, db, SettingInjectedTextConfig)
	if err != nil {
		return o, false, fmt.Errorf("%s: %w", op, err)
	}
	if !found || strings.TrimSpace(raw) == "" {
		return o, false, nil
	}
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		return config.InjectedTextOverride{}, false, fmt.Errorf("%s: decode: %w", op, err)
	}
	if err := o.Validate(); err != nil {
		return config.InjectedTextOverride{}, false, fmt.Errorf("%s: %w", op, err)
	}
	return o, true, nil
}

// SetInjectedTextOverride stores the choice, refusing one
// config.InjectedTextOverride.Validate refuses.
func SetInjectedTextOverride(ctx context.Context, db *sql.DB, o config.InjectedTextOverride) error {
	const op = "store.SetInjectedTextOverride"
	if err := o.Validate(); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return SetSetting(ctx, db, SettingInjectedTextConfig, string(raw))
}

// ClearInjectedTextOverride hands the choice back to the file/env value.
// Clearing twice is a no-op.
func ClearInjectedTextOverride(ctx context.Context, db *sql.DB) error {
	return DeleteSetting(ctx, db, SettingInjectedTextConfig)
}

// AnnouncedInjectedTextDays returns the age last put on record, 0 (every text)
// while none was, and for a row that is no number: what follows is then put on
// record once more rather than not at all.
func AnnouncedInjectedTextDays(ctx context.Context, db *sql.DB) (int, error) {
	raw, _, err := GetSetting(ctx, db, SettingInjectedTextAnnounced)
	if err != nil {
		return 0, fmt.Errorf("store.AnnouncedInjectedTextDays: %w", err)
	}
	days, err := strconv.Atoi(raw)
	if err != nil {
		return 0, nil //nolint:nilerr // no row, or no number: nothing was put on record
	}
	return days, nil
}

// SetAnnouncedInjectedTextDays stores the age just put on record.
func SetAnnouncedInjectedTextDays(ctx context.Context, db *sql.DB, days int) error {
	return SetSetting(ctx, db, SettingInjectedTextAnnounced, strconv.Itoa(days))
}

// RestartInjectedTextWait has the age that text is kept for, the choice here or
// the file/env value, hold only config.InjectedTextWait after now, with every
// text kept until then. An archive just brought text back, perhaps for the very
// text the age had deleted, and the next upkeep would delete it again. The age
// is put on record anew then: the log is another one now. A choice that
// cannot be read stays as it is, and deletes nothing.
func RestartInjectedTextWait(ctx context.Context, db *sql.DB, now time.Time) error {
	if o, _, err := InjectedTextOverride(ctx, db); err == nil {
		o.Was, o.ChosenAt = 0, now.UTC()
		if err := SetInjectedTextOverride(ctx, db, o); err != nil {
			return err
		}
	}
	return DeleteSetting(ctx, db, SettingInjectedTextAnnounced)
}
