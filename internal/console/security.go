package console

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/devices"
)

// This file holds the console's browser-boundary defenses: the response
// headers every console reply carries, the Content-Security-Policy among
// them, and the origin check that guards cookie-authenticated writes.
//
// The origin check is header-only on purpose: the console is the owner's own
// UI with server-rendered forms, and a per-request CSRF token threaded
// through every form would buy nothing the check does not.
//
// The policy is here because of what the console became. It approves access
// to locked projects, warrants, devices and lock declarations, in the same
// origin that draws text agents wrote. The sanitizer (internal/markdown) is
// what keeps that text from becoming markup that runs; the policy is the
// second line behind it: a script that got past the sanitizer is not one of
// this origin's files, so the browser does not run it, and a page cannot ask
// any other origin for anything.
//
// The pages were made to fit a strict policy, not the policy loosened to fit
// the pages: no template carries code (csp_pages.go), so the policy needs no
// nonce, no hash and no 'unsafe-inline' for scripts.

// cspDirective is one directive of the console's policy, and what it is for.
type cspDirective struct {
	text string
	why  string
}

// cspPolicy is the whole policy. Nothing in it names a host or a scheme:
// 'self' is the origin the browser loaded the page from, so the same text
// holds on http://127.0.0.1, behind an https proxy and under a tailnet name.
// For the same reason it never upgrades or blocks insecure requests: the
// console on this computer is plain http.
var cspPolicy = []cspDirective{
	{"default-src 'none'", "what no directive below names is refused: media, frames, a manifest, anything a later browser adds"},
	{"script-src 'self' 'inline-speculation-rules'", "the console's own script files and nothing inline: no nonce, no hash, no eval. The one exception is the layout's speculation rules, which are data that tells the browser which console links to prefetch"},
	{"style-src 'self'", "the stylesheet, and no style block: a script that needs rules of its own builds them through the CSSOM (sky.js)"},
	{"style-src-attr 'unsafe-inline'", "style attributes: the charts, bars and timelines place and size their marks with them, in templates and in the Go that draws them. An attribute styles its own element only"},
	{"img-src 'self' data:", "the console's own images, and data: for the tab icon attention.js draws with a count on it. An image in agent-written text is a link, so no other host is asked"},
	{"font-src 'self'", "the typefaces, which are files of this binary"},
	{"connect-src 'self'", "fetch and the event stream, to the console alone"},
	{"worker-src 'self'", "the service worker (sw.js), which proves the browser's key"},
	{"form-action 'self'", "a form posts to the console alone"},
	{"frame-ancestors 'none'", "nothing may frame the console (X-Frame-Options says the same to older browsers)"},
	{"base-uri 'none'", "no base element: markup that got past the sanitizer cannot point the page's relative links and forms elsewhere"},
	{"object-src 'none'", "no plugin content"},
}

// cspEnforced is the part of the policy a browser enforces today. Each of
// the three forbids something the console has none of (a frame around it, a
// <base>, an <object> or <embed>: TestCSP_EnforcedPartForbidsOnlyWhatIsAbsent),
// so enforcing them cannot break a page, and each closes a way injected
// markup could act without running a script.
var cspEnforced = []string{"frame-ancestors 'none'", "base-uri 'none'", "object-src 'none'"}

// The two header values, built once.
var (
	cspReportOnlyValue = cspText()
	cspEnforcedValue   = strings.Join(cspEnforced, "; ")
)

func cspText() string {
	parts := make([]string, len(cspPolicy))
	for i, d := range cspPolicy {
		parts[i] = d.text
	}
	return strings.Join(parts, "; ")
}

// setSecurityHeaders applies the response headers that hold for every console
// route, public or authenticated.
//
//   - nosniff: the console serves CSS, JS, SVG, JSON and HTML from the same
//     origin, and agent-authored text ends up inside several of them. Content
//     sniffing is what turns "a memory body that happens to start with <html>"
//     into a document the browser renders in this origin.
//   - DENY: nothing in the console is meant to be embedded, so framing it can
//     only be clickjacking -- and every state change here is a one-click POST
//     (archive a memory, approve a plan, apply a gardener proposal), which is
//     precisely what a clickjack aims at. This is the other half of the M2 fix:
//     the origin check below stops a forged POST, and this stops the operator
//     being tricked into making a genuine one.
//   - no-referrer: console URLs carry memory, note, and session ids in the
//     path, and rendered agent markdown may link off-site. Without this,
//     following such a link hands those ids to a third party in the Referer.
//   - Content-Security-Policy-Report-Only: the whole policy (cspPolicy). For
//     one release the browser only reports what the policy would refuse, in
//     its own console, and refuses nothing: a page that turns out to need
//     something the policy forbids still works, and says so. The release
//     after enforces it.
//   - Content-Security-Policy: the three directives that are enforced
//     already (cspEnforced).
//
// The policy names no report address. A report would have to go to the
// console itself (never to another origin), where it is one more route that
// takes input an injected page can shape, for a record the owner would have
// to go and read; and the browsers' extensions fill such a record with
// reports of their own. The record is the browser's own console, and a
// page's securitypolicyviolation event. The proof before a release is the
// review harness (scripts/console-review) run on a build that enforces the
// whole policy: there a refusal is an error line of the page, and the sweep
// lists it. A report-only refusal is not one, so a sweep of an unchanged
// tree does not show it.
//
// Every answer carries both headers, not pages alone: the service worker runs
// under the policy its own script was served with, and a file opened by its
// address is a document too.
func setSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy-Report-Only", cspReportOnlyValue)
	h.Set("Content-Security-Policy", cspEnforcedValue)
}

// secured wraps a console handler so its response carries the security headers.
// Register routes every console handler -- authenticated or not -- through this,
// so coverage is a property of registration rather than something each new route
// has to remember.
func secured(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w.Header())
		next(w, r)
	}
}

// credential names how a request proved itself, which the origin check needs:
// the whole CSRF question is "did the browser attach this credential on its
// own?", and only the cookie is ambient in that way.
type credential int

const (
	credNone credential = iota
	credBearer
	credCookie
)

// classify reports which credential authenticated the request, if any. A
// peer_auth socket request the kernel already authenticated counts as the
// bearer path: no browser can reach a Unix socket, so it carries no CSRF risk.
// Whether that caller may use the console at all is auth's question
// (access.OwnerOnly), not this one's.
//
// Under passkey sign-in (Config.SignIn) the cookie path is a sign-in, never
// the key: a cookie counts only when it and the key the request's proof
// verifies under name a live sign-in together (signin.go). A cookie derived
// from the key, which anything that reads the key can forge, names none. The
// key stays a bearer token for scripts.
//
// A paired device's own credential (a key device's key, a relay's client
// certificate), which the daemon's edge matched before the request got here
// (internal/devices), is the bearer path too: a browser attaches neither on
// its own. It never signs a browser in: the login form compares the shared
// key alone.
//
// auth classifies once and keeps the answer in the request's context
// (classified); a handler asking again gets that answer.
func (s *Service) classify(r *http.Request) credential {
	if c, ok := r.Context().Value(credKey{}).(credential); ok {
		return c
	}
	if access.PeerAuthenticated(r.Context()) {
		return credBearer
	}
	if _, ok := devices.CredentialOf(r.Context()); ok {
		return credBearer
	}
	key := s.cfg.APIKey
	if s.cfg.SignIn != nil {
		if key != "" && bearerEquals(r, key) {
			return credBearer
		}
		if s.signInOf(r).session != nil {
			return credCookie
		}
		return credNone
	}
	if key == "" {
		return credNone
	}
	if bearerEquals(r, key) {
		return credBearer
	}
	if cookieEquals(r, key) {
		return credCookie
	}
	return credNone
}

// safeMethod reports whether a method is read-only by definition and so cannot
// be the target of a CSRF write.
func safeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

// sameOriginRequest reports whether a request demonstrably originated from the
// console's own origin.
//
// This exists because SameSite=Lax -- the console cookie's only cross-site
// defense until now -- computes "site" from the registrable domain and ignores
// the port. On loopback that makes every 127.0.0.1:<port> in existence
// same-site: any other local dev server, or any page the operator opens from
// one, can POST here and the browser will attach the console cookie. The two
// signals below are the ones that do respect the port.
//
// Preference order is deliberate. Sec-Fetch-Site is set by the browser itself
// and cannot be forged by page script; Origin is the compatibility fallback.
// "none" means the navigation had no initiator at all (a typed URL or a
// bookmark), which no attacker page can produce.
//
// A request with neither header is rejected rather than trusted. Every browser
// that can reach this code sends at least one of them on a POST, so the only
// callers this turns away are scripted ones -- and a scripted client should be
// presenting the bearer key, which skips this check entirely.
func sameOriginRequest(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "same-site", "cross-site":
		return false
	}

	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}
