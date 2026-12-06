package console

// The features form's routes (Settings > Features); the cards are
// features.go's.

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// settingsFeaturesSave persists the optional-features form as the stored
// override row. Like the briefing form it rebuilds the WHOLE struct from
// checkbox presence -- an unchecked box submits nothing, so reading only the
// fields that arrived would make "turn it off" indistinguishable from "leave it
// alone". It never rewrites the config file, and it applies immediately in the
// console (agents pick the change up when they next list tools).
func (s *Service) settingsFeaturesSave(w http.ResponseWriter, r *http.Request) {
	// Boundary check before anything is stored: a field that is present but not
	// the checkbox's own value, or a feature_* field naming nothing in the
	// registry, is a caller mistake and must not quietly become "off".
	known := make(map[string]bool, len(features.Registry()))
	for _, f := range features.Registry() {
		known[featureField(f.Key)] = true
	}
	for name, values := range r.PostForm {
		if !strings.HasPrefix(name, featureFieldPrefix) {
			continue
		}
		if !known[name] {
			settingsFeaturesFlash(w, r, fmt.Sprintf("unknown feature field %q", name))
			return
		}
		if len(values) != 1 || values[0] != "1" {
			settingsFeaturesFlash(w, r, fmt.Sprintf("%s must be omitted (off) or set exactly once to 1 (on)", name))
			return
		}
	}

	before, _ := s.featuresConfig(r.Context())
	var cfg config.Features
	changed := make(map[string]any, len(features.Registry()))
	var on []string
	for _, f := range features.Registry() {
		enabled := r.PostFormValue(featureField(f.Key)) != ""
		f.Set(&cfg, enabled)
		changed[string(f.Key)] = enabled
		if enabled {
			on = append(on, f.Label)
		}
	}
	if err := store.SetFeaturesConfig(r.Context(), s.writeDB(), cfg); err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.cfg.Events != nil {
		if _, err := s.eventLog(r.Context()).Record(r.Context(), core.Event{
			Kind:    eventFeaturesChanged,
			Payload: map[string]any{"features": changed, "by": "console"},
		}); err != nil {
			s.logger.Warn("console: record features event", "error", err)
		}
	}
	msg := "Optional features saved: all of them are off."
	if len(on) > 0 {
		msg = "Optional features saved: " + strings.Join(on, ", ") +
			" on. Agents pick the change up on their next session."
	}
	settingsFeaturesNotice(w, r, msg, promptSwitched(before, cfg))
}

// settingsFeaturesReset clears the stored override row, so the effective state
// falls back to the file/env configuration -- which, unless the owner set the
// keys there, means every optional feature is off again. Nothing is deleted:
// the feature's data is untouched either way.
func (s *Service) settingsFeaturesReset(w http.ResponseWriter, r *http.Request) {
	before, _ := s.featuresConfig(r.Context())
	if err := store.ClearFeaturesConfig(r.Context(), s.writeDB()); err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.cfg.Events != nil {
		if _, err := s.eventLog(r.Context()).Record(r.Context(), core.Event{
			Kind:    eventFeaturesChanged,
			Payload: map[string]any{"reset": true, "by": "console"},
		}); err != nil {
			s.logger.Warn("console: record features event", "error", err)
		}
	}
	after, _ := s.featuresConfig(r.Context())
	settingsFeaturesNotice(w, r, "Feature override cleared: back to the file/env configuration.", promptSwitched(before, after))
}

func settingsFeaturesFlash(w http.ResponseWriter, r *http.Request, msg string) {
	settingsBack(w, r, "features", "error", msg, "features")
}

// settingsFeaturesNotice answers a features save or reset with its notice.
// switched names a feature whose switch it changed and whose row has a prompt
// for an agent: the page then lands on that row with the prompt open
// (switchedParam). "" lands on the section.
func settingsFeaturesNotice(w http.ResponseWriter, r *http.Request, msg string, switched features.Key) {
	if switched == "" {
		settingsBack(w, r, "features", "notice", msg, "features")
		return
	}
	target := "/console/settings?s=features&" + switchedParam + "=" + url.QueryEscape(string(switched)) +
		"&notice=" + url.QueryEscape(msg) + "#" + featureRowID(switched)
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// promptedFeatures are the features whose rows carry a prompt for an agent:
// a part of the feature its switch cannot change on its own.
var promptedFeatures = []features.Key{features.ToolRules}

// promptSwitched is the first prompted feature whose state differs between
// before and after, or "".
func promptSwitched(before, after config.Features) features.Key {
	for _, key := range promptedFeatures {
		f, ok := features.Get(key)
		if ok && f.Enabled(before) != f.Enabled(after) {
			return key
		}
	}
	return ""
}

// switchedParam is the Settings page's parameter naming the feature whose
// switch the features form just changed (settingsFeaturesNotice), so its row
// opens its prompt for an agent. Page state only: the JSON is the same with
// or without it. It stays in the address, unlike a notice, so a live refresh
// keeps the prompt open while the owner copies it.
const switchedParam = "switched"

// switchedFeatureParam reads switchedParam: absent is none, and a value that
// names no feature, or one given twice, is refused, as s is.
func switchedFeatureParam(q url.Values) (features.Key, error) {
	values, present := q[switchedParam]
	if !present {
		return "", nil
	}
	if len(values) != 1 {
		return "", fmt.Errorf("parameter %q must be provided at most once", switchedParam)
	}
	key := features.Key(values[0])
	if _, ok := features.Get(key); !ok {
		keys := make([]string, 0, len(features.Registry()))
		for _, f := range features.Registry() {
			keys = append(keys, string(f.Key))
		}
		return "", fmt.Errorf("invalid %s %q: valid values are %s", switchedParam, values[0], strings.Join(keys, ", "))
	}
	return key, nil
}

// featureRowID is a feature row's element id, the anchor a switch's prompt
// lands on.
func featureRowID(key features.Key) string { return "feature-" + string(key) }
