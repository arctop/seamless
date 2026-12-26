package main

import (
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/console"
)

// firstRunHooks is the console's Config.HookSetup: the agent clients on this
// computer whose Seamless hooks doctor finds missing or out of date, with the
// command doctor names for it. The console asks only while Home's
// getting-started path waits for the first session, and runs nothing: both
// checks only read the clients' settings files. A finding doctor names no
// command for (an administrator's managed settings) is left to doctor. nil
// under peer_auth: the daemon's own account has no agent's settings to read.
func firstRunHooks(cfg config.Config) func() []console.HookSetup {
	if cfg.PeerAuth.Enabled {
		return nil
	}
	return func() []console.HookSetup {
		var out []console.HookSetup
		add := func(chk check, client, name string) {
			if chk.status != statusOK && strings.Contains(chk.detail, "run: seamlessd install-hooks") {
				out = append(out, console.HookSetup{Client: client, Command: "seamlessd install-hooks --client " + name})
			}
		}
		add(hooksCheck(cfg), "Claude Code", "claude")
		if chk, detected := codexHooksCheck(cfg); detected {
			add(chk, "Codex", "codex")
		}
		return out
	}
}
