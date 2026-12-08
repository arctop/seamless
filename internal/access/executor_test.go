package access

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

func exResolver(name string) (Account, error) {
	accounts := map[string]Account{
		"owner":               {UID: 501, Name: "owner"},
		"_example_dispatcher": {UID: 502, Name: "_example_dispatcher"},
		"_example_executor":   {UID: 503, Name: "_example_executor"},
		"_example_executor2":  {UID: 504, Name: "_example_executor2"},
	}
	if a, ok := accounts[name]; ok {
		return a, nil
	}
	return Account{}, fmt.Errorf("unknown account %q", name)
}

func exPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted("_example_dispatcher")}, exResolver)
	require.NoError(t, err)
	return p
}

// A warrant executor is a principal kind of its own: the door names it by
// uid, its view reaches no project (not even the global scope) and writes
// nowhere, and it is neither the owner nor a requester.
func TestExecutor_ViewReachesNothing(t *testing.T) {
	p, err := exPolicy(t).WithExecutors([]config.WarrantExecutor{{Account: "_example_executor", Name: "example-code-host",
		Catalogs: []string{"example-code-host"}}}, exResolver)
	require.NoError(t, err)
	require.Len(t, p.Executors(), 1)

	v, ok := p.PeerView(503)
	require.True(t, ok)
	require.Equal(t, KindExecutor, v.Principal().Kind)
	require.Equal(t, "executor", v.Principal().Kind.String())
	require.Equal(t, "example-code-host", v.Executor())
	require.True(t, v.Restricted())
	for _, project := range []string{"", "example-app"} {
		require.False(t, v.Visible(project), project)
		require.False(t, v.Writable(project), project)
	}
	require.ErrorContains(t, v.Refusal("example-app"), "warrant executor example-code-host")

	ctx := WithView(context.Background(), v)
	require.Equal(t, "example-code-host", ExecutorOf(ctx))
	require.Empty(t, AccountOf(ctx), "an executor is no restricted account")
	require.Empty(t, RequesterName(ctx), "an executor is no requester")
	require.False(t, OwnerOnly(ctx))

	// The other principals are as before, and name themselves to warrants.
	owner := WithView(context.Background(), p.OwnerView())
	require.Equal(t, config.WarrantOwnerRequester, RequesterName(owner))
	require.Empty(t, ExecutorOf(owner))
	d, ok := p.PeerView(502)
	require.True(t, ok)
	dctx := WithView(context.Background(), d)
	require.Equal(t, "_example_dispatcher", RequesterName(dctx))
	uid, local := RequesterUID(dctx)
	require.True(t, local)
	require.Equal(t, uint32(502), uid)
	require.Empty(t, RequesterName(context.Background()))

	// Without the executor entry the uid is unknown at the door.
	_, ok = exPolicy(t).PeerView(503)
	require.False(t, ok)
}

// An executor's uid is no other principal's.
func TestWithExecutors_Refusals(t *testing.T) {
	for name, entries := range map[string][]config.WarrantExecutor{
		"owner's uid":     {{Account: "owner", Name: "example-code-host"}},
		"restricted uid":  {{Account: "_example_dispatcher", Name: "example-code-host"}},
		"one uid twice":   {{Account: "_example_executor", Name: "example-a"}, {Account: "503", Name: "example-b"}},
		"relayed":         {{Account: "_example_executor@example-relay", Name: "example-code-host"}},
		"unknown account": {{Account: "_example_nobody", Name: "example-code-host"}},
		"bad name":        {{Account: "_example_executor", Name: "Code Host"}},
	} {
		resolve := func(n string) (Account, error) {
			if n == "503" {
				return Account{UID: 503, Name: "_example_executor"}, nil
			}
			return exResolver(n)
		}
		_, err := exPolicy(t).WithExecutors(entries, resolve)
		require.ErrorIs(t, err, ErrInvalidPolicy, name)
	}
	p, err := exPolicy(t).WithExecutors([]config.WarrantExecutor{{Account: "_example_executor", Name: "example-a"},
		{Account: "_example_executor2", Name: "example-b"}}, exResolver)
	require.NoError(t, err)
	require.Len(t, p.Executors(), 2)
}
