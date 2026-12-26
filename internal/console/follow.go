package console

import (
	"net/http"
	"net/url"
)

// The in-place client (static/navigation.js) sends the owner's POSTs with
// fetch(), and fetch() follows a redirect out of sight: the redirect's own
// headers never reach the page, and a Response's url never carries a
// fragment. A POST answered "303 See Other" to
// /console/settings?s=backups&notice=...#backups would land on the section but
// never on the block its #anchor names. So the client asks, with followHeader,
// for the redirect to be named instead (204, its location in locationHeader),
// and fetches that location itself, fragment kept.
//
// Only a request that asks gets the named form. A browser without script, the
// seam CLI, and a page still running an older navigation.js (the console is
// one document that outlives a daemon update) get the redirect as before.
const (
	followHeader   = "X-Seam-Follow"
	locationHeader = "X-Seam-Location"
)

// The decision contract (plan:console-next H5): a decision that can be taken
// back takes no confirm, and its answer names its undo; one that cannot asks
// first, in the page (data-confirm, shell.js).
//
// undoHeader is how the answer names it: the POST that takes the decision
// back, a route Register mounts through post(), written as its path with the
// form's fields as the query. The in-place clients (navigation.js, and
// panel.js for the reading panel) read it from the named redirect and offer
// Undo in the toast beside the decision's notice, for as long as a toast with
// an action stays. Pressed, it posts those fields to that path the way every
// owner POST goes: the origin check, and this follow contract. The header is
// this daemon's answer to the owner's own POST, never a query parameter, so
// no link can make a page offer a write.
const undoHeader = "X-Seam-Undo"

// followed reports whether r asked to follow its redirect itself: the
// in-place client, which draws a notice as a toast and can carry its Undo.
func followed(r *http.Request) bool { return r.Header.Get(followHeader) == "1" }

// offerUndo names action, with fields, as the POST that undoes the decision
// this request made. A handler calls it before it redirects, and only for a
// decision that landed and can be taken back: the judgement is the handler's
// domain's (gardener.CanUndoResolution), never this file's. A request that
// did not ask to follow gets nothing: a page without script has no toast,
// and its notice says where the undo is.
func offerUndo(w http.ResponseWriter, r *http.Request, action string, fields url.Values) {
	if !followed(r) {
		return
	}
	if len(fields) > 0 {
		action += "?" + fields.Encode()
	}
	w.Header().Set(undoHeader, action)
}

// followable answers h's redirects as named locations when the request asks to
// follow them itself. post() wraps every owner POST in it, so a redirect added
// later is covered without knowing about it.
func followable(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !followed(r) {
			h(w, r)
			return
		}
		h(&followWriter{ResponseWriter: w}, r)
	}
}

// followWriter turns a redirect the browser would follow with a GET (301, 302,
// 303) into a 204 that names its location. A 307 or 308 repeats the method and
// body, which only the browser can do, so it passes through, as does every
// answer that is not a redirect.
type followWriter struct {
	http.ResponseWriter
	named bool
}

func (f *followWriter) WriteHeader(code int) {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther:
		h := f.Header()
		if loc := h.Get("Location"); loc != "" {
			h.Del("Location")
			h.Set(locationHeader, loc)
			// The answer is a pointer, not a page: never store it.
			h.Set("Cache-Control", "no-store")
			f.named = true
			code = http.StatusNoContent
		}
	}
	f.ResponseWriter.WriteHeader(code)
}

// Write drops a named redirect's body (http.Redirect writes one only for a GET,
// but a 204 must carry none whatever wrote it).
func (f *followWriter) Write(b []byte) (int, error) {
	if f.named {
		return len(b), nil
	}
	return f.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (f *followWriter) Unwrap() http.ResponseWriter { return f.ResponseWriter }
