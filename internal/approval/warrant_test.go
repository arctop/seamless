package approval

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
)

// A warrant's ceremony: the challenge is the hash it is given, user
// verification is required, and only the passkeys enrolled under this
// relying party are offered and accepted -- the ones an executor pins.
func TestWarrantAssertion_OverTheHashUnderThisRelyingParty(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	challenge := sha256.Sum256([]byte("a warrant's canonical bytes"))

	_, err := f.svc.WarrantOptions(ctx, challenge)
	require.ErrorIs(t, err, ErrNoPasskey)

	here, err := passkeytest.New(true)
	require.NoError(t, err)
	cred := f.enrollWithCode(t, here, "laptop")
	elsewhere, err := passkeytest.New(true)
	require.NoError(t, err)
	moved := f.enrollWithCode(t, elsewhere, "old laptop")
	_, err = f.db.ExecContext(ctx, `UPDATE approver_credentials SET rp_id = ? WHERE id = ?`, "seamless.example", moved.ID)
	require.NoError(t, err)

	opts, err := f.svc.WarrantOptions(ctx, challenge)
	require.NoError(t, err)
	var o struct {
		PublicKey struct {
			Challenge        string `json:"challenge"`
			RPID             string `json:"rpId"`
			UserVerification string `json:"userVerification"`
			AllowCredentials []struct {
				ID string `json:"id"`
			} `json:"allowCredentials"`
		} `json:"publicKey"`
	}
	require.NoError(t, json.Unmarshal(opts, &o))
	require.Equal(t, base64.RawURLEncoding.EncodeToString(challenge[:]), o.PublicKey.Challenge)
	require.Equal(t, "localhost", o.PublicKey.RPID)
	require.Equal(t, "required", o.PublicKey.UserVerification)
	require.Len(t, o.PublicKey.AllowCredentials, 1, "only the passkey under this relying party")
	require.Equal(t, base64.RawURLEncoding.EncodeToString(here.CredentialID()), o.PublicKey.AllowCredentials[0].ID)

	resp, err := here.Get(opts, origin)
	require.NoError(t, err)
	other := sha256.Sum256([]byte("other bytes"))
	_, err = f.svc.VerifyWarrantAssertion(ctx, other, resp)
	require.Error(t, err, "an assertion over another hash")
	row, err := f.svc.VerifyWarrantAssertion(ctx, challenge, resp)
	require.NoError(t, err)
	require.Equal(t, cred.ID, row.ID)
	used, err := store.ApproverByID(ctx, f.db, cred.ID)
	require.NoError(t, err)
	require.NotNil(t, used.LastUsedAt, "the passkey's use is recorded")

	// An authenticator answers only for a credential the options allow:
	// these name the other passkey, as a page that lied might.
	forged := []byte(strings.ReplaceAll(string(opts), base64.RawURLEncoding.EncodeToString(here.CredentialID()),
		base64.RawURLEncoding.EncodeToString(elsewhere.CredentialID())))
	stray, err := elsewhere.Get(forged, origin)
	require.NoError(t, err)
	_, err = f.svc.VerifyWarrantAssertion(ctx, challenge, stray)
	require.Error(t, err, "a passkey under another relying party signs nothing an executor could verify")

	rpID, origins := f.svc.RelyingParty()
	require.Equal(t, "localhost", rpID)
	require.Equal(t, f.svc.Origins(), origins)
}

// A restricted account reaches neither step.
func TestWarrantAssertion_RefusesARestrictedAccount(t *testing.T) {
	f := newFixture(t)
	accounts := map[string]access.Account{"owner": {UID: 501, Name: "owner"}, "example-helper": {UID: 502, Name: "example-helper"}}
	p, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted("example-helper")},
		func(n string) (access.Account, error) { return accounts[n], nil })
	require.NoError(t, err)
	v, ok := p.PeerView(502)
	require.True(t, ok)
	ctx := access.WithView(context.Background(), v)
	var challenge [32]byte
	_, err = f.svc.WarrantOptions(ctx, challenge)
	require.ErrorIs(t, err, ErrRestricted)
	_, err = f.svc.VerifyWarrantAssertion(ctx, challenge, []byte("{}"))
	require.ErrorIs(t, err, ErrRestricted)
}
