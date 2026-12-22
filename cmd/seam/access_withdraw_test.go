package main

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/agentproc"
	"github.com/arctop/seamless/internal/store"
)

const withdrawnAnswer = `{"id":"01KACCESSREQUEST0000007F3K","short_id":"R-7F3K","project":"example-finance","kind":"move","status":"withdrawn"}`

func TestAccessWithdraw_TakesTheRequestBackAsTheAgent(t *testing.T) {
	ac := newAccessConsole(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(withdrawnAnswer + "\n")) })
	e, out, errb := ac.env()
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"access", "withdraw", " R-7F3K "}), errb.String())
	require.Equal(t, "Withdrew R-7F3K for example-finance: the owner is no longer asked.\n", out.String())

	reqs := ac.requests()
	require.Len(t, reqs, 1)
	require.Equal(t, http.MethodPost, reqs[0].method)
	require.Equal(t, "/console/access/R-7F3K/withdraw?format=json", reqs[0].uri)
	require.Equal(t, "Bearer fixture-key", reqs[0].header.Get("Authorization"))
	if want, ok := agentproc.Anchor(); ok {
		require.Equal(t, want, reqs[0].header.Get(agentProcessHeader), "the daemon settles the filer by it")
	}

	e, out, _ = ac.env()
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"access", "withdraw", "--json", "R-7F3K"}))
	require.Equal(t, withdrawnAnswer+"\n", out.String())
}

func TestAccessWithdraw_SurfacesTheConsolesRefusal(t *testing.T) {
	const msg = "R-7F3K was already denied: only a request still waiting for the owner can be withdrawn"
	ac := newAccessConsole(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"` + msg + `"}`))
	})
	e, out, errb := ac.env()
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"access", "withdraw", "R-7F3K"}))
	require.Equal(t, "error: "+msg+"\n", errb.String())
	require.Empty(t, out.String())
}

func TestAccessWithdraw_RequiresAnID(t *testing.T) {
	e, _, errb := stubEnv()
	require.Equal(t, 2, dispatch(context.Background(), e, []string{"access", "withdraw"}))
	require.Contains(t, errb.String(), "missing argument: seam access withdraw requires <id>")
}

// seam approve says who ended a withdrawn request: the agent, not the owner.
func TestDecidable_Withdrawn(t *testing.T) {
	require.Equal(t, store.ApprovalWithdrawn, statusWithdrawn)
	e, _, _ := stubEnv()
	err := decidable(e, accessOne{Status: statusWithdrawn, Request: accessFacts{Short: "R-7F3K", Project: "example-finance"}})
	require.EqualError(t, err, "R-7F3K was withdrawn by the agent that asked: nothing to decide")
}
