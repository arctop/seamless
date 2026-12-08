package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/warrant"
)

// enrollTestApprover enrolls one credential through a minted code, as the
// console and the Touch ID app do.
func enrollTestApprover(t *testing.T, db *sql.DB, cred store.ApproverCredential, now time.Time) store.ApproverCredential {
	t.Helper()
	ctx := context.Background()
	code, _, err := store.MintEnrollCode(ctx, db, cred.Kind, store.ApproverKeyFingerprint(cred.PublicKey), now)
	require.NoError(t, err)
	stored, err := store.EnrollApprover(ctx, db, cred, code, now)
	require.NoError(t, err)
	return stored
}

func exportSeed(label string) []byte {
	s := sha256.Sum256([]byte("approvers export test: " + label))
	return s[:]
}

// `approvers export --warrants` prints the passkeys enrolled under the
// relying party the daemon serves, as a document package warrant parses,
// with fingerprints that are the ones Seamless shows -- and an executor that
// pins it verifies a warrant those passkeys signed.
func TestApprovers_ExportWarrants(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC)
	cfg := config.Defaults()
	cfg.Addr = "127.0.0.1:9123"
	rpID, origins := cfg.RelyingParty()
	require.Equal(t, "localhost", rpID)

	es, err := passkeytest.ES256Key(exportSeed("es256"))
	require.NoError(t, err)
	ed, err := passkeytest.EdDSAKey(exportSeed("eddsa"))
	require.NoError(t, err)
	p, ok := new(big.Int).SetString("c06fca7f0819871e78badf61d8dc6c9c42127e2b76b07f53213b95b7f7911677ce8c6709970ba9a40e8c4cec4bc991b2178654ee533350a2b63ad3a0e3d2f987d722f219df0ebfd3bd9da48f9e5e576b9da844baae8b98482cbe82db82d2cb81f0f3ebd50055c6a14fb70493ac604bc5fec799c16512c78e2e5a80a6bf6b8f27", 16)
	require.True(t, ok)
	q, ok := new(big.Int).SetString("c46d1d12b1e1ec1bca665fed867561e06cdc6f58e5e46cb0663506d389857d3fda257f4a81bf41a946724027d69ee5a6ffe333e50cd6ac5dc6201b019f2a0333a534ae47223b212a7e4c7b9dff3a0ffa78282a3d13711972c77205fe229e13924d7467c3f7435509ea074338012a39d38f26d2b7743d71105b09ade715abe6ff", 16)
	require.True(t, ok)
	rs, err := passkeytest.RS256Key(p, q)
	require.NoError(t, err)
	elsewhere, err := passkeytest.ES256Key(exportSeed("elsewhere"))
	require.NoError(t, err)
	unrecorded, err := passkeytest.EdDSAKey(exportSeed("unrecorded"))
	require.NoError(t, err)

	enroll := func(name string, k *passkeytest.Key, rp string) store.ApproverCredential {
		cose, err := k.COSEKey()
		require.NoError(t, err)
		return enrollTestApprover(t, db, store.ApproverCredential{
			Kind: store.ApproverPasskey, CredentialID: exportSeed("credential " + name)[:16], PublicKey: cose, Alg: k.Alg,
			Name: name, UserHandle: exportSeed("owner")[:16], RPID: rp,
		}, now)
	}
	laptop := enroll("example-laptop", es, rpID)
	key := enroll("example-security-key", ed, rpID)
	platform := enroll("example-platform", rs, rpID)
	enroll("example-elsewhere", elsewhere, "example.com")
	enroll("example-unrecorded", unrecorded, "")
	enrollTestApprover(t, db, store.ApproverCredential{
		Kind: store.ApproverTouchID, CredentialID: []byte("touch id key"), PublicKey: append([]byte{4}, make([]byte, 64)...),
		Name: "example-mac",
	}, now)

	var doc, notes bytes.Buffer
	cmd, err := parseApprovers([]string{"export", "--warrants"})
	require.NoError(t, err)
	require.NoError(t, cmd.runWith(ctx, db, cfg, unlockTerminal{out: &doc, errOut: &notes}, now, "linux"))

	keys, err := warrant.ParseKeys(doc.Bytes())
	require.NoError(t, err, doc.String())
	require.Equal(t, rpID, keys.RPID)
	require.Equal(t, origins, keys.Origins)
	require.Equal(t, now, keys.GeneratedAt)
	require.Len(t, keys.Passkeys, 3, "the passkeys under this relying party, and no Touch ID key")
	byName := map[string]warrant.Passkey{}
	for _, p := range keys.Passkeys {
		byName[p.Name] = p
	}
	for _, want := range []store.ApproverCredential{laptop, key, platform} {
		got, ok := byName[want.Name]
		require.True(t, ok, want.Name)
		require.Equal(t, want.CredentialID, got.CredentialID)
		require.Equal(t, want.PublicKey, got.COSEKey)
		require.Equal(t, want.Alg, got.Alg)
		require.Equal(t, store.ApproverKeyFingerprint(want.PublicKey), got.Fingerprint, "the fingerprint is the one Seamless shows")
		require.Equal(t, store.ApproverKeyFingerprint(want.PublicKey), warrant.KeyFingerprint(want.PublicKey))
		require.Contains(t, notes.String(), got.Fingerprint)
	}
	require.NotContains(t, doc.String(), "example-elsewhere")
	require.NotContains(t, doc.String(), "example-mac")
	require.Contains(t, notes.String(), "Left out 1 passkey(s) enrolled under another relying party")
	require.Contains(t, notes.String(), "Left out 1 passkey(s) enrolled before Seamless recorded relying parties")
	require.Contains(t, notes.String(), "seamlessd approvers list")

	// `approvers list` shows the same fingerprints, the owner's cross-check.
	var list bytes.Buffer
	require.NoError(t, approvers(ctx, db, cfg, &list, []string{"list"}, now))
	for _, p := range keys.Passkeys {
		require.Contains(t, list.String(), "key "+p.Fingerprint)
	}
	list.Reset()
	require.NoError(t, approvers(ctx, db, cfg, &list, []string{"list", "--json"}, now))
	require.Contains(t, list.String(), `"fingerprint": "`+keys.Passkeys[0].Fingerprint+`"`)

	// An executor that pins the export verifies what the passkey signed.
	catalog, err := warrant.ParseCatalog([]byte(`{"type":"seamless.warrant-catalog/1","name":"code-host","executor":"code-host",
		"description":"","actions":[{"name":"create_change","kind":"action","title":"Open a change request","description":"",
		"params":{"type":"object","properties":{},"additionalProperties":false},"target":[],"objects":[],"preconditions":[],
		"tiers":["passkey"],"batchable":false,"max_ttl_s":3600}]}`))
	require.NoError(t, err)
	w := &warrant.Warrant{
		ID: "01M9AWR4V00000000000000001", Kind: warrant.KindAction, Audience: "code-host", Catalog: "code-host",
		CatalogHash: catalog.HashHex(), Action: "create_change", Tier: warrant.TierSigned,
		IssuedAt: now, ExpiresAt: now.Add(time.Hour), Nonce: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		Requester: warrant.Requester{Principal: "_example_dispatcher", Session: "cc/example"},
	}
	canonical, err := w.Canonical()
	require.NoError(t, err)
	h := warrant.Hash(canonical)
	ad := passkeytest.AuthenticatorData(rpID, passkeytest.FlagUserPresent|passkeytest.FlagUserVerified, 0)
	cd := passkeytest.ClientDataJSON("webauthn.get", h[:], origins[0])
	sig, err := rs.Sign(ad, cd)
	require.NoError(t, err)
	proof, err := (&warrant.Proof{Kind: warrant.ProofPasskey, Covers: warrant.CoversWarrant, CredentialID: platform.CredentialID,
		AuthenticatorData: ad, ClientDataJSON: cd, Signature: sig}).Marshal()
	require.NoError(t, err)
	v := &warrant.Verifier{Audience: "code-host", Catalogs: []*warrant.Catalog{catalog}, Keys: keys, Nonces: &warrant.MemoryNonces{}}
	got, err := v.Verify(ctx, warrant.Request{Canonical: canonical, Proof: proof, Now: now.Add(time.Minute)})
	require.NoError(t, err)
	require.Equal(t, store.ApproverKeyFingerprint(platform.PublicKey), got.Signer)
}

func TestApprovers_ExportArguments(t *testing.T) {
	for _, bad := range [][]string{{"export"}, {"export", "--json"}, {"export", "--warrants", "x"}, {"export", "--warrants", "--warrants"}} {
		_, err := parseApprovers(bad)
		require.ErrorContains(t, err, "export takes --warrants", "%v", bad)
	}
	_, err := parseApprovers([]string{"export", "--warrants"})
	require.NoError(t, err)
}

// With no passkey under the relying party, the export is a valid document
// listing none, and the note says what that means.
func TestApprovers_ExportNone(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	var doc, notes bytes.Buffer
	require.NoError(t, approversExport(ctx, db, config.Defaults(), &doc, &notes, time.Now()))
	keys, err := warrant.ParseKeys(doc.Bytes())
	require.NoError(t, err)
	require.Empty(t, keys.Passkeys)
	require.Contains(t, notes.String(), "accepts no passkey proof")
}
