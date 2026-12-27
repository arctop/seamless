package console

import (
	"html/template"
	"net/http"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

// Held writes on Review, and what a held write's card opens on.
//
// While the Held screen is offered (write screening on, or restricted
// accounts configured: heldModeFor), the writes that wait lead Review, as the
// same card the Held screen draws ("held-card", proposals_shared.html), with
// lockdown one press away in the section's head. With nothing held and
// lockdown off the section is one line at the page's foot, the switch still
// in it. /console/held keeps answering with the whole screen: the review,
// drift and the session marks stay there.

// heldUnquoted takes the YAML quotes off a description's value as the lead
// shows it: the pair around the whole value, and inside single quotes the
// doubled quote that stands for one. escaped is the value already escaped
// for HTML, marks included, so a quote is its entity; a value a mark opens
// or closes is left whole, and so is one with nothing between its quotes.
// The raw file below the lead keeps the quotes as they are on disk.
func heldUnquoted(escaped string) string {
	const single, double = "&#39;", "&#34;"
	for _, q := range []string{single, double} {
		inner, ok := strings.CutPrefix(escaped, q)
		if !ok {
			continue
		}
		if inner, ok = strings.CutSuffix(inner, q); !ok || inner == "" {
			return escaped
		}
		if q == single {
			inner = strings.ReplaceAll(inner, single+single, single)
		}
		return inner
	}
	return escaped
}

// reviewHeld is Review's held writes.
type reviewHeld struct {
	Pending []heldRow
	// Lockdown is the switch's state, and Switch whether the section offers
	// it: only while write screening itself is on.
	Lockdown lockdownView
	Switch   bool
}

// Leads reports whether the section is Review's first: a write waits on the
// owner, or lockdown is on. With neither it is the line at the foot.
func (h *reviewHeld) Leads() bool { return len(h.Pending) > 0 || h.Lockdown.On }

// reviewHeldBack is where a decision on a held write made on Review lands.
const reviewHeldBack = "/console/gardener"

// reviewHeldFor reads Review's held writes through the request's handle,
// as the Held screen reads its queue: nil while the Held screen is not
// offered at all. feats is the features as the request read them.
func (s *Service) reviewHeldFor(r *http.Request, feats config.Features) (*reviewHeld, error) {
	ctx := r.Context()
	mode := s.heldModeFor(feats)
	if mode == heldOff {
		return nil, nil
	}
	pending, err := store.HeldWrites(ctx, s.db(ctx), store.HeldStatusHeld, 0)
	if err != nil {
		return nil, err
	}
	if mode == heldProposals {
		pending = onlyProposals(pending)
	}
	var sessionIDs []string
	for _, h := range pending {
		if h.SessionID != "" {
			sessionIDs = append(sessionIDs, h.SessionID)
		}
	}
	refs, err := store.SessionRefs(ctx, s.db(ctx), sessionIDs)
	if err != nil {
		return nil, err
	}
	v := &reviewHeld{Switch: mode == heldScreening && s.cfg.Screening != nil}
	if v.Switch {
		st := s.cfg.Screening.Lockdown(ctx)
		v.Lockdown = lockdownView{On: st.On, Console: st.Console, File: st.File, FilePath: st.FilePath, Source: st.Source()}
	}
	for _, h := range pending {
		row := s.heldRowOf(r, h, refs, true)
		row.Back = reviewHeldBack
		v.Pending = append(v.Pending, row)
	}
	return v, nil
}

// heldLead is what a held write says, as the card opens on it: its
// description and its body as text, with what each reason matched marked.
type heldLead struct {
	// Description is the value of the file's description line, "" when the
	// write has none (a note, a body alone).
	Description template.HTML
	// Body is the text under the frontmatter, line for line.
	Body template.HTML
}

// heldLeadOf cuts the lead out of a hold's preview. It reads nothing but the
// preview the raw view shows: the text heldPreview already treated (secrets
// redacted, hidden characters spelled out), escaped and marked line by line
// by heldLineMarks, the diff's own renderer. So the lead cannot show a
// character the raw file below it does not show in the same way: there is
// one treatment, and this only chooses which of its lines lead.
//
// The frontmatter is the lines between a first line "---" and the next such
// line; a preview without one is body throughout. nil when there is no text.
func (s *Service) heldLeadOf(preview string, codes []string) *heldLead {
	if preview == "" {
		return nil
	}
	lines := splitLines(preview)
	marked := s.heldLineMarks(preview, codes)
	if len(marked) != len(lines) { // never expected: the marks then go, never the escaping
		marked = make([]template.HTML, len(lines))
		for i, l := range lines {
			marked[i] = template.HTML(template.HTMLEscapeString(l))
		}
	}
	lead := &heldLead{}
	body := 0
	if lines[0] == "---" {
		for i := 1; i < len(lines); i++ {
			if lines[i] == "---" {
				body = i + 1
				break
			}
		}
		const key = "description: "
		for i := 1; i < body-1; i++ {
			if strings.HasPrefix(lines[i], key) {
				// The key is plain text: where a mark opens before it, the
				// whole line shows, marks and all.
				lead.Description = marked[i]
				if rest, ok := strings.CutPrefix(string(marked[i]), key); ok {
					lead.Description = template.HTML(heldUnquoted(rest))
				}
				break
			}
		}
	}
	for body < len(lines) && strings.TrimSpace(lines[body]) == "" {
		body++
	}
	parts := make([]string, 0, len(lines)-body)
	for _, m := range marked[body:] {
		parts = append(parts, string(m))
	}
	lead.Body = template.HTML(strings.Join(parts, "\n"))
	if lead.Description == "" && lead.Body == "" {
		return nil
	}
	return lead
}
