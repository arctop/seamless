package main

// Doctor's "hooks' seam" row on a peer_auth client (server_url is the
// socket): who can replace the seam executable the Claude Code hooks run,
// and, for a copy only root can replace, whether it is still the daemon's
// release.
//
// The hooks run seam as the owner, beside every agent, so whoever can
// rewrite that file runs code as the owner at the next hook. Three layouts
// (docs-src/guides/peer-auth.md, "Keep the hooks' seam out of the daemon's
// reach"):
//
//   - the owner's own copy (~/.local/bin/seam): any agent running as the
//     owner can rewrite it;
//   - the daemon's (/opt/seamless/bin/seam): no agent can, and it moves with
//     the daemon's own updates, but a compromised daemon could rewrite it;
//   - root's (/opt/seamless/client/seam): neither can, and an administrator
//     refreshes it after each update, so it may run a release behind.
//
// The row says which one this machine has. It is information, not a fault,
// for the first two (the guide's trade-off); a root's copy built from another
// commit than the daemon's is a warning, with the refresh step.
//
// And doctor's "client.version" row on every client computer (role: client):
// this computer's seamlessd and the seam its hooks run, against the release
// the server names at /healthz (plan:client-updates: client computers follow
// the server's version). Only published releases are compared, as their
// build tokens read (update.BuildToken, update.ParseBuild).

import (
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/update"
)

// guideClientSection is the guide's section on the root-owned client copy.
const guideClientSection = `"Keep the hooks' seam out of the daemon's reach"`

// clientSeamEnv is what the row reads of the machine, injectable for tests.
type clientSeamEnv struct {
	// seams are the seam executables the hooks run, as the settings record them.
	seams []string
	euid  int
	// inspect is the owner and mode of a path without following a final symlink.
	inspect func(string) (fileFacts, error)
	resolve func(string) (string, error)
	// daemonPin reads root's pin of the daemon's account (access.DaemonAccount).
	daemonPin func() (access.DaemonPin, bool, error)
	// revision is the commit a binary was built from (its embedded VCS
	// revision), ok false when it carries none.
	revision func(path string) (string, bool)
	// daemonCommit is the commit the daemon serves at /healthz, ok false when
	// it cannot be read.
	daemonCommit func() (version, commit string, ok bool)
}

// hostClientSeamEnv reads this machine for cfg.
func hostClientSeamEnv(cfg config.Config) clientSeamEnv {
	env := clientSeamEnv{
		euid: os.Geteuid(), inspect: inspectPath, resolve: filepath.EvalSymlinks, daemonPin: access.DaemonAccount,
		revision: binaryRevision,
		daemonCommit: func() (string, string, bool) {
			return healthzCommit(cfg)
		},
	}
	env.seams = hookSeams()
	return env
}

// hookSeams are the seam executables the Claude Code hooks run, as the
// owner's and the managed settings record them.
func hookSeams() []string {
	var settings, seams []string
	if home, err := expandHome("~/.claude/settings.json"); err == nil {
		settings = append(settings, home)
	}
	if managed, err := claudeManagedSettingsFiles(claudeManagedSettingsDir()); err == nil {
		settings = append(settings, managed...)
	}
	for _, path := range settings {
		bin, _, ok := hooks.RecordedCommandPaths(hooks.ClientClaudeCode, path)
		if !ok {
			continue
		}
		if expanded, err := expandHome(bin); err == nil {
			bin = expanded
		}
		if !slices.Contains(seams, bin) {
			seams = append(seams, bin)
		}
	}
	return seams
}

// binaryRevision is the VCS revision Go embedded in the binary at path.
func binaryRevision(path string) (string, bool) {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return "", false
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && s.Value != "" {
			return s.Value, true
		}
	}
	return "", false
}

// healthzCommit asks the daemon cfg dials which release and commit it runs.
// /healthz sends no credential and reveals no data.
func healthzCommit(cfg config.Config) (string, string, bool) {
	h, ok := readHealthz(cfg)
	if !ok || h.commit == "" {
		return "", "", false
	}
	return h.version, h.commit, true
}

// healthzFacts is what a daemon's /healthz says of its build: the version
// without its "+commit", the commit, and the distribution.
type healthzFacts struct {
	version, commit, distribution string
}

// release is the published release the facts name, as the daemon's build
// token reads: ok false for a build that names none.
func (h healthzFacts) release() (update.Version, bool) {
	return update.ParseBuild(update.BuildToken(h.distribution, h.version))
}

// readHealthz asks the daemon cfg dials for its /healthz, through
// cfg.HTTPClient: ok false when it does not answer 200 with JSON.
func readHealthz(cfg config.Config) (healthzFacts, bool) {
	client, err := cfg.HTTPClient(codexActivityTimeout)
	if err != nil {
		return healthzFacts{}, false
	}
	resp, err := client.Get(cfg.ServerURL() + "/healthz")
	if err != nil {
		return healthzFacts{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return healthzFacts{}, false
	}
	var body struct {
		Version      string `json:"version"`
		Commit       string `json:"commit"`
		Distribution string `json:"distribution"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return healthzFacts{}, false
	}
	version, _, _ := strings.Cut(body.Version, "+")
	return healthzFacts{version: version, commit: body.Commit, distribution: body.Distribution}, true
}

// clientSeamChecks is, on a client computer (role: client), the
// client.version row, and the row for each seam the hooks run on a client of
// a peer_auth socket: elsewhere there is no daemon account to keep it from,
// and the report is as it was.
func clientSeamChecks(cfg config.Config) []check {
	var out []check
	if cfg.IsClient() {
		out = append(out, clientVersionRow(hostClientVersionEnv(cfg)))
	}
	if cfg.SocketPath() == "" || (runtime.GOOS != "darwin" && runtime.GOOS != "linux") {
		return out
	}
	return append(out, clientSeamRows(hostClientSeamEnv(cfg))...)
}

// clientVersionEnv is what the client.version row reads, injectable for
// tests.
type clientVersionEnv struct {
	// distribution, version and commit are this seamlessd's stamp.
	distribution, version, commit string
	// seams are the seam executables this computer's hooks run, else the one
	// beside this seamlessd.
	seams []string
	// revision is the commit a binary was built from (its embedded VCS
	// revision), ok false when it carries none.
	revision func(path string) (string, bool)
	// server reads the server's /healthz, ok false when it does not answer.
	server func() (healthzFacts, bool)
}

// hostClientVersionEnv reads this computer for cfg.
func hostClientVersionEnv(cfg config.Config) clientVersionEnv {
	env := clientVersionEnv{distribution: distribution, version: version, commit: commit, revision: binaryRevision,
		server: func() (healthzFacts, bool) { return readHealthz(cfg) }}
	env.seams = hookSeams()
	if len(env.seams) == 0 {
		if seam := resolveSeamBin(""); filepath.IsAbs(seam) {
			env.seams = []string{seam}
		}
	}
	return env
}

// clientVersionRow is the client.version row: this seamlessd's release and
// each hook seam's against the server's.
//
// seam's own version cannot be read from its file: -X stamps are not in a
// binary's build info, and a release's build info holds no tag. Its commit is
// (vcs.revision, as for root's copy above), and every release builds seam and
// seamlessd from the one commit its tag names. So a seam built from the
// server's commit is the server's build, one built from this seamlessd's
// commit is this seamlessd's, and one from any other commit is neither, which
// is a warning: its release cannot be told, and it may be behind.
func clientVersionRow(env clientVersionEnv) check {
	const name = "client.version"
	own, ownRelease := update.ParseBuild(update.BuildToken(env.distribution, env.version))
	ownWords := "this seamlessd, a build that names no release,"
	if ownRelease {
		ownWords = "seamlessd v" + own.String() + " here"
	}
	h, answered := env.server()
	if !answered {
		return check{statusInfo, name, "the server's /healthz did not answer, so " + ownWords + " was not compared with its release"}
	}
	server, serverRelease := h.release()
	if !serverRelease {
		return check{statusInfo, name, "the server runs a build that names no release, so " + ownWords + " was not compared with it"}
	}
	status := statusOK
	var parts []string
	worse := func(s checkStatus) {
		if s > status {
			status = s
		}
	}
	switch {
	case !ownRelease:
		worse(statusInfo)
		parts = append(parts, ownWords+" is not compared with the server's v"+server.String())
	case own.Compare(server) < 0:
		worse(statusWarn)
		parts = append(parts, fmt.Sprintf("seamlessd v%s here is behind the server's v%s", own, server))
	case own.Compare(server) > 0:
		worse(statusInfo)
		parts = append(parts, fmt.Sprintf("seamlessd v%s here is newer than the server's v%s, which client computers follow", own, server))
	default:
		parts = append(parts, fmt.Sprintf("seamlessd here is the server's release, v%s", server))
	}
	ownCommit := env.commit
	if ownCommit == unknownBuildInfo {
		ownCommit = ""
	}
	for _, seam := range env.seams {
		rev, ok := env.revision(seam)
		switch {
		case !ok:
			worse(statusInfo)
			parts = append(parts, fmt.Sprintf("seam %s names no commit, so its release cannot be told", seam))
		case h.commit != "" && strings.HasPrefix(rev, h.commit):
			parts = append(parts, fmt.Sprintf("seam %s is built from the server's commit", seam))
		case ownCommit != "" && strings.HasPrefix(rev, ownCommit):
			parts = append(parts, fmt.Sprintf("seam %s is built from this seamlessd's commit", seam))
		default:
			worse(statusWarn)
			parts = append(parts, fmt.Sprintf("seam %s is built from commit %s, neither this seamlessd's nor the server's, so it may be behind",
				seam, rev[:min(len(rev), shortCommitLen)]))
		}
	}
	detail := strings.Join(parts, "; ")
	if status == statusWarn {
		detail += fmt.Sprintf(": update Seamless on this computer to the server's release, v%s", server)
	}
	return check{status, name, detail}
}

// clientSeamRows judges each seam in env.
func clientSeamRows(env clientSeamEnv) []check {
	const name = "hooks' seam"
	daemonUID, daemonName := -1, "the daemon's account"
	if pin, pinned, err := env.daemonPin(); err == nil && pinned {
		daemonUID, daemonName = int(pin.UID), pin.Name+" (the daemon's account)"
	}
	var out []check
	for _, seam := range env.seams {
		writers, err := pathWriters(seam, env)
		if err != nil {
			continue // the hooks row reports a missing executable
		}
		switch {
		case slices.Contains(writers, env.euid):
			out = append(out, check{statusInfo, name, fmt.Sprintf("the hooks run %s, which your account can replace, and so can every agent "+
				"running as you; install the hooks with --seam naming a copy only root can replace, as the peer_auth guide does under %s",
				seam, guideClientSection)})
		case daemonUID >= 0 && slices.Contains(writers, daemonUID):
			out = append(out, check{statusInfo, name, fmt.Sprintf("the hooks run %s, which %s can replace: it moves with the daemon's own updates, "+
				"and a compromised daemon could rewrite it; to keep it out of the daemon's reach, see the peer_auth guide under %s",
				seam, daemonName, guideClientSection)})
		case len(writers) == 1 && writers[0] == 0:
			out = append(out, rootSeamRow(seam, env))
		default:
			uids := make([]string, 0, len(writers))
			for _, w := range writers {
				uids = append(uids, describeWriter(w))
			}
			out = append(out, check{statusWarn, name, fmt.Sprintf("the hooks run %s, which %s can replace", seam, strings.Join(uids, " and "))})
		}
	}
	return out
}

// anyAccount stands for "every account": a group- or world-writable path.
const anyAccount = -2

func describeWriter(uid int) string {
	if uid == anyAccount {
		return "every account"
	}
	return "uid " + strconv.Itoa(uid)
}

// rootSeamRow is the row for a seam only root can replace: OK, unless it was
// built from another commit than the daemon runs.
func rootSeamRow(seam string, env clientSeamEnv) check {
	const name = "hooks' seam"
	ok := fmt.Sprintf("the hooks run %s, which only root can replace: neither your agents nor the daemon's account can rewrite it", seam)
	rev, haveRev := env.revision(seam)
	version, commit, haveCommit := env.daemonCommit()
	if !haveRev || !haveCommit {
		return check{statusOK, name, ok + "; refresh it as root after each update the daemon installs (the peer_auth guide, " + guideClientSection + ")"}
	}
	if strings.HasPrefix(rev, commit) {
		return check{statusOK, name, ok + fmt.Sprintf("; it is the daemon's release (v%s)", version)}
	}
	short := rev
	if len(short) > 7 {
		short = short[:7]
	}
	return check{statusWarn, name, fmt.Sprintf("the hooks run %s, root's copy, built from commit %s, but the daemon runs v%s (commit %s): "+
		"refresh it as root, as the peer_auth guide does under %s", seam, short, version, commit, guideClientSection)}
}

// pathWriters lists the accounts that could replace path: the owners of the
// file and of every directory above it (the link's and the target's), but
// root, plus anyAccount where a mode lets every account write (a sticky
// directory aside). root is listed only when no one else is.
func pathWriters(path string, env clientSeamEnv) ([]int, error) {
	real, err := env.resolve(path)
	if err != nil {
		return nil, err
	}
	var writers []int
	add := func(uid int) {
		if !slices.Contains(writers, uid) {
			writers = append(writers, uid)
		}
	}
	facts, err := env.inspect(real)
	if err != nil {
		return nil, err
	}
	if facts.uid != 0 {
		add(int(facts.uid))
	}
	if facts.mode.Perm()&0o022 != 0 {
		add(anyAccount)
	}
	starts := []string{filepath.Dir(real)}
	if d := filepath.Dir(filepath.Clean(path)); d != starts[0] {
		starts = append(starts, d)
	}
	for _, start := range starts {
		start, err := env.resolve(start)
		if err != nil {
			return nil, err
		}
		for dir := start; ; dir = filepath.Dir(dir) {
			f, err := env.inspect(dir)
			if err != nil {
				return nil, err
			}
			if f.uid != 0 {
				add(int(f.uid))
			}
			if f.mode.Perm()&0o022 != 0 && f.mode&os.ModeSticky == 0 {
				add(anyAccount)
			}
			if next := filepath.Dir(dir); next == dir {
				break
			}
		}
	}
	if len(writers) == 0 {
		writers = []int{0}
	}
	return writers, nil
}
