package ownerapi

// The decision, begun and signed, and the unlock of a locked project. This
// file reads the bodies strictly and hands them on: what a phone may decide,
// what its message binds, the verification and every write are behind the
// Backend (internal/console, internal/approval).

import (
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/phonemsg"
)

const (
	// signatureMin and signatureMax bound an ASN.1 ECDSA P-256 signature.
	signatureMin, signatureMax = 8, 80
	// paramsMax bounds how many members a decision's params has.
	paramsMax = 8
)

// readAsk reads what a decision asks: items, decision and params. It checks
// their form alone; whether they are the ones the decision's row takes is the
// backend's (approval.ErrPhoneParams).
func readAsk(o *object) (approval.PhoneAsk, error) {
	var ask approval.PhoneAsk
	rawItems, err := o.take("items")
	if err != nil {
		return ask, err
	}
	items, ok := rawItems.([]any)
	if !ok || len(items) == 0 || len(items) > needs.PhoneApprovalsMax {
		return ask, bad(`"items" must be a list of 1 to 200 items`)
	}
	for _, raw := range items {
		m, ok := raw.(map[string]any)
		id, isID := m["id"].(string)
		hash, isHash := m["hash"].(string)
		// An empty hash is refused here, first: an item that cannot be
		// sealed has none, and an empty one from a client would equal it.
		if !ok || len(m) != 2 || !isID || !isHash || id == "" || len(id) > maxID || !hashForm.MatchString(hash) {
			return ask, bad(`each item must be {"id","hash"}, the hash as sha256: and 64 hex digits`)
		}
		ask.Items = append(ask.Items, phonemsg.Item{ID: id, Hash: hash})
	}
	if ask.Decision, err = o.str("decision", maxID); err != nil {
		return ask, err
	}
	if !decisionForm.MatchString(ask.Decision) {
		return ask, bad(`"decision" must be a decision's name`)
	}
	rawParams, err := o.take("params")
	if err != nil {
		return ask, err
	}
	params, ok := rawParams.(map[string]any)
	if !ok || len(params) > paramsMax {
		return ask, bad(`"params" must be an object of strings and lists of strings`)
	}
	ask.Params = phonemsg.Values{}
	for name, v := range params {
		switch x := v.(type) {
		case string:
			if len(x) > maxText {
				return ask, bad(`a member of "params" is too long`)
			}
			ask.Params[name] = x
		case []any:
			entries, err := stringsOf(x, "params."+name, needs.PhoneApprovalsMax, maxID)
			if err != nil {
				return ask, err
			}
			ask.Params[name] = entries
		default:
			return ask, bad(`"params" must be an object of strings and lists of strings`)
		}
	}
	return ask, nil
}

// serveDecideBegin is POST decide/begin.
func (h *Handler) serveDecideBegin(q *request) {
	o, err := readObject(q.w, q.r, bodyDecide)
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	ask, err := readAsk(o)
	if err == nil {
		err = o.done("items, decision, params")
	}
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	if _, ok := h.reach(q); !ok {
		return
	}
	t, err := h.cfg.Backend.PhoneDecideBegin(q.ctx, q.phone, ask)
	if err != nil {
		h.failed(q, "decide/begin", err)
		return
	}
	bind := map[string]string{}
	for name, v := range t.Bind {
		// A bind member is a string by the allowlist's own table.
		if s, ok := v.(string); ok {
			bind[name] = s
		}
	}
	answer(q.w, 200, Ticket{Ticket: t.Ticket, Challenge: bytesOf(t.Challenge), Bind: bind, Credential: t.Credential,
		Device: t.Device, ExpiresAt: Stamp(t.ExpiresAt)})
}

// serveDecide is POST decide.
func (h *Handler) serveDecide(q *request) {
	o, err := readObject(q.w, q.r, bodyDecide)
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	var in approval.PhoneAnswer
	var sig string
	if in.PhoneAsk, err = readAsk(o); err == nil {
		in.Ticket, err = o.str("ticket", maxID)
	}
	if err == nil {
		sig, err = o.str("signature", maxID)
	}
	if err == nil {
		in.Signature, err = binary(sig, "signature", signatureMin, signatureMax)
	}
	if err == nil && in.Ticket == "" {
		err = bad(`"ticket" must be the ticket decide/begin gave`)
	}
	if err == nil {
		err = o.done("items, decision, params, ticket, signature")
	}
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	if _, ok := h.reach(q); !ok {
		return
	}
	done, err := h.cfg.Backend.PhoneDecide(q.ctx, q.phone, in)
	if err != nil {
		h.failed(q, "decide", err)
		return
	}
	result := done.Result
	if result == nil {
		result = map[string]string{}
	}
	answer(q.w, 200, Done{Kind: done.Kind, Decision: done.Decision, Items: list(done.Items), At: Stamp(done.At), Result: result})
}

// project reads the route's project: a name a project can have.
func project(q *request) (string, bool) {
	p := q.args["project"]
	if !named(p) {
		refuseInput(q.w, bad("the path must name a project"))
		return "", false
	}
	return p, true
}

// serveUnlockBegin is POST unlock/{project}/begin.
func (h *Handler) serveUnlockBegin(q *request) {
	p, ok := project(q)
	if !ok {
		return
	}
	if err := readNothing(q.w, q.r); err != nil {
		refuseInput(q.w, err)
		return
	}
	t, err := h.cfg.Backend.PhoneUnlockBegin(q.ctx, q.phone, p)
	if err != nil {
		h.failed(q, "unlock/begin", err)
		return
	}
	answer(q.w, 200, UnlockTicket{Unlock: t.Unlock, Project: t.Project, Challenge: bytesOf(t.Challenge), Credential: t.Credential,
		Device: t.Device, ExpiresAt: Stamp(t.ExpiresAt)})
}

// serveUnlock is POST unlock/{project}.
func (h *Handler) serveUnlock(q *request) {
	p, ok := project(q)
	if !ok {
		return
	}
	o, err := readObject(q.w, q.r, bodySmall)
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	var sig []byte
	unlock, err := o.str("unlock", maxID)
	if err == nil && unlock == "" {
		err = bad(`"unlock" must be the unlock begin gave`)
	}
	if err == nil {
		var raw string
		if raw, err = o.str("signature", maxID); err == nil {
			sig, err = binary(raw, "signature", signatureMin, signatureMax)
		}
	}
	if err == nil {
		err = o.done("unlock, signature")
	}
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	u, err := h.cfg.Backend.PhoneUnlockFinish(q.ctx, q.phone, p, unlock, sig)
	if err != nil {
		h.failed(q, "unlock", err)
		return
	}
	answer(q.w, 200, Unlock{Unlock: u.Unlock, Project: u.Project, ExpiresAt: Stamp(u.ExpiresAt)})
}

// serveUnlockEnd is POST unlock/{project}/end. It only takes away the
// phone's own access, so a session is all it asks for.
func (h *Handler) serveUnlockEnd(q *request) {
	p, ok := project(q)
	if !ok {
		return
	}
	if err := readNothing(q.w, q.r); err != nil {
		refuseInput(q.w, err)
		return
	}
	if err := h.cfg.Backend.PhoneUnlockEnd(q.ctx, q.phone, p); err != nil {
		h.failed(q, "unlock/end", err)
		return
	}
	// The phone's streams read through the reach that just shrank: they end,
	// and the phone opens one again.
	h.endStreams(q.phone.DeviceID, endUnlock)
	answer(q.w, 200, Relocked{Project: p, Locked: true})
}

// serveUnlocks is GET unlocks.
func (h *Handler) serveUnlocks(q *request) {
	if _, err := query(q.r); err != nil {
		refuseInput(q.w, err)
		return
	}
	rc, ok := h.reach(q)
	if !ok {
		return
	}
	open, err := h.cfg.Backend.PhoneUnlocks(q.ctx, q.phone)
	if err != nil {
		h.failed(q, "unlocks", err)
		return
	}
	out := Unlocks{Unlocks: []Unlock{}, Locked: list(rc.Locked)}
	for _, u := range open {
		out.Unlocks = append(out.Unlocks, Unlock{Unlock: u.Unlock, Project: u.Project, ExpiresAt: Stamp(u.ExpiresAt)})
	}
	answer(q.w, 200, out)
}
