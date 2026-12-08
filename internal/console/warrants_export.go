package console

// The Approvers page's "Export for executors" (WR1 section 7): the
// pinned-keys document an executor pins to verify passkey proofs -- every
// passkey enrolled under the relying party, with its fingerprint, and the
// origins an assertion may come from -- built and recorded exactly as
// `seamlessd approvers export --warrants` builds and records it
// (warrants.ExportKeys, RecordExport). The record is what lets this page and
// doctor say when the passkeys have changed since, which an executor that
// never fetches keys cannot notice by itself.
//
// It shows while the Warrants screen does (warrantsOn): under peer_auth, with
// the feature on.

import (
	"net/http"
	"time"

	"github.com/arctop/seamless/internal/warrants"
)

// wrExportKey is one passkey the export lists.
type wrExportKey struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// wrKeysExport is the Approvers page's export section.
type wrKeysExport struct {
	RPID    string        `json:"rp_id"`
	Origins []string      `json:"origins"`
	Keys    []wrExportKey `json:"passkeys"`
	// Exported says an export was recorded, at ExportedAt; Changed that the
	// passkeys (or the relying party, or its origins) changed since.
	Exported   bool      `json:"exported"`
	ExportedAt time.Time `json:"exported_at,omitzero"`
	Changed    bool      `json:"changed"`
	// Elsewhere and Unrecorded count the passkeys left out: enrolled under
	// another relying party, or before one was recorded.
	Elsewhere  int `json:"elsewhere,omitempty"`
	Unrecorded int `json:"unrecorded,omitempty"`
	// Command is the same export in a terminal, as the daemon's account.
	Command string `json:"-"`
	// Problem is why the export cannot be built (a stored key Verify could
	// not use); the button is not offered then.
	Problem string `json:"problem,omitempty"`
}

// warrantKeysFor is the Approvers page's export section, nil while the
// Warrants screen is not offered.
func (s *Service) warrantKeysFor(r *http.Request) *wrKeysExport {
	ctx := r.Context()
	if !s.warrantsOn(s.effectiveFeatures(ctx)) || s.cfg.Approvals == nil {
		return nil
	}
	rpID, origins := s.cfg.Approvals.RelyingParty()
	out := &wrKeysExport{RPID: rpID, Origins: origins, Keys: []wrExportKey{},
		Command: s.daemonCommand("approvers export --warrants > seamless-warrant-keys.json")}
	st, err := warrants.KeysExportState(ctx, s.writeDB(), rpID, origins)
	if err != nil {
		out.Problem = err.Error()
		return out
	}
	for _, p := range st.Current.Keys.Passkeys {
		out.Keys = append(out.Keys, wrExportKey{Name: p.Name, Fingerprint: p.Fingerprint})
	}
	out.Exported, out.Changed = st.Exported, st.Changed
	if st.Exported {
		out.ExportedAt = st.Last.At
	}
	out.Elsewhere, out.Unrecorded = st.Current.Elsewhere, st.Current.Unrecorded
	return out
}

// warrantKeysExport is POST /console/warrants/keys: the pinned-keys document,
// as a download, recorded as the last export. It is a POST because it
// records; the document itself is public keys only.
func (s *Service) warrantKeysExport(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Approvals == nil {
		s.notFound(w, r, warrantsOffWords)
		return
	}
	ctx := r.Context()
	now := time.Now().UTC()
	rpID, origins := s.cfg.Approvals.RelyingParty()
	exp, err := warrants.ExportKeys(ctx, s.writeDB(), rpID, origins, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := warrants.RecordExport(ctx, s.writeDB(), exp, now); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="seamless-warrant-keys.json"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(exp.Doc)
}
