package devices

// The owner API's edge (phone.go): what the daemon's TCP edge does with a
// request under OwnerAPIPrefix while the phones feature is on.
//
//   - Nothing under the prefix crosses plain http, loopback included: such a
//     request is refused before anything of it is read (403, reason tls). A
//     pairing carries nothing secret, but a session token would cross in the
//     clear, and a phone's check of the server certificate needs TLS.
//   - A request on a connection that presented a client certificate is
//     refused: a phone presents none, and a relay's connection is no way to
//     the owner API.
//   - A path that is not in its clean form is refused, so no route beyond
//     the prefix is ever reached through it.
//   - pair, session/begin and session take no credential, are read strictly
//     (one JSON object of exactly the members they name, at most
//     maxPairBody). Pairings and failed opens are limited by the address they
//     come from; an open that verifies never is, since a proxy or a NAT gives
//     many callers one address.
//   - Every other route takes a session or nothing. A bearer token of a
//     session token's shape must be an open session of a phone that is
//     active now, or the request is refused here (401): it never passes on
//     as an unknown key. The request is registered before the phone's row is
//     read, as a relay's is, so a revocation ends it. It then carries the
//     phone (PhoneOf) and no Credential, to this package's device routes or,
//     for any other path, to the routes behind the edge.
//   - A request with no session token passes on unmarked: a route behind the
//     edge that needs a phone asks PhoneOf, and refuses.

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
)

// errPlainHTTPPhone is a request under OwnerAPIPrefix that did not come over
// TLS.
var errPlainHTTPPhone = errors.New("this server takes a phone's requests over TLS only")

// deviceIDForm is a device id's form, a ULID: session/begin answers for any
// id of this form, and for nothing else.
var deviceIDForm = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// serveOwnerAPI is the edge for a request under OwnerAPIPrefix, with the
// phones feature on. next is the routes behind the edge.
func (s *Service) serveOwnerAPI(w http.ResponseWriter, r *http.Request, next http.Handler) {
	StripRelayAttributes(r.Header)
	StripRelayBuild(r.Header)
	if r.TLS == nil {
		// Unread, and unlogged: whoever sends these decides how many.
		writePairJSON(w, http.StatusForbidden, pairError{Error: errPlainHTTPPhone.Error(), Reason: "tls"})
		return
	}
	if len(r.TLS.PeerCertificates) > 0 {
		w.Header().Set("Connection", "close")
		writePairJSON(w, http.StatusForbidden, pairError{Error: "a phone presents no certificate: this address is not served to a relay's connection",
			Reason: "certificate"})
		return
	}
	if path.Clean(r.URL.Path) != r.URL.Path {
		writePairJSON(w, http.StatusNotFound, pairError{Error: "no such address", Reason: "path"})
		return
	}
	switch r.URL.Path {
	case PhonePairPath:
		s.phoneRoute(w, r, http.MethodPost, s.servePhonePair)
		return
	case PhoneSessionBeginPath:
		s.phoneRoute(w, r, http.MethodPost, s.serveSessionBegin)
		return
	case PhoneSessionPath:
		s.phoneRoute(w, r, http.MethodPost, s.serveSessionOpen)
		return
	}
	own := r.URL.Path == PhoneDevicePath || r.URL.Path == PhoneRevokePath
	token, hasToken := bearerToken(r)
	if !hasToken || !strings.HasPrefix(token, SessionTokenPrefix) {
		if own {
			writePairJSON(w, http.StatusUnauthorized, pairError{Error: "this address needs a phone's session", Reason: "session"})
			return
		}
		// No session: the routes behind the edge see no phone and no device.
		next.ServeHTTP(w, r)
		return
	}
	sess, ok := s.phones.session(token, s.cfg.Now())
	if !ok {
		writePairJSON(w, http.StatusUnauthorized, pairError{Error: "that session is not open: it ended, or this server restarted. Open another",
			Reason: "session"})
		return
	}
	reads, cancelReads := s.bounded(r.Context())
	defer cancelReads()
	// Registered first, then read: a revocation, whenever it commits, either
	// finds the request registered and ends it, or is seen by this read.
	ctx, done := s.track(r.Context(), sess.device)
	defer done()
	d, err := store.DeviceByID(reads, s.cfg.DB, sess.device)
	if err != nil && !errors.Is(err, store.ErrDeviceNotFound) {
		s.refuse(w, r, err)
		return
	}
	if err != nil || d.Kind != KindPhone || d.Status != store.DeviceActive || d.ApprovedBy != store.DeviceApprovedTerminal ||
		PublicKeyHash(d.PublicKey) != sess.keyHash {
		// Revoked from another process, or no longer the phone the session
		// was opened for: its sessions end here.
		s.phones.drop(sess.device)
		writePairJSON(w, http.StatusUnauthorized, pairError{Error: "that session is not open: this phone is no longer paired", Reason: "session"})
		return
	}
	if d.TouchDue(s.cfg.Now()) {
		writes, cancelWrites := s.bounded(r.Context())
		if err := store.TouchDevice(writes, s.cfg.DB, d.ID, s.cfg.Now()); err != nil {
			s.cfg.Logger.Warn("devices: record a phone's use", "device", d.ID, "error", err)
		}
		cancelWrites()
	}
	phone := Phone{DeviceID: d.ID, Name: d.Name, KeyHash: sess.keyHash, Session: sess.id, ExpiresAt: sess.expires}
	r = r.Clone(withPhone(ctx, phone))
	switch r.URL.Path {
	case PhoneDevicePath:
		s.phoneRoute(w, r, http.MethodGet, s.servePhoneDevice)
	case PhoneRevokePath:
		s.phoneRoute(w, r, http.MethodPost, s.servePhoneRevoke)
	default:
		next.ServeHTTP(w, r)
	}
}

// PhonePaired reports whether p is still the phone its session was opened
// for, as the edge judges it at every request: active, paired by the terminal
// step, with the transport key of the session. A request that lives longer
// than one read (the owner API's stream) asks it again as it goes: a
// revocation made by another process (the terminal's) ends no request of this
// one by itself. A read that fails answers false.
func (s *Service) PhonePaired(ctx context.Context, p Phone) bool {
	reads, cancel := s.bounded(ctx)
	defer cancel()
	d, err := store.DeviceByID(reads, s.cfg.DB, p.DeviceID)
	return err == nil && d.Kind == KindPhone && d.Status == store.DeviceActive && d.ApprovedBy == store.DeviceApprovedTerminal &&
		PublicKeyHash(d.PublicKey) == p.KeyHash
}

// phoneRoute serves one of this package's routes for its one method.
func (s *Service) phoneRoute(w http.ResponseWriter, r *http.Request, method string, h http.HandlerFunc) {
	if r.Method != method {
		w.Header().Set("Allow", method)
		writePairJSON(w, http.StatusMethodNotAllowed, pairError{Error: "this address takes " + method, Reason: "input"})
		return
	}
	h(w, r)
}

// limited answers a request past its address's limit (429), and reports
// whether it did.
func (s *Service) limited(w http.ResponseWriter, r *http.Request, ok bool) bool {
	if ok {
		return false
	}
	s.NotePhoneRefusal(r.Context(), "", RefusedLimit)
	w.Header().Set("Retry-After", "60")
	writePairJSON(w, http.StatusTooManyRequests, pairError{Error: "too many requests from this address: wait a minute", Reason: RefusedLimit})
	return true
}

// readPhoneBody reads a route's JSON body strictly: a Content-Type of
// application/json (so a page in a browser cannot post one across origins
// without a preflight this server never answers), at most maxPairBody bytes,
// one JSON object with no duplicate member (jcs.Parse) holding exactly the
// members named, each a string, but for "v", which is the number 1. It
// answers the refusal itself.
func readPhoneBody(w http.ResponseWriter, r *http.Request, members ...string) (map[string]string, bool) {
	bad := func(msg string) (map[string]string, bool) {
		writePairJSON(w, http.StatusBadRequest, pairError{Error: msg, Reason: "input"})
		return nil, false
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return bad("the request's Content-Type must be application/json")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPairBody))
	if err != nil {
		return bad("the request must be one JSON object of at most 4096 bytes")
	}
	parsed, err := jcs.Parse(raw)
	if err != nil {
		return bad("the request must be one JSON object: " + err.Error())
	}
	obj, ok := parsed.(map[string]any)
	if !ok || len(obj) != len(members) {
		return bad("the request must be one JSON object of exactly: " + strings.Join(members, ", "))
	}
	out := make(map[string]string, len(members))
	for _, name := range members {
		v, present := obj[name]
		if !present {
			return bad("the request must be one JSON object of exactly: " + strings.Join(members, ", "))
		}
		if name == "v" {
			if n, isNumber := v.(float64); !isNumber || n != 1 {
				return bad(`"v" must be 1`)
			}
			continue
		}
		str, isString := v.(string)
		if !isString {
			return bad(`"` + name + `" must be a string`)
		}
		out[name] = str
	}
	return out, true
}

// binaryMember decodes a member that carries bytes: base64url without
// padding, in its one spelling.
func binaryMember(s string) ([]byte, bool) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return raw, err == nil && len(raw) > 0
}

// servePhonePair is POST pair: {"v":1,"name","transport_key","approver_key",
// "leaf","sig_transport","sig_approver","app","version","security"}. The app's
// id and version are unsigned words of whoever asks, held to letters, digits
// and ". _ - +" (store.NewPhone): the owner reads them before they approve.
func (s *Service) servePhonePair(w http.ResponseWriter, r *http.Request) {
	source := phoneSource(r.RemoteAddr)
	if s.limited(w, r, s.phones.allow("pair", source, maxPairPerSource, s.cfg.Now())) {
		return
	}
	in, ok := readPhoneBody(w, r, "v", "name", "transport_key", "approver_key", "leaf", "sig_transport", "sig_approver",
		"app", "version", "security")
	if !ok {
		return
	}
	pair := PhonePairInput{Name: in["name"], Leaf: in["leaf"], App: in["app"], Version: in["version"], Security: in["security"],
		From: peerAddr(r.RemoteAddr)}
	var okT, okA, okST, okSA bool
	pair.TransportKey, okT = binaryMember(in["transport_key"])
	pair.ApproverKey, okA = binaryMember(in["approver_key"])
	pair.SigTransport, okST = binaryMember(in["sig_transport"])
	pair.SigApprover, okSA = binaryMember(in["sig_approver"])
	if !okT || !okA || !okST || !okSA {
		writePairJSON(w, http.StatusBadRequest, pairError{Error: "the keys and the signatures are base64url without padding", Reason: "input"})
		return
	}
	answer, err := s.PairPhone(r.Context(), pair)
	if err != nil {
		s.phoneRefused(w, r, err)
		return
	}
	writePairJSON(w, http.StatusOK, answer)
}

// serveSessionBegin is POST session/begin: {"device"}.
func (s *Service) serveSessionBegin(w http.ResponseWriter, r *http.Request) {
	// No limit: a ticket stores nothing and costs one keyed hash, and a limit
	// by address is everybody's where callers share one (a proxy, a NAT), so
	// whoever drew sixty a minute would keep the owner's phone from its own.
	in, ok := readPhoneBody(w, r, "device")
	if !ok {
		return
	}
	if !deviceIDForm.MatchString(in["device"]) {
		writePairJSON(w, http.StatusBadRequest, pairError{Error: `"device" must be a device id`, Reason: "input"})
		return
	}
	ticket, err := s.BeginSession(in["device"])
	if err != nil {
		s.phoneRefused(w, r, err)
		return
	}
	writePairJSON(w, http.StatusOK, ticket)
}

// serveSessionOpen is POST session: {"device","ticket","leaf","sig"}.
func (s *Service) serveSessionOpen(w http.ResponseWriter, r *http.Request) {
	source := phoneSource(r.RemoteAddr)
	now := s.cfg.Now()
	// An address past its limit is still read and checked: the one thing a
	// caller that shares the address cannot make is the phone's signature. A
	// request that verifies is served; one that does not is told the limit,
	// whatever was wrong with it, and counted no further.
	over := s.phones.over("open", source, maxFailedOpenPerSource, now)
	in, ok := readPhoneBody(w, r, "device", "ticket", "leaf", "sig")
	if !ok {
		return
	}
	sig, okSig := binaryMember(in["sig"])
	if !okSig || !deviceIDForm.MatchString(in["device"]) {
		writePairJSON(w, http.StatusBadRequest, pairError{Error: `"device" must be a device id, and "sig" base64url without padding`, Reason: "input"})
		return
	}
	opened, err := s.OpenSession(r.Context(), SessionInput{Device: in["device"], Ticket: in["ticket"], Leaf: in["leaf"], Sig: sig})
	if err != nil {
		var status *PhoneStatusError
		switch {
		case errors.As(err, &status):
		case over:
			s.limited(w, r, false)
			return
		default:
			// A failed open counts against the address, never the phone.
			s.phones.count("open", source, now)
		}
		s.phoneRefused(w, r, err)
		return
	}
	writePairJSON(w, http.StatusOK, opened)
}

// phoneDevice is what a phone is told of its own row.
type phoneDevice struct {
	Device              string     `json:"device"`
	Name                string     `json:"name"`
	Fingerprint         string     `json:"fingerprint"`
	ApproverFingerprint string     `json:"approver_fingerprint"`
	Credential          string     `json:"credential"`
	PairedAt            *time.Time `json:"paired_at,omitempty"`
	App                 string     `json:"app"`
	Version             string     `json:"version"`
	Security            string     `json:"security"`
	SessionExpiresAt    time.Time  `json:"session_expires_at"`
}

// servePhoneDevice is GET device: the row of the phone that asks, and the id
// of its approver credential.
func (s *Service) servePhoneDevice(w http.ResponseWriter, r *http.Request) {
	phone, _ := PhoneOf(r.Context())
	reads, cancel := s.bounded(r.Context())
	defer cancel()
	p, err := store.PhoneByID(reads, s.cfg.DB, phone.DeviceID)
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	cred, err := store.PhoneApprover(reads, s.cfg.DB, phone.DeviceID)
	if err != nil && !errors.Is(err, store.ErrApproverNotFound) {
		s.refuse(w, r, err)
		return
	}
	writePairJSON(w, http.StatusOK, phoneDevice{Device: p.ID, Name: p.Name, Fingerprint: p.Fingerprint,
		ApproverFingerprint: p.ApproverFingerprint, Credential: cred.ID, PairedAt: p.EnrolledAt, App: p.AppID, Version: p.AppVersion,
		Security: p.AppSecurity, SessionExpiresAt: phone.ExpiresAt.UTC()})
}

// servePhoneRevoke is POST device/revoke: the phone that asks unpairs
// itself. It removes its own access and nothing else: its approver key and
// what that key approved end with it, as when the owner revokes it. The
// request names no device: it is the session's.
func (s *Service) servePhoneRevoke(w http.ResponseWriter, r *http.Request) {
	phone, _ := PhoneOf(r.Context())
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPairBody))
	if body := strings.TrimSpace(string(raw)); err != nil || (body != "" && body != "{}") {
		writePairJSON(w, http.StatusBadRequest, pairError{Error: "this request carries no body: it unpairs the phone that asks", Reason: "input"})
		return
	}
	// The revocation ends this request's own context: it runs to its end on
	// one that does not.
	d, err := s.Revoke(context.WithoutCancel(r.Context()), phone.DeviceID, store.DeviceByPhone)
	if err != nil && !errors.Is(err, store.ErrDeviceEnded) {
		s.refuse(w, r, err)
		return
	}
	writePairJSON(w, http.StatusOK, map[string]string{"device": phone.DeviceID, "status": cmpStatus(d.Status)})
}

// cmpStatus is a revoked phone's status as it is told: revoked, also for one
// another request ended first.
func cmpStatus(status string) string {
	if status == "" {
		return store.DeviceRevoked
	}
	return status
}

// phoneRefused answers a refused pairing or session in fixed words a phone
// can act on, and records the refusals worth a record.
func (s *Service) phoneRefused(w http.ResponseWriter, r *http.Request, err error) {
	status, reason, msg := http.StatusBadRequest, "input", plainError(err)
	var notPaired *PhoneStatusError
	switch {
	case errors.As(err, &notPaired):
		// Told to a valid signature alone: the word is the phone's status.
		status, reason, msg = http.StatusForbidden, notPaired.Status, notPaired.Error()
	case errors.Is(err, ErrPhoneSignature):
		status, reason, msg = http.StatusForbidden, RefusedSignature, ErrPhoneSignature.Error()
		s.NotePhoneRefusal(r.Context(), "", RefusedSignature)
	case errors.Is(err, ErrPhoneTicket):
		status, reason, msg = http.StatusForbidden, RefusedTicket, ErrPhoneTicket.Error()
		s.NotePhoneRefusal(r.Context(), "", RefusedTicket)
	case errors.Is(err, ErrPhoneLeaf):
		status, reason, msg = http.StatusForbidden, RefusedLeaf, ErrPhoneLeaf.Error()
		s.NotePhoneRefusal(r.Context(), "", RefusedLeaf)
	case errors.Is(err, ErrPhoneKey):
		reason, msg = "key", ErrPhoneKey.Error()
	case errors.Is(err, store.ErrDeviceKeyTaken):
		status, reason, msg = http.StatusConflict, "key", "one of these keys is already paired or waiting: a phone makes new keys for every pairing"
	case errors.Is(err, store.ErrInvalidDevice):
		// The name's form, or the app's report: the store's own words.
	default:
		s.cfg.Logger.Error("devices: a phone's request failed", "path", r.URL.Path, "error", err)
		status, reason, msg = http.StatusInternalServerError, "server", "the server could not take this request; try again"
	}
	writePairJSON(w, status, pairError{Error: msg, Reason: reason})
}
