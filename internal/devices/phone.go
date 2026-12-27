package devices

// Phones (plan:phone-app; the phones feature, off by default): the third
// device kind. A phone holds two hardware keys and no bearer key:
//
//   - the transport key opens short sessions, with no prompt, on the owner
//     API (OwnerAPIPrefix) and nowhere else;
//   - the approver key signs the owner's decisions, with a biometric per use.
//     This package records it at pairing and enrolls it with the terminal
//     step; what it may sign is internal/approval's.
//
// The phone begins its own pairing (POST pair): it posts both public keys
// and one signature by each over a message that names both, its name and the
// server certificate it saw (phonemsg.Pairing), and gets a short code that
// only names the waiting row. Nothing secret is shown anywhere. One thing
// makes it active: ApprovePhone, which `seamlessd devices phone` runs in a
// terminal on the server after the owner compared the name and both
// fingerprints. No route, no passkey and no phone calls it.
//
// A session is a token (SessionTokenPrefix and 32 random bytes), given for a
// signature by the transport key over a ticket of this process and the
// server certificate the phone saw on that connection (phonemsg.Session).
// The server keeps the token's hash in memory: it lasts SessionTTL, is never
// renewed, and none survives a restart.
//
// The edge looks a token up only under OwnerAPIPrefix, and marks the request
// with PhoneOf, never with WithCredential. So Bearer, the one verifier MCP,
// the hooks, A2A and the console share, is false for a phone by
// construction, and it refuses a phone outright as well.
//
// Everything a caller can send without a credential (pair, session/begin, a
// failed session) is limited by the address it comes from, never by the
// phone it names, so a network peer cannot lock the owner's phone out.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// KindPhone is a paired phone, as the store names it.
const KindPhone = store.DevicePhoneKind

// OwnerAPIPrefix is the path every route of the owner API lives under: the
// one place a phone's session is a credential. It is a frozen contract: the
// routes of this package (pair, session/begin, session, device and
// device/revoke) and every route another package mounts for a phone are
// beneath it, and the edge marks a request with PhoneOf there alone.
const OwnerAPIPrefix = "/api/owner/v1"

// The routes of the owner API this package serves, from the edge.
const (
	// PhonePairPath takes a phone's pairing request. No credential.
	PhonePairPath = OwnerAPIPrefix + "/pair"
	// PhoneSessionBeginPath hands out a ticket and its challenge. No
	// credential, and nothing is stored.
	PhoneSessionBeginPath = OwnerAPIPrefix + "/session/begin"
	// PhoneSessionPath opens a session for a signature by the transport key.
	PhoneSessionPath = OwnerAPIPrefix + "/session"
	// PhoneDevicePath says what the phone's own row holds. A session.
	PhoneDevicePath = OwnerAPIPrefix + "/device"
	// PhoneRevokePath unpairs the phone that asks. A session.
	PhoneRevokePath = OwnerAPIPrefix + "/device/revoke"
)

// SessionTokenPrefix starts every session token: the edge tells one from any
// other bearer token by it, and a secret scanner can find one.
const SessionTokenPrefix = "seamless_ps_"

const (
	// SessionTTL is how long a session lasts. It is never renewed: the phone
	// opens another.
	SessionTTL = 15 * time.Minute
	// sessionTicketTTL is how long a ticket of session/begin is good for.
	sessionTicketTTL = 60 * time.Second
	// maxPhoneSessions is how many sessions one phone holds at once; a new
	// one displaces its oldest.
	maxPhoneSessions = 4
	// sessionTokenBytes is a token's randomness: 256 bits.
	sessionTokenBytes = 32
	// ticketNonceBytes is a ticket's nonce.
	ticketNonceBytes = 16
	// PairingScheme starts the text a phone scans to find this server.
	PairingScheme = "seamless-pair:1"
)

// The limits on what a caller sends without a credential, each per source
// address in a window of phoneLimitWindow.
const (
	phoneLimitWindow = time.Minute
	// maxPairPerSource is how many pairing requests one address makes.
	maxPairPerSource = 6
	// maxFailedOpenPerSource is how many session opens of one address may
	// fail (a bad ticket, leaf or signature) before the next that fails is
	// answered with the limit. One that verifies is served all the same:
	// callers behind one proxy or NAT share an address, and none of them may
	// keep the owner's phone out.
	maxFailedOpenPerSource = 10
	// maxLimitSources bounds the limiter's table; past it the oldest windows
	// go, so the table never grows by what a caller sends.
	maxLimitSources = 4096
)

// ProofTerminal is a pairing the terminal step approved: a phone's.
const ProofTerminal = "terminal"

// The fixed words access.phone_refused records as its reason from this
// package. Another package that refuses a phone records its own.
const (
	RefusedSignature = "signature"
	RefusedTicket    = "ticket"
	RefusedLeaf      = "leaf"
	RefusedLimit     = "limit"
)

var (
	// ErrPhonesOff is a phone operation on a server whose phones feature is
	// off.
	ErrPhonesOff = errors.New("this server pairs no phone: the phones feature is off")
	// ErrPhoneApproval is a passkey approval asked for a phone's pairing. A
	// phone's pairing enrolls an approver key, and an enrolled key never
	// vouches for a new one: the terminal step on the server is the one thing
	// that approves it.
	ErrPhoneApproval = errors.New("a phone is not approved here: its pairing enrolls an approver key, so only " +
		"`seamlessd devices phone`, run in a terminal on the server, approves it")
	// ErrPhoneKey is a phone's key that is not a P-256 key in its one
	// encoding, or two keys that are the same.
	ErrPhoneKey = errors.New("a phone pairs with two different P-256 keys: the transport key as a DER SubjectPublicKeyInfo, " +
		"the approver key as an uncompressed point")
	// ErrPhoneLeaf is a pairing or a session that names a server certificate
	// this server does not serve.
	ErrPhoneLeaf = errors.New("that is not the certificate this server serves")
	// ErrPhoneSignature is a signature that does not verify.
	ErrPhoneSignature = errors.New("the signature does not verify")
	// ErrPhoneTicket is a ticket that is malformed, past its deadline or used
	// already. (One from before a restart fails as a signature does: its
	// challenge was made under a secret this process never had.)
	ErrPhoneTicket = errors.New("the ticket is not valid: it is expired or used. Begin again")
)

// PhonesConfig turns the phones feature on for a Service.
type PhonesConfig struct {
	// Certificates are the server certificates a phone may see where TLS
	// ends somewhere else than this daemon (a proxy in front of it), each as
	// phonemsg.Leaf prints one. The certificate this daemon serves itself
	// (Service.ServeLeaf) is accepted beside them. The first one listed is
	// the one the pairing text names.
	Certificates []string
}

// Phone is the paired phone whose session a request presented. The edge sets
// it under OwnerAPIPrefix once the token matched a session and the phone's
// row, read for this request, is active. It is a frozen contract.
type Phone struct {
	// DeviceID is the phone's device id.
	DeviceID string
	// Name is the phone's name.
	Name string
	// KeyHash is the hex SHA-256 of the transport key's DER
	// SubjectPublicKeyInfo: what the phone's token hash for a console unlock
	// is made of.
	KeyHash string
	// Session is an opaque id of this session, the same for every request of
	// it and unlike any other session's: what a limit per session counts by.
	// It is not the token and tells nothing of it.
	Session string
	// ExpiresAt is when the session ends.
	ExpiresAt time.Time
}

type phoneKey struct{}

// withPhone returns ctx carrying p. Only the edge calls it.
func withPhone(ctx context.Context, p Phone) context.Context {
	return context.WithValue(ctx, phoneKey{}, p)
}

// PhoneOf returns the paired phone whose session the request presented, when
// the edge matched one: only a request under OwnerAPIPrefix, over TLS, with a
// live session token of a phone that is active now, has it. A request that
// has it carries no Credential (CredentialOf), and Bearer is false for it. It
// is a frozen contract.
func PhoneOf(ctx context.Context) (Phone, bool) {
	p, ok := ctx.Value(phoneKey{}).(Phone)
	return p, ok && p.DeviceID != ""
}

// underOwnerAPI reports whether path is the owner API's.
func underOwnerAPI(path string) bool {
	return path == OwnerAPIPrefix || strings.HasPrefix(path, OwnerAPIPrefix+"/")
}

// phoneSession is one open session, as the server keeps it: the hash of its
// token is the key it is found by.
type phoneSession struct {
	device  string
	keyHash string
	id      string
	opened  time.Time
	expires time.Time
}

// limitWindow counts one address's requests of one kind in one window.
type limitWindow struct {
	start time.Time
	n     int
}

// phoneState is what the phones feature keeps in memory. All of it is gone
// at a restart: the secret (so no earlier ticket verifies), the claimed
// nonces and the sessions.
type phoneState struct {
	// secret keys the challenges of this process.
	secret []byte
	// listed are PhonesConfig.Certificates, normalized.
	listed []string
	// served is the certificate this daemon serves (ServeLeaf); "" until set.
	served atomic.Pointer[string]

	mu sync.Mutex
	// used are the nonces of the tickets a session was opened with, each
	// until its deadline.
	used map[string]int64
	// sessions are the open sessions by token hash, and byDevice each
	// phone's token hashes, oldest first.
	sessions map[string]phoneSession
	byDevice map[string][]string
	// limits counts by "<what> <source>".
	limits map[string]limitWindow
	// refused coalesces access.phone_refused: per reason, how many since the
	// last event and when that was.
	refused map[string]refusedCount
}

type refusedCount struct {
	n    int
	last time.Time
}

// refusedEvery is how often one reason records an access.phone_refused
// event at most: the refusals in between are counted into the next.
const refusedEvery = time.Minute

func newPhoneState(cfg PhonesConfig) (*phoneState, error) {
	secret := make([]byte, sha256.Size)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("devices: phones: %w", err)
	}
	st := &phoneState{secret: secret, used: map[string]int64{}, sessions: map[string]phoneSession{},
		byDevice: map[string][]string{}, limits: map[string]limitWindow{}, refused: map[string]refusedCount{}}
	for _, c := range cfg.Certificates {
		leaf, err := NormalizeLeaf(c)
		if err != nil {
			return nil, fmt.Errorf("devices: phones: %w", err)
		}
		if !slices.Contains(st.listed, leaf) {
			st.listed = append(st.listed, leaf)
		}
	}
	return st, nil
}

// NormalizeLeaf reads a certificate fingerprint as a person may write it in
// the config (the bare 64 hex digits, or openssl's upper-case pairs joined by
// colons) and returns it as phonemsg.Leaf prints it.
func NormalizeLeaf(s string) (string, error) { return config.PhoneLeaf(s) }

// PhonesOn reports whether the phones feature is on for this service.
func (s *Service) PhonesOn() bool { return s.phones != nil }

// ServeLeaf tells the service the certificate the daemon's TLS listener
// serves, in its DER form: the one a phone that dials this daemon sees. The
// daemon calls it with the certificate it loaded, before it serves, and
// again should it ever serve another. It does nothing while the phones
// feature is off.
func (s *Service) ServeLeaf(der []byte) {
	if s.phones == nil {
		return
	}
	leaf := phonemsg.Leaf(der)
	s.phones.served.Store(&leaf)
}

// ServeLeafFingerprint is ServeLeaf for a caller that holds the
// certificate's fingerprint, as NormalizeLeaf returns it, and not its bytes:
// a one-shot command that read the certificate file.
func (s *Service) ServeLeafFingerprint(leaf string) {
	if s.phones == nil {
		return
	}
	s.phones.served.Store(&leaf)
}

// leaves are the certificates a phone may have seen, as they stand now.
func (st *phoneState) leaves() []string {
	out := slices.Clone(st.listed)
	if p := st.served.Load(); p != nil && *p != "" && !slices.Contains(out, *p) {
		out = append(out, *p)
	}
	return out
}

// leafServed reports whether leaf is a certificate this server serves now. A
// leaf of another length is none.
func (st *phoneState) leafServed(leaf string) bool {
	ok := false
	for _, known := range st.leaves() {
		if subtle.ConstantTimeCompare([]byte(leaf), []byte(known)) == 1 {
			ok = true
		}
	}
	return ok
}

// PhoneFacts are what the Devices page and the terminal show of the phones
// feature.
type PhoneFacts struct {
	// Text is what a phone scans or its owner types to find this server:
	// PairingScheme, the server's https origin and the certificate's
	// fingerprint. Nothing in it is secret. "" with Why set when there is none
	// to show.
	Text string `json:"text,omitempty"`
	// URL and Leaf are its two parts.
	URL  string `json:"url,omitempty"`
	Leaf string `json:"leaf,omitempty"`
	// Why says why there is no text: the address is not https, names a user,
	// or no certificate is known yet.
	Why string `json:"why,omitempty"`
	// Loopback says the address is this computer's loopback, which no phone
	// reaches.
	Loopback bool `json:"loopback,omitempty"`
}

// PhoneFacts returns what a phone needs to find this server; ok is false
// while the phones feature is off.
func (s *Service) PhoneFacts() (PhoneFacts, bool) {
	if s.phones == nil {
		return PhoneFacts{}, false
	}
	var f PhoneFacts
	origin, err := httpsOrigin(s.cfg.Server.URL)
	leaves := s.phones.leaves()
	switch {
	case s.cfg.Server.PairingNamesUser():
		f.Why = "server_url names a user: remove it, Seamless uses none, then restart the daemon"
	case err != nil:
		f.Why = "this server's address is not https: a phone pairs over TLS only. Set server_url to the https address phones reach it at"
	case len(leaves) == 0:
		f.Why = "no server certificate is known yet"
	default:
		f.URL, f.Leaf = origin, leaves[0]
		f.Text = PairingText(origin, leaves[0])
		f.Loopback = s.cfg.Server.PairingLoopbackOnly()
	}
	return f, true
}

// PairingText is the text a phone scans: PairingScheme, then the server's
// origin, percent-encoded, and the certificate's fingerprint.
func PairingText(origin, leaf string) string {
	return PairingScheme + "?url=" + url.QueryEscape(origin) + "&leaf=" + leaf
}

// httpsOrigin is the https origin of a server address: scheme, host and
// port, nothing else.
func httpsOrigin(addr string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(addr))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return "", errors.New("not an https address")
	}
	return "https://" + strings.ToLower(u.Host), nil
}

// phoneSource is the address a request counts against, from its peer
// address: an IPv4 address by itself, every loopback address as one, an IPv6
// address by its /64, anything else by its text. It is the rule the store
// counts waiting pairings by (its peerSource), so a limit and a cap agree on
// who is one caller.
func phoneSource(remoteAddr string) string {
	ip, err := netip.ParseAddr(remoteAddr)
	if err != nil {
		ap, perr := netip.ParseAddrPort(remoteAddr)
		if perr != nil {
			return "text " + remoteAddr
		}
		ip = ap.Addr()
	}
	ip = ip.Unmap()
	switch {
	case ip.IsLoopback():
		return "loopback"
	case ip.Is4():
		return ip.String()
	}
	p, err := ip.WithZone("").Prefix(64)
	if err != nil {
		return "text " + remoteAddr
	}
	return p.String()
}

// peerAddr is a request's peer address without its port, for the record.
func peerAddr(remoteAddr string) string {
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return ap.Addr().Unmap().WithZone("").String()
	}
	return remoteAddr
}

// allow counts one more request of what from source in the window at now,
// and reports whether it is within limit.
func (st *phoneState) allow(what, source string, limit int, now time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.bump(what, source, now) <= limit
}

// over reports whether source has reached limit for what at now, counting
// nothing.
func (st *phoneState) over(what, source string, limit int, now time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	w, ok := st.limits[what+" "+source]
	return ok && now.Sub(w.start) < phoneLimitWindow && w.n >= limit
}

// count counts one more of what from source at now (a failed open).
func (st *phoneState) count(what, source string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.bump(what, source, now)
}

// bump is allow's and count's counter. The caller holds mu.
func (st *phoneState) bump(what, source string, now time.Time) int {
	key := what + " " + source
	w, ok := st.limits[key]
	if !ok || now.Sub(w.start) >= phoneLimitWindow {
		if !ok && len(st.limits) >= maxLimitSources {
			st.trimLimits(now)
		}
		w = limitWindow{start: now}
	}
	w.n++
	st.limits[key] = w
	return w.n
}

// trimLimits makes room in the limiter's table: the windows that ended go,
// and when none has, the oldest quarter. The caller holds mu.
func (st *phoneState) trimLimits(now time.Time) {
	for k, w := range st.limits {
		if now.Sub(w.start) >= phoneLimitWindow {
			delete(st.limits, k)
		}
	}
	if len(st.limits) < maxLimitSources {
		return
	}
	type entry struct {
		key   string
		start time.Time
	}
	all := make([]entry, 0, len(st.limits))
	for k, w := range st.limits {
		all = append(all, entry{k, w.start})
	}
	slices.SortFunc(all, func(a, b entry) int { return a.start.Compare(b.start) })
	for _, e := range all[:len(all)/4] {
		delete(st.limits, e.key)
	}
}

// newSessionTicket returns a ticket good for sessionTicketTTL from now, with
// its deadline and nonce: "v1.<deadline>.<nonce>", the form the console's
// sign-in ticket has.
func newSessionTicket(now time.Time) (string, int64, []byte, error) {
	nonce := make([]byte, ticketNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return "", 0, nil, err
	}
	deadline := now.Add(sessionTicketTTL).Unix()
	return "v1." + strconv.FormatInt(deadline, 10) + "." + base64.RawURLEncoding.EncodeToString(nonce), deadline, nonce, nil
}

// parseSessionTicket reads a ticket still good at now: its deadline and
// nonce. Its form is strict, so one ticket has one spelling.
func parseSessionTicket(ticket string, now time.Time) (int64, []byte, error) {
	parts := strings.Split(ticket, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return 0, nil, ErrPhoneTicket
	}
	deadline, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || parts[1] != strconv.FormatInt(deadline, 10) {
		return 0, nil, ErrPhoneTicket
	}
	nonce, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil || len(nonce) != ticketNonceBytes {
		return 0, nil, ErrPhoneTicket
	}
	if now.Unix() >= deadline || deadline > now.Add(sessionTicketTTL).Unix() {
		return 0, nil, ErrPhoneTicket
	}
	return deadline, nonce, nil
}

// sessionChallenge is the bytes a phone's transport key signs to open a
// session: a keyed hash, under this process's secret, of the purpose, the
// ticket's deadline and nonce, and the device it was drawn for, each followed
// by a zero byte. Only this process can make it, and it changes with any
// part.
func (st *phoneState) sessionChallenge(deadline int64, nonce []byte, device string) []byte {
	m := hmac.New(sha256.New, st.secret)
	for _, part := range [][]byte{[]byte(phonemsg.TagSession), []byte(strconv.FormatInt(deadline, 10)), nonce, []byte(device)} {
		m.Write(part)
		m.Write([]byte{0})
	}
	return m.Sum(nil)
}

// claim marks a ticket's nonce used, refusing one used already. Entries past
// their deadline go first: parseSessionTicket refuses their tickets anyway.
func (st *phoneState) claim(nonce []byte, deadline int64, now time.Time) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	for k, d := range st.used {
		if now.Unix() >= d {
			delete(st.used, k)
		}
	}
	key := string(nonce)
	if _, ok := st.used[key]; ok {
		return ErrPhoneTicket
	}
	st.used[key] = deadline
	return nil
}

// sessionTokenHash is what the server keeps of a session token.
func sessionTokenHash(token string) string {
	sum := sha256.Sum256([]byte("seamless phone session token v1\x00" + token))
	return hex.EncodeToString(sum[:])
}

// isSessionToken reports whether s has a session token's shape.
func isSessionToken(s string) bool {
	if !strings.HasPrefix(s, SessionTokenPrefix) {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s[len(SessionTokenPrefix):])
	return err == nil && len(raw) == sessionTokenBytes
}

// open mints a session for the phone device with transport key hash keyHash
// at now, and returns its token, given once, and when it ends. The phone's
// sessions past their end go first; past maxPhoneSessions its oldest goes.
func (st *phoneState) open(device, keyHash string, now time.Time) (string, time.Time, error) {
	raw := make([]byte, sessionTokenBytes+16)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := SessionTokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:sessionTokenBytes])
	sess := phoneSession{device: device, keyHash: keyHash, id: hex.EncodeToString(raw[sessionTokenBytes:]), opened: now,
		expires: now.Add(SessionTTL)}
	hash := sessionTokenHash(token)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.expire(now)
	held := st.byDevice[device]
	for len(held) >= maxPhoneSessions {
		delete(st.sessions, held[0])
		held = held[1:]
	}
	st.sessions[hash] = sess
	st.byDevice[device] = append(held, hash)
	return token, sess.expires, nil
}

// expire drops every session past its end at now. The caller holds mu.
func (st *phoneState) expire(now time.Time) {
	for hash, sess := range st.sessions {
		if now.Before(sess.expires) {
			continue
		}
		delete(st.sessions, hash)
		st.byDevice[sess.device] = slices.DeleteFunc(st.byDevice[sess.device], func(h string) bool { return h == hash })
		if len(st.byDevice[sess.device]) == 0 {
			delete(st.byDevice, sess.device)
		}
	}
}

// session returns the open session token names at now.
func (st *phoneState) session(token string, now time.Time) (phoneSession, bool) {
	if !isSessionToken(token) {
		return phoneSession{}, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	sess, ok := st.sessions[sessionTokenHash(token)]
	if !ok || !now.Before(sess.expires) {
		return phoneSession{}, false
	}
	return sess, true
}

// drop ends every session of the phone device, and returns how many.
func (st *phoneState) drop(device string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	n := len(st.byDevice[device])
	for _, hash := range st.byDevice[device] {
		delete(st.sessions, hash)
	}
	delete(st.byDevice, device)
	return n
}

// dropPhoneSessions ends the sessions of the device id, if the feature is on.
func (s *Service) dropPhoneSessions(id string) int {
	if s.phones == nil {
		return 0
	}
	return s.phones.drop(id)
}

// NotePhoneRefusal records that a phone's request was refused for reason, a
// fixed word, as access.phone_refused. The events are coalesced: one reason
// records at most one event every refusedEvery, which carries how many
// refusals it stands for, so a caller that is refused in a loop cannot fill
// the event log. device is the phone when the request proved which one it
// came from (its session, or a valid signature), and "" otherwise: an id a
// caller merely claimed is never recorded.
func (s *Service) NotePhoneRefusal(ctx context.Context, device, reason string) {
	if s.phones == nil {
		return
	}
	now := s.cfg.Now()
	st := s.phones
	st.mu.Lock()
	c := st.refused[reason]
	c.n++
	due := c.last.IsZero() || now.Sub(c.last) >= refusedEvery
	n := c.n
	if due {
		c = refusedCount{last: now}
	}
	st.refused[reason] = c
	st.mu.Unlock()
	if !due {
		return
	}
	s.record(ctx, core.Event{Kind: EventPhoneRefused, ItemID: device, Payload: map[string]any{"reason": reason, "count": n}})
}

// notePhonePending records that the phone device began to wait, as
// access.device_pending. Coalesced as a refusal is (NotePhoneRefusal), and
// for the same reason: anybody who reaches the listener posts pairings in a
// loop, each one accepted, and the event log keeps access events for good.
// At most one event every refusedEvery, naming the phone that caused it and
// how many pairings it stands for.
func (s *Service) notePhonePending(ctx context.Context, device string) {
	const key = "\x00pending" // no refusal's word
	now := s.cfg.Now()
	st := s.phones
	st.mu.Lock()
	c := st.refused[key]
	c.n++
	due := c.last.IsZero() || now.Sub(c.last) >= refusedEvery
	n := c.n
	if due {
		c = refusedCount{last: now}
	}
	st.refused[key] = c
	st.mu.Unlock()
	if !due {
		return
	}
	s.record(ctx, core.Event{Kind: EventPending, ItemID: device, Payload: map[string]any{"kind": KindPhone, "count": n}})
}

// phoneKeys are a pairing request's two keys, checked.
type phoneKeys struct {
	transportSPKI  []byte
	transportPoint []byte
	transport      *ecdsa.PublicKey
	approverPoint  []byte
	approverSPKI   []byte
	approver       *ecdsa.PublicKey
}

// parsePhoneKeys checks a pairing's keys: the transport key a DER
// SubjectPublicKeyInfo of a P-256 key in exactly the encoding Go writes (so
// one key has one hash), the approver key a raw uncompressed P-256 point on
// the curve, and the two different.
func parsePhoneKeys(transportSPKI, approverPoint []byte) (phoneKeys, error) {
	parsed, err := x509.ParsePKIXPublicKey(transportSPKI)
	if err != nil {
		return phoneKeys{}, ErrPhoneKey
	}
	transport, ok := parsed.(*ecdsa.PublicKey)
	if !ok || transport.Curve != elliptic.P256() {
		return phoneKeys{}, ErrPhoneKey
	}
	canonical, err := x509.MarshalPKIXPublicKey(transport)
	if err != nil || subtle.ConstantTimeCompare(canonical, transportSPKI) != 1 {
		return phoneKeys{}, ErrPhoneKey
	}
	if len(approverPoint) != 65 || approverPoint[0] != 0x04 {
		return phoneKeys{}, ErrPhoneKey
	}
	approver, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), approverPoint)
	if err != nil {
		return phoneKeys{}, ErrPhoneKey
	}
	transportPoint, err := transport.Bytes()
	if err != nil {
		return phoneKeys{}, ErrPhoneKey
	}
	approverSPKI, err := x509.MarshalPKIXPublicKey(approver)
	if err != nil {
		return phoneKeys{}, ErrPhoneKey
	}
	if subtle.ConstantTimeCompare(transportPoint, approverPoint) == 1 {
		return phoneKeys{}, ErrPhoneKey
	}
	return phoneKeys{transportSPKI: transportSPKI, transportPoint: transportPoint, transport: transport,
		approverPoint: approverPoint, approverSPKI: approverSPKI, approver: approver}, nil
}

// verifyPhoneSignature checks an ASN.1 ECDSA P-256 signature by pub over
// SHA-256 of message: the form the Touch ID approver's signature has.
func verifyPhoneSignature(pub *ecdsa.PublicKey, message, signature []byte) bool {
	digest := sha256.Sum256(message)
	return ecdsa.VerifyASN1(pub, digest[:], signature)
}

// PhonePairInput is a phone's pairing request, as the endpoint read it.
type PhonePairInput struct {
	Name string
	// TransportKey is the transport key as a DER SubjectPublicKeyInfo, and
	// ApproverKey the approver key as a raw uncompressed P-256 point.
	TransportKey []byte
	ApproverKey  []byte
	// Leaf is the server certificate the phone saw.
	Leaf string
	// SigTransport and SigApprover are the two keys' signatures over the
	// pairing message.
	SigTransport []byte
	SigApprover  []byte
	// App, Version and Security are the app's report of itself.
	App      string
	Version  string
	Security string
	// From is the address the request came from.
	From string
}

// PhonePairAnswer is what a phone is told of its pairing: the device, the
// code it shows, and until when it waits.
type PhonePairAnswer struct {
	Device       string    `json:"device"`
	Code         string    `json:"code"`
	PendingUntil time.Time `json:"pending_until"`
}

// PairPhone takes a phone's pairing request: it checks the name's form, both
// keys, the certificate the phone saw and both signatures over the message
// built again from the request (phonemsg.Pairing), and records the phone as
// waiting. Nothing is active and no key is enrolled until the terminal step
// (ApprovePhone). Whether the name is free is that step's question: this
// answer is the same for a free name and a taken one.
func (s *Service) PairPhone(ctx context.Context, in PhonePairInput) (PhonePairAnswer, error) {
	const op = "devices.PairPhone"
	if s.phones == nil {
		return PhonePairAnswer{}, fmt.Errorf("%s: %w", op, ErrPhonesOff)
	}
	if err := store.ValidDeviceName(in.Name); err != nil {
		return PhonePairAnswer{}, fmt.Errorf("%s: %w", op, err)
	}
	keys, err := parsePhoneKeys(in.TransportKey, in.ApproverKey)
	if err != nil {
		return PhonePairAnswer{}, fmt.Errorf("%s: %w", op, err)
	}
	if !s.phones.leafServed(in.Leaf) {
		return PhonePairAnswer{}, fmt.Errorf("%s: %w", op, ErrPhoneLeaf)
	}
	msg, err := phonemsg.Pairing{TransportKey: keys.transportSPKI, ApproverKey: keys.approverPoint, Leaf: in.Leaf, Name: in.Name}.Message()
	if err != nil {
		return PhonePairAnswer{}, fmt.Errorf("%s: %w: %w", op, store.ErrInvalidDevice, err)
	}
	// Both, always: each key signs that the two belong together.
	okTransport := verifyPhoneSignature(keys.transport, msg, in.SigTransport)
	okApprover := verifyPhoneSignature(keys.approver, msg, in.SigApprover)
	if !okTransport || !okApprover {
		return PhonePairAnswer{}, fmt.Errorf("%s: %w", op, ErrPhoneSignature)
	}
	p, code, err := store.BeginPhonePairing(ctx, s.cfg.DB, store.NewPhone{Name: in.Name, TransportKey: keys.transportSPKI,
		TransportPoint: keys.transportPoint, ApproverKey: keys.approverPoint, ApproverSPKI: keys.approverSPKI, From: in.From,
		AppID: in.App, AppVersion: in.Version, AppSecurity: in.Security}, s.cfg.Now())
	if err != nil {
		return PhonePairAnswer{}, fmt.Errorf("%s: %w", op, err)
	}
	// The name was chosen by a caller nobody approved yet: the event names
	// the device and its kind alone.
	s.notePhonePending(ctx, p.ID)
	return PhonePairAnswer{Device: p.ID, Code: code, PendingUntil: p.PendingUntil.UTC()}, nil
}

// SessionTicket is a begun session: the ticket the phone sends back, and the
// challenge its transport key signs with it.
type SessionTicket struct {
	Ticket    string `json:"ticket"`
	Challenge string `json:"challenge"`
}

// BeginSession hands out a ticket and its challenge for the device id. It
// answers for any id and stores nothing: whether a phone of that id exists
// is told only to a valid signature (OpenSession).
func (s *Service) BeginSession(device string) (SessionTicket, error) {
	const op = "devices.BeginSession"
	if s.phones == nil {
		return SessionTicket{}, fmt.Errorf("%s: %w", op, ErrPhonesOff)
	}
	ticket, deadline, nonce, err := newSessionTicket(s.cfg.Now())
	if err != nil {
		return SessionTicket{}, fmt.Errorf("%s: %w", op, err)
	}
	return SessionTicket{Ticket: ticket, Challenge: phonemsg.Bytes(s.phones.sessionChallenge(deadline, nonce, device))}, nil
}

// PhoneStatusError is a session asked by a phone that proved its key and is
// not paired: Status is pending, denied, expired or revoked. Only a valid
// signature is told it.
type PhoneStatusError struct{ Status string }

func (e *PhoneStatusError) Error() string { return "this phone is " + e.Status }

// SessionInput is a session open, as the endpoint read it.
type SessionInput struct {
	Device string
	Ticket string
	// Leaf is the server certificate the phone saw on this connection.
	Leaf string
	Sig  []byte
}

// OpenedSession is a session just opened: its token, given once, and when it
// ends.
type OpenedSession struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// decoyKey verifies nothing: a session open that names no phone is checked
// against it, so the answer takes the time a real phone's takes.
var decoyKey = func() *ecdsa.PublicKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic("devices: decoy key: " + err.Error())
	}
	return &k.PublicKey
}()

// OpenSession opens a session for a signature by a phone's transport key.
// In this order: the ticket (its form, its deadline); the challenge, made
// again from the ticket and the device; the certificate the phone saw, which
// must be one this server serves; the signature, over the message built again
// from the request (phonemsg.Session), against the stored key; and only then
// the phone's status. A phone that is not active is told its status
// (*PhoneStatusError) and nothing else; an id that names no phone fails as a
// bad signature does. For an active phone the ticket's nonce is claimed, once,
// and the session minted.
func (s *Service) OpenSession(ctx context.Context, in SessionInput) (OpenedSession, error) {
	const op = "devices.OpenSession"
	if s.phones == nil {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, ErrPhonesOff)
	}
	now := s.cfg.Now()
	deadline, nonce, err := parseSessionTicket(in.Ticket, now)
	if err != nil {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, err)
	}
	challenge := s.phones.sessionChallenge(deadline, nonce, in.Device)
	if !s.phones.leafServed(in.Leaf) {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, ErrPhoneLeaf)
	}
	msg, err := phonemsg.Session{Challenge: challenge, Device: in.Device, Leaf: in.Leaf, Ticket: in.Ticket}.Message()
	if err != nil {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, ErrPhoneSignature)
	}
	reads, cancel := s.bounded(ctx)
	defer cancel()
	d, err := store.DeviceByID(reads, s.cfg.DB, in.Device)
	key := decoyKey
	known := false
	switch {
	case errors.Is(err, store.ErrDeviceNotFound):
	case err != nil:
		return OpenedSession{}, fmt.Errorf("%s: %w", op, err)
	case d.Kind == KindPhone:
		if parsed, perr := x509.ParsePKIXPublicKey(d.PublicKey); perr == nil {
			if pub, ok := parsed.(*ecdsa.PublicKey); ok && pub.Curve == elliptic.P256() {
				key, known = pub, true
			}
		}
	}
	if !verifyPhoneSignature(key, msg, in.Sig) || !known {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, ErrPhoneSignature)
	}
	if status := d.StatusAt(now); status != store.DeviceActive {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, &PhoneStatusError{Status: status})
	}
	// Paired means the terminal step made it active and its approver key is
	// enrolled, both at once (store.ActivatePhone). A row that says active
	// without either was not written by this release: an earlier one, run on
	// this database after a downgrade, approves any waiting row with a
	// passkey and removes approver keys without their phones. Such a phone is
	// told it is revoked, and pairs again.
	if d.ApprovedBy != store.DeviceApprovedTerminal {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, &PhoneStatusError{Status: store.DeviceRevoked})
	}
	if _, err := store.PhoneApprover(reads, s.cfg.DB, d.ID); errors.Is(err, store.ErrApproverNotFound) {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, &PhoneStatusError{Status: store.DeviceRevoked})
	} else if err != nil {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := s.phones.claim(nonce, deadline, now); err != nil {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, err)
	}
	token, expires, err := s.phones.open(d.ID, PublicKeyHash(d.PublicKey), now)
	if err != nil {
		return OpenedSession{}, fmt.Errorf("%s: %w", op, err)
	}
	return OpenedSession{Token: token, ExpiresAt: expires.UTC()}, nil
}

// ListPhones returns every phone (store.ListPhones): the waiting ones, the
// paired ones and the ended ones. List returns the computers.
func (s *Service) ListPhones(ctx context.Context) ([]store.Phone, error) {
	out, err := store.ListPhones(ctx, s.cfg.DB)
	if err != nil {
		return nil, fmt.Errorf("devices.ListPhones: %w", err)
	}
	return out, nil
}

// ApprovePhone is the terminal step's write: it makes the waiting phone code
// names active and enrolls its approver key (store.ActivatePhone), and
// records the pairing: access.device_paired with proof terminal and the
// credential. shown is the phone the owner was shown and said yes to
// (store.PhoneByCode).
//
// It is a function of the terminal command, on the database it opened as the
// daemon's account, and no method of the Service the daemon serves with: no
// route approves a phone.
func ApprovePhone(ctx context.Context, db *sql.DB, rec *events.Recorder, code string, shown store.Phone,
	now time.Time) (store.Phone, store.ApproverCredential, error) {
	p, cred, err := store.ActivatePhone(ctx, db, code, shown, now)
	if err != nil {
		return store.Phone{}, store.ApproverCredential{}, fmt.Errorf("devices.ApprovePhone: %w", err)
	}
	if rec != nil {
		// The pairing is committed: a failed record does not undo it.
		if _, err := rec.Record(context.WithoutCancel(ctx), core.Event{Kind: EventPaired, ItemID: p.ID, Payload: map[string]any{
			"kind": p.Kind, "name": p.Name, "proof": ProofTerminal, "credential": cred.ID}}); err != nil {
			slog.Warn("devices: record event", "kind", EventPaired, "error", err)
		}
	}
	return p, cred, nil
}
