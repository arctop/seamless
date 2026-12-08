package warrants

// What the owner's console (WR3) asks of the service besides the owner's
// decisions in owner.go: which proof kinds a warrant waiting for a signature
// accepts, so the page offers only the ceremonies that can sign it, and the
// batch cap and the SSHSIG check the page states.

import (
	"context"

	"github.com/arctop/seamless/internal/store"
)

// AcceptedProofs lists the proof kinds a signed-tier warrant accepts:
// those its catalog version lists, narrowed by the owner's tier for its
// action (passkey or sshsig only). It answers for any warrant, whatever its
// state; whether it still waits for a signature is the caller's to judge.
func (s *Service) AcceptedProofs(ctx context.Context, w store.Warrant) ([]string, error) {
	a, err := s.actionOf(ctx, w)
	if err != nil {
		return nil, err
	}
	tier, err := s.configTier(ctx, w.Catalog, w.Action)
	if err != nil {
		return nil, err
	}
	return proofKinds(a, tier), nil
}

// MaxBatch is warrants.max_batch: the most warrants one batch signature
// covers.
func (s *Service) MaxBatch() int { return s.cfg.Warrants.MaxBatch }

// ChecksSSHSigners reports whether warrants.ssh_signers is set: an SSHSIG
// proof is then checked against that allowed_signers file before it is
// stored, and recorded verified; otherwise it is checked for form only.
func (s *Service) ChecksSSHSigners() bool { return len(s.signers) > 0 }
