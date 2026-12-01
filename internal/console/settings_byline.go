package console

// The sidebar's byline: the "by Arctop" line under the Seamless name at the
// top of the sidebar, which the owner may hide in Settings > Experience. The
// choice is the installation's (store.SettingConsoleByline), so every browser
// draws the sidebar the same way; it changes nothing else, and nothing an
// agent receives. Hidden, the brand link's title drops "by Arctop" too.

import (
	"context"
	"net/http"

	"github.com/arctop/seamless/internal/store"
)

// bylineFormID is the Experience row's form: its id (the autosave script finds
// the form again by it after a morph) and the fragment a save returns to.
const bylineFormID = "experience-byline"

// bylineHidden reports whether the owner hid the sidebar's byline. A failed
// read draws the line, as an unset row does: presentation state never takes a
// page down.
func (s *Service) bylineHidden(ctx context.Context) bool {
	hidden, err := store.ConsoleBylineHidden(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: sidebar byline", "error", err)
		return false
	}
	return hidden
}

// settingsBylineSave stores whether the sidebar shows its "by Arctop" line.
// Form field byline, "on" or "off", says whether it shows; byline_set=1 says
// the form sets it from a checkbox, so byline=on present is on and absent is
// off (the row's switch posts no field when unchecked). A form carrying
// neither is refused, never read as off. Showing the line deletes the stored
// row; hiding it stores one.
func (s *Service) settingsBylineSave(w http.ResponseWriter, r *http.Request) {
	setValues, set := r.PostForm["byline_set"]
	if set && (len(setValues) != 1 || setValues[0] != "1") {
		settingsBylineFlash(w, r, "byline_set must be given exactly once, as 1")
		return
	}
	var show bool
	if _, present := r.PostForm["byline"]; present {
		on, refusal := onOffField(r.PostForm, "byline")
		if refusal != "" {
			settingsBylineFlash(w, r, refusal)
			return
		}
		show = on
	} else if !set {
		settingsBylineFlash(w, r, "nothing to save: send byline=on or off (or byline_set=1 with byline=on when on)")
		return
	}
	if err := store.SetConsoleBylineHidden(r.Context(), s.writeDB(), !show); err != nil {
		s.serverError(w, r, err)
		return
	}
	msg := "The “by Arctop” line is hidden from the sidebar, in every browser."
	if show {
		msg = "The “by Arctop” line shows under the Seamless name again, in every browser."
	}
	settingsBack(w, r, "experience", "notice", msg, bylineFormID)
}

func settingsBylineFlash(w http.ResponseWriter, r *http.Request, msg string) {
	settingsBack(w, r, "experience", "error", msg, bylineFormID)
}
