package approval

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
)

// FF6: the hash-bound ceremony. The challenge a passkey signs is exactly the
// hash's 32 bytes; a ceremony finishes once, for the purpose and the hash it
// began with, and a passkey's use is recorded.

const (
	ffHashA = "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ffHashB = "sha256:" + "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

// ffChallenge reads the challenge out of a begin's assertion options.
func ffChallenge(t *testing.T, options json.RawMessage) []byte {
	t.Helper()
	var opts struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	require.NoError(t, json.Unmarshal(options, &opts))
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(opts.PublicKey.Challenge, "="))
	require.NoError(t, err)
	return b
}

func TestFF6HashChallenge_IsTheHashsBytes(t *testing.T) {
	b, err := HashChallenge(ffHashA)
	require.NoError(t, err)
	require.Len(t, b, 32)
	require.Equal(t, byte(0x01), b[0])
	for _, bad := range []string{"", "0123", "sha256:", "sha256:ABCDEF" + strings.Repeat("0", 58),
		"sha1:" + strings.Repeat("0", 64), "sha256:" + strings.Repeat("0", 63), "sha256:" + strings.Repeat("g", 64)} {
		_, err := HashChallenge(bad)
		require.ErrorIs(t, err, ErrInvalidHash, bad)
	}
}

func TestFF6HashApproval_SingleUseBoundToPurposeAndHash(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	_, err := f.svc.BeginHashApproval(ctx, HashFamilyChange, ffHashA)
	require.ErrorIs(t, err, ErrNoPasskey, "nothing to assert with until a passkey is enrolled")

	key, err := passkeytest.New(true)
	require.NoError(t, err)
	cred := f.enrollWithCode(t, key, "security key")

	_, err = f.svc.BeginHashApproval(ctx, "something_else", ffHashA)
	require.ErrorIs(t, err, ErrInvalidHash, "a purpose this build does not know")
	_, err = f.svc.BeginHashApproval(ctx, HashFamilyChange, "sha256:nothex")
	require.ErrorIs(t, err, ErrInvalidHash)

	begun, err := f.svc.BeginHashApproval(ctx, HashFamilyChange, ffHashA)
	require.NoError(t, err)
	want, err := HashChallenge(ffHashA)
	require.NoError(t, err)
	require.Equal(t, want, ffChallenge(t, begun.Options), "the passkey signs exactly the hash")

	// Another purpose or another hash finds no ceremony, and ends it: a
	// ceremony is single use whether or not its finish verifies.
	resp, err := key.Get(begun.Options, origin)
	require.NoError(t, err)
	_, err = f.svc.FinishHashApproval(ctx, begun.ID, HashTaskApprovals, ffHashA, resp)
	require.ErrorIs(t, err, ErrNoHashApproval, "another purpose")
	_, err = f.svc.FinishHashApproval(ctx, begun.ID, HashFamilyChange, ffHashA, resp)
	require.ErrorIs(t, err, ErrNoHashApproval, "the mismatched finish used the ceremony up")

	begun, err = f.svc.BeginHashApproval(ctx, HashFamilyChange, ffHashA)
	require.NoError(t, err)
	resp, err = key.Get(begun.Options, origin)
	require.NoError(t, err)
	_, err = f.svc.FinishHashApproval(ctx, begun.ID, HashFamilyChange, ffHashB, resp)
	require.ErrorIs(t, err, ErrNoHashApproval, "another hash: the world moved since the begin")

	begun, err = f.svc.BeginHashApproval(ctx, HashTaskApprovals, ffHashB)
	require.NoError(t, err)
	resp, err = key.Get(begun.Options, origin)
	require.NoError(t, err)
	f.now = f.now.Add(time.Minute)
	got, err := f.svc.FinishHashApproval(ctx, begun.ID, HashTaskApprovals, ffHashB, resp)
	require.NoError(t, err)
	require.Equal(t, cred.ID, got.ID)
	used, err := store.ApproverByID(ctx, f.db, cred.ID)
	require.NoError(t, err)
	require.NotNil(t, used.LastUsedAt, "the passkey's use is recorded")
	_, err = f.svc.FinishHashApproval(ctx, begun.ID, HashTaskApprovals, ffHashB, resp)
	require.ErrorIs(t, err, ErrNoHashApproval, "a ceremony is used once")

	// Late: the ceremony waits hashApprovalTTL.
	late, err := f.svc.BeginHashApproval(ctx, HashFamilyChange, ffHashA)
	require.NoError(t, err)
	resp, err = key.Get(late.Options, origin)
	require.NoError(t, err)
	f.now = f.now.Add(hashApprovalTTL)
	_, err = f.svc.FinishHashApproval(ctx, late.ID, HashFamilyChange, ffHashA, resp)
	require.ErrorIs(t, err, ErrNoHashApproval)
}

func TestFF6HashApproval_PasskeysOffAndRestricted(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	off := New(Config{DB: f.db})
	_, err := off.BeginHashApproval(ctx, HashFamilyChange, ffHashA)
	require.ErrorIs(t, err, ErrPasskeysOff)
	_, err = off.FinishHashApproval(ctx, "x", HashFamilyChange, ffHashA, nil)
	require.ErrorIs(t, err, ErrPasskeysOff)

	policy, err := access.New(config.PeerAuth{Owner: "owner", Restricted: config.BareRestricted("_example_agent")},
		func(n string) (access.Account, error) {
			if n == "owner" {
				return access.Account{UID: 501, Name: n}, nil
			}
			return access.Account{UID: 470, Name: n}, nil
		})
	require.NoError(t, err)
	view, ok := policy.PeerView(470)
	require.True(t, ok)
	restricted := access.WithView(ctx, view)
	_, err = f.svc.BeginHashApproval(restricted, HashFamilyChange, ffHashA)
	require.Error(t, err, "a restricted account approves nothing")
	_, err = f.svc.FinishHashApproval(restricted, "x", HashFamilyChange, ffHashA, nil)
	require.Error(t, err)
}
