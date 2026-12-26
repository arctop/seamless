package console

// What Home draws around its queue (plan:console-next I5): the first run's
// level choice and the health line. They came with the address: Home is the
// console's first screen, so what only the first screen says is said here.
// The queue itself, its rail and its pane are inbox.go's.

import (
	"context"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// homeFrame is the parts around the queue (HTML only).
type homeFrame struct {
	// Welcome is the one-time level picker, shown until the owner chooses a
	// level or dismisses it; nil once they have.
	Welcome *welcomeCard
	// Health is the "is it working?" line: which agents work here, semantic
	// recall, the last briefing, backups and the version.
	Health []healthFact
}

// homeFrameFor reads the frame. A read that fails costs its part, never the
// page.
func (s *Service) homeFrameFor(ctx context.Context) homeFrame {
	out := homeFrame{Health: s.healthFacts(ctx)}
	if lvl := s.consoleLevel(ctx); !lvl.Welcomed {
		out.Welcome = s.welcomeCardFor(s.effectiveFeatures(ctx), lvl)
	}
	return out
}

// welcomeCard is the Home welcome card: the first-run level choice, made
// non-blocking on purpose -- a newcomer cannot judge a level before seeing
// anything, and a wrong pick costs one click.
type welcomeCard struct {
	// Seeded marks an upgraded installation (the migration chose advanced):
	// the card announces the picker rather than asking a newcomer.
	Seeded bool
	Cards  []levelCard
	// OfferScreening offers write screening beside the level choice, as an
	// unchecked box, while the feature is off. It is a feature toggle, never
	// part of a level: levels change what the owner sees, screening changes
	// what agents receive. Ticked, whichever button sends the card turns it
	// on through the same store call and event as Settings -> Features.
	OfferScreening bool
	// ScreeningField is the checkbox's form field (feature_screening).
	ScreeningField string

	// OfferMessageBoard offers the message board (board_post, board_read,
	// board_channel, seam board) the same way, while the feature is off: it
	// too changes what agents receive and can do, not what the owner sees.
	// MessageBoardField is its checkbox's form field (feature_message_board).
	OfferMessageBoard bool
	MessageBoardField string

	// OfferToolRules offers tool-time rules the same way, while they are
	// off: they too change what agents receive (a Bash command's rule), and
	// take effect once seamlessd install-hooks adds their hook.
	OfferToolRules bool
	// ToolRulesField is that checkbox's form field (feature_tool_rules).
	ToolRulesField string

	// OfferFamilyFences offers family fences the same way, while they are
	// off: they change what agents can reach (a fenced family, and the
	// restricted accounts' family-shaped reach), never what the owner sees.
	// FamilyFencesField is its checkbox's form field (feature_family_fences).
	OfferFamilyFences bool
	FamilyFencesField string

	// OfferWarrants offers warrants the same way, while they are off on a
	// daemon whose peer_auth is on: they change what agents can ask for (an
	// action an executor outside Seamless runs once you sign it). Without
	// peer_auth the box would turn on nothing, so it is not offered; Settings
	// -> Features still lists the feature and says why. WarrantsField is its
	// checkbox's form field (feature_warrants).
	OfferWarrants bool
	WarrantsField string
}

// welcomeCardFor builds the card for the level in force and the features that
// are off.
func (s *Service) welcomeCardFor(feats config.Features, lvl levelState) *welcomeCard {
	return &welcomeCard{
		Seeded: lvl.Source == store.ConsoleLevelSeeded,
		Cards:  levelCards(feats, lvl.Level),
		// Offered only while it is off and a screening service is wired:
		// a box that could turn on nothing would be a fake control.
		OfferScreening: !features.Enabled(feats, features.Screening) && s.cfg.Screening != nil,
		ScreeningField: featureField(features.Screening),

		// The message board: nothing to wire, so offered whenever it
		// is off.
		OfferMessageBoard: !features.Enabled(feats, features.MessageBoard),
		MessageBoardField: featureField(features.MessageBoard),

		OfferToolRules: !features.Enabled(feats, features.ToolRules),
		ToolRulesField: featureField(features.ToolRules),

		// Family fences: nothing to wire either. A fence that exists
		// holds whether or not they are on, so the box offers only the
		// surfaces that make and change one.
		OfferFamilyFences: !features.Enabled(feats, features.FamilyFences),
		FamilyFencesField: featureField(features.FamilyFences),

		// Warrants: only where the warrants service is wired (peer_auth
		// on), like screening's box -- one that could turn on nothing
		// would be a fake control.
		OfferWarrants: !features.Enabled(feats, features.Warrants) && s.cfg.Warrants != nil,
		WarrantsField: featureField(features.Warrants),
	}
}
