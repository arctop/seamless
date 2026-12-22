package main

// peer_auth at the transport edge: the policy, the preflight that refuses a
// deployment in which the boundary would not hold, the Unix-socket listener,
// and the handlers that put each request's principal into its context. The
// policy itself is internal/access; everything past these handlers reads the
// View they install and nothing else.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/shellcmd"
	"github.com/arctop/seamless/internal/store"
)

// errPeerAuthPreflight marks a peer_auth deployment serve refuses to run: a
// boundary that is configured but would not hold is worse than none, because
// the owner believes it is up.
var errPeerAuthPreflight = errors.New("peer_auth preflight")

// peerAuthEnv is what the preflight reads from the running process, injectable
// so tests can play a daemon account without being one.
type peerAuthEnv struct {
	euid    int                             // the daemon's effective uid
	egid    int                             // the daemon's effective gid: the one group a TLS key may be readable by
	resolve access.Resolver                 // OS account lookup
	exe     func() (string, error)          // this binary's path
	inspect func(string) (fileFacts, error) // owner and mode of a path (no symlink follow)
	// systemAccount judges the daemon's uid when no pin names its account
	// (access.SystemAccount; nil is that too, so an env that forgot it is held
	// to the real rule).
	systemAccount func(uid uint32) (bool, string)
	// daemonAccount reads root's pin of the daemon's account
	// (access.DaemonAccount; nil is that too).
	daemonAccount func() (access.DaemonPin, bool, error)
}

// fileFacts is what the permission checks need of one path.
type fileFacts struct {
	uid     uint32
	gid     uint32
	mode    os.FileMode
	isDir   bool
	symlink bool
	socket  bool
}

func defaultPeerAuthEnv() peerAuthEnv {
	return peerAuthEnv{
		euid:          os.Geteuid(),
		egid:          os.Getegid(),
		resolve:       access.LookupAccount,
		exe:           os.Executable,
		inspect:       inspectPath,
		systemAccount: access.SystemAccount,
		daemonAccount: access.DaemonAccount,
	}
}

// isSystemAccount is env.systemAccount, access.SystemAccount when unset.
func (env peerAuthEnv) isSystemAccount(uid uint32) (bool, string) {
	if env.systemAccount == nil {
		return access.SystemAccount(uid)
	}
	return env.systemAccount(uid)
}

// daemonPin is env.daemonAccount, access.DaemonAccount when unset.
func (env peerAuthEnv) daemonPin() (access.DaemonPin, bool, error) {
	if env.daemonAccount == nil {
		return access.DaemonAccount()
	}
	return env.daemonAccount()
}

// guideAccountSection is the guide's section that creates and pins the
// daemon's account.
const guideAccountSection = `"Deploy it: the daemon runs as its own account"`

// pinCommand is the one command line that pins account as the daemon's: the
// guide's two lines as one, with sudo and the tools root runs named by their
// full paths (shellcmd). id runs as the owner, so it stays a bare name.
// account must be ValidDaemonAccountName: it is printed into a shell command.
func pinCommand(account string) string {
	t := shellcmd.ToolsFor(runtime.GOOS)
	return fmt.Sprintf(`echo "%s $(id -u %s)" | %s && %s`, account, account,
		t.AsRoot(t.Tee, access.DaemonAccountPath, ">/dev/null"), t.AsRoot(t.Chmod, "0644", access.DaemonAccountPath))
}

// releaseSignersInstallCommand is the command root runs to put the release
// signers' file at path, root's and 0644, on goos: sudo and install by their
// full paths (shellcmd), the file the owner names in its placeholder.
func releaseSignersInstallCommand(goos, path string) string {
	t := shellcmd.ToolsFor(goos)
	return t.AsRoot(t.Install, "-o", "root", "-m", "0644", "<release_signers>", shellcmd.PosixArg(path))
}

// noPinNote is serve's warning and doctor's row when no pin names the
// daemon's account.
func (rt *peerAuthRuntime) noPinNote() string {
	return fmt.Sprintf("no pin at %s names the daemon's account, so seam approve, seam touchid enroll and the Touch ID approver "+
		"fall back to accepting any system account as the daemon's, another service's or a restricted role account included: "+
		"pin this one, as an administrator: %s", access.DaemonAccountPath, pinCommand(rt.daemonAccountName()))
}

// daemonAccountName is the name of the account this process runs as, for the
// pin command: "_seamless", the guide's, when that is the owner or root (not
// the daemon's) or the name does not resolve to one a pin may hold.
func (rt *peerAuthRuntime) daemonAccountName() string {
	if rt.env.euid > 0 && rt.env.euid != int(rt.policy.Owner().UID) && rt.env.resolve != nil {
		if a, err := rt.env.resolve(strconv.Itoa(rt.env.euid)); err == nil && a.UID == uint32(rt.env.euid) && access.ValidDaemonAccountName(a.Name) {
			return a.Name
		}
	}
	return "_seamless"
}

// peerAuthRuntime is peer_auth as serve runs it.
type peerAuthRuntime struct {
	policy *access.Policy
	cfg    config.PeerAuth
	env    peerAuthEnv
}

// preparePeerAuth builds the policy and runs the filesystem preflight, before
// serve opens or creates anything: the daemon must not run as the owner (whose
// processes would then read every file it writes) nor as root, and must run as
// the account root pinned (access.DaemonAccount) or, with no pin, as a system
// account (access.SystemAccount): seam approve and the Touch ID approver refuse
// any other daemon. A pin that is there but not believed is refused, and so is
// a restricted account that is the pinned one. The data directory, the config
// file and this binary must be beyond the owner's reach; and the socket
// directory must be one only the daemon (or root) can write.
func preparePeerAuth(cfg config.Config, env peerAuthEnv) (*peerAuthRuntime, error) {
	if !access.PeerCredSupported {
		return nil, fmt.Errorf("%w: this platform has no Unix-socket peer credentials Seamless can read (macOS and Linux only)", errPeerAuthPreflight)
	}
	policy, err := access.New(cfg.PeerAuth, env.resolve)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPeerAuthPreflight, err)
	}
	// Warrant executors (warrants.executors) are principals of their own on
	// the socket, whether or not the warrants feature is on right now: the
	// door knows them, and the MCP surface answers them only while it is.
	if policy, err = policy.WithExecutors(cfg.Warrants.Executors, env.resolve); err != nil {
		return nil, fmt.Errorf("%w: %w", errPeerAuthPreflight, err)
	}
	rt := &peerAuthRuntime{policy: policy, cfg: cfg.PeerAuth, env: env}
	if problems := rt.filesystemProblems(cfg, true); len(problems) > 0 {
		return nil, fmt.Errorf("%w: %s", errPeerAuthPreflight, strings.Join(problems, "; "))
	}
	return rt, nil
}

// filesystemProblems lists every reason the files would not hold the boundary,
// for serve (which refuses on any) and doctor (which reports each). create lets
// serve make a missing data dir; doctor only looks.
func (rt *peerAuthRuntime) filesystemProblems(cfg config.Config, create bool) []string {
	var problems []string
	owner := rt.policy.Owner()
	pin, pinned, pinErr := rt.env.daemonPin()
	switch {
	case rt.env.euid == int(owner.UID):
		problems = append(problems, fmt.Sprintf("the daemon runs as %s, the owner: every process of that account could read the data directory directly -- run it as its own account (a LaunchDaemon or systemd unit with a dedicated user)", owner.Name))
	case rt.env.euid == 0:
		problems = append(problems, "the daemon runs as root: run it as its own unprivileged account (a LaunchDaemon with UserName, or a systemd unit with User=)")
	case pinErr != nil:
		// Below, whoever runs this.
	default:
		ok, rule := access.DaemonUID(uint32(rt.env.euid), pin, pinned, rt.env.isSystemAccount)
		switch {
		case ok:
		case pinned:
			problems = append(problems, fmt.Sprintf("the daemon runs as uid %d, but %s, and seam approve and the Touch ID approver accept no other: "+
				"run the daemon as %s, or have root rewrite the pin as the peer_auth guide does under %s", rt.env.euid, rule, pin.Name, guideAccountSection))
		default:
			problems = append(problems, fmt.Sprintf("the daemon runs as uid %d, which is not a system account (%s), and with no pin at %s, seam approve "+
				"and the Touch ID approver refuse a daemon that is not one: run it as a system account, created and pinned as the peer_auth "+
				"guide does under %s (dscl with a uid below 500 on macOS, useradd --system on Linux)", rt.env.euid, rule, access.DaemonAccountPath, guideAccountSection))
		}
	}
	if pinErr != nil {
		problems = append(problems, fmt.Sprintf("%v -- serve and its clients trust no daemon while it stands: have root rewrite it as the peer_auth guide does under %s", pinErr, guideAccountSection))
	}
	if pinned {
		for _, a := range rt.policy.RestrictedAccounts() {
			if a.UID == pin.UID {
				problems = append(problems, fmt.Sprintf("peer_auth.restricted lists %s (uid %d), the account %s pins as the daemon's: the clients would trust "+
					"a socket it serves -- list another account, or have root correct the pin", a.Name, a.UID, pin.Path))
			}
		}
	}
	if p := rt.privateDirProblem("data_dir", cfg.DataDir, create); p != "" {
		problems = append(problems, p)
	}
	if p := rt.socketDirProblem(filepath.Dir(rt.cfg.Socket.Path)); p != "" {
		problems = append(problems, p)
	}
	if src := cfg.SourcePath(); src != "" {
		if p := rt.trustedFileProblem(configFileWhat, src); p != "" {
			problems = append(problems, p)
		}
	}
	if exe, err := rt.env.exe(); err != nil {
		problems = append(problems, "cannot locate this binary to check who may replace it: "+err.Error())
	} else if p := rt.trustedFileProblem("seamlessd binary", exe); p != "" {
		problems = append(problems, p)
	}
	// update.release_signers decides which releases the daemon's own updater
	// installs, so not even the daemon's account may change it: root's file,
	// through root's directories, and keys serve can read.
	if path := cfg.Update.ReleaseSigners; path != "" {
		fsys := signersFS{euid: rt.env.euid, inspect: rt.env.inspect, open: func(p string) (io.ReadCloser, error) { return os.Open(p) }}
		if _, err := loadReleaseSigners(path, true, fsys); err != nil {
			problems = append(problems, err.Error()+" -- have root install it: "+releaseSignersInstallCommand(runtime.GOOS, path))
		}
	}
	// The TLS pair: whoever can read the key serves the console's own name with
	// the real certificate, on another port or address, and whoever can rewrite
	// either file decides what the daemon presents at its next start.
	if cfg.TLSEnabled() {
		for _, f := range []struct{ what, path string }{
			{tlsCertWhat, cfg.TLS.CertFile},
			{tlsKeyWhat, cfg.TLS.KeyFile},
		} {
			if p := rt.trustedFileProblem(f.what, f.path); p != "" {
				problems = append(problems, p+rt.tlsLayoutHint())
			}
		}
	}
	return problems
}

// tlsCertWhat and tlsKeyWhat are how the preflight names the TLS pair. The key
// is a secret, so like the config file it must also be unreadable by other
// accounts.
const (
	tlsCertWhat = "tls.cert_file"
	tlsKeyWhat  = "tls.key_file"
)

// tlsLayoutHint ends a TLS file's problem with where the guide keeps the pair.
func (rt *peerAuthRuntime) tlsLayoutHint() string {
	return fmt.Sprintf(" -- keep the certificate and key under /opt/seamless/etc/tls (root:%s, the key 0640) and point tls.cert_file "+
		"and tls.key_file there, as the peer_auth guide does under %s", rt.daemonAccountName(), guideMoveSection)
}

// guideMoveSection is the guide's section that moves an existing install over,
// TLS files included.
const guideMoveSection = `"Move an existing install over"`

// privateDirProblem checks a directory only the daemon may enter: owned by the
// daemon's account, no group or world bits at all, and reached through
// directories no other account can rewrite. create makes a missing directory
// (0700) once its parent has passed.
func (rt *peerAuthRuntime) privateDirProblem(key, dir string, create bool) string {
	if p := rt.ancestorProblem(key, dir); p != "" {
		return p
	}
	facts, err := rt.env.inspect(dir)
	if errors.Is(err, os.ErrNotExist) && create {
		if mkErr := os.Mkdir(dir, 0o700); mkErr != nil {
			return fmt.Sprintf("%s %s does not exist and could not be created: %v", key, dir, mkErr)
		}
		facts, err = rt.env.inspect(dir)
	}
	if err != nil {
		return fmt.Sprintf("%s %s: %v", key, dir, err)
	}
	switch {
	case facts.symlink:
		return fmt.Sprintf("%s %s is a symlink: point the config at the real directory", key, dir)
	case !facts.isDir:
		return fmt.Sprintf("%s %s is not a directory", key, dir)
	case int(facts.uid) != rt.env.euid:
		return fmt.Sprintf("%s %s is owned by uid %d, not the daemon's account (uid %d): chown it to the daemon's account", key, dir, facts.uid, rt.env.euid)
	case facts.mode.Perm()&0o077 != 0:
		return fmt.Sprintf("%s %s is mode %04o: it must be 0700 (no group or world access) -- chmod 700 %s", key, dir, facts.mode.Perm(), dir)
	}
	return ""
}

// socketDirProblem checks the socket's directory: it may be searchable by the
// accounts that connect, but writable by nobody except the daemon (or root),
// since whoever can write it can unlink the socket and listen in its place --
// and every caller would then hand its traffic to an impostor.
func (rt *peerAuthRuntime) socketDirProblem(dir string) string {
	if p := rt.ancestorProblem("peer_auth.socket.path", dir); p != "" {
		return p
	}
	facts, err := rt.env.inspect(dir)
	if err != nil {
		return fmt.Sprintf("socket directory %s: %v -- create it (owned by the daemon's account, mode 0755)", dir, err)
	}
	switch {
	case facts.symlink:
		return fmt.Sprintf("socket directory %s is a symlink: point peer_auth.socket.path at the real directory", dir)
	case !facts.isDir:
		return fmt.Sprintf("socket directory %s is not a directory", dir)
	case facts.uid != 0 && int(facts.uid) != rt.env.euid:
		return fmt.Sprintf("socket directory %s is owned by uid %d: it must belong to the daemon's account or root", dir, facts.uid)
	case facts.mode.Perm()&0o022 != 0:
		return fmt.Sprintf("socket directory %s is mode %04o: it must not be group- or world-writable (0755 lets callers reach the socket without letting them replace it)", dir, facts.mode.Perm())
	}
	return ""
}

// configFileWhat is how the preflight names the config file. It holds secrets,
// so like the TLS key (tlsKeyWhat) it must also be unreadable by other
// accounts.
const configFileWhat = "config file"

// trustedFileProblem checks a file the daemon trusts (its config, its own
// binary, its TLS pair): whoever can rewrite it can switch the boundary off at
// the next start, so it must belong to root or the daemon's account and be
// writable by no one else, through directories no one else can rewrite. The
// TLS key must also be readable by no account but the daemon's: world-readable
// never, group-readable only by the daemon's own group.
func (rt *peerAuthRuntime) trustedFileProblem(what, path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Sprintf("%s %s: %v", what, path, err)
	}
	if p := rt.ancestorProblem(what, real); p != "" {
		return p
	}
	// A symlink's own directory decides what the link points at next start.
	if real != filepath.Clean(path) {
		if p := rt.ancestorProblem(what, path); p != "" {
			return p
		}
	}
	facts, err := rt.env.inspect(real)
	if err != nil {
		return fmt.Sprintf("%s %s: %v", what, real, err)
	}
	switch {
	case facts.uid != 0 && int(facts.uid) != rt.env.euid:
		return fmt.Sprintf("%s %s is owned by uid %d: it must belong to root or the daemon's account, or that account can rewrite the daemon's rules", what, real, facts.uid)
	case facts.mode.Perm()&0o022 != 0:
		return fmt.Sprintf("%s %s is mode %04o: it must not be group- or world-writable", what, real, facts.mode.Perm())
	case what == configFileWhat && facts.mode.Perm()&0o004 != 0:
		return fmt.Sprintf("%s %s is mode %04o: every account can read it, and it holds the bearer key; %s", what, real, facts.mode.Perm(), rt.groupOnlyFix(facts))
	case what == tlsKeyWhat && facts.mode.Perm()&0o004 != 0:
		return fmt.Sprintf("%s %s is mode %04o: every account can read the TLS private key, and with it serve this daemon's name; %s", what, real, facts.mode.Perm(), rt.groupOnlyFix(facts))
	case what == tlsKeyWhat && facts.mode.Perm()&0o040 != 0 && int(facts.gid) != rt.env.egid:
		// 0600 keeps a key the daemon's account owns readable by it; a key root
		// owns would then be root's alone, and the daemon could not load it.
		fix := "chgrp it to the daemon's group"
		if int(facts.uid) == rt.env.euid {
			fix += ", or make it 0600"
		}
		return fmt.Sprintf("%s %s is mode %04o with group %d, not the daemon's group (%d): that group's members can read the TLS private key; %s", what, real, facts.mode.Perm(), facts.gid, rt.env.egid, fix)
	}
	return ""
}

// groupOnlyFix is the advice for a file every account can read: 0640, with
// the daemon's group as its group. A file in another group would be closed
// to the daemon at 0640 when root owns it, and open to that group's members
// when the daemon's account does, so it is told to take the daemon's group
// first.
func (rt *peerAuthRuntime) groupOnlyFix(facts fileFacts) string {
	if int(facts.gid) == rt.env.egid {
		return "make it 0640, readable by the daemon's group only"
	}
	return fmt.Sprintf("chgrp it to the daemon's group (%d) and make it 0640, readable by that group only", rt.env.egid)
}

// ancestorProblem walks every directory above path (symlinks resolved first)
// and refuses one another account could rewrite: owned by someone other than
// root or the daemon's account, or group/world-writable without the sticky bit.
// A directory the owner account controls anywhere above the data is a
// directory it can rename the data out of and replace.
func (rt *peerAuthRuntime) ancestorProblem(key, path string) string {
	parent := filepath.Dir(filepath.Clean(path))
	real, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return fmt.Sprintf("%s %s: %v", key, parent, err)
	}
	for dir := real; ; dir = filepath.Dir(dir) {
		facts, err := rt.env.inspect(dir)
		if err != nil {
			return fmt.Sprintf("%s: directory %s: %v", key, dir, err)
		}
		sticky := facts.mode&os.ModeSticky != 0
		switch {
		case facts.uid != 0 && int(facts.uid) != rt.env.euid:
			return fmt.Sprintf("%s: directory %s above it is owned by uid %d, who could rename it away and replace it -- keep the daemon's files under directories owned by root or the daemon's account (outside any person's home)", key, dir, facts.uid)
		case facts.mode.Perm()&0o022 != 0 && !sticky:
			return fmt.Sprintf("%s: directory %s above it is mode %04o, writable by other accounts", key, dir, facts.mode.Perm())
		}
		if next := filepath.Dir(dir); next == dir {
			return ""
		}
	}
}

// projectProblems checks the config file's locks against the projects table:
// every project it force-locks must exist -- a misspelled entry leaves the
// project it meant open, which is exactly the failure peer_auth exists to
// prevent -- and must carry an isolation fence (confidential or sealed), which
// keeps it out of the family, parent and cross-project gardener surfaces the
// policy does not reach on its own. A console lock is not checked here: the
// store holds those rules at the write, and a refusal to start could only be
// cleared by hand.
func projectProblems(ctx context.Context, db *sql.DB, policy *access.Policy) ([]string, error) {
	var problems []string
	for _, slug := range policy.ForceLocked() {
		p, found, err := store.ProjectBySlug(ctx, db, slug)
		if err != nil {
			return nil, err
		}
		if !found {
			problems = append(problems, fmt.Sprintf("peer_auth names project %q, which does not exist: if that is a typo, the project it meant is NOT protected", slug))
			continue
		}
		if !p.Isolation.FencesOutbound() {
			problems = append(problems, fmt.Sprintf("project %q is locked (peer_auth) but its isolation is %s: make it confidential first (seam project isolation %s confidential --yes)", slug, isolationWord(p.Isolation), slug))
		}
	}
	return problems, nil
}

func isolationWord(i core.Isolation) string {
	if i == "" {
		return string(core.IsolationOpen)
	}
	return string(i)
}

// listenSocket binds the peer_auth socket: a stale socket of the daemon's own
// is removed first (the data-dir lock already proved no other daemon of this
// install is running), anything else at the path is refused, and the file gets
// the configured mode and group.
func (rt *peerAuthRuntime) listenSocket() (net.Listener, error) {
	path := rt.cfg.Socket.Path
	if facts, err := rt.env.inspect(path); err == nil {
		if !facts.socket || int(facts.uid) != rt.env.euid {
			return nil, fmt.Errorf("%w: %s exists and is not this daemon's socket: remove it by hand if it is stale", errPeerAuthPreflight, path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("seamlessd.serve: remove stale socket %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("seamlessd.serve: socket %s: %w", path, err)
	}
	mode, err := rt.cfg.Socket.SocketFileMode()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("seamlessd.serve: listen on %s: %w", path, err)
	}
	if err := os.Chmod(path, os.FileMode(mode)); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("seamlessd.serve: chmod socket %s: %w", path, err)
	}
	if g := strings.TrimSpace(rt.cfg.Socket.Group); g != "" {
		gid, err := lookupGID(g)
		if err != nil {
			_ = ln.Close()
			return nil, fmt.Errorf("seamlessd.serve: peer_auth.socket.group: %w", err)
		}
		if err := os.Chown(path, -1, gid); err != nil {
			_ = ln.Close()
			return nil, fmt.Errorf("seamlessd.serve: chgrp socket %s to %s (the daemon's account must be a member): %w", path, g, err)
		}
	}
	return ln, nil
}

func lookupGID(name string) (int, error) {
	var (
		g   *user.Group
		err error
	)
	if _, nerr := strconv.Atoi(name); nerr == nil {
		g, err = user.LookupGroupId(name)
	} else {
		g, err = user.LookupGroup(name)
	}
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

// ownerHandler marks every TCP request as the owner's. The bearer key still
// decides whether a request is authenticated at all; this only says whose reach
// an authenticated one carries. A request a relay peer_auth.relays maps
// forwarded is judged again inside the device edge (relayHandler).
func ownerHandler(policy *access.Policy, next http.Handler) http.Handler {
	view := policy.OwnerView()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(access.WithView(r.Context(), view)))
	})
}

// peerCredKey carries the kernel's answer for one socket connection from
// ConnContext to peerHandler.
type peerCredKey struct{}

type peerCred struct {
	uid uint32
	err error
	// chain walks the connecting process's parent chain (access.Peer.Chain),
	// per request: the tree as it is when the request runs. Nil when the
	// kernel named no process for the connection (chainErr says why).
	chain    func() ([]access.ChainHop, error)
	chainErr error
}

// peerConnContext reads the peer's uid, and the process that connected, once
// per connection, at accept, from the kernel. It never fails the connection:
// peerHandler refuses a request whose connection has no credential, and a
// connection whose process could not be read simply holds no lease.
func peerConnContext(ctx context.Context, c net.Conn) context.Context {
	uid, err := access.PeerUID(c)
	cred := peerCred{uid: uid, err: err}
	if err == nil {
		if peer, perr := access.ReadPeer(c); perr != nil {
			cred.chainErr = perr
		} else {
			cred.chain = peer.Chain
		}
	}
	return context.WithValue(ctx, peerCredKey{}, cred)
}

// peerReadBound bounds the store reads the peer_auth edge makes for one
// request before its route runs, together: whether access requests are on,
// the leases on the caller's process chain, and a restricted account's reach
// and family_fences. The route's own bound starts only after them -- Bash's
// pre-tool-use gets hooks.ToolRulesHookTimeout inside the seam client's 1s --
// so the edge gets half of it. Unbounded, a lease read queued behind a long
// statement on the store's one writer connection could spend the client's
// whole second here, and the hook then failed open before it began.
//
// The reads go through the store's read pool (store.ActiveAccessLeasesFor,
// store.ReachProjects), so only a pool that cannot serve them reaches the
// bound. A read that runs out answers as a failed read does, closed: no lease,
// so every locked project stays locked for that request (leasedView); a 503
// for a restricted account, whichever of its reads ran out, rather than a
// reach it would misread as no projects (restrictedReachView). Nothing is
// remembered: the next request reads again.
const peerReadBound = hooks.ToolRulesHookTimeout / 2

// edgeReadBound is the bound storeLeasesWith gives the edge: peerReadBound.
// This package's tests raise it (TestMain), as their hook rigs raise the
// hooks' bound (paHookTimeout), so a race run on a loaded machine never spends
// it; a test of the bound itself sets peerLeases.bound.
var edgeReadBound = peerReadBound

// peerLeases is how peerHandler opens locked projects: it loads the live
// leases of a process chain (store.ActiveAccessLeasesFor) at now. The zero
// value loads none, so every locked project stays locked.
type peerLeases struct {
	load func(ctx context.Context, processKeys []string, now time.Time) ([]access.Lease, error)
	now  func() time.Time
	// chains reports, for one request, whether to walk the owner's process
	// chain even while nothing is locked: read grants (access requests:
	// isolation.requests, or the family_fences feature, requestsOn) under
	// peer_auth are keyed on it. Asked per request, so the walk follows the
	// console's toggle and costs nothing while access requests are off. Nil
	// walks none.
	chains func(ctx context.Context) bool
	// reach loads the projects a restricted account's reach is drawn from for
	// one request (store.ReachProjects), on this socket or through a relay:
	// the open ones, and the confidential or sealed ones a single-project
	// only entry may name. The View applies the account's rule and drops the
	// locked ones. Nil loads none, so such an account reaches only the global
	// scope, read-only.
	reach func(ctx context.Context) (store.RestrictedReachStates, error)
	// familyFences reports, for one request, whether the family_fences
	// feature is on (the console's override over the file's), which a
	// family-shaped restricted entry needs to reach anything. An error
	// refuses the request. Nil reads it off: such an entry then reaches
	// nothing.
	familyFences func(ctx context.Context) (bool, error)
	// tabGrants loads the tab grants a family-shaped restricted account's
	// process chain holds (store.TabGrantsFor; plan dispatcher-hub, DA-T3),
	// live and ended: the View keeps the live ones that are its own
	// (access.View.WithTabGrants). Nil loads none, so no grantable project is
	// reached.
	tabGrants func(ctx context.Context, processKeys []string) ([]store.AccessGrant, error)
	// expired records access.expired for a tab grant whose end passed with no
	// revocation and none recorded yet (store.TabGrantExpiryDue), at the first
	// judgment after the end -- the gardener's sweep records the rest. Nil
	// records nothing here.
	expired func(ctx context.Context, g store.AccessGrant, now time.Time)
	// bound bounds the reads above for one request, together (peerReadBound,
	// through storeLeasesWith). Zero leaves them to the request's context.
	bound time.Duration
}

// edgeContext is the context the edge's reads for one request share: ctx
// bounded at l.bound, or ctx itself when l.bound is zero. The route is served
// with the request's own context, never this one.
func (l peerLeases) edgeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if l.bound <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, l.bound)
}

// storeLeases is the daemon's peerLeases: rows from the database, judged
// again by the View, with the optional features read over an empty base (the
// console's stored override alone).
func storeLeases(db *sql.DB) peerLeases { return storeLeasesWith(db, config.Features{}) }

// storeLeasesWith is storeLeases with the file/env optional-features base the
// console's override is layered over: serve passes cfg.Features. The edge's
// reads share edgeReadBound (peerReadBound).
//
// This is the one live features read that does not keep the last good
// override (store.LiveFeaturesConfig, liveFeatures): family_fences on is what
// lets a family-shaped restricted account reach any project, so a failed read
// must close that reach, never open it on a remembered on. It answers its
// error, on which the edge refuses the request (restrictedReachView): read as
// off, it would serve an account that reaches nothing, and a declared lock
// would answer as a missing one. Its reads that succeed still refresh the
// handle's last good for the other callers.
func storeLeasesWith(db *sql.DB, base config.Features) peerLeases {
	return peerLeases{
		familyFences: func(ctx context.Context) (bool, error) {
			feats, _, err := store.FeaturesConfig(ctx, db, base)
			if err != nil {
				return false, err
			}
			return features.Enabled(feats, features.FamilyFences), nil
		},
		load: func(ctx context.Context, keys []string, now time.Time) ([]access.Lease, error) {
			rows, err := store.ActiveAccessLeasesFor(ctx, db, keys, now)
			if err != nil {
				return nil, err
			}
			return store.AccessLeases(rows), nil
		},
		now: time.Now,
		tabGrants: func(ctx context.Context, keys []string) ([]store.AccessGrant, error) {
			return store.TabGrantsFor(ctx, db, keys)
		},
		reach: func(ctx context.Context) (store.RestrictedReachStates, error) {
			return store.ReachProjects(ctx, db)
		},
		bound: edgeReadBound,
	}
}

// peerHandler admits a socket request only when the kernel named a peer the
// policy knows, and serves it with that peer's View. Everyone else gets 403
// before any route runs. For the owner, while the policy locks a project, the
// View also carries the connection's process chain and the leases live on it
// (leasedView). The store reads that build the View share leases.bound
// (peerReadBound), and each answers closed when it runs out.
func peerHandler(policy *access.Policy, leases peerLeases, logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cred, ok := r.Context().Value(peerCredKey{}).(peerCred)
		if !ok || cred.err != nil {
			logger.Warn("peer_auth: socket request without a peer credential", "error", cred.err)
			access.NoteRefusal(r.Context(), screening.RefusedPeerUnknown)
			http.Error(w, "forbidden: no peer credential", http.StatusForbidden)
			return
		}
		view, known := policy.PeerView(cred.uid)
		if !known && policy.RestrictedDisabled(cred.uid) {
			logger.Error("peer_auth: refused a restricted account whose entry is disabled: its exclude names a project "+
				"that does not exist (seamlessd doctor names it)", "uid", cred.uid)
			access.NoteRefusal(r.Context(), screening.RefusedPeerUnknown)
			http.Error(w, fmt.Sprintf("forbidden: uid %d's peer_auth.restricted entry is disabled until the owner corrects it "+
				"(seamlessd doctor names the cause)", cred.uid), http.StatusForbidden)
			return
		}
		if !known {
			logger.Warn("peer_auth: refused socket peer", "uid", cred.uid)
			access.NoteRefusal(r.Context(), screening.RefusedPeerUnknown)
			http.Error(w, fmt.Sprintf("forbidden: uid %d is not configured under peer_auth", cred.uid), http.StatusForbidden)
			return
		}
		if view.Principal().Kind == access.KindExecutor && !executorRoute(r.URL.Path) {
			// A warrant executor reaches the MCP endpoint alone, where only
			// the warrant tools answer it -- with a control list, also the
			// task reads of those projects' metadata: no console, hook, A2A
			// or feed.
			access.NoteRefusal(r.Context(), screening.RefusedPeerUnreach)
			http.Error(w, "forbidden: a warrant executor reaches /api/mcp only (the warrant tools, and with a control "+
				"list the task reads of those projects)", http.StatusForbidden)
			return
		}
		edge, cancel := leases.edgeContext(r.Context())
		defer cancel()
		if view.Principal().Kind == access.KindOwner && (policy.HasLocked() || (leases.chains != nil && leases.chains(edge))) {
			view = leasedView(edge, policy, cred, leases, logger, view)
		}
		if view.Principal().Kind == access.KindRestricted {
			if _, shaped := view.FamilyShaped(); shaped {
				// A family-shaped entry's conversations are held by their
				// process chain (the clearance rule), so its view carries it,
				// and the tab grants that chain holds (DA-T3).
				view = restrictedChainView(policy, cred, logger, view)
			}
			var err error
			if view, err = restrictedReachView(edge, r.Context(), leases, view); err != nil {
				refuseUnreadReach(w, logger, err, "uid", cred.uid)
				return
			}
		}
		ctx := access.WithView(r.Context(), view)
		if view.Principal().Kind == access.KindOwner {
			ctx = access.WithAgentChain(ctx, sync.OnceValue(func() bool { return chainHasAgent(cred) }))
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// reachUnreadError is a restricted account's request whose reach could not be
// read: what names the read that failed, for the refusal and the log.
type reachUnreadError struct {
	what string
	err  error
}

func (e *reachUnreadError) Error() string { return e.what + " could not be read: " + e.err.Error() }
func (e *reachUnreadError) Unwrap() error { return e.err }

// restrictedReachView is a restricted account's view with its reach attached,
// on this machine's socket and through a relay alike: the projects' states
// right now, judged per request like a lease, and, for a family-shaped entry,
// whether family_fences is on and the live tab grants its chain holds (a relay's
// keys name the relay, so only a grant to that relay's process matches). The
// View applies the account's rule.
//
// Any of the three reads that fails, or runs out of the edge's bound (edge),
// is an error, on which the caller refuses the request (refuseUnreadReach). A
// view drawn without one of them reaches less than the account does, and
// everything it answers then -- a declared lock is "not found", a project of
// its own is unknown -- reads as a fact. ctx is the request's own context,
// which records a tab grant whose end passed.
func restrictedReachView(edge, ctx context.Context, leases peerLeases, view access.View) (access.View, error) {
	var (
		states store.RestrictedReachStates
		family bool
		err    error
	)
	if leases.reach != nil {
		if states, err = leases.reach(edge); err != nil {
			return view, &reachUnreadError{what: "the project list", err: err}
		}
	}
	if _, shaped := view.FamilyShaped(); shaped {
		if leases.familyFences != nil {
			if family, err = leases.familyFences(edge); err != nil {
				return view, &reachUnreadError{what: "whether family fences are on", err: err}
			}
		}
		if view, err = tabGrantedView(edge, ctx, leases, view); err != nil {
			return view, &reachUnreadError{what: "the account's tab grants", err: err}
		}
	}
	return view.WithReachStates(states.States(family)), nil
}

// refuseUnreadReach answers a restricted account's request whose reach could
// not be read: 503, naming the read that failed and never its error, which the
// log carries with who (its attributes). It says nothing of any project or
// lock, and the next request reads again.
func refuseUnreadReach(w http.ResponseWriter, logger *slog.Logger, err error, who ...any) {
	what := "the account's reach"
	var unread *reachUnreadError
	if errors.As(err, &unread) {
		what = unread.what
	}
	logger.Warn("peer_auth: a restricted account's reach is unavailable; refusing its request", append(who, "error", err)...)
	http.Error(w, "service unavailable: "+what+" could not be read; ask again", http.StatusServiceUnavailable)
}

// executorRoute reports whether path is one a warrant executor may reach:
// the MCP endpoint.
func executorRoute(path string) bool {
	return path == "/api/mcp" || strings.HasPrefix(path, "/api/mcp/")
}

// chainHasAgent reports whether an agent program is in the connection's process
// chain as the kernel names it. A chain that cannot be walked counts as an
// agent's: the guards that ask would rather send the owner to the console.
func chainHasAgent(cred peerCred) bool {
	if cred.chain == nil {
		return true
	}
	hops, err := cred.chain()
	if err != nil {
		return true
	}
	for _, h := range hops {
		if approval.IsAgentProgram(h.Name) {
			return true
		}
	}
	return false
}

// leasedView is the owner's socket view with the connection's process chain
// and its live leases attached. It fails closed: a connection whose process
// the kernel did not name, a chain that cannot be walked (the process that
// connected is gone), or a lease lookup that fails or runs out of the edge's
// bound (ctx, peerReadBound) leaves the view without a lease, on which every
// locked project stays locked.
func leasedView(ctx context.Context, policy *access.Policy, cred peerCred, leases peerLeases, logger *slog.Logger, plain access.View) access.View {
	if cred.chain == nil {
		logger.Debug("peer_auth: no process for this connection; locked projects stay locked", "error", cred.chainErr)
		return plain
	}
	hops, err := cred.chain()
	if err != nil {
		logger.Warn("peer_auth: process chain unavailable; locked projects stay locked", "error", err)
		return plain
	}
	view, ok := policy.PeerChainView(cred.uid, access.Tokens(hops))
	if !ok || !view.Principal().HasProcess || leases.load == nil {
		return view
	}
	now := time.Now
	if leases.now != nil {
		now = leases.now
	}
	at := now()
	keys := make([]string, 0, len(hops))
	for _, h := range hops {
		keys = append(keys, h.Token.Key())
	}
	rows, err := leases.load(ctx, keys, at)
	if err != nil {
		logger.Warn("peer_auth: lease lookup failed; locked projects stay locked", "error", err)
		return view
	}
	return view.WithLeases(at, rows)
}

// restrictedChainView is a family-shaped restricted account's socket view with
// the connection's kernel-verified process chain attached: the holder of its
// clearance. It fails closed: a connection whose process the kernel did not
// name, or a chain that cannot be walked, leaves the plain view, which
// reaches the family's plain members alone (access.View.WithReachStates).
func restrictedChainView(policy *access.Policy, cred peerCred, logger *slog.Logger, plain access.View) access.View {
	if cred.chain == nil {
		logger.Debug("peer_auth: no process for a restricted account's connection; it reaches its family's plain members alone",
			"uid", cred.uid, "error", cred.chainErr)
		return plain
	}
	hops, err := cred.chain()
	if err != nil {
		logger.Warn("peer_auth: a restricted account's process chain is unavailable; it reaches its family's plain members alone",
			"uid", cred.uid, "error", err)
		return plain
	}
	view, ok := policy.PeerChainView(cred.uid, access.Tokens(hops))
	if !ok {
		return plain
	}
	return view
}

// tabGrantedView is a family-shaped restricted account's chained view with the
// live tab grants its chain holds attached (access.View.WithTabGrants; plan
// dispatcher-hub, DA-T3). A view that may ask for nothing (access.View.TabAsks)
// holds none, and is returned as it is. A lookup that fails or runs out of the
// edge's bound (edge) is an error, on which the request is refused
// (restrictedReachView). A grant on the chain whose end passed unrecorded is
// recorded as access.expired here (leases.expired), with the request's own
// context (ctx): the first judgment after its end.
func tabGrantedView(edge, ctx context.Context, leases peerLeases, view access.View) (access.View, error) {
	if leases.tabGrants == nil || !view.TabAsks() {
		return view, nil
	}
	rows, err := leases.tabGrants(edge, view.Principal().ChainKeys())
	if err != nil {
		return view, err
	}
	now := time.Now
	if leases.now != nil {
		now = leases.now
	}
	at := now()
	if leases.expired != nil {
		for _, g := range rows {
			if store.TabGrantExpiryDue(g, at) {
				leases.expired(ctx, g, at)
			}
		}
	}
	return view.WithTabGrants(at, store.AccessGrants(rows)), nil
}

// tabExpiryRecorder is peerLeases.expired for the daemon: it marks the grant
// (store.MarkTabGrantExpired) and, when this call is the one that marked it,
// records access.expired (store.TabExpiredEvent). Best effort: a failure is
// logged, and the gardener's sweep records the grant later.
func tabExpiryRecorder(db *sql.DB, rec *events.Recorder, logger *slog.Logger) func(context.Context, store.AccessGrant, time.Time) {
	return func(ctx context.Context, g store.AccessGrant, now time.Time) {
		marked, err := store.MarkTabGrantExpired(ctx, db, g.ID, now)
		if err != nil {
			logger.Warn("peer_auth: record a tab grant's expiry", "grant", g.ID, "error", err)
			return
		}
		if !marked || rec == nil {
			return
		}
		if _, err := rec.Record(context.WithoutCancel(ctx), store.TabExpiredEvent(g)); err != nil {
			logger.Warn("peer_auth: record access.expired", "grant", g.ID, "error", err)
		}
	}
}

// restrictedEntryAttrs are a restricted entry's shape as the startup log
// writes it: exclude= and only=, and a family-shaped entry's family=,
// compartments=, control=, open=, open_read=, grantable=, converse= and tighten=, each
// only when set, and board_direct=true when it is set.
func restrictedEntryAttrs(e access.RestrictedEntry) []any {
	var attrs []any
	for _, kv := range []struct {
		key   string
		slugs []string
	}{{"exclude", e.Exclude}, {"only", e.Only}} {
		if len(kv.slugs) > 0 {
			attrs = append(attrs, kv.key, strings.Join(kv.slugs, ","))
		}
	}
	if e.Family == "" {
		return attrs
	}
	attrs = append(attrs, "family", e.Family)
	for _, kv := range []struct {
		key   string
		slugs []string
	}{{"compartments", e.Compartments}, {"control", e.Control}, {"open", e.Open}, {"open_read", e.OpenRead},
		{"grantable", e.Grantable}, {"converse", e.Converse}} {
		if len(kv.slugs) > 0 {
			attrs = append(attrs, kv.key, strings.Join(kv.slugs, ","))
		}
	}
	attrs = append(attrs, "tighten", e.Tighten)
	if e.BoardDirect {
		attrs = append(attrs, "board_direct", true)
	}
	return attrs
}

// logPolicy writes the policy into the startup log: which account is the owner,
// what is locked, and each restricted account. Slugs and account names only.
func (rt *peerAuthRuntime) logPolicy(logger *slog.Logger) {
	owner := rt.policy.Owner()
	logger.Info("peer_auth enabled", "socket", rt.cfg.Socket.Path, "owner", owner.Name, "owner_uid", owner.UID,
		"locked", strings.Join(rt.policy.OwnerLocked(), ","))
	for _, e := range rt.policy.RestrictedEntries() {
		attrs := append([]any{"user", e.Account.Name, "uid", e.Account.UID}, restrictedEntryAttrs(e)...)
		if e.Disabled {
			logger.Error("peer_auth restricted account disabled: its exclude names a project that does not exist, so serve "+
				"refuses it until the entry is corrected (seamlessd doctor names it)", attrs...)
			continue
		}
		logger.Info("peer_auth restricted account", attrs...)
	}
	logWarrantExecutors(logger, rt.policy)
	for _, name := range slices.Sorted(maps.Keys(rt.cfg.Relays)) {
		logger.Info("peer_auth relay mapped", "relay", name, "owner_uid", rt.cfg.Relays[name].OwnerUID)
		for _, e := range rt.policy.RelayRestrictedEntries(name) {
			attrs := append([]any{"relay", name, "user", e.Account.Name, "uid", e.Account.UID}, restrictedEntryAttrs(e)...)
			if e.Disabled {
				logger.Error("peer_auth relay restricted account disabled: its exclude names a project that does not exist, so "+
					"serve refuses it until the entry is corrected (seamlessd doctor names it)", attrs...)
				continue
			}
			logger.Info("peer_auth relay restricted account", attrs...)
		}
	}
	switch pin, pinned, err := rt.env.daemonPin(); {
	case err != nil:
		// The preflight refused it; nothing reaches here.
	case pinned:
		logger.Info("peer_auth daemon account pinned", "pin", pin.Path, "user", pin.Name, "uid", pin.UID)
	default:
		logger.Warn("peer_auth: " + rt.noPinNote())
	}
}
