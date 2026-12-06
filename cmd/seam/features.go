package main

// seam features -- the optional features, on or off, as the daemon resolves
// them.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
)

var featuresCmd = spec("features", groupObservability,
	"the optional features, on or off, as the daemon resolves them",
	noArgs(), bindFeatures, runFeatures).
	withLong(`Prints each optional feature's state as the daemon resolves it: the config
file and its environment variables, then the console's stored override
(Settings > Features). That is the state every gate reads, whatever this
computer's own config file says. One line a feature: its key, on or off, and
its name.

--json prints the daemon's featuresConfig as one line of JSON, an object of
booleans by key:

  {"research":false,"screening":false,...,"tool_rules":true}

for a script. An administrator's install of Claude Code's managed settings,
for one, can write the tool-time rules hook only while tool_rules is on.

It reads the console's settings, which answer the owner alone. Exit 1 when the
daemon cannot be asked, refuses, or answers without the features (a daemon
older than optional features).`)

type featuresOpts struct {
	asJSON *bool
}

func bindFeatures(fs *flag.FlagSet) *featuresOpts {
	return &featuresOpts{asJSON: jsonFlag(fs, "print the daemon's featuresConfig as one line of JSON (for scripts) instead of the text rendering")}
}

// featuresPath is the console route the state comes from: the settings page's
// JSON, whose featuresConfig is the contract seam doctor reads too
// (consoleFeatures).
const featuresPath = "/console/settings?format=json"

func runFeatures(_ context.Context, e *env, o *featuresOpts, _ []string) error {
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	raw, err := featuresConfigRaw(cfg)
	if err != nil {
		return err
	}
	if *o.asJSON {
		// Compacted, never decoded: a key this CLI does not know (a newer
		// daemon's feature) reaches the script as the daemon sent it.
		var line bytes.Buffer
		if err := json.Compact(&line, raw); err != nil {
			return fmt.Errorf("unreadable featuresConfig from %s: %w", featuresPath, err)
		}
		return writeRaw(e.stdout, line.Bytes())
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(raw, &state); err != nil {
		return fmt.Errorf("unreadable featuresConfig from %s: %w", featuresPath, err)
	}
	for _, row := range featureRows(state) {
		fmt.Fprintln(e.stdout, row)
	}
	return nil
}

// featuresConfigRaw is the daemon's featuresConfig object, as sent. An answer
// without one is an error, never an empty object: absent must not read as
// "every feature off" (consoleFeatures says why).
func featuresConfigRaw(cfg config.Config) (json.RawMessage, error) {
	body, err := consoleRaw(cfg, featuresPath)
	if err != nil {
		return nil, err
	}
	var data struct {
		FeaturesConfig json.RawMessage `json:"featuresConfig"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, fmt.Errorf("unreadable console response from %s: %w", featuresPath, err)
	}
	if trimmed := bytes.TrimSpace(data.FeaturesConfig); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("the daemon's settings carry no featuresConfig: it is older than optional features")
	}
	return data.FeaturesConfig, nil
}

// featureRows renders the state, one aligned line a feature: the features this
// CLI knows in the registry's order, with their names, then any other key the
// daemon sent (a newer daemon's), by key. A value that is not a boolean is
// shown as sent.
func featureRows(state map[string]json.RawMessage) []string {
	type row struct{ key, value, label string }
	var rows []row
	known := map[string]bool{}
	for _, f := range features.Registry() {
		key := string(f.Key)
		v, ok := state[key]
		if !ok {
			continue // a daemon older than this feature has no such switch
		}
		known[key] = true
		rows = append(rows, row{key, printable(onOff(v)), f.Label})
	}
	var extra []string
	for key := range state {
		if !known[key] {
			extra = append(extra, key)
		}
	}
	slices.Sort(extra)
	for _, key := range extra {
		rows = append(rows, row{printable(key), printable(onOff(state[key])), ""})
	}
	width := 0
	for _, r := range rows {
		width = max(width, len(r.key))
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		line := fmt.Sprintf("%-*s  %-3s  %s", width, r.key, r.value, r.label)
		out = append(out, strings.TrimRight(line, " "))
	}
	return out
}

// onOff words a feature's value: on, off, or the value as sent when it is not
// a boolean.
func onOff(v json.RawMessage) string {
	switch string(bytes.TrimSpace(v)) {
	case "true":
		return "on"
	case "false":
		return "off"
	default:
		return string(bytes.TrimSpace(v))
	}
}
