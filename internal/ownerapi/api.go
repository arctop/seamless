// Package ownerapi is the owner API, version 1: what a paired phone reads and
// decides, under devices.OwnerAPIPrefix (/api/owner/v1). It exists only while
// the phones feature is on (plan:phone-app, step A8; design sections 4 to 7,
// 9 and 13).
//
// It is a public, versioned contract. A phone app comes from a store and
// cannot follow the server release by release, so within v1 a member is only
// ever added: never renamed, retyped or removed. The reference page
// (docs-src/reference/owner-api.md) is generated from this package: the routes
// from the table the handler serves (routes), each member from the wire
// types' own tags (wire.go), each example from the golden file a test holds
// the handler to (golden/).
//
// # The door
//
// A phone's session is the only credential: devices.PhoneOf, which the edge
// sets under the prefix for a live session token of a phone that is active
// now, and for nothing else. Every route but hello refuses a request without
// it (401, session), so the console's cookie, the bearer key, a socket caller
// and a relay get no answer here. hello says the API versions and nothing
// else. pair, session/begin, session, device and device/revoke are served by
// internal/devices at the edge and never reach this package; the reference
// documents them beside its own.
//
// Nothing here crosses plain http: a request with no TLS state is refused
// before it is routed, as the edge refuses it, so a caller on the peer_auth
// socket gets no answer either.
//
// # What it may do
//
// It reads through the phone's reach (Backend.WithPhone): the handle on which
// every locked project the phone has not opened is absent. The lists, the
// counts and the order are the console's own models, from the same calls.
// It holds no store write: every write a phone causes (a decision, an unlock)
// is the console's and the approval service's, behind the Backend, and a test
// holds this package to importing neither the store nor database/sql.
//
// # What a client cannot do to it
//
// Every body is one JSON object, read strictly (jcs.Parse: no duplicate
// member, no invalid UTF-8) and capped; every query parameter is known or
// refused; every list is paged; every request but the stream has a deadline
// and a write deadline; each phone has a bound on its requests in flight and
// on its streams, and each session on the decisions it begins (the console's,
// approval.PhoneBeginsMax).
package ownerapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/notify"
)

// Version is the version this package serves.
const Version = 1

// Prefix is where it is mounted: devices.OwnerAPIPrefix.
const Prefix = devices.OwnerAPIPrefix

// What a backend's read answers when the request asked for something that is
// not there, or asked wrongly. The handler turns each into its fixed word.
var (
	// ErrNotFound is a plan, a task or a day this phone cannot read: one that
	// does not exist and one a lock hides are not told apart.
	ErrNotFound = errors.New("nothing by that name is readable from this phone")
	// ErrQuery is a parameter the read does not take as given.
	ErrQuery = errors.New("the request's parameters are not ones this address takes")
	// ErrOff is a read of an optional feature that is off on this server.
	ErrOff = errors.New("that is off on this server")
)

// Backend is what the owner API needs from the console. *console.Service is
// one (internal/console/phone_decide.go, phone_reach.go, phone_read*.go).
// Every method but WithPhone takes the context WithPhone returned: its reads
// go through the phone's handle.
type Backend interface {
	// WithPhone returns ctx reading what p reads now, and that reach. With an
	// error nothing locked is open, and the request is refused.
	WithPhone(ctx context.Context, p devices.Phone) (context.Context, approval.PhoneReach, error)

	// PhoneItems lists what waits on the owner as the phone reads it, in the
	// console's order; PhoneItem is one item with its detail
	// (approval.ErrPhoneGone when it no longer waits or cannot be seen);
	// PhoneFacts the canonical facts of an access request.
	PhoneItems(ctx context.Context) ([]needs.Item, error)
	PhoneItem(ctx context.Context, id string) (needs.Item, error)
	PhoneFacts(ctx context.Context, requestID string) ([]byte, error)
	// PhoneItemExtra reads what the API serves of one item beside the model's
	// own detail: the whole texts a phone can hold to a digest, one page of a
	// review's entries (after an entry's id, at most limit), and what the
	// owner chooses from.
	PhoneItemExtra(ctx context.Context, it needs.Item, after string, limit int) (ItemExtra, error)

	// The decision: begun, then signed.
	PhoneDecideBegin(ctx context.Context, p devices.Phone, ask approval.PhoneAsk) (approval.PhoneTicket, error)
	PhoneDecide(ctx context.Context, p devices.Phone, answer approval.PhoneAnswer) (approval.PhoneDone, error)

	// The unlock of a locked project, for this phone alone.
	PhoneUnlockBegin(ctx context.Context, p devices.Phone, project string) (approval.PhoneUnlockTicket, error)
	PhoneUnlockFinish(ctx context.Context, p devices.Phone, project, unlock string, signature []byte) (approval.PhoneUnlocked, error)
	PhoneUnlockEnd(ctx context.Context, p devices.Phone, project string) error
	PhoneUnlocks(ctx context.Context, p devices.Phone) ([]approval.PhoneUnlocked, error)

	// The Work board and the Diary, from the models the console draws.
	// project is "" for every project, "global" for the global scope, else a
	// slug. Each answers the whole list: the handler pages it.
	PhonePlans(ctx context.Context, project, lens, window string) (Plans, error)
	PhonePlan(ctx context.Context, project, plan string) (Plan, error)
	PhoneTasks(ctx context.Context, project string) (Tasks, error)
	PhoneTask(ctx context.Context, id string) (Task, error)
	PhoneDiary(ctx context.Context, day string) (diary.Entry, error)
	// PhoneDiaryFirst is the first day the phone's Diary has anything of,
	// YYYY-MM-DD, "" when it has nothing at all.
	PhoneDiaryFirst(ctx context.Context) (string, error)
}

// ItemExtra is what a backend reads of one item beside the model's detail.
// The handler decides how each part is marked (detail.go).
type ItemExtra struct {
	// Body is a proposed task's whole stored body.
	Body *string
	// Content is a held write's content as the console shows it, with what
	// looks like a secret blanked; Blanked says something was.
	Content *string
	Blanked bool
	// File is the file of a captured plan's note, byte for byte, nil when it
	// could not be read.
	File []byte
	// Entries is one page of a review's entries, sealed, and More whether
	// others follow.
	Entries []Entry
	More    bool
	// Reports, Choices and Page are served as they are. ReportsMore is how
	// many older reports, of the ones this phone may read, the backend left
	// out of Reports.
	Reports     []Report
	ReportsMore int
	Choices     *Choices
	Page        string
	// Advisory is Item.Advisory.
	Advisory bool
}

// Limits bounds what one phone may hold of the server. The zero value is the
// defaults.
type Limits struct {
	// Timeout is every request's deadline but the stream's.
	Timeout time.Duration
	// InFlight is how many requests of one phone run at once.
	InFlight int
	// StreamsPerPhone is how many streams one phone holds: a new one ends its
	// oldest. Streams is how many all phones hold.
	StreamsPerPhone, Streams int
	// Beat is the stream's heartbeat, and WriteTimeout how long one write of
	// an answer may take.
	Beat, WriteTimeout time.Duration
}

func (l Limits) withDefaults() Limits {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	dur := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	dur(&l.Timeout, 30*time.Second)
	def(&l.InFlight, 8)
	def(&l.StreamsPerPhone, 2)
	def(&l.Streams, 32)
	dur(&l.Beat, 25*time.Second)
	dur(&l.WriteTimeout, 10*time.Second)
	return l
}

// Config wires a Handler.
type Config struct {
	Backend Backend
	// Watch is the daemon's one watch of the wake signals: the stream and the
	// list's wake rows follow it, and nothing here makes a second. nil serves
	// no stream and no wake rows.
	Watch *notify.Watch
	// Wakes stands in for Watch where a test follows rows of its own. Leave
	// it nil: New follows Watch.
	Wakes Wakes
	// Push serves the push address (GET, POST and DELETE push): the handler
	// of the package that keeps a phone's push registration, which reads the
	// phone from devices.PhoneOf itself. It is served behind this package's
	// door like every other address. nil is a server without push: the
	// address then answers as an unknown path does.
	Push http.Handler
	// Paired reports whether a phone is still paired (devices.Service's
	// PhonePaired): the stream asks it before every batch and at every
	// heartbeat, and ends when it says no. nil asks nothing.
	Paired func(ctx context.Context, p devices.Phone) bool
	// Now is the clock, time.Now when nil.
	Now    func() time.Time
	Logger *slog.Logger
	Limits Limits
}

// Follower is one consumer of the wake signals: a *notify.Follower, whose
// package comment is the contract.
type Follower interface {
	More() <-chan struct{}
	Now(ctx context.Context) (notify.Moment, error)
	After(ctx context.Context, cursor string, limit int) ([]notify.Signal, error)
	Close()
}

// Wakes is where the API follows the wake signals from. see is the
// follower's rule, asked for every signal as it is read.
type Wakes interface {
	Follow(see func(project string) bool) Follower
}

type watchWakes struct{ w *notify.Watch }

func (a watchWakes) Follow(see func(project string) bool) Follower { return a.w.Follow(see) }

// WatchOf is the daemon's watch as the API follows it, nil for none.
func WatchOf(w *notify.Watch) Wakes {
	if w == nil {
		return nil
	}
	return watchWakes{w}
}

// Handler serves the owner API. Mount it at Prefix + "/", behind the edge.
type Handler struct {
	cfg    Config
	lim    Limits
	routes []route

	// phoneOf reads the phone the edge put on a request: devices.PhoneOf,
	// but in a test of the door's own checks.
	phoneOf func(context.Context) (devices.Phone, bool)

	mu sync.Mutex
	// inFlight counts each phone's requests that are running.
	inFlight map[string]int
	// streams are the open streams, oldest first.
	streams []*stream
}

// New returns the handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Backend == nil {
		return nil, errors.New("ownerapi: a backend is required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Wakes == nil {
		cfg.Wakes = WatchOf(cfg.Watch)
	}
	h := &Handler{cfg: cfg, lim: cfg.Limits.withDefaults(), inFlight: map[string]int{}, phoneOf: devices.PhoneOf}
	h.routes = h.table()
	return h, nil
}

// request is one request past the door.
type request struct {
	w     http.ResponseWriter
	r     *http.Request
	ctx   context.Context
	phone devices.Phone
	// args are the route's path parameters, by name.
	args map[string]string
}

// route is one address of the API: what the handler serves and what the
// reference page says of it, in one place.
type route struct {
	Endpoint
	// open says the route takes no credential (hello).
	open bool
	// stream says the route is long-lived: no deadline, its own cap.
	stream bool
	// push says the route is Config.Push's: without one it is no address.
	push  bool
	serve func(h *Handler, q *request)
}

// match reports whether the path's segments (below the prefix, still escaped)
// are the route's, and its path parameters, unescaped. A fixed segment is
// matched as written: an escaped spelling of one names no route.
func (rt route) match(segs []string) (map[string]string, bool) {
	want := strings.Split(rt.Path, "/")
	if len(want) != len(segs) {
		return nil, false
	}
	var args map[string]string
	for i, seg := range want {
		if !strings.HasPrefix(seg, "{") {
			if seg != segs[i] {
				return nil, false
			}
			continue
		}
		value, err := url.PathUnescape(segs[i])
		if err != nil || value == "" || !utf8.ValidString(value) {
			return nil, false
		}
		if args == nil {
			args = map[string]string{}
		}
		args[seg[1:len(seg)-1]] = value
	}
	return args, true
}

// ServeHTTP is the door, then the route.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// On every answer, the refusals included: nothing keeps one, nothing
	// guesses its type.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.TLS == nil {
		refuse(w, wordTLS, "the owner API is served over TLS only")
		return
	}
	path, ok := strings.CutPrefix(r.URL.EscapedPath(), Prefix+"/")
	if !ok {
		refuse(w, wordPath, "")
		return
	}
	segs := strings.Split(path, "/")
	var found *route
	var args map[string]string
	var allow []string
	for i := range h.routes {
		if h.routes[i].serve == nil || (h.routes[i].push && h.cfg.Push == nil) {
			// An address the edge serves never reaches this handler, and
			// the push address is none on a server without push.
			continue
		}
		a, ok := h.routes[i].match(segs)
		if !ok {
			continue
		}
		allow = append(allow, h.routes[i].Method)
		if h.routes[i].Method == r.Method {
			found, args = &h.routes[i], a
		}
	}
	switch {
	case len(allow) == 0:
		refuse(w, wordPath, "")
		return
	case found == nil:
		w.Header().Set("Allow", strings.Join(allow, ", "))
		refuse(w, wordMethod, "this address takes "+strings.Join(allow, " or "))
		return
	}
	q := &request{w: w, r: r, ctx: r.Context(), args: args}
	if found.open {
		found.serve(h, q)
		return
	}
	phone, isPhone := h.phoneOf(r.Context())
	_, device := devices.CredentialOf(r.Context())
	if !isPhone || device || access.PeerAuthenticated(r.Context()) || access.AccountOf(r.Context()) != "" {
		// No session, or a request that is more than a phone's own: the
		// console's cookie, the bearer key, a paired computer, a socket
		// caller, a restricted account and no credential at all are one
		// answer.
		refuse(w, wordSession, "this address needs a phone's session")
		return
	}
	q.phone = phone
	if found.stream {
		found.serve(h, q)
		return
	}
	if !h.enter(phone.DeviceID) {
		w.Header().Set("Retry-After", "1")
		refuse(w, wordLimit, "too many requests of this phone are running: wait for one to end")
		return
	}
	defer h.leave(phone.DeviceID)
	ctx, cancel := context.WithTimeout(r.Context(), h.lim.Timeout)
	defer cancel()
	q.ctx = ctx
	// A client that does not read its answer holds the write no longer than
	// this. A connection that cannot take a deadline answers as it can. The
	// connection's deadlines are the wall clock's, whatever clock judges a
	// session.
	rc := http.NewResponseController(w)
	h.bounded("write", rc.SetWriteDeadline(time.Now().Add(h.lim.Timeout+h.lim.WriteTimeout)))
	// And one that sends its body a byte at a time holds the read no longer
	// than the request's own deadline, whatever the listener allows.
	h.bounded("read", rc.SetReadDeadline(time.Now().Add(h.lim.Timeout)))
	found.serve(h, q)
}

// bounded notes a deadline a connection would not take. One that takes none
// at all (a recorder in a test) is no news; the request's own deadline still
// ends what the handler does.
func (h *Handler) bounded(which string, err error) {
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		h.cfg.Logger.Debug("ownerapi: a connection took no deadline", "which", which, "error", err)
	}
}

// enter counts one more running request of the phone, false past its bound.
func (h *Handler) enter(device string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inFlight[device] >= h.lim.InFlight {
		return false
	}
	h.inFlight[device]++
	return true
}

func (h *Handler) leave(device string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inFlight[device]--; h.inFlight[device] <= 0 {
		delete(h.inFlight, device)
	}
}

// reach puts the phone's reach on the request: every read after it goes
// through the phone's handle. It answers the refusal itself, and fails
// closed: a reach that could not be read refuses the request.
func (h *Handler) reach(q *request) (approval.PhoneReach, bool) {
	ctx, rc, err := h.cfg.Backend.WithPhone(q.ctx, q.phone)
	if err != nil {
		h.failed(q, "reach", err)
		return approval.PhoneReach{}, false
	}
	q.ctx = ctx
	return rc, true
}

// answer writes v as the whole answer.
func answer(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"the server could not write this answer","reason":"server"}` + "\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)+1))
	w.WriteHeader(status)
	// The answer is committed: a write error is the client gone.
	_, _ = w.Write(append(body, '\n'))
}

// Register mounts the handler on mux: the prefix itself too, so that the mux
// answers it with no redirect of its own.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.Handle(Prefix, h)
	mux.Handle(Prefix+"/", h)
}

// list is s, never nil: a list is always present on the wire.
func list[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
