package console

// Settings > Backups' card on the text given to agents: how long the event log
// keeps the wording of what reached them (gardener.injected_text_days), as a
// list of choices with what each deletes now and saves in a year. The numbers
// are this install's own: the upkeep counts the text by day
// (store.CountInjectedText), so the page reads one row and no text. Deleted
// text comes back only from a backup, so nothing is deleted until the owner
// chooses, a choice that deletes more asks first and then waits a day in which
// it can be taken back (gardener.ReadInjectedTextDays), and both routes are the
// owner's own decision (ownerHands). The upkeep reads the choice at each pass.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// injectedTextAnchor is the card's element id, where its POSTs return to.
const injectedTextAnchor = "injected-text"

// injectedTextChoices are the ages the card offers, 0 for every text. One the
// config file names beside them is listed among them.
var injectedTextChoices = []int{30, 90, 180, 365, 0}

// injectedTextPanel is the card's view.
type injectedTextPanel struct {
	// Counted is false until the upkeep has counted the text once.
	Counted bool
	// Total is all the text there is, PerDay what comes in a day and YearOn
	// what there would be in a year with every text kept: "" while there is
	// too little to go by.
	Total, PerDay, YearOn string
	Rows                  []injectedTextRow
	// ChipSource and SourceNote are the source chip's ("file" or "override").
	ChipSource, SourceNote string
	// Unreadable marks a stored choice that cannot be read: nothing is deleted
	// until the owner chooses again.
	Unreadable bool
	// InUse is the age in force, and From when the row that waits will be.
	InUse int
	From  time.Time
}

// injectedTextRow is one choice.
type injectedTextRow struct {
	Days  int
	Label string
	// Deletes is what it deletes of today's text and Saves the room saved a
	// year from now, "" where that is not known.
	Deletes, Saves string
	// InUse marks the age in force, and Waits the one that will be.
	InUse, Waits bool
	// Confirm is what choosing it asks first, "" for one that deletes nothing.
	Confirm string
}

// injectedTextFor says how long an age keeps the text: "for 90 days".
func injectedTextFor(days int) string {
	switch days {
	case 0:
		return "for good"
	case 180:
		return "for 6 months"
	case 365:
		return "for a year"
	}
	return "for " + strconv.Itoa(days) + " days"
}

// injectedTextLabel names an age in the list.
func injectedTextLabel(days int) string {
	switch days {
	case 0:
		return "Keep everything"
	case 180:
		return "Keep 6 months"
	case 365:
		return "Keep 1 year"
	}
	return "Keep " + strconv.Itoa(days) + " days"
}

// injectedTextPanelFor builds the card.
func (s *Service) injectedTextPanelFor(ctx context.Context) injectedTextPanel {
	p := injectedTextPanel{ChipSource: "file"}
	inUse, err := gardener.ReadInjectedTextDays(ctx, s.db(ctx), s.cfg.GardenerCfg.InjectedTextDays, time.Now())
	if err != nil {
		s.logger.Warn("console: the stored choice of how long to keep the text given to agents is unreadable", "error", err)
		p.Unreadable = true
	}
	p.InUse, p.From = inUse.Days, inUse.From
	switch inUse.Source {
	case gardener.SourceConsole:
		p.ChipSource = "override"
		p.SourceNote = "Chosen in this console, so it wins over the config file until you reset it."
	case gardener.SourceConfig:
		p.SourceNote = "From gardener.injected_text_days in the config file or its environment variable. Choosing here wins over it until you reset it."
	default:
		p.SourceNote = "Nothing is deleted unless you choose it here or set gardener.injected_text_days in the config file."
	}
	sizes, counted, err := store.ReadInjectedTextSizes(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: the count of the text given to agents is unreadable", "error", err)
	}
	p.Counted = counted
	perDay, known := sizes.PerDay()
	if counted {
		p.Total = humanBytes(sizes.Estimate(0).Now)
		if known {
			p.PerDay, p.YearOn = humanBytes(perDay), humanBytes(sizes.Estimate(0).Now+365*perDay)
		}
	}
	ages := slices.Clone(injectedTextChoices)
	for _, own := range []int{inUse.Days, inUse.Next} {
		if !slices.Contains(ages, own) {
			at := slices.IndexFunc(ages, func(d int) bool { return d == 0 || d > own })
			ages = slices.Insert(ages, at, own)
		}
	}
	for _, days := range ages {
		row := injectedTextRow{Days: days, Label: injectedTextLabel(days),
			InUse: !p.Unreadable && days == inUse.Days, Waits: inUse.Waits() && days == inUse.Next}
		e := sizes.Estimate(days)
		if counted {
			switch {
			case e.Deletes > 0:
				row.Deletes = "about " + humanBytes(e.Deletes)
			case days > 0:
				row.Deletes = "nothing yet"
			default:
				row.Deletes = "nothing"
			}
			if known {
				row.Saves = "nothing"
				if e.Saves > 0 {
					row.Saves = "about " + humanBytes(e.Saves)
				}
			}
		}
		if config.InjectedTextDeletesMore(days, inUse.Days) && (!counted || e.Deletes > 0) {
			what := "text"
			if e.Deletes > 0 {
				what = "about " + humanBytes(e.Deletes) + " of text"
			}
			row.Confirm = fmt.Sprintf("Delete %s older than %s? For a day you can take it back; after that only a backup can.", what, injectedTextAgo(days))
		}
		p.Rows = append(p.Rows, row)
	}
	return p
}

// injectedTextAgo is an age as the time since: "90 days", "6 months".
func injectedTextAgo(days int) string {
	switch days {
	case 180:
		return "6 months"
	case 365:
		return "a year"
	}
	return strconv.Itoa(days) + " days"
}

// settingsInjectedTextSave stores the owner's choice: days, once, 0 for every
// text or at least config.MinInjectedTextDays.
func (s *Service) settingsInjectedTextSave(w http.ResponseWriter, r *http.Request) {
	values := r.PostForm["days"]
	if len(values) != 1 {
		injectedTextFlash(w, r, "days must be given exactly once: nothing was changed")
		return
	}
	days, err := strconv.Atoi(values[0])
	if err != nil || (config.InjectedTextOverride{Days: &days, ChosenAt: time.Now()}).Validate() != nil {
		injectedTextFlash(w, r, fmt.Sprintf("The text can be kept for %d days or more, or for good (0): nothing was changed.", config.MinInjectedTextDays))
		return
	}
	s.chooseInjectedText(w, r, &days, "Saved. ")
}

// settingsInjectedTextReset hands the choice back to the config file.
func (s *Service) settingsInjectedTextReset(w http.ResponseWriter, r *http.Request) {
	s.chooseInjectedText(w, r, nil, "The config file decides again. ")
}

// chooseInjectedText stores the choice, records what it changes, and says what
// comes of it.
func (s *Service) chooseInjectedText(w http.ResponseWriter, r *http.Request, days *int, said string) {
	ctx, now := r.Context(), time.Now().UTC()
	before, after, err := gardener.ChooseInjectedTextDays(ctx, s.writeDB(), days, s.cfg.GardenerCfg.InjectedTextDays, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.cfg.Events != nil {
		if err := gardener.AnnounceInjectedTextDays(ctx, s.writeDB(), s.eventLog(ctx), before.Days, after, now, "console"); err != nil {
			s.logger.Warn("console: record the choice of how long to keep the text given to agents", "error", err)
		}
	}
	msg := said + "The text given to agents is kept " + injectedTextFor(after.Next) + "."
	if after.Waits() {
		msg = said + "In 24 hours, text given to agents that is older than " + injectedTextAgo(after.Next) + " is deleted. Until then you can take it back here."
	}
	settingsBack(w, r, "backups", "notice", msg, injectedTextAnchor)
}

func injectedTextFlash(w http.ResponseWriter, r *http.Request, msg string) {
	settingsBack(w, r, "backups", "error", msg, injectedTextAnchor)
}
