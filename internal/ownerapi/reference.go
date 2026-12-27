package ownerapi

// The reference: the API as data, and that data as the reference page.
//
// One table (table) holds every address the handler serves, with what the
// page says of it; the handler routes by it and the page lists it, so an
// address cannot be served and not documented, or the reverse. The members of
// an answer are read from the wire types' own tags, and each example is the
// golden file a test holds the handler to (golden/, embedded here). cmd/docsgen
// renders Markdown into docs-src/reference/owner-api.md's page.

import (
	"embed"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/arctop/seamless/internal/devices"
)

//go:embed golden
var golden embed.FS

// Param is one query parameter or body member of a request.
type Param struct {
	Name, Type, Doc string
	Required        bool
}

// Endpoint is one address of the API, as the reference states it.
type Endpoint struct {
	Method string
	// Path is the address below the prefix: "needs", "unlock/{project}/begin".
	Path string
	// Says is what the address does.
	Says string
	// Open says the address takes no credential; every other takes a phone's
	// session.
	Open bool
	// Elsewhere says the address is served by internal/devices at the edge,
	// and only documented here.
	Elsewhere bool
	// Push says the address is answered by the handler of the package that
	// keeps a phone's push registration (Config.Push), behind this package's
	// door, and exists only on a server that has one.
	Push  bool
	Query []Param
	Body  []Param
	// BodyNote says what the body is when it is no object of members.
	BodyNote string
	// Answer is the zero value of the answer's wire type, nil when the page
	// states the answer by hand (Members).
	Answer  any
	Members []Param
	// Words are the refusals the address adds to the ones every address can
	// answer, by their fixed word.
	Words []string
	// Example is the request the golden file golden/<Name>.json answers:
	// its query string, and its body for a POST.
	Example     string
	ExampleBody string
}

// Name is the endpoint's short name: its golden file's, and its anchor's.
func (e Endpoint) Name() string {
	name := strings.NewReplacer("/", "-", "{", "", "}", "").Replace(e.Path)
	switch {
	case e.Method == http.MethodPost && (e.Path == "session" || e.Path == "unlock/{project}"):
		return name + "-open"
	case e.Push && e.Method == http.MethodPost:
		return name + "-register"
	case e.Push && e.Method == http.MethodDelete:
		return name + "-forget"
	}
	return name
}

// Address is the endpoint's whole path.
func (e Endpoint) Address() string { return Prefix + "/" + e.Path }

func pageParams(def, most int) []Param {
	return []Param{
		{Name: "limit", Type: "number", Doc: fmt.Sprintf("How many rows the page holds at most: 1 to %d, %d when absent.", most, def)},
		{Name: "after", Type: "cursor", Doc: "The `next` of the page before. Absent for the first page."},
	}
}

var projectParam = Param{Name: "project", Type: "string",
	Doc: "A project's name, or `global` for the global scope. Absent: every project this phone reads."}

// table is every address of the API: the ones this package serves, each with
// its handler, and the five the edge serves.
func (h *Handler) table() []route {
	return []route{
		{Endpoint: Endpoint{Method: "GET", Path: "hello", Open: true, Answer: Hello{},
			Says: "Says which versions of the owner API this server serves, and nothing else: not its build, not its name. " +
				"It is the one address that outlives its version: a server that stopped serving v1 still answers it."},
			open: true, serve: (*Handler).serveHello},

		{Endpoint: Endpoint{Method: "POST", Path: "pair", Open: true, Elsewhere: true,
			Says: "Begins this phone's pairing. Nothing is active until the owner runs `seamlessd devices phone` in a terminal on " +
				"the server, having compared the name and both fingerprints. Both signatures are over the pairing message " +
				"(`seamless phone pairing v1`). At most 4096 bytes.",
			Body: []Param{
				{"v", "number", "The number 1.", true},
				{"name", "string", "The phone's name: lower case, as a device name.", true},
				{"transport_key", "bytes", "The transport key: a P-256 key as a DER SubjectPublicKeyInfo.", true},
				{"approver_key", "bytes", "The approver key: a P-256 key as a raw uncompressed point of 65 bytes.", true},
				{"leaf", "string", "The server certificate the phone saw: 64 lowercase hex digits of the SHA-256 of its DER form.", true},
				{"sig_transport", "bytes", "The transport key's signature over the pairing message.", true},
				{"sig_approver", "bytes", "The approver key's signature over the pairing message.", true},
				{"app", "string", "The app's application id, as it reports it.", true},
				{"version", "string", "The app's version, as it reports it.", true},
				{"security", "string", "Where the keys live, as the app reports it: `strongbox` or `tee`.", true},
			},
			Members: []Param{
				{"device", "string", "The device id of the waiting phone.", true},
				{"code", "string", "The code the phone shows: it names the waiting row for the terminal step, and is no secret.", true},
				{"pending_until", "time", "Until when the pairing waits (10 minutes).", true},
			},
			Words: []string{"input", "limit", "leaf", "signature", "key"}}},
		{Endpoint: Endpoint{Method: "POST", Path: "session/begin", Open: true, Elsewhere: true,
			Says: "Hands out a ticket and its challenge for a device id. It answers for any id and stores nothing.",
			Body: []Param{{"device", "string", "The phone's device id.", true}},
			Members: []Param{
				{"ticket", "string", "The ticket: good for 60 seconds, once.", true},
				{"challenge", "bytes", "The challenge the transport key signs with it.", true},
			},
			Words: []string{"input", "limit"}}},
		{Endpoint: Endpoint{Method: "POST", Path: "session", Open: true, Elsewhere: true,
			Says: "Opens a session for a signature by the transport key over the session message (`seamless phone session v1`). " +
				"A phone that proved its key and is not paired is told its status as the word: `pending`, `denied`, `expired` or `revoked` (403).",
			Body: []Param{
				{"device", "string", "The phone's device id.", true},
				{"ticket", "string", "The ticket of session/begin.", true},
				{"leaf", "string", "The server certificate the phone saw on this connection.", true},
				{"sig", "bytes", "The transport key's signature over the session message.", true},
			},
			Members: []Param{
				{"token", "string", "The session token, given once: `seamless_ps_` and 32 random bytes. Send it as `Authorization: Bearer`, on a connection with the certificate the phone signed, and never anywhere else.", true},
				{"expires_at", "time", "When the session ends (15 minutes). It is never renewed: open another.", true},
			},
			Words: []string{"input", "limit", "ticket", "leaf", "signature"}}},
		{Endpoint: Endpoint{Method: "GET", Path: "device", Elsewhere: true,
			Says: "What the server holds of the phone that asks.",
			Members: []Param{
				{"device", "string", "The device id.", true},
				{"name", "string", "The phone's name.", true},
				{"fingerprint", "string", "The transport key's fingerprint, as the server computed it.", true},
				{"approver_fingerprint", "string", "The approver key's fingerprint.", true},
				{"credential", "string", "The id of the phone's approver credential: a member of every message it signs.", true},
				{"paired_at", "time", "When the terminal step paired it.", false},
				{"app", "string", "The application id the app reported.", true},
				{"version", "string", "The version the app reported.", true},
				{"security", "string", "Where the keys live, as the app reported.", true},
				{"session_expires_at", "time", "When this session ends.", true},
			}}},
		{Endpoint: Endpoint{Method: "POST", Path: "device/revoke", Elsewhere: true,
			Says:     "Unpairs the phone that asks: its sessions, its approver key, its unlocks and what its key approved end. It names no device.",
			BodyNote: "No body, or `{}`.",
			Members: []Param{
				{"device", "string", "The device id.", true},
				{"status", "string", "`revoked`.", true},
			}}},

		{Endpoint: Endpoint{Method: "GET", Path: "needs", Answer: Needs{}, Query: pageParams(needsPage, needsPageMax),
			Says: "Everything that waits on the owner, as this phone may read it, in the console's order. Each item is its sealed " +
				"bytes: the phone hashes them, parses them strictly, and draws what the owner signs from that parse alone.",
			Words: []string{"cursor"}, Example: "?limit=2"},
			serve: (*Handler).serveNeeds},
		{Endpoint: Endpoint{Method: "GET", Path: "item", Answer: Item{},
			Query: append([]Param{{"id", "string", "The item's id.", true}}, pageParams(entriesPage, entriesPageMax)...),
			Says: "One item: the list's item with the list's hash, and what is read for it alone. `limit` and `after` page the " +
				"entries of the proposals review.",
			Words: []string{"gone", "cursor"}, Example: "?id=step-approval%3A01JPH0NE0000000000000000T1"},
			serve: (*Handler).serveItem},
		{Endpoint: Endpoint{Method: "POST", Path: "decide/begin", Answer: Ticket{},
			Says: "Begins a decision. The server reads each item now, compares its hash, checks that a phone makes this decision " +
				"and that `params` has exactly the members its row names, and answers what the phone signs with: " +
				"`seamless phone decision v1`, one zero byte, and the canonical JSON of `{bind, challenge, credential, decision, " +
				"device, items, params, ticket}`. Nothing is stored. Call it when the owner presses the decision, then ask for the fingerprint. " +
				"At most 65536 bytes.",
			Body:  askParams(),
			Words: []string{"gone", "changed", "row", "params", "kept_out", "paused", "limit"}, ExampleBody: exampleAsk},
			serve: (*Handler).serveDecideBegin},
		{Endpoint: Endpoint{Method: "POST", Path: "decide", Answer: Done{},
			Says: "Makes a signed decision: the same items, decision and params again, the ticket, and the approver key's signature " +
				"over the message. The server checks the ticket and that every item is still what the phone hashed (409, nothing " +
				"written), rebuilds the message from its own state, verifies the signature with this phone's own credential, and " +
				"only then applies the decision and records it.",
			Body: append(askParams(),
				Param{"ticket", "string", "The ticket of decide/begin.", true},
				Param{"signature", "bytes", "The approver key's signature: ASN.1 ECDSA P-256 over SHA-256 of the message.", true}),
			Words: []string{"gone", "changed", "row", "params", "ticket", "signature", "kept_out", "paused"}, ExampleBody: exampleAnswer},
			serve: (*Handler).serveDecide},

		{Endpoint: Endpoint{Method: "POST", Path: "unlock/{project}/begin", Answer: UnlockTicket{},
			Says: "Begins this phone's unlock of a locked project. The phone signs `seamless phone unlock v1`, one zero byte, and " +
				"the canonical JSON of `{challenge, credential, device, project, unlock}`.",
			BodyNote: "No body, or `{}`.", Words: []string{"not_locked", "kept_out", "paused"}, Example: "example-finance"},
			serve: (*Handler).serveUnlockBegin},
		{Endpoint: Endpoint{Method: "POST", Path: "unlock/{project}", Answer: Unlock{},
			Says: "Opens the locked project for this phone alone, for the approver key's signature over the unlock message. " +
				"It is never a lease: no agent reads through it.",
			Body: []Param{
				{"unlock", "string", "The unlock's id, of begin.", true},
				{"signature", "bytes", "The approver key's signature over the unlock message.", true},
			},
			Words:   []string{"not_locked", "kept_out", "paused", "ticket", "signature"},
			Example: "example-finance", ExampleBody: exampleUnlock},
			serve: (*Handler).serveUnlock},
		{Endpoint: Endpoint{Method: "POST", Path: "unlock/{project}/end", Answer: Relocked{},
			Says: "Locks the project again for this phone, at once. It asks for no signature: it only takes the phone's own access " +
				"away. The phone's streams end, and it drops what it held of the project.",
			BodyNote: "No body, or `{}`.", Example: "example-finance"},
			serve: (*Handler).serveUnlockEnd},
		{Endpoint: Endpoint{Method: "GET", Path: "unlocks", Answer: Unlocks{},
			Says: "What this phone has open now, and which locked projects it has not opened."},
			serve: (*Handler).serveUnlocks},

		{Endpoint: Endpoint{Method: "GET", Path: "plans", Answer: Plans{},
			Query: append([]Param{projectParam,
				{Name: "lens", Type: "string", Doc: "`plans` (every plan still open, the default) or `shipped`."},
				{Name: "window", Type: "string", Doc: "With the shipped lens: `24h`, `7d` (the default), `30d` or `all`."},
			}, pageParams(workPage, workPageMax)...),
			Says: "The Work board's plans: every plan still open by state, or the shipped ones. What waits on the owner in a " +
				"scope is the needs list's items of that project: the board keeps no second list.",
			Words: []string{"locked", "cursor"}, Example: "?limit=2"},
			serve: (*Handler).servePlans},
		{Endpoint: Endpoint{Method: "GET", Path: "plan", Answer: Plan{},
			Query: []Param{
				{"project", "string", "The plan's project, `global` for the global scope.", true},
				{"plan", "string", "The plan's slug.", true},
			},
			Says: "One plan: its sentence, its steps in columns, and its dependency facts, from the one graph pass the console's " +
				"card and page read.",
			Words: []string{"locked", "not_found"}, Example: "?project=example-ops&plan=ship-the-thing"},
			serve: (*Handler).servePlan},
		{Endpoint: Endpoint{Method: "GET", Path: "tasks", Answer: Tasks{},
			Query: append([]Param{projectParam}, pageParams(workPage, workPageMax)...),
			Says: "The tasks outside a plan, and the plan steps that wait on the owner, in the list's groups and order. A project's " +
				"plans and tasks are this address and `plans`, each with `project`.",
			Words: []string{"locked", "cursor"}, Example: "?project=example-ops&limit=2"},
			serve: (*Handler).serveTasks},
		{Endpoint: Endpoint{Method: "GET", Path: "task", Answer: Task{},
			Query: []Param{{"id", "string", "The task's id.", true}},
			Says:  "One task: its body, its state, both directions of its dependencies and its history.",
			Words: []string{"not_found"}, Example: "?id=01JPH0NE0000000000000000T2"},
			serve: (*Handler).serveTask},
		{Endpoint: Endpoint{Method: "GET", Path: "diary", Answer: Diary{},
			Query: []Param{{Name: "day", Type: "day", Doc: "The local day. Absent: today."}},
			Says:  "One local day of the Diary: what was worked on, by which agents, and what it took.",
			Words: []string{"feature_off", "not_found"}, Example: "?day=2026-12-24"},
			serve: (*Handler).serveDiary},

		{Endpoint: Endpoint{Method: "GET", Path: "push", Push: true,
			Says: "What the server holds of this phone's push registration. A push wakes the app and carries nothing to show: " +
				"its body is a wake row's id and kind, and the app reads the list. The address exists only on a server that sends " +
				"pushes: elsewhere it answers `path`.",
			Members: []Param{
				{"registration", "object", "This phone's registration, or null: `kind`, and `host`, the host of the endpoint it registered. The endpoint itself is in no answer.", true},
				{"last", "object", "What became of the newest push to this phone, or null: `at` (a time, with a fraction of a second), `outcome` (`sent`, `gone`, `later`, `refused`, `register-again`, `not-sent`, `gave-up`), and where there is one the push service's `status` and a `why`. After `register-again` the push service refuses this server's key for good: the phone makes a new endpoint and registers it.", true},
				{"public_key", "string", "The key an endpoint has to be made for (a web push client's applicationServerKey). A phone whose endpoint was made for another key makes a new one and registers it.", true},
				{"kinds", "list of string", "The kinds of registration this server takes: `fcm`, `unifiedpush`.", true},
			},
			Words: []string{"kind", "endpoint", "host", "key"}},
			push: true, serve: (*Handler).servePush},
		{Endpoint: Endpoint{Method: "POST", Path: "push", Push: true,
			Says: "Registers where this phone is woken, in place of the registration it had. At most 4096 bytes.",
			Body: []Param{
				{"kind", "string", "`fcm` or `unifiedpush`.", true},
				{"endpoint", "string", "The push endpoint: https, for `fcm` the push host of that service and no other.", true},
				{"p256dh", "bytes", "The phone's web push public key.", true},
				{"auth", "bytes", "The phone's web push auth secret.", true},
			},
			Members: []Param{
				{"kind", "string", "The kind registered.", true},
				{"host", "string", "The endpoint's host.", true},
			},
			Words:       []string{"kind", "endpoint", "host", "key"},
			ExampleBody: `{"auth":"AAECAwQFBgcICQoLDA0ODw","endpoint":"https://push.example.org/wake/abc","kind":"unifiedpush","p256dh":"BAECAwQ"}`},
			push: true, serve: (*Handler).servePush},
		{Endpoint: Endpoint{Method: "DELETE", Path: "push", Push: true,
			Says: "Forgets this phone's registration. It answers 204 and no body, also when there was none."},
			push: true, serve: (*Handler).servePush},

		{Endpoint: Endpoint{Method: "GET", Path: "stream",
			Query: []Param{{Name: "after", Type: "string",
				Doc: "The id of the last wake row the phone handled, or the list's `wake.cursor`. Absent: the stream starts at now. A `Last-Event-ID` header is read in its place."}},
			Says: "One long answer of server-sent events (`text/event-stream`): something began to wait on the owner. It ends with " +
				"the session and with the first of this phone's unlocks to end; open another. A phone holds two at most: a third ends the oldest.",
			Words: []string{"limit"}},
			stream: true, serve: (*Handler).serveStream},
	}
}

func askParams() []Param {
	return []Param{
		{"items", "list", "The items decided, each `{\"id\",\"hash\"}` with the hash the phone computed over the sealed bytes it drew. One item; for the approval of proposed tasks 1 to 200, sorted by id.", true},
		{"decision", "string", "The decision's name, as the sealed item offers it.", true},
		{"params", "object", "Exactly the members the decision's row names, each a string; `entries` is a list of strings. `{}` for a decision that takes none.", true},
	}
}

// The examples' request bodies. A test sends each as it stands and holds the
// answer to the golden file, so the page's request is the one that was
// answered: the hash is the fixture gate's own.
const (
	exampleItems     = `"items":[{"id":"gates:01JPH0NE0000000000000000G1","hash":"sha256:12118c5d41cf42f333edadd0e6c320690ea6fe18e462e6cec85bcb418cc5795f"}]`
	exampleSignature = "MEQCIBtqWZ5c0vJYQ1p7m2Q3wq0c3V8hXyqk1F0s2nT4d6aLAiA7yZ3mK1p0Xb2c9dQe5fR8gH1jT4uW6vY0zA2bC3dE5g"
	exampleAsk       = `{` + exampleItems + `,"decision":"clear","params":{"note":"Go ahead."}}`
	exampleAnswer    = `{` + exampleItems + `,"decision":"clear","params":{"note":"Go ahead."},"ticket":"v1.1798286700.AAECAwQFBgcICQoLDA0ODw","signature":"` + exampleSignature + `"}`
	exampleUnlock    = `{"unlock":"01JPH0NE0000000000000000W1","signature":"` + exampleSignature + `"}`
)

// servePush hands a request of the push address to its handler, past the
// door: the session, the phone's bound on requests in flight and the
// request's deadline are this package's, and the answer is the handler's.
func (h *Handler) servePush(q *request) {
	if q.r.URL.RawQuery != "" {
		refuseInput(q.w, bad("this address takes no parameter"))
		return
	}
	h.cfg.Push.ServeHTTP(q.w, q.r.WithContext(q.ctx))
}

// serveHello is GET hello.
func (h *Handler) serveHello(q *request) {
	if _, err := query(q.r); err != nil {
		refuseInput(q.w, err)
		return
	}
	answer(q.w, http.StatusOK, Hello{Versions: []int{Version}, Ending: []int{}})
}

// Reference is every address of the API, in the page's order.
func Reference() []Endpoint {
	var out []Endpoint
	for _, rt := range (&Handler{}).table() {
		out = append(out, rt.Endpoint)
	}
	return out
}

// Golden is the golden answer of the endpoint named name, false when it has
// none.
func Golden(name string) ([]byte, bool) {
	b, err := golden.ReadFile("golden/" + name + ".json")
	if err != nil {
		if b, err = golden.ReadFile("golden/" + name + ".txt"); err != nil {
			return nil, false
		}
	}
	return b, true
}

// typeName is a wire type as the page names it.
func typeName(t reflect.Type) string {
	switch t {
	case reflect.TypeFor[Time]():
		return "time"
	case reflect.TypeFor[Day]():
		return "day"
	case reflect.TypeFor[Hash]():
		return "hash"
	case reflect.TypeFor[Bytes]():
		return "bytes"
	case reflect.TypeFor[Cursor]():
		return "cursor"
	}
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int:
		return "number"
	case reflect.Pointer:
		return typeName(t.Elem())
	case reflect.Slice:
		return "list of " + typeName(t.Elem())
	case reflect.Map:
		return "object of " + typeName(t.Elem()) + "s"
	case reflect.Struct:
		return "[" + t.Name() + "](#type-" + strings.ToLower(t.Name()) + ")"
	}
	return t.String()
}

// member is one member of a wire type.
type member struct {
	Name, Type, Doc string
	Optional        bool
	elem            reflect.Type // the struct type the member holds, if any
}

// membersOf reads a wire struct's members from its tags.
func membersOf(t reflect.Type) []member {
	var out []member
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		m := member{Name: name, Type: typeName(f.Type), Doc: f.Tag.Get("doc"), Optional: strings.Contains(opts, "omitempty")}
		elem := f.Type
		for elem.Kind() == reflect.Pointer || elem.Kind() == reflect.Slice || elem.Kind() == reflect.Map {
			elem = elem.Elem()
		}
		if elem.Kind() == reflect.Struct {
			m.elem = elem
		}
		out = append(out, m)
	}
	return out
}

// wireTypes is every struct type reachable from roots, each once, in the
// order first met.
func wireTypes(roots ...reflect.Type) []reflect.Type {
	var out []reflect.Type
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		if slices.Contains(out, t) {
			return
		}
		out = append(out, t)
		for _, m := range membersOf(t) {
			if m.elem != nil {
				walk(m.elem)
			}
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return out
}

func writeMembers(b *strings.Builder, ms []member) {
	b.WriteString("| Member | Type | | What it holds |\n|---|---|---|---|\n")
	for _, m := range ms {
		presence := "always"
		if m.Optional {
			presence = "optional"
		}
		fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n", m.Name, m.Type, presence, cell(m.Doc))
	}
	b.WriteString("\n")
}

func writeParams(b *strings.Builder, head string, ps []Param) {
	fmt.Fprintf(b, "| %s | Type | | What it holds |\n|---|---|---|---|\n", head)
	for _, p := range ps {
		presence := "optional"
		if p.Required {
			presence = "required"
		}
		fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n", p.Name, p.Type, presence, cell(p.Doc))
	}
	b.WriteString("\n")
}

// cell is text inside a table cell.
func cell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "<", "&lt;")
	return strings.ReplaceAll(s, ">", "&gt;")
}

// common are the refusals every address behind a session can answer.
var common = []string{"tls", "session", "path", "method", "input", "limit", "server"}

// Markdown is the reference page's generated part.
func Markdown() string {
	var b strings.Builder
	eps := Reference()

	b.WriteString("## Addresses {#addresses}\n\n| Address | Credential | What it does |\n|---|---|---|\n")
	for _, e := range eps {
		cred := "a session"
		if e.Open {
			cred = "none"
		}
		says, _, _ := strings.Cut(e.Says, ". ")
		fmt.Fprintf(&b, "| [`%s %s`](#%s) | %s | %s. |\n", e.Method, e.Path, e.Name(), cred, cell(strings.TrimSuffix(says, ".")))
	}
	b.WriteString("\n## Refusals {#refusals}\n\n")
	b.WriteString("Every refusal is a status and one JSON object, [Problem](#type-problem). Match on the status and on `reason`; show `error`.\n\n")
	b.WriteString("| `reason` | Status | What happened, and what to do |\n|---|---|---|\n")
	for _, w := range words {
		fmt.Fprintf(&b, "| `%s` | %d | %s |\n", w.Reason, w.Status, cell(w.Means))
	}
	b.WriteString("\nThe addresses of pairing and sessions add four of their own: `certificate` (403: the connection presented a client " +
		"certificate, which a phone never does), `leaf` (403: the certificate the phone names is not one this server serves), `key` " +
		"(400 or 409: a key that is not a P-256 key in its one encoding, or one already paired or waiting), and a phone's status as the " +
		"word (403: `pending`, `denied`, `expired`, `revoked`). They answer a wrong method with `input` and 405, and a failure of " +
		"their own with `server` and 500.\n\n")
	b.WriteString("The push address adds four: `kind` (400: a kind this server does not take), `endpoint` (400: no endpoint a push " +
		"can be sent to), `host` (400: a host this server does not send to) and `key` (400: no web push key). It answers a failure " +
		"of its own with `server` and 500.\n\n")
	fmt.Fprintf(&b, "Every address behind a session can answer %s. Each address below lists what it adds.\n\n", codeList(common))

	for _, e := range eps {
		fmt.Fprintf(&b, "## %s %s {#%s}\n\n%s\n\n", e.Method, e.Address(), e.Name(), e.Says)
		switch {
		case e.Open && e.Elsewhere:
			b.WriteString("No credential. Limited by the address the request comes from, never by the phone it names.\n\n")
		case e.Open:
			b.WriteString("No credential.\n\n")
		default:
			b.WriteString("Credential: a phone's session.\n\n")
		}
		if len(e.Query) > 0 {
			writeParams(&b, "Query", e.Query)
		}
		if len(e.Body) > 0 {
			writeParams(&b, "Body member", e.Body)
		}
		if e.BodyNote != "" {
			b.WriteString("Body: " + e.BodyNote + "\n\n")
		}
		switch {
		case e.Path == "stream":
			writeStream(&b)
		case e.Answer != nil:
			t := reflect.TypeOf(e.Answer)
			fmt.Fprintf(&b, "Answers [%s](#type-%s):\n\n", t.Name(), strings.ToLower(t.Name()))
			writeMembers(&b, membersOf(t))
		case len(e.Members) > 0:
			b.WriteString("Answers:\n\n")
			writeParams(&b, "Member", e.Members)
		}
		if len(e.Words) > 0 {
			fmt.Fprintf(&b, "Refusals of its own: %s.\n\n", codeList(e.Words))
		}
		if ex, ok := Golden(e.Name()); ok {
			line := e.Method + " " + e.Address()
			if strings.HasPrefix(e.Example, "?") {
				line += e.Example
			} else if e.Example != "" {
				line = strings.Replace(line, "{project}", e.Example, 1)
			}
			lang := "json"
			if e.Path == "stream" {
				lang = "text"
			}
			b.WriteString("```text\n" + line + "\n")
			if e.ExampleBody != "" {
				b.WriteString(e.ExampleBody + "\n")
			}
			b.WriteString("```\n\n```" + lang + "\n" + strings.TrimRight(string(ex), "\n") + "\n```\n\n")
		}
	}

	b.WriteString("## What holds an item's detail {#detail-checks}\n\n")
	b.WriteString("A line of [Detail](#type-detail) carries `check`, the rule by which a phone holds it to the sealed item, or " +
		"`unsigned`. The sum is the one of the phone's vectors: SHA-256 over each member's length in bytes as a decimal number, a " +
		"colon and its bytes, written `sha256:` and 64 hex digits. The server applies each rule before it names it, so a line that " +
		"fails its rule on the phone is a fault: show nothing of it.\n\n")
	b.WriteString("| `check` | Kind | The rule |\n|---|---|---|\n")
	for _, c := range checks {
		fmt.Fprintf(&b, "| `%s` | `%s` | %s |\n", c.Name, c.Kind, cell(c.Rule))
	}
	b.WriteString("\nEverything else is unsigned: a plan's steps, a gate's chain, a claim holder's state, a held write's diff, a " +
		"warrant's parsed fields, the mishap reports, a conversation's counterparts and the durations offered with their cap.\n\n")

	b.WriteString("## Types {#types}\n\n")
	var roots []reflect.Type
	for _, e := range eps {
		if e.Answer != nil {
			roots = append(roots, reflect.TypeOf(e.Answer))
		}
	}
	roots = append(roots, reflect.TypeFor[Problem](), reflect.TypeFor[StreamOpen](), reflect.TypeFor[StreamReset](), reflect.TypeFor[StreamEnd]())
	for _, t := range wireTypes(roots...) {
		fmt.Fprintf(&b, "### %s {#type-%s}\n\n", t.Name(), strings.ToLower(t.Name()))
		writeMembers(&b, membersOf(t))
	}
	return b.String()
}

func writeStream(b *strings.Builder) {
	b.WriteString("Each event has a name (`event:`) and one JSON object (`data:`); a wake event's `id:` is its row's id. " +
		"An event of a name a client does not know is skipped.\n\n")
	b.WriteString("| Event | Data | When |\n|---|---|---|\n")
	rows := []struct{ name, data, when string }{
		{eventOpen, "[StreamOpen](#type-streamopen)", "First, once."},
		{eventWake, "[Signal](#type-signal)", "Something began to wait. Fetch the list or the item: a signal is a hint, never a fact to show."},
		{eventBeat, "`{}`", "Every " + strconv.Itoa(int(Limits{}.withDefaults().Beat.Seconds())) + " seconds, so a dead connection is told from a quiet one."},
		{eventReset, "[StreamReset](#type-streamreset)", "The cursor was not one this server knows (another database, a backup restored). Load the list again."},
		{eventEnd, "[StreamEnd](#type-streamend)", "Last, when the server ends the stream. A stream that ends without it lost its connection, or its phone was revoked."},
	}
	for _, r := range rows {
		fmt.Fprintf(b, "| `%s` | %s | %s |\n", r.name, r.data, r.when)
	}
	b.WriteString("\n")
}

func codeList(names []string) string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, "`"+n+"`")
	}
	return strings.Join(out, ", ")
}

// The fixed paths the edge serves, held to the table by a test.
var edgePaths = []string{devices.PhonePairPath, devices.PhoneSessionBeginPath, devices.PhoneSessionPath, devices.PhoneDevicePath,
	devices.PhoneRevokePath}
