package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/internal/store/storetest"
)

// WR6: doctor's warrants rows name each requester's kind and uid, and each
// catalog with who may request from it.

// A requester row names what kind of principal it is and its uid: the
// owner's own agents, a restricted account here (named, or by its uid), or a
// relay's restricted account with its uid on that computer.
func TestWarrantChecks_RequesterKinds(t *testing.T) {
	resolve := func(name string) (access.Account, error) {
		if name == "_example_dispatcher" {
			return access.Account{UID: 502, Name: name}, nil
		}
		return wdResolve(name)
	}
	pa := config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted("_example_dispatcher"),
		Relays: map[string]config.PeerRelay{"example-laptop": {OwnerUID: 501,
			Restricted: config.BareRelayRestricted(map[string]uint32{"_example_ci": 480})}}}
	policy, err := access.New(pa, resolve)
	require.NoError(t, err)
	require.Equal(t, "the owner's own agents, uid 501", requesterKind(policy, config.WarrantOwnerRequester))
	require.Equal(t, "restricted account, uid 502", requesterKind(policy, "_example_dispatcher"))
	require.Equal(t, "restricted account, uid 502", requesterKind(policy, "502"), "an entry may name the account by its uid")
	require.Equal(t, "restricted account on relay example-laptop, uid 480 there", requesterKind(policy, "_example_ci@example-laptop"))
	require.Equal(t, "restricted account", requesterKind(nil, "_example_dispatcher"))
	require.Equal(t, "restricted account on relay example-laptop", requesterKind(nil, "_example_ci@example-laptop"))
}

// A catalog no requester lists says nothing can be filed for it, as
// information; an ssh_signers file that allows no key in seamless-warrant
// fails (serve refuses to start on it), and one that does counts its keys.
func TestWarrantChecks_CatalogsAndSigners(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cfg := wdConfig()
	cfg.Warrants.Requesters = nil
	cfg.Warrants.Tiers = nil
	policy, err := access.New(cfg.PeerAuth, wdResolve)
	require.NoError(t, err)
	policy, err = policy.WithExecutors(cfg.Warrants.Executors, wdResolve)
	require.NoError(t, err)
	text := checksText(warrantChecks(ctx, cfg, db, policy))
	require.Contains(t, text, "[info] warrants.requesters: none: no one may request a warrant")
	require.Contains(t, text, "[info] warrants.catalogs: example-code-host (executor example-code-host): not declared yet "+
		"(the executor declares it with warrant_catalog), and no warrant can be filed for it until it is; no requester lists it, "+
		"so no warrant can be filed for it")

	key, err := sshsigtest.NewKey(sshsig.KeySKEd25519)
	require.NoError(t, err)
	signers := filepath.Join(t.TempDir(), "allowed_signers")
	require.NoError(t, os.WriteFile(signers, []byte(key.SignersLine("owner", "git")+"\n"), 0o600))
	cfg.Warrants.SSHSigners = signers
	require.Contains(t, checksText(warrantChecks(ctx, cfg, db, policy)), "[fail] warrants.ssh_signers: warrants: ssh_signers "+signers+
		" allows no key in namespace seamless-warrant")
	require.NoError(t, os.WriteFile(signers, []byte(key.SignersLine("owner", "git,seamless-warrant")+"\n"), 0o600))
	require.Contains(t, checksText(warrantChecks(ctx, cfg, db, policy)), "[ok] warrants.ssh_signers: "+signers+
		" allows 1 key(s) in namespace seamless-warrant")
}
