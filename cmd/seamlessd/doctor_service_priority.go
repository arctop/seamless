package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/arctop/seamless/internal/shellcmd"
)

// launchdProcessType is the ProcessType of every launchd service file Seamless
// writes. launchd throttles the CPU and I/O of a job that names none (its
// "Standard") and the kernel schedules it below ordinary programs: priority
// 20, where a program started from a terminal has 31. A build or a test suite
// that keeps every core busy then holds the daemon off the CPU for seconds,
// reads and timers alike, and every hook in flight runs out of its time. An
// Interactive job is scheduled as the programs that wait for it are.
const launchdProcessType = "Interactive"

// servicePriorityChecks is a warning for each installed launchd service file
// of Seamless's whose ProcessType is not launchdProcessType, with the commands
// that set it. An update replaces the binaries and leaves a system service's
// file as it is, so one written before Seamless named the key stays throttled
// until someone edits it. No row for a file that is right, absent or
// unreadable, and none off macOS.
func servicePriorityChecks(goos, home string, read func(string) ([]byte, error)) []check {
	if goos != "darwin" {
		return nil
	}
	const name = "service priority"
	var out []check
	warn := func(path, fix string) {
		data, err := read(path)
		if err != nil || plistString(data, "ProcessType") == launchdProcessType {
			return
		}
		out = append(out, check{statusWarn, name, fmt.Sprintf("%s has no ProcessType %s, so macOS runs the service below "+
			"ordinary programs, and hooks time out while builds or tests keep this Mac busy; %s", path, launchdProcessType, fix)})
	}
	for _, label := range []string{launchdLabel, legacyLaunchdLabel} {
		warn(launchdPlist(home, label), "re-run the installer (or `make install` from a clone), which writes it")
	}
	t := shellcmd.ToolsFor(goos)
	for _, label := range []string{systemDaemonLabel, legacySystemDaemonLabel, clientRelayLabel} {
		path := systemDaemonPlistDir + "/" + label + ".plist"
		warn(path, "set it and load the file again: "+strings.Join([]string{
			t.AsRoot(t.Plutil, "-replace", "ProcessType", "-string", launchdProcessType, path),
			t.AsRoot(t.Launchctl, "bootout", "system/"+label),
			t.AsRoot(t.Launchctl, "bootstrap", "system", path),
		}, " && ")+" (if the last one answers Input/output error, the old process is still stopping: run it again)")
	}
	return out
}

// plistString returns the string value of a launchd plist's top-level key, or
// "" when the plist has none or does not parse.
func plistString(data []byte, key string) string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	depth, lastKey := 0, ""
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth != 2 || (t.Name.Local != "key" && t.Name.Local != "string") { // plist > dict > here
				depth++
				lastKey = ""
				continue
			}
			var v string
			if err := dec.DecodeElement(&v, &t); err != nil {
				return ""
			}
			if v = strings.TrimSpace(v); t.Name.Local == "key" {
				lastKey = v
			} else if lastKey == key {
				return v
			} else {
				lastKey = ""
			}
		case xml.EndElement:
			depth--
		}
	}
}
