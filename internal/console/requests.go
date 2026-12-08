package console

import (
	"context"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
)

// grantsOn reports whether the read grants serve this request: Config.Grants
// is wired (serve wires it always), and access requests are on -- the config's
// isolation.requests (Config.IsolationRequests), or the family_fences feature,
// read live (features.RequestsOn) -- so the Settings toggle turns the access
// pages' grants, moves and requests on and off without a restart. Off, every
// page reads as on a daemon without read grants.
func (s *Service) grantsOn(ctx context.Context) bool {
	if s.cfg.Grants == nil {
		return false
	}
	return s.grantsOnWith(s.effectiveFeatures(ctx))
}

// grantsOnWith is grantsOn over features the caller already resolved.
func (s *Service) grantsOnWith(feats config.Features) bool {
	return s.cfg.Grants != nil && features.RequestsOn(s.cfg.IsolationRequests, feats)
}
