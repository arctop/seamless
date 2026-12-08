package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// fxSettings is the console's settings JSON as the daemon indents it, with
// features this CLI does not know (an older daemon's tell, a newer daemon's
// feature), which --json must keep.
const fxSettings = `{
  "features": [],
  "featuresConfig": {
    "research": false,
    "screening": false,
    "repo_locks": true,
    "diary": false,
    "tell": true,
    "tool_rules": true,
    "zz_future": false
  },
  "featuresOverridden": true
}
`

func featuresConsole(t *testing.T, status int, body string) *accessConsole {
	t.Helper()
	return newAccessConsole(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/console/settings" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

// The text rendering: the registry's features in its order, with their names,
// then the keys this CLI does not know, by key.
func TestFeatures_TextListsEachFeature(t *testing.T) {
	ac := featuresConsole(t, http.StatusOK, fxSettings)
	e, out, errb := ac.env()
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"features"}), errb.String())
	require.Equal(t, strings.Join([]string{
		"research    off  Research labs & trials",
		"screening   off  Write screening",
		"repo_locks  on   Repo locks",
		"diary       off  Diary",
		"tool_rules  on   Tool-time rules",
		"tell        on",
		"zz_future   off",
	}, "\n")+"\n", out.String())
	reqs := ac.requests()
	require.Len(t, reqs, 1)
	require.Equal(t, "/console/settings?format=json", reqs[0].uri)
	require.Equal(t, "Bearer fixture-key", reqs[0].header.Get("Authorization"))
}

// --json is the featuresConfig object on one line, every key kept: the
// contract an administrator's script reads.
func TestFeatures_JSONIsOneLineOfTheDaemonsObject(t *testing.T) {
	ac := featuresConsole(t, http.StatusOK, fxSettings)
	e, out, errb := ac.env()
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"features", "--json"}), errb.String())
	require.Equal(t, `{"research":false,"screening":false,"repo_locks":true,"diary":false,"tell":true,"tool_rules":true,"zz_future":false}`+"\n",
		out.String())
}

// No answer is never "every feature off": an answer without featuresConfig, a
// refusal and an unreachable daemon each exit 1 with nothing on stdout.
func TestFeatures_NoStateExitsOne(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"no featuresConfig", http.StatusOK, `{"features":[]}`, "older than optional features"},
		{"null featuresConfig", http.StatusOK, `{"featuresConfig":null}`, "older than optional features"},
		{"refused", http.StatusForbidden, `{"error":"forbidden: the console is the owner's"}`, "forbidden"},
		{"not JSON", http.StatusOK, `<html></html>`, "not JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ac := featuresConsole(t, tc.status, tc.body)
			for _, argv := range [][]string{{"features"}, {"features", "--json"}} {
				e, out, errb := ac.env()
				require.Equal(t, 1, dispatch(context.Background(), e, argv), "%v", argv)
				require.Empty(t, out.String(), "%v", argv)
				require.Contains(t, errb.String(), tc.want, "%v", argv)
			}
		})
	}

	// The daemon down.
	ac := featuresConsole(t, http.StatusOK, fxSettings)
	e, out, _ := ac.env()
	ac.srv.Close()
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"features", "--json"}))
	require.Empty(t, out.String())
}

func TestFeatures_TakesNoArguments(t *testing.T) {
	_, err := parse(commands(), []string{"features", "tool_rules"})
	require.Error(t, err)
	e, _, _ := stubEnv()
	require.Equal(t, 2, dispatch(context.Background(), e, []string{"features", "tool_rules"}))
}

// Against the real console: the keys and their order are the daemon's
// config.Features, the state the gates read.
func TestFeatures_RealConsoleAnswersTheEffectiveState(t *testing.T) {
	rig := newHeldRig(t, config.Features{RepoLocks: true, ToolRules: true}, false)
	e, out, errb := rig.env()
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"features", "--json"}), errb.String())
	require.Equal(t, `{"research":false,"screening":false,"repo_locks":true,"diary":false,"tool_rules":true,"message_board":false,"family_fences":false,"warrants":false}`+"\n",
		out.String())
}
