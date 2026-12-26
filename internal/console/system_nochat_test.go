package console

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/gardener"
)

// System draws no chat model: no part of that name, no part that speaks of
// one, and nothing that points at the part that is gone. That holds with a
// chat client behind the gardener too (a test's; the daemon builds none).
func TestSystemNochat_NoChatModelPart(t *testing.T) {
	_, plain := newConsole(t)
	_, _, withChat := newConsoleWithChat(t, `{"ops":[]}`)
	for name, mux := range map[string]*http.ServeMux{"no gardener": plain, "a chat client": withChat} {
		d := systemJSON(t, mux)
		ids := map[string]bool{}
		for _, p := range d.Parts {
			ids[p.ID] = true
		}
		require.False(t, ids["llm"], "%s: the Chat model part is gone", name)
		for _, p := range d.Parts {
			// The part's words. Fact values are left out: they hold paths.
			words := []string{p.Label, p.Role, p.What, p.Hero.Label, p.Hero.Value, p.HrefLabel, p.SparkLabel}
			for _, f := range p.Facts {
				words = append(words, f.Label)
			}
			for _, m := range p.Metrics {
				words = append(words, m.Label)
			}
			if p.TurnOn != nil {
				words = append(words, p.TurnOn.Text)
			}
			low := strings.ToLower(strings.Join(words, "\n"))
			require.NotContains(t, low, "chat", "%s: part %s", name, p.ID)
			require.NotContains(t, low, "digest", "%s: part %s", name, p.ID)
			for _, other := range p.Talks {
				require.True(t, ids[other], "%s: part %s works with %q, which is no part", name, p.ID, other)
			}
		}

		// The provider is where vectors come from, and only that. With
		// embeddings off it is off, whatever the gardener holds: a chat
		// client no longer makes it "in use".
		provider := partByID(d, "provider")
		require.Equal(t, "Where vectors come from.", provider.Role, name)
		require.Contains(t, provider.What, "for embeddings, and for nothing else", name)
		require.Equal(t, []string{"embeddings"}, provider.Talks, name)
		require.Equal(t, partOff, provider.State, name)
		require.Equal(t, "None", provider.Hero.Value, name)
	}

	page := getPeek(t, plain, "/console/system").Body.String()
	require.NotContains(t, page, "Chat model")
	require.NotContains(t, page, `data-pick="llm"`)
}

// The 3D scene lays out its own table of parts, so the orb that stood for
// the chat model, its trace and its beam went from it with the part.
// TestSystem_PartsMatchTheScene holds the two tables equal; this holds the
// leftovers a table check cannot see.
func TestSystemNochat_SceneHasNoOrb(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("static", "orrery.js"))
	require.NoError(t, err)
	js := string(src)
	for _, gone := range []string{"'llm'", "Chat model", "model: 'orb'", "orb: function"} {
		require.NotContains(t, js, gone)
	}
	require.NotContains(t, sceneParts(t), "llm")
	require.Contains(t, js, "var BEAMS = [['embeddings', 'provider'], ['updates', 'github']];")
}

// The Gardener part's readout lists the checks a pass skips. A pass that
// needs a chat model is not one the owner can turn on, so it is left out
// there as on the Gardener's status line.
func TestSystemNochat_GardenerFactsLeaveChatOnlyPassesOut(t *testing.T) {
	cfg := gardener.Config{Propose: true, DigestDays: 30, TriggerMishaps: 3, TriggerMishapDays: 30}
	cfg.Features.ToolRules = true
	ctx, _, garden, mux := gdConsole(t, cfg, nil, true)

	labels := func(facts []systemFact) []string {
		var out []string
		for _, f := range facts {
			out = append(out, f.Label+": "+f.Value)
		}
		return out
	}
	facts := labels(gardenerFacts(ctx, garden, time.Now()))
	require.Contains(t, facts, "Skips dedup: no embeddings")
	for _, f := range facts {
		require.NotContains(t, f, gardener.PassDigest)
		require.NotContains(t, f, gardener.PassMishapTrigger)
		require.NotContains(t, f, "chat")
	}

	part := partByID(systemJSON(t, mux), "gardener")
	require.Contains(t, labels(part.Facts), "Skips dedup: no embeddings")
	for _, f := range labels(part.Facts) {
		require.NotContains(t, f, "chat")
	}
}
