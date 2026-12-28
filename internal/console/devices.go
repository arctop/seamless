package console

// The Devices section of Settings (plan networked-relay): the computers paired with this
// server, relays and key devices together, how to pair another, and the
// owner's approval of a pairing under peer_auth. It exists only on a server
// that serves other computers (Config.Devices set); on a default install
// every route here is a 404 and no page names it.
//
// A phone (the phones feature, off by default; devices_phone.go) has its own
// section there: the text the app takes to find this server, the phones that
// wait with the terminal command that pairs one, and the paired ones. No
// route here pairs a phone: the page denies and revokes, and nothing else.
//
// A pairing code is minted here (or with `seamlessd devices code` on the
// server) and shown once, in the answer to the request that minted it: it is
// never put in a URL. Without peer_auth the code is the approval, so the page
// says so. Under peer_auth a pairing waits here until the owner approves it
// with a passkey, from a browser on the relying party's origin, after
// comparing the fingerprint with the one the other computer shows.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/update"
)

// DevicesView is what the Devices page needs of the daemon's device pairing
// (*devices.Service).
type DevicesView interface {
	List(ctx context.Context) ([]store.Device, error)
	MintCode(ctx context.Context, by string) (devices.Code, error)
	// RevokeWith revokes a device, and with a phone the computers it had
	// approved that with names.
	RevokeWith(ctx context.Context, id, by string, with []string) (devices.Revoked, error)
	// DenyPending denies a relay's or a key device's pairing while it waits,
	// and never ends a device that is paired: a phone's denial.
	DenyPending(ctx context.Context, id, by string) (store.Device, error)
	PeerAuth() bool
	Server() devices.ServerFacts
	// Approvals is the passkey approval under peer_auth, nil otherwise.
	Approvals() devices.Approver
	BeginApproval(ctx context.Context, id string) (devices.Ceremony, error)
	FinishApproval(ctx context.Context, id, ticket string, response []byte) (store.Device, error)
	// InPlace reports whether the device waits for the owner's approval in
	// place: under peer_auth, an active relay its one-time code alone paired
	// that peer_auth.relays maps (owner decision R-D6).
	InPlace(d store.Device) bool
	// ListPhones returns every phone: List returns the computers alone.
	// PhoneFacts is what the app needs to find this server; ok is false while
	// the phones feature is off.
	ListPhones(ctx context.Context) ([]store.Phone, error)
	PhoneFacts() (facts devices.PhoneFacts, ok bool)
}

// devicesPath is the address of the Devices section (settings_sections.go).
const devicesPath = "/console/devices"

// devicesOff reports that this console pairs no devices, having answered a
// 404.
func (s *Service) devicesOff(w http.ResponseWriter, r *http.Request) bool {
	if s.cfg.Devices == nil {
		s.notFound(w, r, "this server pairs no devices: it serves no other computers")
		return true
	}
	return false
}

// deviceRow is one device as the page shows it.
type deviceRow struct {
	store.Device
	// Now is its status as of the request (a pending one past its deadline
	// reads as expired).
	Now string `json:"status_now"`
	// InPlace is an active relay its one-time code alone paired that waits
	// for the owner's approval in place (DevicesView.InPlace).
	InPlace bool `json:"in_place,omitempty"`
	// OnPhone names the phone its pairing was approved on, "" for none.
	OnPhone string `json:"-"`
	// Builds are the builds it last reported, as the page words them.
	Builds deviceBuilds `json:"builds"`
}

// deviceBuild is one build a paired device reported, as the page shows it:
// words made from a parsed version (update.ParseBuild over what the edge
// recorded), never from the text a header carried.
type deviceBuild struct {
	// Version is a published release's version, "v0.12.3"; "" otherwise.
	Version string `json:"version,omitempty"`
	// Source is a build that names no published release.
	Source bool `json:"source,omitempty"`
	// None is a relay whose requests name no build: one of a release from
	// before relays named theirs.
	None bool `json:"none,omitempty"`
	// Behind says it is older than this server's release: a release behind
	// it, or a relay that names no build.
	Behind bool       `json:"behind,omitempty"`
	SeenAt *time.Time `json:"seen_at,omitempty"`
}

// Words names the build for a person.
func (b deviceBuild) Words() string {
	switch {
	case b.Version != "":
		return b.Version
	case b.None:
		return "of an earlier release, which names no build"
	}
	return "a source build"
}

// deviceBuilds are a paired device's builds: its relay's seamlessd and seam.
// Each is nil until a request recorded it.
type deviceBuilds struct {
	Relay *deviceBuild `json:"relay,omitempty"`
	Seam  *deviceBuild `json:"seam,omitempty"`
}

// Behind says one of its builds is behind this server's.
func (d deviceRow) Behind() bool {
	return (d.Builds.Relay != nil && d.Builds.Relay.Behind) || (d.Builds.Seam != nil && d.Builds.Seam.Behind)
}

// daemonBuild is this server's own release, as its build token reads
// (update.BuildToken, update.ParseBuild): ok is false for a build that names
// no release, and for a console that runs no update check, and then no device
// is marked behind.
func (s *Service) daemonBuild() (update.Version, bool) {
	if s.cfg.Updates == nil {
		return update.Version{}, false
	}
	st := s.cfg.Updates.Status()
	return update.ParseBuild(update.BuildToken(st.Distribution, st.Version))
}

// devicesBuildsOf words a device's recorded builds against the server's
// release (ok false: none to compare with).
func devicesBuildsOf(d store.Device, server update.Version, ok bool) deviceBuilds {
	return deviceBuilds{
		Relay: devicesBuildOf(d.RelayBuild, d.RelayBuildSeenAt, true, server, ok),
		Seam:  devicesBuildOf(d.SeamBuild, d.SeamBuildSeenAt, false, server, ok),
	}
}

// devicesBuildOf words one recorded build (store.ValidDeviceBuild's forms):
// nil when none was recorded.
func devicesBuildOf(recorded string, seen *time.Time, relay bool, server update.Version, ok bool) *deviceBuild {
	if seen == nil {
		return nil
	}
	b := &deviceBuild{SeenAt: seen}
	switch v, parsed := update.ParseBuild(recorded); {
	case parsed:
		b.Version = "v" + v.String()
		b.Behind = ok && v.Compare(server) < 0
	case recorded == "" && relay:
		// The relay names no build: it predates this server, whose relays
		// name theirs.
		b.None, b.Behind = true, ok
	case recorded == "":
		return nil
	default:
		b.Source = true
	}
	return b
}

// KindLabel names the device's kind for a person.
func (d deviceRow) KindLabel() string {
	if d.Kind == store.DeviceRelayKind {
		return "Relay"
	}
	return "Key device"
}

// Ident is what the owner recognizes it by: a relay's fingerprint, a key
// device's key prefix (its fingerprint while it waits).
func (d deviceRow) Ident() string {
	if d.Kind == store.DeviceKeyKind && d.KeyPrefix != "" {
		return d.KeyPrefix + "…"
	}
	return d.Fingerprint
}

// ApprovedHow says what approved it: the credential that did may be a
// passkey's or a paired phone's key.
func (d deviceRow) ApprovedHow() string {
	if d.OnPhone != "" {
		return "your approval on the phone " + d.OnPhone
	}
	if d.ApprovedBy != "" {
		return "your approval"
	}
	return "its one-time code"
}

// devicesData is the Devices page.
type devicesData struct {
	// Server is what the page shows of the server: its address with any user
	// and password taken out (devices.ServerFacts.Shown).
	Server   devices.ServerFacts `json:"server"`
	PeerAuth bool                `json:"peer_auth"`
	// NeedsTLS says no other computer can pair with this server
	// (devices.ServerFacts.PairingNeedsTLS): the page offers no code.
	NeedsTLS bool `json:"needs_tls,omitempty"`
	// NamesUser says this server's address names a user
	// (devices.ServerFacts.PairingNamesUser): the page offers no code and no
	// one-liner, and says to take the user out of server_url.
	NamesUser bool `json:"names_user,omitempty"`
	// Loopback says this server's address is this computer's loopback
	// (devices.ServerFacts.PairingLoopbackOnly): the one-liners carry it, so
	// no other computer can use them. The page says so, and still offers a
	// code, for a client on this computer.
	Loopback bool `json:"loopback,omitempty"`
	// Renewal says, from devices.RelayRenewalWarning before the served
	// certificate's notAfter, that every relay paired here must pair again
	// once it is renewed, and names them (owner decision R-D2); nil
	// otherwise.
	Renewal *devices.Renewal `json:"renewal,omitempty"`
	Pending []deviceRow      `json:"pending"`
	// InPlace are the relays waiting for the owner's approval in place: paired
	// with their one-time code alone, mapped under peer_auth, refused until a
	// passkey approves them where they stand (owner decision R-D6). They are
	// listed here and not under Paired.
	InPlace []deviceRow `json:"in_place,omitempty"`
	Paired  []deviceRow `json:"paired"`
	Ended   []deviceRow `json:"ended"`
	// Phones is the page's phone section (devices_phone.go): nil on a server
	// whose phones feature is off and that holds no phone.
	Phones *phonesData `json:"phones,omitempty"`
	// ServerBuild is this server's release, "v0.12.3", that a paired device's
	// builds are compared with; "" for a build that names no release, and
	// then none is marked behind.
	ServerBuild string `json:"server_build,omitempty"`
	// Code is a code just minted, for a browser that posted the form without
	// the page's script; nil otherwise. It is never in a URL.
	Code *devices.Code `json:"code,omitempty"`
	// CodeMinutes is how long a code lasts.
	CodeMinutes int `json:"-"`
	// UnixCommand and WindowsCommand pair another computer, with a
	// placeholder where the code goes (or the code itself, with Code set).
	UnixCommand    string `json:"-"`
	WindowsCommand string `json:"-"`
	// The passkey approval's preconditions (peer_auth): a browser, passkeys
	// configured, one enrolled, and this page on the relying party's origin.
	Browser    bool   `json:"-"`
	PasskeysOn bool   `json:"-"`
	HasPasskey bool   `json:"-"`
	OnOrigin   bool   `json:"-"`
	Origin     string `json:"-"`
}

// devicesCodePlaceholder stands in for a code in the commands the page shows
// before one is minted.
const devicesCodePlaceholder = "XXXX-XXXX-XXXX-XXXX"

// devicesFor assembles the page for this request.
func (s *Service) devicesFor(r *http.Request, code *devices.Code) (devicesData, error) {
	ctx := r.Context()
	list, err := s.cfg.Devices.List(ctx)
	if err != nil {
		return devicesData{}, err
	}
	phones, err := s.cfg.Devices.ListPhones(ctx)
	if err != nil {
		return devicesData{}, err
	}
	phoneNames := map[string]string{}
	for _, p := range phones {
		phoneNames[p.ID] = p.Name
	}
	now := time.Now()
	server := s.cfg.Devices.Server()
	d := devicesData{Server: server.Shown(), PeerAuth: s.cfg.Devices.PeerAuth(), Code: code,
		CodeMinutes: int(store.PairingCodeTTL / time.Minute), Browser: s.classify(r) == credCookie}
	d.NeedsTLS = server.PairingNeedsTLS()
	d.NamesUser = server.PairingNamesUser()
	d.Loopback = server.PairingLoopbackOnly()
	own, release := s.daemonBuild()
	if release {
		d.ServerBuild = "v" + own.String()
	}
	for _, dev := range list {
		row := deviceRow{Device: dev, Now: dev.StatusAt(now), Builds: devicesBuildsOf(dev, own, release),
			OnPhone: phoneNames[dev.ApprovedByPhone]}
		switch row.Now {
		case store.DevicePending:
			d.Pending = append(d.Pending, row)
		case store.DeviceActive:
			if s.cfg.Devices.InPlace(dev) {
				row.InPlace = true
				d.InPlace = append(d.InPlace, row)
				continue
			}
			d.Paired = append(d.Paired, row)
		default:
			d.Ended = append(d.Ended, row)
		}
	}
	d.Phones = s.phonesFor(phones, list, now)
	d.Renewal = devices.RenewalDue(server.CertNotAfter, list, now)
	shown := devicesCodePlaceholder
	if code != nil {
		shown = code.Code
	}
	d.UnixCommand, d.WindowsCommand = devices.ClientCommands(d.Server, shown)
	if a := s.cfg.Devices.Approvals(); a != nil {
		d.PasskeysOn = a.PasskeysOn()
		creds, err := store.ApproverCredentials(ctx, s.writeDB(), store.ApproverPasskey)
		if err != nil {
			return devicesData{}, err
		}
		d.HasPasskey = len(creds) > 0
		if origins := a.Origins(); len(origins) > 0 {
			d.Origin = origins[0]
			d.OnOrigin = slices.Contains(origins, requestOrigin(r))
		}
	}
	return d, nil
}

// devicesPage is GET /console/devices.
func (s *Service) devicesPage(w http.ResponseWriter, r *http.Request) {
	if s.devicesOff(w, r) {
		return
	}
	d, err := s.devicesFor(r, nil)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, "devices", pageData{Title: "Devices", Active: "devices", Data: d})
}

// devicesCode is POST /console/devices/code: a fresh pairing code, shown
// once, in this answer: JSON for the page's script and the CLI, the page
// itself for a browser without the script. A server no other computer can
// pair with (an address of plain http to another host), or whose address
// names a user, mints none: 409 (devices.ServerFacts.PairingRefusal).
func (s *Service) devicesCode(w http.ResponseWriter, r *http.Request) {
	if s.devicesOff(w, r) {
		return
	}
	if err := s.cfg.Devices.Server().PairingRefusal(); err != nil {
		s.formError(w, r, http.StatusConflict, err.Error())
		return
	}
	code, err := s.cfg.Devices.MintCode(r.Context(), store.DeviceByConsole)
	if errors.Is(err, store.ErrTooManyPairingCodes) {
		s.formError(w, r, http.StatusTooManyRequests, "too many pairing codes are waiting to be used: use one, or wait ten minutes")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if wantsJSON(r) {
		unix, windows := devices.ClientCommands(s.cfg.Devices.Server(), code.Code)
		writeJSON(w, http.StatusOK, map[string]any{"code": code.Code, "expires_at": code.ExpiresAt.UTC().Format(time.RFC3339),
			"approval": code.Approval, "unix": unix, "windows": windows})
		return
	}
	d, err := s.devicesFor(r, &code)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, "devices", pageData{Title: "Devices", Active: "devices", Data: d})
}

// devicesRevoke is POST /console/devices/{id}/revoke: an active device is
// revoked, a pending pairing denied. For a phone, each `with` names a computer
// the phone had approved that is revoked in the same step; the phone may have
// ended before.
func (s *Service) devicesRevoke(w http.ResponseWriter, r *http.Request) {
	if s.devicesOff(w, r) {
		return
	}
	revoked, err := s.cfg.Devices.RevokeWith(r.Context(), r.PathValue("id"), store.DeviceByConsole, r.PostForm["with"])
	d := revoked.Device
	switch {
	case errors.Is(err, devices.ErrNotThatPhones):
		s.formError(w, r, http.StatusConflict, "that phone did not approve every computer named: nothing was revoked; load the page again")
		return
	case errors.Is(err, store.ErrDeviceNotFound):
		s.notFound(w, r, "no such device")
		return
	case errors.Is(err, store.ErrDeviceEnded):
		s.formError(w, r, http.StatusConflict, "that device is already revoked")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, revokedView{deviceRow: deviceRow{Device: d, Now: d.Status}, With: revoked.With, Left: revoked.Left})
		return
	}
	notice := "Revoked " + d.Name + ": it is refused from its next request."
	switch {
	case d.Status == store.DeviceDenied:
		notice = "Denied the pairing of " + d.Name + "."
	case d.Kind == store.DevicePhoneKind:
		notice = phoneRevokedNotice(revoked)
	}
	http.Redirect(w, r, devicesPath+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

// devicesApproval reads what both approval routes share, and writes the
// answer when the request cannot go on.
func (s *Service) devicesApproval(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s.devicesOff(w, r) {
		return "", false
	}
	if s.cfg.Devices.Approvals() == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "pairings on this server need no passkey: the one-time code is the approval"})
		return "", false
	}
	if s.classify(r) != credCookie {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "approving a device needs a passkey: open this page in the browser you sign in to the console with"})
		return "", false
	}
	return r.PathValue("id"), true
}

// devicesApproveBegin is POST /console/devices/{id}/approve/begin.
func (s *Service) devicesApproveBegin(w http.ResponseWriter, r *http.Request) {
	id, ok := s.devicesApproval(w, r)
	if !ok {
		return
	}
	begun, err := s.cfg.Devices.BeginApproval(r.Context(), id)
	if err != nil {
		s.deviceApprovalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, begun)
}

// devicesApproveFinish is POST /console/devices/{id}/approve/finish.
func (s *Service) devicesApproveFinish(w http.ResponseWriter, r *http.Request) {
	id, ok := s.devicesApproval(w, r)
	if !ok {
		return
	}
	d, err := s.cfg.Devices.FinishApproval(r.Context(), id, r.PostForm.Get("ticket"), []byte(r.PostForm.Get("response")))
	if err != nil {
		s.deviceApprovalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deviceRow{Device: d, Now: d.Status})
}

// deviceApprovalError answers a refused approval in the owner's words.
func (s *Service) deviceApprovalError(w http.ResponseWriter, r *http.Request, err error) {
	msg, status := "", http.StatusConflict
	switch {
	case errors.Is(err, store.ErrDeviceNotFound):
		msg, status = "no such device", http.StatusNotFound
	case errors.Is(err, devices.ErrPhoneApproval):
		msg = phoneApprovalWords
	case errors.Is(err, approval.ErrDeviceNotWaiting):
		msg = "that device is not waiting for approval: it was approved, denied or revoked, or its ten minutes ran out"
	case errors.Is(err, approval.ErrNoPasskey):
		msg = "no passkey is enrolled: add one on the Approvers page first"
	case errors.Is(err, approval.ErrSignInTicket):
		msg = "this approval expired or was already used; start again"
	case errors.Is(err, approval.ErrPasskeysOff):
		msg = "passkeys are not configured on this daemon"
	case errors.Is(err, passkey.ErrUnknownCredential):
		msg = "that passkey is not enrolled here"
	case errors.Is(err, approval.ErrRestricted):
		msg, status = "a restricted account approves nothing", http.StatusForbidden
	}
	if msg != "" {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	s.approverError(w, r, err)
}
