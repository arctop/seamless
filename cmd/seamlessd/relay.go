//go:build darwin || linux

package main

// seamlessd relay: the relay daemon on a client computer (plan
// networked-relay; internal/relay holds what it does). `relay serve` serves
// the socket agents dial beside a peer_auth daemon and forwards every request
// to the server it paired with; `relay pair` pairs it. Both run as the relay's
// own account, never as root or a person's: the preflight refuses any other
// (relay.Env.Problems). Installing the account, the layout and the service is
// the client setup's root step, not this command's. `relay upgrade`
// (relay_upgrade.go) is the owner's, run as themselves after an update: it
// puts this seamlessd into root's copy, through sudo, and restarts the relay.
// A relay whose account the owner handed its binary updates itself instead
// (relay_self_serve.go).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/update"
)

// errRelayPreflight marks a layout or account the relay refuses to run with,
// as serve's errPeerAuthPreflight does for the daemon.
var errRelayPreflight = errors.New("relay preflight")

// relayUsage is `seamlessd relay`'s help.
const relayUsage = `usage:
  seamlessd relay serve [--data-dir DIR] [--socket PATH] [--socket-mode MODE] [--socket-group GROUP]
      serve the socket agents dial (default %[2]s) and forward every request to the server this relay
      is paired with; run it as the relay's own account (a LaunchDaemon or systemd unit), never as root.
      By default every local account may connect (mode 0666). Under peer_auth the server judges each
      uid once the owner maps this relay in peer_auth.relays, and refuses it until then; without
      peer_auth every caller is the owner. So restrict the socket: --socket-mode 0660 and a
      --socket-group holding the owner alone (and this account), as seamlessd setup installs it
  seamlessd relay pair --server URL --code CODE [--owner-uid UID] [--fingerprint SHA256] [--ca-file PEM]
                       [--name NAME] [--replace] [--json] [--data-dir DIR]
      pair this relay with a server, as the relay's account, running this binary by its root-owned path
      (%[3]s): CODE comes from the server's Devices page or seamlessd devices code; give
      --code - to paste it, so it stays out of the process list and your shell history; --fingerprint is
      the server certificate's SHA-256 as the server shows it, compared before the code is sent;
      --owner-uid is the uid of the account your agents run as on this computer (id -u; default: the
      account that ran sudo, SUDO_UID), which the server records: without peer_auth it serves that uid
      alone through this relay. A renewed server certificate means pairing again with --replace
  seamlessd relay upgrade [--print] [--root-owned]
      after an update, put this seamlessd (a release no older than root's copy, %[3]s) into root's
      copy and restart the relay, then wait until it answers again: run it as yourself, in a terminal of
      your own, where sudo asks for your password; --print prints the commands instead, to read first
      or to run as an administrator. It does nothing when root's copy is this one already. Where the
      owner handed the relay's account its binary (chown -R), the relay follows the server's release by
      itself and this refuses; --root-owned makes the binary root's again, as the root step left it
  The data directory defaults to %[1]s (0700, the relay's account's).
`

// relayUsageText is relayUsage with the defaults filled in.
func relayUsageText() string {
	return fmt.Sprintf(relayUsage, relay.DefaultDataDir, relay.DefaultSocketPath, relay.DefaultBinary)
}

// runRelay is `seamlessd relay <command>`.
func runRelay(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, relayUsageText())
		return errors.New("seamlessd relay: name a command: serve, pair or upgrade")
	}
	switch args[0] {
	case "serve":
		return runRelayServe(args[1:])
	case "pair":
		return runRelayPair(args[1:])
	case "upgrade":
		return runRelayUpgrade(args[1:])
	case "help", "-h", "--help":
		fmt.Fprint(os.Stdout, relayUsageText())
		return nil
	}
	return fmt.Errorf("seamlessd relay: unknown command %q: valid commands are serve, pair, upgrade", args[0])
}

// relayServeOptions is one `seamlessd relay serve`.
type relayServeOptions struct {
	layout relay.Layout
	env    relay.Env
	// access is who may connect to the socket (--socket-mode, --socket-group).
	access relay.SocketAccess
	logger *slog.Logger
	// ready, when set, is told the socket's address once it is bound.
	ready func(net.Addr)
	// self is the account the relay refuses as a caller
	// (relay.Forwarder.RefusingAccount); nil is the account it runs as,
	// env.EUID. Only a test whose relay and caller are one uid names another.
	self *uint32
	// selfUpdate is the relay's self-update (relay_self_serve.go): nil for a
	// relay that never updates itself (a source build; most tests). Even set,
	// it does nothing unless the relay's account owns its binary.
	selfUpdate *relaySelfEnv
}

// runRelayServe parses `seamlessd relay serve` and serves until SIGINT or
// SIGTERM.
func runRelayServe(args []string) error {
	fs := flag.NewFlagSet("relay serve", flag.ContinueOnError)
	dataDir := fs.String("data-dir", relay.DefaultDataDir, "the relay's data directory: its pairing and key (0700)")
	socket := fs.String("socket", relay.DefaultSocketPath, "the socket agents dial")
	mode := fs.String("socket-mode", config.DefaultPeerSocketMode, "the socket's mode, in octal: who may try to connect")
	group := fs.String("socket-group", "", "a group to hand the socket to (by name or gid), with a mode such as 0660")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("seamlessd relay serve: unexpected argument %q", fs.Arg(0))
	}
	access, err := relaySocketAccess(*mode, *group)
	if err != nil {
		return fmt.Errorf("seamlessd relay serve: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	o := relayServeOptions{
		layout: relay.Layout{DataDir: filepath.Clean(*dataDir), Socket: filepath.Clean(*socket)},
		env:    relay.HostEnv(),
		access: access,
		logger: slog.Default(),
	}
	if update.IsReleaseBuild(distribution, version) {
		o.selfUpdate = hostRelaySelfEnv(o.layout)
	}
	err = relayServe(ctx, o)
	if errors.Is(err, errRelaySwapped) {
		// A clean exit: the service manager starts the binary now on disk.
		slog.Default().Info(err.Error())
		return nil
	}
	return err
}

// relaySocketAccess reads --socket-mode and --socket-group as serve reads
// peer_auth.socket's mode and group.
func relaySocketAccess(mode, group string) (relay.SocketAccess, error) {
	bits, err := config.PeerSocket{Mode: mode}.SocketFileMode()
	if err != nil {
		return relay.SocketAccess{}, fmt.Errorf("--socket-mode: %w", err)
	}
	a := relay.SocketAccess{Mode: os.FileMode(bits)}
	if g := strings.TrimSpace(group); g != "" {
		gid, err := lookupGID(g)
		if err != nil {
			return relay.SocketAccess{}, fmt.Errorf("--socket-group %s: %w", g, err)
		}
		if gid == 0 {
			return relay.SocketAccess{}, fmt.Errorf("--socket-group %s is root's group: name a group of the accounts that may connect", g)
		}
		a.GID = gid
	}
	return a, nil
}

// relayServe runs the relay until ctx ends: the self-update's start (a swap
// this binary was put in place by settled first), the preflight, the data
// dir's lock, the pairing, the socket, then the forwarder. It refuses to start
// on any preflight problem and while unpaired; a server it cannot reach is no
// reason not to start, since every request fails closed until it answers. A
// self-update that put a new release in place ends it with errRelaySwapped; a
// new release that did not reach the server, put back, with errRelayPutBack.
func relayServe(ctx context.Context, o relayServeOptions) (err error) {
	const op = "seamlessd.relay"
	logger := o.logger
	if logger == nil {
		logger = slog.Default()
	}
	var upd *relaySelf
	if o.selfUpdate != nil {
		if upd, err = startRelaySelf(ctx, *o.selfUpdate, logger); err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
		if upd != nil {
			defer upd.close()
			// A new release that stops before it confirms puts the old one back.
			defer func() { err = upd.unconfirmed(err) }()
		}
	}
	if problems := o.env.Problems(o.layout, true); len(problems) > 0 {
		return fmt.Errorf("%s: %w: %s", op, errRelayPreflight, strings.Join(problems, "; "))
	}
	lock, err := waitLockFile(ctx, filepath.Join(o.layout.DataDir, relay.LockName), dataDirLockWait, dataDirLockPoll, func(path, holder string) {
		logger.Info("relay data dir in use; waiting for the relay that holds it to exit", "lock", path, "holder", holder)
	})
	if errors.Is(err, errLockHeld) {
		return fmt.Errorf("%s: another relay serves %s: %w", op, o.layout.DataDir, err)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = lock.Close() }()
	st, err := relay.LoadState(o.layout.DataDir)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	rt, err := st.Transport(o.layout.DataDir)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	server, err := relay.ServerURLOf(st.ServerURL)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	ln, err := o.env.ListenWith(o.layout.Socket, o.access)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	logger.Info("seamless relay listening", "socket", o.layout.Socket, "server", st.ServerURL,
		"server_fingerprint", st.ServerFingerprint, "device", st.DeviceID, "name", st.Name, "version", buildVersion())
	if o.ready != nil {
		o.ready(ln.Addr())
	}
	// The goroutines below end with serveCtx, which every return cancels
	// before it waits for them.
	var probe sync.WaitGroup
	defer probe.Wait()
	serveCtx, restart := context.WithCancelCause(ctx)
	defer restart(nil)
	probe.Go(func() { relayStartupProbe(serveCtx, server.String(), rt, logger) })
	if upd != nil {
		ask := relaySelfAsk
		if o.selfUpdate.ask != nil {
			ask = o.selfUpdate.ask
		}
		probe.Go(func() { upd.run(serveCtx, restart, ask(rt, server.String())) })
	}
	self := uint32(o.env.EUID) // the preflight refused a negative one
	if o.self != nil {
		self = *o.self
	}
	// The relay's own account (the pinned one, which holds its key) is never a caller it vouches for.
	fwd := relay.NewForwarder(server, st.ServerFingerprint, rt, logger).RefusingAccount(self).
		PairingAgainWith(st.PairAgainCommand(o.layout.DataDir)).ReportingBuild(distribution, version)
	if err := relay.Serve(serveCtx, ln, fwd, logger); err != nil {
		return err
	}
	if cause := context.Cause(serveCtx); errors.Is(cause, errRelaySwapped) || errors.Is(cause, errRelayPutBack) {
		return cause
	}
	return nil
}

// relayStartupProbe tells the log whether the server answers the relay at
// start: its /healthz over the pinned, certificate-presenting transport. It
// decides nothing; every request is judged on its own.
func relayStartupProbe(ctx context.Context, server string, rt http.RoundTripper, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	status, detail, err := relayHealthz(ctx, &http.Client{Transport: rt, CheckRedirect: config.RefuseRedirect}, server+"/healthz")
	switch accepted, why := relayProbeVerdict(status, err); {
	case err != nil:
		logger.Warn("relay: the server does not answer yet; every request fails closed until it does", "server", server, "error", err)
	case accepted:
		logger.Info("relay: the server answers, with the pinned certificate, and accepts this relay", "server", server, "status", status)
	default:
		logger.Warn("relay: "+why, "server", server, "status", status, "answer", detail)
	}
}

// relayPairOptions is one `seamlessd relay pair`.
type relayPairOptions struct {
	dataDir string
	env     relay.Env
	pair    relay.PairOptions
	json    bool
	// ownerFrom says where pair.OwnerUID came from, for the output:
	// relayOwnerFlag or relayOwnerSudo.
	ownerFrom string
}

// Where a pairing's owner uid came from (relayOwnerUID).
const (
	relayOwnerFlag = "--owner-uid"
	relayOwnerSudo = "the account that ran sudo (SUDO_UID)"
)

// relayOwnerUID settles the owner's uid a pairing records: --owner-uid as
// given, which always wins, else sudo's SUDO_UID, a hint that names the
// account that ran the printed `sudo -u <relay account>` command, else none,
// which is refused. Root (0) is never the owner, as peer_auth.relays says.
// It returns the uid and where it came from.
func relayOwnerUID(flagValue, sudoUID string) (uint32, string, error) {
	parse := func(s string) (uint32, error) {
		n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
		if err != nil {
			return 0, fmt.Errorf("%q is not a uid", s)
		}
		if n == 0 {
			return 0, errors.New("uid 0 is root, which is never the owner")
		}
		return uint32(n), nil
	}
	if strings.TrimSpace(flagValue) != "" {
		uid, err := parse(flagValue)
		if err != nil {
			return 0, "", fmt.Errorf("--owner-uid: %w: give the uid of the account your agents run as on this computer (id -u)", err)
		}
		return uid, relayOwnerFlag, nil
	}
	if strings.TrimSpace(sudoUID) != "" {
		uid, err := parse(sudoUID)
		if err != nil {
			return 0, "", fmt.Errorf("SUDO_UID: %w: name the owner's uid with --owner-uid (id -u, as the account your agents run as)", err)
		}
		return uid, relayOwnerSudo, nil
	}
	return 0, "", errors.New("--owner-uid is required: the uid of the account your agents run as on this computer (id -u), " +
		"which the server records; without peer_auth it serves that uid alone through this relay")
}

// runRelayPair parses `seamlessd relay pair` and pairs, waiting for the
// owner's approval where the server asks for it, until SIGINT or SIGTERM.
func runRelayPair(args []string) error {
	fs := flag.NewFlagSet("relay pair", flag.ContinueOnError)
	server := fs.String("server", "", "the server's address, https://host:port (required)")
	code := fs.String("code", "", "the one-time pairing code (required; - reads it from stdin)")
	fingerprint := fs.String("fingerprint", "", "the server certificate's SHA-256 fingerprint, as the server shows it")
	caFile := fs.String("ca-file", "", "the root certificate the server's certificate chains to, when the system does not trust it")
	name := fs.String("name", "", "the host name this relay speaks for (default: this computer's)")
	ownerUID := fs.String("owner-uid", "", "the uid of the account your agents run as on this computer (default: SUDO_UID)")
	replace := fs.Bool("replace", false, "replace the pairing this relay holds")
	asJSON := fs.Bool("json", false, "print the pairing as JSON")
	dataDir := fs.String("data-dir", relay.DefaultDataDir, "the relay's data directory (0700)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("seamlessd relay pair: unexpected argument %q", fs.Arg(0))
	}
	if strings.TrimSpace(*server) == "" || strings.TrimSpace(*code) == "" {
		return errors.New("seamlessd relay pair: --server and --code are required")
	}
	owner, ownerFrom, err := relayOwnerUID(*ownerUID, os.Getenv("SUDO_UID"))
	if err != nil {
		return fmt.Errorf("seamlessd relay pair: %w", err)
	}
	o := relayPairOptions{dataDir: filepath.Clean(*dataDir), env: relay.HostEnv(), json: *asJSON, ownerFrom: ownerFrom,
		pair: relay.PairOptions{Server: *server, Code: *code, Name: *name, OwnerUID: owner, ServerFingerprint: *fingerprint,
			Replace: *replace}}
	if *code == "-" {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("seamlessd relay pair: read the code from stdin: %w", err)
		}
		o.pair.Code = strings.TrimSpace(line)
	}
	if *caFile != "" {
		ca, err := os.ReadFile(*caFile)
		if err != nil {
			return fmt.Errorf("seamlessd relay pair: --ca-file: %w", err)
		}
		o.pair.CA = ca
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return relayPair(ctx, o, os.Stdout, os.Stderr)
}

// relayBinaryProblem is serve's check of the binary it runs, made for pair
// too: a pairing writes the relay's key, so the binary making it must be one
// no account but root and the relay's can replace -- run by its root-owned
// path, never one a PATH lookup under sudo -u finds in a person's home. The
// binary and every directory above it belong to root or the relay's account
// and are writable by no one else (a sticky directory aside). "" when it
// passes, or when env names no binary to check (Exe nil).
func relayBinaryProblem(env relay.Env) string {
	if env.Exe == nil || env.Inspect == nil {
		return ""
	}
	exe, err := env.Exe()
	if err != nil {
		return "cannot locate this binary to check who may replace it: " + err.Error()
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return fmt.Sprintf("the seamlessd binary %s: %v", exe, err)
	}
	for path := real; ; path = filepath.Dir(path) {
		f, err := env.Inspect(path)
		if err != nil {
			return fmt.Sprintf("the seamlessd binary: %s: %v", path, err)
		}
		sticky := f.IsDir && f.Mode&os.ModeSticky != 0
		switch {
		case f.UID != 0 && int(f.UID) != env.EUID:
			return fmt.Sprintf("the seamlessd binary %s: %s is owned by uid %d, who could replace what runs as the relay's account -- "+
				"pair with %s, root's copy", real, path, f.UID, relay.DefaultBinary)
		case f.Mode.Perm()&0o022 != 0 && !sticky:
			return fmt.Sprintf("the seamlessd binary %s: %s is mode %04o, writable by other accounts -- pair with %s, root's copy",
				real, path, f.Mode.Perm(), relay.DefaultBinary)
		}
		if next := filepath.Dir(path); next == path {
			return ""
		}
	}
}

// relayPairJSON is what --json prints: the pairing's public facts, never its
// key.
type relayPairJSON struct {
	ServerURL         string     `json:"server_url"`
	ServerFingerprint string     `json:"server_fingerprint"`
	DeviceID          string     `json:"device_id"`
	Name              string     `json:"name"`
	Fingerprint       string     `json:"fingerprint"`
	ServerNotAfter    *time.Time `json:"server_not_after,omitempty"`
	OwnerUID          uint32     `json:"owner_uid"`
	PairedAt          time.Time  `json:"paired_at"`
}

// relayPair pairs the relay as o says, after the account and data directory
// checks (a key must never land where another account could read it), and
// tells out what was pinned.
func relayPair(ctx context.Context, o relayPairOptions, out, notes io.Writer) error {
	const op = "seamlessd relay pair"
	problems := o.env.PairProblems(o.dataDir)
	if p := relayBinaryProblem(o.env); p != "" {
		problems = append(problems, p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s: %w: %s", op, errRelayPreflight, strings.Join(problems, "; "))
	}
	waitOut := out
	if o.json {
		waitOut = notes
	}
	o.pair.Waiting = func(fp string) {
		fmt.Fprintf(waitOut, "The server waits for the owner's approval: approve this computer on the server's Devices page, with a passkey.\n"+
			"The page shows this relay's key as %s: approve it only if it shows that.\n", fp)
	}
	st, err := relay.Pair(ctx, o.dataDir, o.pair)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if o.json {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(relayPairJSON{ServerURL: st.ServerURL, ServerFingerprint: st.ServerFingerprint, ServerNotAfter: st.ServerNotAfter,
			DeviceID: st.DeviceID, Name: st.Name, Fingerprint: st.Fingerprint, OwnerUID: st.OwnerUID, PairedAt: st.PairedAt})
	}
	fmt.Fprintf(out, "Paired: this relay speaks for %s (device %s) on %s.\n", st.Name, st.DeviceID, st.ServerURL)
	until := ""
	if st.ServerNotAfter != nil {
		until = ", valid until " + st.ServerNotAfter.UTC().Format(time.DateOnly)
	}
	fmt.Fprintf(out, "  The server's certificate: SHA-256 %s%s.\n", st.ServerFingerprint, until)
	fmt.Fprintln(out, "  The relay forwards to that certificate alone: compare it with the one the server shows (seamlessd devices code prints it).")
	fmt.Fprintln(out, "  A renewed certificate is another one: once the server renews it, pair this relay again (seamlessd doctor names the command).")
	fmt.Fprintf(out, "  This relay's key: %s, as the server's Devices page shows it.\n", st.Fingerprint)
	from := o.ownerFrom
	if from == "" {
		from = relayOwnerFlag
	}
	fmt.Fprintf(out, "  The owner here: uid %d (from %s). Without peer_auth the server serves that uid alone through this relay;\n"+
		"    if your agents run as another account, pair again with --replace --owner-uid <its uid>.\n", st.OwnerUID, from)
	fmt.Fprintln(out, "Start the relay, or restart it, to serve this pairing: seamlessd relay serve, as this account.")
	return nil
}
