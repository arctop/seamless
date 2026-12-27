package console

// What the owner API serves of one waiting item beside the model's own
// detail (internal/needs' Reader.One): the whole texts a phone can hold to a
// digest inside the sealed item, one page of a review's entries, and what
// the owner chooses from. Every read goes through the phone's handle, and
// nothing here writes.

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerapi"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// phoneReportsMax is how many mishap reports one item answer carries.
const phoneReportsMax = 100

// PhoneItemExtra reads, for an item PhoneItem returned:
//
//   - a proposed task: its whole stored body;
//   - a held write: its content as every console surface shows it, with what
//     looks like a secret blanked, and whether anything was;
//   - a captured plan: its note's file, byte for byte;
//   - the proposals review: one page of its entries, sealed
//     (needs.SealProposal), newest first, after the entry after names, at
//     most limit of them; ownerapi.ErrCursor when after names none;
//   - the mishaps review: the reports not yet reviewed, newest first;
//   - an access request and a board conversation: the durations offered,
//     their cap, and the sessions a conversation may be opened with;
//   - the item's page on the console.
//
// A part that cannot be read is left out: the item is still served, and the
// owner API marks what it has.
func (s *Service) PhoneItemExtra(ctx context.Context, it needs.Item, after string, limit int) (ownerapi.ItemExtra, error) {
	out := ownerapi.ItemExtra{Page: needScreen(it)}
	db := s.db(ctx)
	switch it.Kind {
	case needs.Proposed:
		t, err := store.TaskByID(ctx, db, it.Thing)
		if err != nil {
			s.logger.Warn("console: a phone's item: proposed task", "error", err)
			break
		}
		out.Body = &t.Body
	case needs.Held:
		h, ok, err := store.HeldWriteByID(ctx, db, it.Thing)
		if err != nil || !ok {
			if err != nil {
				s.logger.Warn("console: a phone's item: held write", "error", err)
			}
			break
		}
		shown := screening.RedactSecrets(h.Content)
		out.Content, out.Blanked = &shown, shown != h.Content
	case needs.Plans:
		if s.cfg.Files == nil {
			break
		}
		n, ok, err := store.NoteByID(ctx, db, it.Thing)
		if err != nil || !ok {
			break
		}
		file, err := s.cfg.Files.Store().ReadFile(n.FilePath)
		if err != nil {
			s.logger.Warn("console: a phone's item: plan note", "error", err)
			break
		}
		out.File = []byte(file)
	case needs.Proposals:
		all, err := store.PendingProposals(ctx, db, "")
		if err != nil {
			return out, fmt.Errorf("console.PhoneItemExtra: %w", err)
		}
		start := 0
		if after != "" {
			i := slices.IndexFunc(all, func(p store.Proposal) bool { return p.ID == after })
			if i < 0 {
				return out, ownerapi.ErrCursor
			}
			start = i + 1
		}
		end := min(start+max(limit, 1), len(all))
		out.Entries = []ownerapi.Entry{}
		for _, p := range all[start:end] {
			sealed, err := needs.SealProposal(p)
			if err != nil {
				// No canonical form: it cannot be drawn or named by a phone.
				s.logger.Warn("console: a phone's item: proposal", "id", p.ID, "error", err)
				continue
			}
			out.Entries = append(out.Entries, ownerapi.Entry{ID: p.ID, Sealed: ownerapi.BytesOf(sealed)})
		}
		out.More = end < len(all)
	case needs.Mishaps:
		out.Reports, out.ReportsMore = s.phoneReports(ctx, it)
	case needs.Access:
		out.Choices = &ownerapi.Choices{Durations: slices.Clone(approval.Durations), Cap: s.maxLease()}
		// The request page's own badge, by the model's word: an approval that
		// takes no approver key is one the bearer key makes too.
		out.Advisory = slices.ContainsFunc(it.Decisions, func(d needs.Decision) bool {
			return d.Name == needs.Approve && d.Proof == needs.ProofNone
		})
	case needs.Conversation:
		conv, ok := s.conversations()
		if !ok {
			break
		}
		f, err := conv.ConversationFacts(ctx, it.Thing)
		if err != nil {
			s.logger.Warn("console: a phone's item: conversation", "error", err)
			break
		}
		c := &ownerapi.Choices{Durations: slices.Clone(f.Durations), Cap: f.MaxLease}
		for _, p := range f.Candidates {
			c.Counterparts = append(c.Counterparts, ownerapi.Counterpart{Session: p.Session, Name: p.Name, Project: p.Home})
		}
		out.Choices = c
	}
	return out, nil
}

// phoneReports is the mishap reports not yet reviewed, newest first, through
// the request's handle: what the Mishaps screen lists above its stamp. It
// holds phoneReportsMax, and more is how many older ones it left out: the
// item's own count, which was read through the same handle, less the ones
// here. A report this phone may not read is in neither.
func (s *Service) phoneReports(ctx context.Context, it needs.Item) (out []ownerapi.Report, more int) {
	count, _ := it.Fact("count")
	waiting, err := strconv.Atoi(count.Value)
	if err != nil {
		waiting = 0 // no count to go by: a list that is cut still says one more
	}
	db := s.db(ctx)
	since, reviewed, err := store.MishapsReviewedAt(ctx, db)
	if err != nil {
		s.logger.Warn("console: a phone's item: mishaps reviewed stamp", "error", err)
		return nil, waiting
	}
	// One past the bound, so that a list that ends there is told from one
	// that was cut.
	f := store.MishapFilter{Limit: phoneReportsMax + 1}
	if reviewed {
		f.Since = since
	}
	rows, err := store.ListMishaps(ctx, db, f)
	if err != nil {
		s.logger.Warn("console: a phone's item: mishaps", "error", err)
		return nil, waiting
	}
	namer := s.sessionNamer(ctx)
	out = []ownerapi.Report{}
	for _, m := range rows {
		if reviewed && !m.At.After(since) {
			continue
		}
		r := ownerapi.Report{At: approval.PhoneTime(m.At), Type: string(m.Type), Project: m.Project, Text: m.Description}
		if sess := namer(m.SessionID); sess.ID != "" {
			r.Session = sessionLabel(sess)
		}
		out = append(out, r)
	}
	if len(out) > phoneReportsMax {
		out = out[:phoneReportsMax]
		more = max(waiting-len(out), 1)
	}
	return out, more
}
