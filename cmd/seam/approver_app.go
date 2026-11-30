package main

// The Touch ID approver app (plan step T) as the seam CLI sees it: where
// `seam touchid enroll` installs it, and how the mcp-proxy bridge launches it
// when the daemon asks (core.ApproverNotification, plan step E).
//
// The app is opened through LaunchServices (open -n -a), never run as a child
// of the bridge: a process started under tmux, or under an agent with no
// terminal, may not reach the login session's Touch ID prompt, and an app that
// LaunchServices starts always does.
//
// Nothing here is trusted by the approval. The helper takes the socket path and
// the request id from its arguments, but reads the request's facts and
// challenge from the daemon itself and refuses a socket whose peer is not the
// daemon's account; the key it signs with is one only the signed helper can
// use. A wrong argument therefore yields a refusal, or a truthful prompt the
// owner may decline. What the launch does check is the app itself, right before
// open (verifyApproverForLaunch): a substitute under ~/Applications could
// capture an enrollment code or phish a password before any of that applies.

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/arctop/seamless/internal/update"
)

// approverAppName is the app bundle's name under ~/Applications.
const approverAppName = "Seamless Approve.app"

// approverAppPath is where seam touchid enroll installs the app for the
// account whose home is home.
func approverAppPath(home string) string {
	return filepath.Join(home, "Applications", approverAppName)
}

// The shapes the launch's arguments must have. They come from a daemon
// notification and become a program's arguments: an id or a duration that
// began with "-" would be read by the helper as a flag.
var (
	approverRequestID = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	approverDuration  = regexp.MustCompile(`^[0-9A-Za-z]{1,16}$`)
)

// errNoApproverSocket is a launch from a bridge whose server_url does not name
// the peer_auth socket: the helper talks to the daemon only through it.
var errNoApproverSocket = errors.New("the Touch ID approver needs server_url to name the peer_auth socket (unix:///path)")

// approverApproveArgs is the helper's command line for one approval: the
// socket to read the request from and answer on, the request, the duration
// the owner chose in the dialog, and, when clientRole is set, --role client:
// on a client computer (onClientComputer) the socket is the relay's, and the
// account the daemon names is the server's, which the helper then does not
// look up (as seam touchid enroll's approverEnrollArgs). A server's argv has
// no --role, and neither has a client's when the app predates the flag
// (approverTakesRole): an app installed before it refuses it.
func approverApproveArgs(socket, requestID, duration string, clientRole bool) []string {
	argv := []string{"approve", "--socket", socket, "--request", requestID, "--for", duration}
	if clientRole {
		argv = append(argv, "--role", "client")
	}
	return argv
}

// approverRoleSince is the first release whose app takes --role (commit
// 538c94b1, first tagged v0.10.4). An app from before it refuses any argument
// it does not know, so it is never given one.
var approverRoleSince = update.Version{Major: 0, Minor: 10, Patch: 4}

// approverTakesRole reports whether the app at app takes --role: a release
// from approverRoleSince on, and any app whose version names no release (a
// local or development build, or one whose version cannot be read), which is
// given --role as before. An older release is not: without the flag it does
// on a client what every app did before it, holding the account the daemon
// names to the socket's peer by name, which passes where the relay's account
// and the server's daemon account share setup's default name.
func approverTakesRole(ctx context.Context, run approverRunner, app string) bool {
	v, ok := approverRelease(ctx, run, app)
	return !ok || v.Compare(approverRoleSince) >= 0
}

// approverRelease is the release the app at app was built for: ok is false
// when its version cannot be read or names no release.
func approverRelease(ctx context.Context, run approverRunner, app string) (update.Version, bool) {
	raw, err := approverVersion(ctx, run, app)
	if err != nil {
		return update.Version{}, false
	}
	return update.ParseBuild(raw)
}

// maxInfoPlistBytes bounds the read of an app's Info.plist, which is about
// 1 KB: only a misplaced file reaches the cap.
const maxInfoPlistBytes = 256 << 10

// approverVersionKey is the Info.plist key that carries the version the app
// was built as (scripts/approver/build.sh stamps it): a release's is the bare
// X.Y.Z of its tag, a local build's is APPROVER_VERSION (0.0.0-dev unless
// set).
const approverVersionKey = "SeamlessVersion"

// approverVersion reads the SeamlessVersion of the app at app, as written:
// update.ParseBuild then says whether it names a release. The build writes
// an XML property list, read here without running anything; a binary one
// is converted by plutil, through run, so it costs one short program only
// then.
func approverVersion(ctx context.Context, run approverRunner, app string) (string, error) {
	path := filepath.Join(app, "Contents", "Info.plist")
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxInfoPlistBytes+1))
	_ = f.Close()
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxInfoPlistBytes {
		return "", fmt.Errorf("%s is larger than %d bytes", path, maxInfoPlistBytes)
	}
	if bytes.HasPrefix(data, []byte("bplist")) {
		var out bytes.Buffer
		var errb strings.Builder
		code, err := run(ctx, []string{"plutil", "-convert", "xml1", "-o", "-", path}, nil, &out, &errb)
		if err != nil {
			return "", fmt.Errorf("run plutil: %w", err)
		}
		if code != 0 {
			return "", fmt.Errorf("plutil cannot read %s (exit status %d): %s", path, code, oneLine(errb.String()))
		}
		data = out.Bytes()
	}
	v, err := plistString(data, approverVersionKey)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

// errPlistNoKey is a property list whose top-level dictionary lacks the key.
var errPlistNoKey = errors.New("no such key")

// plistString reads the string value of key in an XML property list's
// top-level dictionary. A key of a nested dictionary is not it, and a value
// that is not a string is an error.
func plistString(data []byte, key string) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	depth := 0
	lastKey, haveKey := "", false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("%s: %w", key, errPlistNoKey)
		}
		if err != nil {
			return "", fmt.Errorf("not a property list: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch depth {
			case 1:
				if t.Name.Local != "plist" {
					return "", fmt.Errorf("not a property list: <%s>", t.Name.Local)
				}
				continue
			case 2:
				if t.Name.Local != "dict" {
					return "", fmt.Errorf("not a property list of a dictionary: <%s>", t.Name.Local)
				}
				continue
			}
			// A child of the top-level dictionary: a key, or its value.
			var text string
			if t.Name.Local == "key" || (haveKey && lastKey == key && t.Name.Local == "string") {
				if err := dec.DecodeElement(&text, &t); err != nil {
					return "", fmt.Errorf("not a property list: %w", err)
				}
			} else if err := dec.Skip(); err != nil {
				return "", fmt.Errorf("not a property list: %w", err)
			}
			depth--
			switch {
			case t.Name.Local == "key":
				lastKey, haveKey = text, true
				continue
			case haveKey && lastKey == key:
				if t.Name.Local != "string" {
					return "", fmt.Errorf("%s is a <%s>, not a string", key, t.Name.Local)
				}
				return text, nil
			}
			haveKey = false
		case xml.EndElement:
			depth--
		}
	}
}

// approverRunner runs a command line; exec.Command in production, a fake in
// tests. It matches env.exec.
type approverRunner func(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)

// launchApprover opens the Touch ID helper at app for one approval, through
// LaunchServices, and returns once open has handed it over (open does not wait
// for the app). goos is the platform: the helper exists only on macOS. self is
// this seam binary, whose Developer ID team the app is pinned to. onClient is
// a client computer's bridge: its app is told --role client when it takes the
// flag (approverTakesRole, approverApproveArgs).
func launchApprover(ctx context.Context, run approverRunner, self func() (string, error), goos, app, socket, requestID, duration string, onClient bool) error {
	switch {
	case goos != "darwin":
		return errors.New("the Touch ID approver exists only on macOS")
	case socket == "":
		return errNoApproverSocket
	case !approverRequestID.MatchString(requestID):
		return fmt.Errorf("refusing to launch the Touch ID approver for %q, which is not a request id", requestID)
	case !approverDuration.MatchString(duration):
		return fmt.Errorf("refusing to launch the Touch ID approver for duration %q", duration)
	case !filepath.IsAbs(socket):
		return fmt.Errorf("the peer_auth socket %q is not an absolute path", socket)
	}
	if err := verifyApproverForLaunch(ctx, run, self, app); err != nil {
		return err
	}
	clientRole := onClient && approverTakesRole(ctx, run, app)
	argv := append([]string{"open", "-n", "-a", app, "--args"}, approverApproveArgs(socket, requestID, duration, clientRole)...)
	code, err := run(ctx, argv, nil, io.Discard, io.Discard)
	if err != nil {
		return fmt.Errorf("open the Touch ID approver: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("open the Touch ID approver at %s: exit status %d (is it installed? seam touchid enroll)", app, code)
	}
	return nil
}
