package console

// The Devices page's phone section (plan:phone-app; the phones feature, off
// by default). It shows the pairing text the app takes to find this server,
// as a QR code to scan and as text, the phones that wait, each with what the
// owner compares and the one terminal command that pairs it, the paired
// phones and the ended ones.
//
// The page pairs no phone. A phone's pairing enrolls a key that signs the
// owner's decisions, so the one thing that approves it is `seamlessd devices
// phone`, run in a terminal on the server (as the daemon's account under
// peer_auth): no passkey, no button and no route here does, and the passkey
// approval's routes refuse a phone's id (devices.ErrPhoneApproval). What the
// page does is deny a phone that waits and revoke one that is paired, through
// the route every device is revoked by. A revocation offers to take the
// computers the phone had approved with it: whoever held a lost phone may have
// let one in. The offer stays on a phone that has ended, because it can unpair
// itself with no touch.
//
// The section exists with the feature on, and also on a server that still
// holds a phone after the feature was turned off: a phone no list showed
// could not be revoked. A server with neither shows no word of it.

import (
	"strings"
	"time"

	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/qr"
	"github.com/arctop/seamless/internal/store"
)

// phoneApprovalWords answers a passkey approval asked for a phone.
const phoneApprovalWords = "a phone is not approved here: pair it with `seamlessd devices phone`, in a terminal on the server"

// phoneRow is one phone as the page shows it.
type phoneRow struct {
	store.Phone
	// Now is its status as of the request (a waiting one past its deadline
	// reads as expired).
	Now string `json:"status_now"`
	// Approved are the computers this phone approved that are still paired:
	// the page offers to revoke them with it, and once it has ended, without.
	Approved []deviceRow `json:"approved,omitempty"`
}

// From names the address its pairing came from.
func (p phoneRow) From() string {
	if p.RemoteAddr == "" {
		return "an address that was not recorded"
	}
	return p.RemoteAddr
}

// Reported is what the app said of itself, as the page shows it: the words
// are the phone's own, and nothing is decided by them.
func (p phoneRow) Reported() string {
	app, version := p.AppID, p.AppVersion
	if app == "" {
		app = "(no app id)"
	}
	if version == "" {
		version = "(no version)"
	}
	return "app " + app + ", version " + version + ", keys in " + p.AppSecurity
}

// phoneQR is the pairing text's code as the template draws it: black on white
// in both themes (console.css, --scan-ink), since a scanner reads a light code
// on a dark ground badly or not at all.
type phoneQR struct {
	// Side is its width and height in modules, the quiet zone with them, and
	// Px in CSS pixels.
	Side, Px int
	// Path is every dark module, as one SVG path in modules.
	Path string
}

// qrPagePx is about how wide a code is drawn, which leaves it whole on a
// phone's screen, and qrModulePx the least a module takes, so that a phone
// held before a screen tells them apart.
const (
	qrPagePx   = 300
	qrModulePx = 3
)

// newPhoneQR returns text's code, nil when it has none. A module takes a
// whole number of pixels, so every one is drawn alike.
func newPhoneQR(text string) *phoneQR {
	if text == "" {
		return nil
	}
	code, err := qr.Encode(text)
	if err != nil {
		// Too long, the one way it fails: the page shows the text alone.
		return nil
	}
	return &phoneQR{Side: code.Side(), Px: code.Side() * max(qrPagePx/code.Side(), qrModulePx), Path: code.Path()}
}

// phonesData is the Devices page's phone section.
type phonesData struct {
	// On says the phones feature is on. Off, the section only lists the
	// phones the server still holds, so the owner can revoke them.
	On bool `json:"on"`
	// Facts is the pairing text the app takes to find this server.
	// Nothing in it is secret.
	Facts devices.PhoneFacts `json:"facts"`
	// QR is that text as the code the app scans: nil where there is no text,
	// and where the text is too long for one.
	QR *phoneQR `json:"-"`
	// Command is the terminal step that pairs a waiting phone: as the
	// daemon's account, through sudo -k, when the daemon knows how that
	// account is reached (peer_auth).
	Command string     `json:"command"`
	Waiting []phoneRow `json:"waiting"`
	Paired  []phoneRow `json:"paired"`
	Ended   []phoneRow `json:"ended"`
}

// phonesFor assembles the phone section at now, of the server's phones and
// computers: nil when the feature is off and the server holds no phone.
func (s *Service) phonesFor(phones []store.Phone, computers []store.Device, now time.Time) *phonesData {
	facts, on := s.cfg.Devices.PhoneFacts()
	if !on && len(phones) == 0 {
		return nil
	}
	p := &phonesData{On: on, Facts: facts, QR: newPhoneQR(facts.Text), Command: s.daemonCommand("devices phone")}
	for _, phone := range phones {
		row := phoneRow{Phone: phone, Now: phone.StatusAt(now)}
		for _, c := range devices.ApprovedByPhone(computers, phone.ID) {
			row.Approved = append(row.Approved, deviceRow{Device: c, Now: c.StatusAt(now)})
		}
		switch row.Now {
		case store.DevicePending:
			// A waiting phone means something only while one can be paired.
			if on {
				p.Waiting = append(p.Waiting, row)
				continue
			}
			p.Ended = append(p.Ended, row)
		case store.DeviceActive:
			p.Paired = append(p.Paired, row)
		default:
			p.Ended = append(p.Ended, row)
		}
	}
	return p
}

// revokedView is a revocation's JSON: the device as it now stands, and for a
// phone the computers revoked with it and those it approved that are still
// paired.
type revokedView struct {
	deviceRow
	With []store.Device `json:"revoked_with,omitempty"`
	Left []store.Device `json:"still_paired,omitempty"`
}

// phoneRevokedNotice says what a phone's revocation ended, and which of the
// computers it had approved are left.
func phoneRevokedNotice(r devices.Revoked) string {
	names := func(list []store.Device) string {
		out := make([]string, len(list))
		for i, d := range list {
			out[i] = d.Name
		}
		return strings.Join(out, ", ")
	}
	notice := "Revoked phone " + r.Device.Name + ": it is refused from its next request, its approver key is removed, and the leases " +
		"and read grants that key approved ended."
	if r.Ended {
		notice = "Phone " + r.Device.Name + " had ended before."
	}
	if len(r.With) > 0 {
		notice += " Revoked with it, since it had approved them: " + names(r.With) + "."
	}
	if len(r.Left) > 0 {
		notice += " Still paired, though it approved them: " + names(r.Left) + "."
	}
	return notice
}
