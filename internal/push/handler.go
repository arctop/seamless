package push

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/push/pushcfg"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
)

// Path is where the Handler is served, behind the edge that names the phone.
const Path = devices.OwnerAPIPrefix + "/push"

// maxBody bounds a registration's body: an endpoint (maxEndpoint) and two keys.
const maxBody = 4096

// HandlerConfig wires a Handler.
type HandlerConfig struct {
	DB *sql.DB
	// Keys and Hosts are the Sender's.
	Keys  *Keys
	Hosts pushcfg.Hosts
	// Changed is Worker.Changed.
	Changed func()
	// Events records access.phone_push; nil records none.
	Events *events.Recorder
	Logger *slog.Logger
}

// NewHandler returns what a paired phone asks at Path, for itself alone: the
// phone is the one whose session the edge matched (devices.PhoneOf), and a
// request without one is refused.
//
//   - GET answers its registration, or null: the kind and the endpoint's host;
//     what became of the newest push; the public key an endpoint has to be made
//     for (Keys.Public, a web push client's applicationServerKey) and the kinds
//     taken: KindFCM only while the owner lists Google's host, so an app that
//     asks first tells Google nothing for a server that would not take it. The
//     first GET makes this install's key pair. A phone whose
//     endpoint was made for another key makes a new one and registers it: no
//     push can reach it at the old one.
//   - POST registers {"auth","endpoint","kind","p256dh"} in place of the
//     registration the phone had, and answers its kind and host.
//   - DELETE forgets the registration. It answers nothing (204), also when
//     there was none.
//
// Whoever holds an endpoint may be able to wake the phone, so it is in no
// answer, no log line and no event: they name its host.
func NewHandler(cfg HandlerConfig) http.Handler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &handler{cfg}
}

type handler struct{ cfg HandlerConfig }

// What the Handler answers with. None holds a Registration or a Subscription.
type (
	registeredView struct {
		Kind string `json:"kind"`
		Host string `json:"host"`
	}
	lastView struct {
		At      time.Time `json:"at"`
		Outcome Outcome   `json:"outcome"`
		Status  int       `json:"status,omitempty"`
		Why     string    `json:"why,omitempty"`
	}
	stateView struct {
		Registration *registeredView `json:"registration"`
		Last         *lastView       `json:"last"`
		PublicKey    string          `json:"public_key"`
		Kinds        []string        `json:"kinds"`
	}
	// refusalView has the members the pairing routes' refusals have.
	refusalView struct {
		Error  string `json:"error"`
		Reason string `json:"reason"`
	}
)

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	phone, ok := devices.PhoneOf(r.Context())
	if !ok {
		refuse(w, http.StatusUnauthorized, "session", "this address needs a phone's session")
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.show(w, r, phone.DeviceID)
	case http.MethodPost:
		h.register(w, r, phone.DeviceID)
	case http.MethodDelete:
		if err := store.ForgetPhonePush(r.Context(), h.cfg.DB, phone.DeviceID); err != nil {
			h.failed(w, r, err)
			return
		}
		h.cfg.Changed()
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "DELETE, GET, POST")
		refuse(w, http.StatusMethodNotAllowed, "input", "this address takes DELETE, GET and POST")
	}
}

func (h *handler) show(w http.ResponseWriter, r *http.Request, device string) {
	row, registered, err := store.PhonePushOf(r.Context(), h.cfg.DB, device)
	if err != nil {
		h.failed(w, r, err)
		return
	}
	view := stateView{Kinds: h.kinds()}
	if view.PublicKey, err = h.cfg.Keys.Public(); err != nil {
		h.failed(w, r, err)
		return
	}
	if registered {
		state := stateOf(row)
		view.Registration = &registeredView{Kind: state.Kind, Host: state.Host}
		if last := state.Last; !last.At.IsZero() {
			view.Last = &lastView{At: last.At, Outcome: last.Outcome, Status: last.Status, Why: last.Why}
		}
	}
	reply(w, http.StatusOK, view)
}

// kinds are the kinds of registration this server takes. Which hosts
// KindUnifiedPush may name is the owner's list, asked at each registration.
func (h *handler) kinds() []string {
	if h.cfg.Hosts.Has(googlePush, httpsPort) {
		return []string{KindFCM, KindUnifiedPush}
	}
	return []string{KindUnifiedPush}
}

func (h *handler) register(w http.ResponseWriter, r *http.Request, device string) {
	reg, wrong := readRegistration(w, r)
	if wrong != "" {
		refuse(w, http.StatusBadRequest, "input", wrong)
		return
	}
	if err := reg.Check(h.cfg.Hosts); err != nil {
		refuse(w, http.StatusBadRequest, refusedFor(err), err.Error())
		return
	}
	changed, err := store.RegisterPhonePush(r.Context(), h.cfg.DB, store.PhonePush{DeviceID: device, Kind: reg.Kind, Endpoint: reg.Endpoint,
		P256dh: reg.P256dh, Auth: reg.Auth}, time.Now())
	if errors.Is(err, store.ErrDeviceNotFound) {
		// Revoked since the edge matched its session.
		refuse(w, http.StatusUnauthorized, "session", "this phone is no longer paired")
		return
	}
	if err != nil {
		h.failed(w, r, err)
		return
	}
	if changed {
		h.cfg.Logger.Info("push: a phone registered", "phone", device, "kind", reg.Kind, "host", reg.Host())
		h.record(r.Context(), device, reg)
		h.cfg.Changed()
	}
	reply(w, http.StatusOK, registeredView{Kind: reg.Kind, Host: reg.Host()})
}

// record puts the new address into the event log: from here on this server
// sends to a place it did not before.
func (h *handler) record(ctx context.Context, device string, reg Registration) {
	if h.cfg.Events == nil {
		return
	}
	if _, err := h.cfg.Events.Record(context.WithoutCancel(ctx), core.Event{Kind: core.EventPhonePush, ItemID: device,
		Payload: map[string]any{"kind": reg.Kind, "host": reg.Host()}}); err != nil {
		h.cfg.Logger.Warn("push: record event", "kind", core.EventPhonePush, "error", err)
	}
}

// readRegistration reads a registration as strictly as the pairing routes read
// theirs: application/json, so a page in a browser cannot post one across
// origins; at most maxBody bytes; one JSON object with no member twice, and
// exactly these four, each a string. wrong is what is not so, in words that
// quote nothing of what was sent.
func readRegistration(w http.ResponseWriter, r *http.Request) (reg Registration, wrong string) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return reg, "the request's Content-Type must be application/json"
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		return reg, "the request must be one JSON object of at most 4096 bytes"
	}
	const shape = "the request must be one JSON object of exactly auth, endpoint, kind and p256dh, each a string"
	parsed, err := jcs.Parse(raw)
	if err != nil {
		return reg, shape
	}
	members := map[string]*string{"auth": &reg.Auth, "endpoint": &reg.Endpoint, "kind": &reg.Kind, "p256dh": &reg.P256dh}
	object, ok := parsed.(map[string]any)
	if !ok || len(object) != len(members) {
		return reg, shape
	}
	for name, into := range members {
		if *into, ok = object[name].(string); !ok {
			return reg, shape
		}
	}
	return reg, ""
}

// refusedFor is the word a phone goes by for what Registration.Check refused.
func refusedFor(err error) string {
	switch {
	case errors.Is(err, ErrKind):
		return "kind"
	case errors.Is(err, ErrHost):
		return "host"
	case errors.Is(err, ErrPhoneKey):
		return "key"
	}
	return "endpoint"
}

func (h *handler) failed(w http.ResponseWriter, r *http.Request, err error) {
	h.cfg.Logger.Error("push: a phone's request failed", "method", r.Method, "error", err)
	refuse(w, http.StatusInternalServerError, "server", "the server could not take this request; try again")
}

func refuse(w http.ResponseWriter, status int, reason, message string) {
	reply(w, status, refusalView{Error: message, Reason: reason})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) //nolint:errcheck // the phone hung up; there is nobody left to tell
}
