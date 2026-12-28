package gardener

import (
	"context"
	"database/sql"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// InjectedTextDays is how long the text that reached agents is kept, and who
// says so.
type InjectedTextDays struct {
	// Days is the age past which the upkeep removes it now, 0 for never.
	Days int
	// Source is SourceDefault, SourceConfig or SourceConsole: who decided last.
	Source string
	// Next is what that decision asks for. It is Days, except while a choice
	// that deletes more waits: then it holds from From, zero otherwise.
	Next int
	From time.Time
}

// Waits reports whether a choice that deletes more is not in force yet.
func (d InjectedTextDays) Waits() bool { return !d.From.IsZero() }

// ReadInjectedTextDays reads the console's stored choice from db and answers
// the age in force at now: the choice, or without one base, the file/env value.
// One that deletes more than what held before it is in force only
// config.InjectedTextWait after it was made, a reset to such a file/env value
// included; one made in the future, by a clock set wrong or a row nobody here
// wrote, has not happened yet. The upkeep and the console call it when they
// decide, so a change applies without a restart. An error decides nothing, and
// the upkeep then removes nothing: what it would remove does not come back.
func ReadInjectedTextDays(ctx context.Context, db *sql.DB, base int, now time.Time) (InjectedTextDays, error) {
	o, found, err := store.InjectedTextOverride(ctx, db)
	if err != nil {
		return InjectedTextDays{}, err
	}
	d := InjectedTextDays{Next: base, Source: SourceDefault}
	switch {
	case o.Days != nil:
		d.Next, d.Source = *o.Days, SourceConsole
	case base > 0:
		d.Source = SourceConfig
	}
	d.Days = d.Next
	if from := o.ChosenAt.Add(config.InjectedTextWait); found && now.Before(from) && config.InjectedTextDeletesMore(d.Next, o.Was) {
		d.Days, d.From = o.Was, from
	}
	return d, nil
}

// ChooseInjectedTextDays stores the owner's choice made at now, days nil
// handing it back to base, and answers the ages before and after it. What held
// before is read here, so a choice made while another waits is measured by what
// is in force and not by the one that waits. After a stored choice that cannot
// be read nothing was being removed, so that counts as keeping every text.
func ChooseInjectedTextDays(ctx context.Context, db *sql.DB, days *int, base int, now time.Time) (before, after InjectedTextDays, err error) {
	before, err = ReadInjectedTextDays(ctx, db, base, now)
	if err != nil {
		before = InjectedTextDays{}
	}
	if days == nil && !config.InjectedTextDeletesMore(base, before.Days) {
		err = store.ClearInjectedTextOverride(ctx, db)
	} else {
		err = store.SetInjectedTextOverride(ctx, db, config.InjectedTextOverride{Days: days, Was: before.Days, ChosenAt: now.UTC()})
	}
	if err != nil {
		return before, before, err
	}
	after, err = ReadInjectedTextDays(ctx, db, base, now)
	return before, after, err
}

// AnnounceInjectedTextDays puts a change made at now on record: the age was
// before it, d after it, by "console", or "daemon" for one the upkeep found.
// The store notes the age only once the event is in the log, so the upkeep
// makes up for one that did not get there.
func AnnounceInjectedTextDays(ctx context.Context, db *sql.DB, rec *events.Recorder, was int, d InjectedTextDays, now time.Time, by string) error {
	from := now
	if d.Waits() {
		from = d.From
	}
	if _, err := rec.Record(ctx, core.Event{Kind: core.EventInjectedTextDays, Payload: map[string]any{
		"was_days": was, "days": d.Next, "deletes_more": config.InjectedTextDeletesMore(d.Next, was),
		"holds_from": core.FormatTime(from), "source": d.Source, "by": by}}); err != nil {
		return err
	}
	return store.SetAnnouncedInjectedTextDays(ctx, db, d.Next)
}

// announceInjectedTextDays puts the age the upkeep is about to go by on record
// when it deletes more than the last one the log names: one from the config
// file or the environment, which holds from the start, and on an install that
// never named any, whatever it is. false means that it could not, and the pass
// then removes nothing.
func (s *Service) announceInjectedTextDays(ctx context.Context, d InjectedTextDays, now time.Time) bool {
	was, err := store.AnnouncedInjectedTextDays(ctx, s.db)
	switch {
	case err != nil || was == d.Next:
	case config.InjectedTextDeletesMore(d.Next, was):
		err = AnnounceInjectedTextDays(ctx, s.db, s.events, was, d, now, "daemon")
	default:
		err = store.SetAnnouncedInjectedTextDays(ctx, s.db, d.Next)
	}
	if err != nil {
		s.logger.Warn("gardener: record how long the text that reached agents is kept; removing none", "error", err)
	}
	return err == nil
}
