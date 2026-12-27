package ownerapi

// The refusals. Every one is a status and a fixed word (Problem.Reason): a
// client matches on those two and shows the text. One word has one status
// here. The table is the reference page's, and a test holds every refusal
// the handler can write to a row of it.

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/notify"
)

// word is one fixed refusal.
type word struct {
	Reason string
	Status int
	// Text is the refusal's default words, and Means its line on the
	// reference page: what happened and what a client does next.
	Text  string
	Means string
}

var (
	wordInput = word{"input", http.StatusBadRequest, "the request is not what this address takes",
		"The body, a query parameter or a path parameter is not what the address takes: a member missing, unknown or twice, a value of another type or form, a body over the limit, a Content-Type other than application/json. Fix the request."}
	wordParams = word{"params", http.StatusBadRequest, approval.ErrPhoneParams.Error(),
		"The decision's items or params are not exactly the ones its row names, or a value among them is one the decision does not take: an access for good with another duration than session, a through past the newest report. A client's table is out of date, or wrong."}
	wordSession = word{"session", http.StatusUnauthorized, "this address needs a phone's session",
		"No session, or one that ended (15 minutes), was displaced, or belongs to a phone no longer paired. Open another; when that answers revoked, the phone is unpaired."}
	wordTLS = word{"tls", http.StatusForbidden, "the owner API is served over TLS only",
		"The request did not come over TLS."}
	wordRow = word{"row", http.StatusForbidden, approval.ErrPhoneRow.Error(),
		"A phone does not make this decision: it is made on the item's page on the console."}
	wordTicket = word{"ticket", http.StatusForbidden, approval.ErrPhoneTicket.Error(),
		"The ticket or the begun unlock is malformed, past its deadline, used, another phone's, or from before the server restarted. Begin again."}
	wordSignature = word{"signature", http.StatusForbidden, approval.ErrPhoneSignature.Error(),
		"The signature does not verify over the message the server rebuilt. Five in ten minutes pause the phone."}
	wordKeptOut = word{"kept_out", http.StatusForbidden, approval.ErrPhoneKeptOut.Error(),
		"This server keeps phones away from its locked projects: no approval of access to one, no unlock."}
	wordLocked = word{"locked", http.StatusForbidden, "that project is locked, and this phone has not opened it",
		"The request named a locked project this phone has not opened. The answer names the project and nothing of it."}
	wordPath = word{"path", http.StatusNotFound, "no such address",
		"The path is no address of this API."}
	wordGone = word{"gone", http.StatusNotFound, approval.ErrPhoneGone.Error(),
		"The item no longer waits, or this phone cannot see it: the two are not told apart. Load the list again."}
	wordNotFound = word{"not_found", http.StatusNotFound, ErrNotFound.Error(),
		"No plan, task or day by that name is readable from this phone: one that does not exist and one a lock hides are not told apart."}
	wordNotLocked = word{"not_locked", http.StatusNotFound, "that project is not locked: there is nothing to unlock",
		"The project is not locked on this server, or does not exist."}
	wordOff = word{"feature_off", http.StatusNotFound, ErrOff.Error(),
		"The address reads an optional feature that is off on this server (the Diary)."}
	wordMethod = word{"method", http.StatusMethodNotAllowed, "this address does not take that method",
		"The address exists and takes another method: the Allow header names it."}
	wordChanged = word{"changed", http.StatusConflict, "an item is not what this phone showed: nothing was written",
		"An item moved since the phone hashed it. Nothing was written. The answer carries the fresh items: draw them again, and let the owner decide again."}
	wordHeld = word{approval.PhoneCannotHeld, http.StatusConflict, "a live claim holds that gate: release the claim first",
		"A well-signed decision the server will not carry out as things stand: a live claim holds the gate. Nothing was written; the item still waits."}
	wordStale = word{approval.PhoneCannotStale, http.StatusConflict, "that held write's target changed after it was held: discard it instead",
		"The held write's target changed after it was held: releasing it would undo that change. Nothing was written. Discard it instead."}
	wordNever = word{approval.PhoneCannotNever, http.StatusConflict, "no proof approves that request: deny it",
		"A request no proof approves (a sealed project, a process that is no agent, a move that no longer fits). Nothing was written. Deny it."}
	wordNoService = word{approval.PhoneCannotOff, http.StatusConflict, "this server does not run what makes that decision",
		"The decision's service does not run on this server. Nothing was written."}
	wordFailed = word{approval.PhoneCannotFailed, http.StatusConflict, "none of those entries could be carried out",
		"None of the review's entries named could be carried out. Nothing was written; the console's page says why."}
	wordCannot = word{"cannot", http.StatusConflict, "that decision cannot be made as things stand: read it on the console",
		"A well-signed decision the server will not carry out, for a reason this version of the page does not name. Nothing was written."}
	wordCursor = word{"cursor", http.StatusGone, "that cursor no longer names a place in the list",
		"The cursor names nothing in the list as it stands (the row it stood on left). Start the list again without one."}
	wordVersion = word{"version", http.StatusGone, "this server no longer serves this version of the owner API",
		"Reserved: what every address of a version but hello answers once a server stopped serving it. The app needs an update."}
	wordLimit = word{"limit", http.StatusTooManyRequests, "too many requests",
		"A bound was reached: requests of this phone in flight, decisions begun in this session (120: open another session), streams, or requests from this address without a credential. Retry-After says when to try again."}
	wordPaused = word{"paused", http.StatusTooManyRequests, "this phone's signatures failed too often",
		"Five signatures of this phone failed within ten minutes: it decides and unlocks nothing until the time in until (fifteen minutes). Reads go on."}
	wordServer = word{"server", http.StatusServiceUnavailable, "the server could not answer this request; try again",
		"The server failed or ran out of time. Nothing is known to have been written by a read; after a decide, read the item again before deciding again."}
)

// words is every refusal of this package, in the order the reference lists
// them.
var words = []word{wordInput, wordParams, wordSession, wordTLS, wordRow, wordTicket, wordSignature, wordKeptOut, wordLocked,
	wordPath, wordGone, wordNotFound, wordNotLocked, wordOff, wordMethod, wordChanged, wordHeld, wordStale, wordNever,
	wordNoService, wordFailed, wordCannot, wordCursor, wordVersion, wordLimit, wordPaused, wordServer}

// refuse writes a refusal: the word, and text in its place when given.
func refuse(w http.ResponseWriter, wd word, text string) {
	refuseWith(w, wd, Problem{Error: text})
}

// refuseWith is refuse with the members a few refusals add.
func refuseWith(w http.ResponseWriter, wd word, p Problem) {
	if p.Error == "" {
		p.Error = wd.Text
	}
	p.Reason = wd.Reason
	answer(w, wd.Status, p)
}

// wordOf is the fixed word of an error a backend returned. An error it does
// not know is the server's: its text never reaches a phone.
func wordOf(err error) word {
	var changed *approval.PhoneChangedError
	var paused *approval.PhonePausedError
	var cannot *approval.PhoneCannotError
	switch {
	case errors.As(err, &changed):
		return wordChanged
	case errors.As(err, &paused):
		return wordPaused
	case errors.As(err, &cannot):
		for _, w := range []word{wordHeld, wordStale, wordNever, wordNoService, wordFailed} {
			if w.Reason == cannot.Reason {
				return w
			}
		}
		return wordCannot
	case errors.Is(err, approval.ErrPhoneLimit):
		return wordLimit
	case errors.Is(err, approval.ErrPhoneGone):
		return wordGone
	case errors.Is(err, approval.ErrPhoneRow):
		return wordRow
	case errors.Is(err, approval.ErrPhoneParams):
		return wordParams
	case errors.Is(err, approval.ErrPhoneTicket):
		return wordTicket
	case errors.Is(err, approval.ErrPhoneSignature):
		return wordSignature
	case errors.Is(err, approval.ErrPhoneKeptOut):
		return wordKeptOut
	case errors.Is(err, approval.ErrPhoneNotLocked):
		return wordNotLocked
	case errors.Is(err, approval.ErrPhoneNotPaired):
		return wordSession
	case errors.Is(err, ErrNotFound):
		return wordNotFound
	case errors.Is(err, ErrQuery):
		return wordInput
	case errors.Is(err, ErrOff):
		return wordOff
	case errors.Is(err, notify.ErrUnknownCursor):
		return wordCursor
	}
	return wordServer
}

// failed answers an error a backend returned, in its fixed word. What the
// server itself got wrong is logged and told in fixed words only.
func (h *Handler) failed(q *request, what string, err error) {
	wd := wordOf(err)
	p := Problem{}
	var changed *approval.PhoneChangedError
	var paused *approval.PhonePausedError
	switch {
	case errors.As(err, &changed):
		p.Changed = list(changed.Items)
		p.Items = h.fresh(q, changed.Items)
	case errors.As(err, &paused):
		p.Until = Stamp(paused.Until)
		if wait := int(paused.Until.Sub(h.cfg.Now()).Seconds()) + 1; wait > 0 {
			q.w.Header().Set("Retry-After", strconv.Itoa(wait))
		}
	case wd == wordInput:
		// The read's own words say which parameter: they name no content.
		p.Error = err.Error()
	case wd == wordLimit:
		// A session that began too many decisions: the next one may.
		p.Error = approval.ErrPhoneLimit.Error()
		q.w.Header().Set("Retry-After", "60")
	case wd == wordServer:
		if errors.Is(err, context.Canceled) {
			// The client went away, or its phone was revoked: nobody reads this.
			h.cfg.Logger.Debug("ownerapi: request ended", "what", what, "device", q.phone.DeviceID)
		} else {
			h.cfg.Logger.Error("ownerapi: request failed", "what", what, "path", q.r.URL.Path, "device", q.phone.DeviceID, "error", err)
		}
		q.w.Header().Set("Retry-After", "5")
	}
	refuseWith(q.w, wd, p)
}

// fresh reads the items a refused decision found changed, as they are now:
// what a 409 carries, so the phone draws them without another call. One that
// no longer waits, or cannot be read, is left out.
func (h *Handler) fresh(q *request, ids []string) []Item {
	out := []Item{}
	for _, id := range ids {
		if len(out) == freshMax {
			break
		}
		it, err := h.cfg.Backend.PhoneItem(q.ctx, id)
		if err != nil {
			continue
		}
		out = append(out, itemHead(it))
	}
	return out
}

// freshMax bounds the items a 409 carries: the rest are read one by one.
const freshMax = 20
