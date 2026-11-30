package main

// doctor's relay report (plan networked-relay; internal/relay): on a computer
// with a relay -- its data directory exists -- the account it runs as, the
// layout its preflight holds it to, whether root's copy of seamlessd (the one
// its service runs) is this one, its pairing (which server, which pinned
// certificate), its socket, and whether the server answers it. Anywhere else
// there is no row at all.
//
// Run doctor as the relay's account (sudo -u) to see everything: its data
// directory is 0700, so another account sees the account, the layout, the
// socket and the path through it, but not the pairing.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/shellcmd"
	"github.com/arctop/seamless/internal/update"
)

// relayDoctorEnv is where doctor looks for a relay; tests point it at a temp
// layout and play its account.
type relayDoctorEnv struct {
	layout relay.Layout
	env    relay.Env
	// account names a uid for the report.
	account func(uid uint32) string
	// timeout bounds each probe.
	timeout time.Duration
}

// defaultRelayDoctorEnv is this machine's: the root-owned layout.
func defaultRelayDoctorEnv() relayDoctorEnv {
	return relayDoctorEnv{layout: relay.DefaultLayout(), env: relay.HostEnv(), account: relayAccountName, timeout: 5 * time.Second}
}

// relayAccountName is uid's account name, or "uid N" when it has none.
func relayAccountName(uid uint32) string {
	if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil && u.Username != "" {
		return u.Username
	}
	return "uid " + strconv.FormatUint(uint64(uid), 10)
}

// relayDoctorChecks is the relay report: no rows unless a relay's data
// directory is there.
func relayDoctorChecks(ctx context.Context, e relayDoctorEnv) []check {
	const name = "relay"
	if !relay.Supported {
		return nil
	}
	dir := e.layout.DataDir
	facts, err := e.env.Inspect(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return []check{{statusFail, name, fmt.Sprintf("the relay's data directory %s: %v", dir, err)}}
	}
	if e.account == nil {
		e.account = relayAccountName
	}
	if e.timeout <= 0 {
		e.timeout = 5 * time.Second
	}
	// The relay's account is the one that owns its data directory: the relay
	// refuses to run as any other. The checks are made as that account; the
	// binary only when doctor runs as it, since no other can tell which binary
	// the relay's service runs.
	acct := facts.UID
	asRelay := e.env.EUID == int(acct)
	judge := e.env
	judge.EUID = int(acct)
	if !asRelay {
		judge.Exe = nil
	}
	out := []check{relayAccountRow(judge, acct, e.account(acct))}
	problems := judge.Problems(e.layout, false)
	for _, p := range problems {
		out = append(out, check{statusFail, name, p})
	}
	if len(problems) == 0 {
		what := "the account, the data directory, the socket's directory and the pairing files"
		if judge.Exe != nil {
			what += " and this binary"
		}
		out = append(out, check{statusOK, name, what + " pass the relay's preflight"})
	}
	if row, ok := relayBinaryRow(e, acct); ok {
		out = append(out, row)
	}
	st, pairing := relayPairingRow(dir, acct, e.account(acct))
	out = append(out, pairing)
	if st != nil {
		if row, ok := relayOwnerRow(*st); ok {
			out = append(out, row)
		}
		out = append(out, relayCertificateRow(*st, e.layout.DataDir, time.Now()))
	}
	out = append(out, relaySocketRow(ctx, e, acct, asRelay))
	if row, ok := relayAccessRow(e); ok {
		out = append(out, row)
	}
	if st != nil {
		out = append(out, relayServerRow(ctx, e, *st))
	}
	return out
}

// relayAccountRow says which account the relay runs as, and how the agents'
// clients will judge a socket it serves: by root's pin of the daemon's
// account, or with none, as a system account.
func relayAccountRow(e relay.Env, uid uint32, account string) check {
	const name = "relay.account"
	who := fmt.Sprintf("%s (uid %d)", account, uid)
	if e.DaemonAccount == nil {
		e.DaemonAccount = access.DaemonAccount
	}
	pin, pinned, err := e.DaemonAccount()
	switch {
	case err != nil:
		return check{statusFail, name, fmt.Sprintf("the relay runs as %s, but %v: seam, its hooks, its bridge and the Touch ID helper "+
			"trust no socket while it stands", who, err)}
	case pinned && pin.UID == uid:
		return check{statusOK, name, fmt.Sprintf("the relay runs as %s, the account %s pins: seam, its hooks, its bridge and the "+
			"Touch ID helper trust no other account answering the socket", who, pin.Path)}
	case pinned:
		return check{statusFail, name, fmt.Sprintf("the relay's data directory belongs to %s, but %s pins %s: the agents' clients "+
			"refuse a socket the relay serves as another account", who, pin.Path, pin)}
	}
	cmd := ""
	if access.ValidDaemonAccountName(account) {
		cmd = ": " + pinCommand(account)
	}
	return check{statusWarn, name, fmt.Sprintf("the relay runs as %s, and no pin at %s names it, so seam, its hooks, its bridge and "+
		"the Touch ID helper accept any system account answering the socket: pin it, as an administrator%s", who, access.DaemonAccountPath, cmd)}
}

// relayLayoutBinary is root's copy of seamlessd in layout l, the one the
// relay's service runs: bin/seamlessd beside the relay's data directory, as
// the root step installs them (relay.DefaultBinary in the default layout).
func relayLayoutBinary(l relay.Layout) string {
	return filepath.Join(filepath.Dir(l.DataDir), "bin", "seamlessd")
}

// relayBinaryRow compares root's copy of seamlessd with the seamlessd running
// doctor, by their SHA-256s. An update replaces the owner's own copy alone
// (~/.local/bin), so the relay runs the one before until seamlessd relay
// upgrade copies this one into root's place (block 2 of its root step's copy)
// and restarts the relay. Root's copy is 0755, so any account reads it. No
// row when doctor cannot locate itself. Where the owner handed the binary to
// the relay's account, acct, the relay follows the server instead, and the
// row says how that stands (relaySelfRow).
func relayBinaryRow(e relayDoctorEnv, acct uint32) (check, bool) {
	const name = "relay.binary"
	bin := relayLayoutBinary(e.layout)
	if owners, err := readRelayBinOwners(e.env.Inspect, bin); err == nil && owners.handedTo(acct) {
		return relaySelfRow(owners, acct), true
	}
	if e.env.Exe == nil {
		return check{}, false
	}
	upgrade := "run seamlessd relay upgrade, as yourself, in a terminal of your own: it copies this seamlessd into root's place " +
		"through sudo and restarts the relay (seamlessd relay upgrade --print shows its commands first): " +
		setupDocs + "guides/network-install/#the-relays-root-step"
	theirs, err := clientExeSHA256(func() (string, error) { return bin, nil })
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return check{statusWarn, name, fmt.Sprintf("no seamlessd at %s, the one the relay's service runs -- put this one there: %s", bin, upgrade)}, true
	case err != nil:
		return check{statusWarn, name, fmt.Sprintf("cannot compare root's copy of seamlessd, %s, with this one: %v", bin, err)}, true
	}
	self, err := e.env.Exe()
	if err != nil {
		return check{statusWarn, name, "cannot locate this seamlessd to compare it with root's copy, " + bin + ": " + err.Error()}, true
	}
	ours, err := clientExeSHA256(func() (string, error) { return self, nil })
	switch {
	case err != nil:
		return check{statusWarn, name, fmt.Sprintf("cannot compare this seamlessd, %s, with root's copy, %s: %v", self, bin, err)}, true
	case ours == theirs:
		return check{statusInfo, name, fmt.Sprintf("root's copy of seamlessd, %s, which the relay's service runs, is this one", bin)}, true
	}
	return check{statusWarn, name, fmt.Sprintf("the relay runs a different seamlessd from this one (%s): root's copy, %s, which its "+
		"service runs, differs (an update replaces yours alone) -- update root's copy: %s", self, bin, upgrade)}, true
}

// relaySelfRow is relay.binary where the relay's account, acct, owns its
// binary or the directory it is in: whole, the relay follows the server's
// release by itself, and the row gives its last update's record (beside the
// binary, readable by any account); in half, it does not, and the row names
// both ways out.
func relaySelfRow(o relayBinOwners, acct uint32) check {
	const name = "relay.binary"
	back := "seamlessd relay upgrade --root-owned, as yourself in a terminal of your own, makes it root's again"
	if !o.selfUpdating(acct) {
		what := o.dir
		if o.dirOf.UID == acct {
			what = o.binary
		}
		if o.binaryMissing {
			return check{statusWarn, name, fmt.Sprintf("no seamlessd at %s, the one the relay's service runs, in a directory the relay's "+
				"account owns: %s and puts yours there", o.binary, back)}
		}
		return check{statusWarn, name, fmt.Sprintf("the relay's account owns part of what it runs but not %s, so the relay does not "+
			"update itself: as an administrator, hand it both (%s), or %s", what, strings.TrimSpace(strings.ReplaceAll(clientRelaySelfUpdateCommand(runtime.GOOS), "\n", " ")), back)}
	}
	head := fmt.Sprintf("the relay's account owns %s and the seamlessd in it, so a release relay follows the server's release by "+
		"itself (%s)", o.dir, back)
	rec, err := update.ReadRelaySelfRecord(o.dir)
	if err != nil {
		return check{statusWarn, name, fmt.Sprintf("%s; its update record cannot be read: %v", head, err)}
	}
	words, warn := relaySelfRecordWords(rec)
	if warn {
		return check{statusWarn, name, head + "; " + words}
	}
	return check{statusInfo, name, head + "; " + words}
}

// relayRestartCommand restarts the relay's service on goos: its LaunchDaemon
// on macOS, its system unit on Linux. The running relay keeps the binary it
// started with until then. Root runs it, so sudo and the service manager are
// named by their full paths (shellcmd.ToolsFor), as the root step names them.
func relayRestartCommand(goos string) string {
	t := shellcmd.ToolsFor(goos)
	if goos == "darwin" {
		return t.AsRoot(t.Launchctl, "kickstart", "-k", "system/"+clientRelayLabel)
	}
	return t.AsRoot(t.Systemctl, "restart", strings.TrimSuffix(clientRelayUnit, ".service"))
}

// relayPairingRow reads the pairing: which server, which certificate it pins,
// and which device the server enrolled. The state comes back when it loads.
func relayPairingRow(dir string, uid uint32, account string) (*relay.State, check) {
	const name = "relay.pairing"
	st, err := relay.LoadState(dir)
	switch {
	case errors.Is(err, relay.ErrNotPaired):
		return nil, check{statusFail, name, fmt.Sprintf("not paired: pair it as %s with seamlessd relay pair --server URL --code CODE "+
			"(the code comes from the server's Devices page or seamlessd devices code)", account)}
	case errors.Is(err, fs.ErrPermission):
		return nil, check{statusInfo, name, fmt.Sprintf("%s is readable by the relay's account alone (%s, uid %d): run doctor as it "+
			"to see which server it is paired with and the certificate it pins", dir, account, uid)}
	case err != nil:
		return nil, check{statusFail, name, err.Error() + " -- pair it again with seamlessd relay pair --replace"}
	}
	owner := ""
	if st.OwnerUID != 0 {
		owner = fmt.Sprintf("; the owner here is uid %d, the one uid a server without peer_auth serves through it", st.OwnerUID)
	}
	return &st, check{statusOK, name, fmt.Sprintf("paired with %s as %s (device %s) on %s; the server's certificate is pinned "+
		"(SHA-256 %s); this relay's key is %s%s", st.ServerURL, st.Name, st.DeviceID, st.PairedAt.Format("2006-01-02"),
		st.ServerFingerprint, st.Fingerprint, owner)}
}

// relayOwnerRow warns about a pairing that names no owner's uid here (owner
// decision R-D1): an earlier release made it, so the server recorded none,
// and one without peer_auth serves every caller of this relay as the owner.
// ok is false for a pairing that names one; the pairing row shows it.
func relayOwnerRow(st relay.State) (check, bool) {
	if st.OwnerUID != 0 {
		return check{}, false
	}
	return check{statusWarn, "relay.owner", "this pairing names no owner's uid here (an earlier release made it): a server " +
		"without peer_auth serves every account that reaches the socket as you -- re-pair to bind the owner's uid: revoke " +
		"device " + st.DeviceID + " on the server's Devices page, then seamlessd relay pair --replace --owner-uid <your uid here>"}, true
}

// relayCertificateRow shows the pinned certificate's notAfter (owner decision
// R-D2): a relay pins the server's exact certificate, so once the server
// renews it the relay refuses it until it pairs again. From
// devices.RelayRenewalWarning before it, and past it, a warn naming the
// command that pairs again (relay.State.PairAgainCommand); before, info. A
// pairing from an earlier release recorded none: info, unknown, re-pair to
// record it.
func relayCertificateRow(st relay.State, dataDir string, now time.Time) check {
	const name = "relay.certificate"
	if st.ServerNotAfter == nil {
		return check{statusInfo, name, "the pinned certificate's expiry is unknown: this pairing is from an earlier release, which " +
			"recorded none -- re-pair to record it (it is the command a renewal needs anyway): " + st.PairAgainCommand(dataDir)}
	}
	until := st.ServerNotAfter.UTC().Format(time.DateOnly)
	switch left := st.ServerNotAfter.Sub(now); {
	case left <= 0:
		return check{statusWarn, name, fmt.Sprintf("the pinned certificate expired on %s: once the server serves its renewal, pair "+
			"this relay again (revoke it on the server's Devices page first): %s", until, st.PairAgainCommand(dataDir))}
	case left <= devices.RelayRenewalWarning:
		return check{statusWarn, name, fmt.Sprintf("the pinned certificate is valid until %s, in %d day(s): a renewal is another "+
			"certificate, so once the server renews it, pair this relay again (revoke it on the server's Devices page first): %s",
			until, int(left/(24*time.Hour)), st.PairAgainCommand(dataDir))}
	}
	return check{statusInfo, name, fmt.Sprintf("the pinned certificate is valid until %s; a renewal means pairing this relay again", until)}
}

// relaySocketRow checks the socket agents dial: the relay's own, and
// answering. Doctor run as another account (the owner) also sends /healthz
// through it, which the relay forwards: an answer is the whole path working.
func relaySocketRow(ctx context.Context, e relayDoctorEnv, acct uint32, asRelay bool) check {
	const name = "relay.socket"
	sock := e.layout.Socket
	f, err := e.env.Inspect(sock)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return check{statusFail, name, fmt.Sprintf("no socket at %s: the relay is not running -- start its service", sock)}
	case err != nil:
		return check{statusFail, name, fmt.Sprintf("%s: %v", sock, err)}
	case !f.Socket:
		return check{statusFail, name, fmt.Sprintf("%s is not a socket: the relay cannot serve the path agents dial", sock)}
	case f.UID != acct:
		return check{statusFail, name, fmt.Sprintf("%s belongs to uid %d, not the relay's account (uid %d): another process holds the "+
			"path agents dial", sock, f.UID, acct)}
	}
	cfg := config.Defaults()
	cfg.AdvertisedURL = "unix://" + sock
	client, err := cfg.HTTPClient(e.timeout)
	if err != nil {
		return check{statusFail, name, err.Error()}
	}
	if asRelay {
		// The relay's own account is not one the server serves: the dial is
		// the check, and relay.server below the server's side.
		conn, err := (&net.Dialer{Timeout: e.timeout}).DialContext(ctx, "unix", sock)
		if err != nil {
			return check{statusFail, name, fmt.Sprintf("the relay does not answer at %s: %v", sock, err)}
		}
		_ = conn.Close() //nolint:errcheck // a probe: the connection carried nothing
		return check{statusOK, name, sock + " is the relay's, and it answers"}
	}
	client.CheckRedirect = config.RefuseRedirect
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	status, line, err := relayHealthz(ctx, client, config.SocketBaseURL+"/healthz")
	switch {
	case err != nil:
		return check{statusFail, name, fmt.Sprintf("the relay does not answer at %s: %v", sock, err)}
	case status == http.StatusOK:
		return check{statusOK, name, sock + " is the relay's, and the server behind it answered /healthz through it"}
	case strings.HasPrefix(relayErrorText(line), "seamless relay: "):
		return check{statusFail, name, relayErrorText(line)}
	case status == http.StatusUnauthorized:
		return check{statusFail, name, fmt.Sprintf("the server refuses this relay (%s): pair it again", line)}
	}
	return check{statusWarn, name, fmt.Sprintf("the server answered /healthz through the relay with %d: %s", status, line)}
}

// relayAccessRow says who may connect to the relay's socket, and what that
// means: a server under peer_auth refuses a relay peer_auth.relays does not
// map and judges each uid a mapped one reports, and one without it takes every
// caller for the owner, so on a computer with other accounts the socket's mode
// and group are the only thing between them and the owner's reach there.
func relayAccessRow(e relayDoctorEnv) (check, bool) {
	const name = "relay.access"
	f, err := e.env.Inspect(e.layout.Socket)
	if err != nil || !f.Socket {
		return check{}, false
	}
	if f.Mode.Perm()&0o006 == 0 {
		return check{statusInfo, name, fmt.Sprintf("only the relay's account and group %d may connect to %s (mode %04o)",
			f.GID, e.layout.Socket, f.Mode.Perm())}, true
	}
	return check{statusWarn, name, fmt.Sprintf("every local account may connect to %s (mode %04o): a server without peer_auth takes "+
		"every caller for the owner (one under peer_auth refuses this relay until it maps it in peer_auth.relays, then judges each "+
		"uid) -- restrict the socket to a group holding the owner alone (and the relay's account): run the relay with --socket-mode "+
		"0660 --socket-group %s, as seamlessd setup installs it, and restart it", e.layout.Socket, f.Mode.Perm(), clientRelayGroup)}, true
}

// relayServerRow sends /healthz to the server as the relay does: its
// certificate presented, the server's pinned.
func relayServerRow(ctx context.Context, e relayDoctorEnv, st relay.State) check {
	const name = "relay.server"
	rt, err := st.Transport(e.layout.DataDir)
	if err != nil {
		return check{statusFail, name, err.Error()}
	}
	defer rt.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	status, line, err := relayHealthz(ctx, &http.Client{Transport: rt, CheckRedirect: config.RefuseRedirect}, st.ServerURL+"/healthz")
	accepted, why := relayProbeVerdict(status, err)
	switch {
	case errors.Is(err, devices.ErrServerFingerprint):
		return check{statusFail, name, relay.CertificateChanged(st.ServerURL, st.ServerFingerprint, err, st.PairAgainCommand(e.layout.DataDir))}
	case err != nil:
		return check{statusFail, name, fmt.Sprintf("%s does not answer (%v): every agent call through the relay fails until it does", st.ServerURL, err)}
	case accepted:
		return check{statusOK, name, st.ServerURL + " answers with the pinned certificate and accepts this relay"}
	case status == http.StatusUnauthorized:
		return check{statusFail, name, fmt.Sprintf("%s refuses this relay (%s): pair it again", st.ServerURL, line)}
	}
	return check{statusWarn, name, fmt.Sprintf("%s: %s (/healthz answered %d: %s)", st.ServerURL, why, status, line)}
}

// relayProbeVerdict reads the server's answer to a probe the relay sent as
// itself (no caller, so no relay headers): any answer but 401 or a 5xx is the
// server's edge accepting the relay's certificate. A server that judges
// relayed callers refuses the probe itself, which names none (400, 403); that
// is the pairing working.
func relayProbeVerdict(status int, err error) (accepted bool, why string) {
	switch {
	case err != nil:
		return false, ""
	case status == http.StatusUnauthorized:
		return false, "the server refuses this relay's certificate: pair it again"
	case status >= 500:
		return false, "the server answers, but not well"
	}
	return true, ""
}

// relayErrorText is the error a JSON refusal carries, else line itself.
func relayErrorText(line string) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(line), &e) == nil && e.Error != "" {
		return e.Error
	}
	return line
}

// relayHealthz GETs target through client and returns the status and the
// first line of the answer (for a refusal's words).
func relayHealthz(ctx context.Context, client *http.Client, target string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if err != nil {
		// The status is the answer; a body cut short only loses its words.
		return resp.StatusCode, "", nil
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(body)), "\n")
	return resp.StatusCode, line, nil
}
