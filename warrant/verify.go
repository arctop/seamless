package warrant

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/jcs"
)

// ErrVerifier is a Verifier that cannot judge anything: no audience, no
// catalog, no nonce store, or a catalog addressed to another executor.
var ErrVerifier = errors.New("warrant: the verifier is not configured")

// Verifier holds what an executor pins once and never fetches while it
// verifies: its own name, its catalogs, the owner's passkeys and SSH keys,
// and its store of spent nonces. A Verifier is safe for concurrent use when
// its NonceStore is.
type Verifier struct {
	// Audience is the executor's own name: a warrant addressed to any other
	// is refused.
	Audience string
	// Catalogs are the catalog versions the executor accepts (ParseCatalog):
	// usually one, its current catalog; an older version stays here for as
	// long as the executor still honors warrants made against it.
	Catalogs []*Catalog
	// Keys are the pinned passkeys (ParseKeys); nil accepts no passkey
	// proof.
	Keys *Keys
	// Signers are the allowed SSH signers (ParseSSHSigners); nil accepts no
	// SSHSIG proof.
	Signers *SSHSigners
	// Nonces is the executor's spent-nonce store. Required.
	Nonces NonceStore
	// Skew is the clock skew allowed on issued_at and expires_at; zero is
	// DefaultSkew.
	Skew time.Duration
}

// Request is one warrant to verify.
type Request struct {
	// Canonical is the warrant's canonical bytes (decoded from the base64url
	// Seamless hands out).
	Canonical []byte
	// Proof is the proof record's JSON; empty for an automatic warrant.
	Proof []byte
	// Now is the executor's clock.
	Now time.Time
}

// Verified is a warrant every check passed.
type Verified struct {
	Warrant *Warrant
	// Hash is the warrant's hash, computed here from its bytes.
	Hash [32]byte
	// Proof is the proof kind (ProofPasskey or ProofSSHSIG), "" for an
	// automatic warrant; Covers is what it signed (CoversWarrant or
	// CoversBatch).
	Proof  string
	Covers string
	// Batch and BatchHash are the signed batch, when Covers is CoversBatch.
	Batch     *Batch
	BatchHash [32]byte
	// Signer names the key that signed: a passkey's fingerprint, or an SSH
	// key's SHA256 fingerprint. SignerName is the passkey's label or the
	// allowed_signers principals.
	Signer     string
	SignerName string
	// SignCount is the authenticator's signature counter (a passkey's
	// authenticator data, a security key's SSHSIG counter): an executor may
	// require it to increase per key when it is not zero. Synced passkeys
	// always report 0.
	SignCount uint32
	// KeepNonceUntil is how long the executor keeps the nonce once it has
	// claimed the warrant: expires_at plus the skew.
	KeepNonceUntil time.Time
}

// HashHex is the warrant's hash in lowercase hex, the form the claim names.
func (v *Verified) HashHex() string { return hex.EncodeToString(v.Hash[:]) }

// The authenticator-data flags a passkey proof must carry.
const (
	flagUserPresent  = 0x01
	flagUserVerified = 0x04
)

// Verify runs the verification spec's checks 1 to 10 over one warrant, in
// order, and returns the first failure as a *Refusal with its Code:
//
//  1. bytes: strict, canonical, integers only (noncanonical)
//  2. hash: SHA-256 of the bytes, computed here
//  3. type: a seamless.warrant/1 with no unknown field (bad_type)
//  4. audience and catalog (wrong_audience, unknown_action, catalog_mismatch)
//  5. shape against the action (params_invalid)
//  6. time, with the skew, and a scope warrant's life against its renewal
//     period plus the action's grace (not_yet_valid, expired)
//  7. tier and proof kind (tier_not_accepted, bad_proof)
//  8. the challenge target: the warrant, or a batch listing it (not_in_batch)
//  9. the proof: a passkey assertion (unknown_credential, client_data,
//     wrong_challenge, wrong_origin, wrong_rp, flags, bad_signature) or an
//     SSHSIG signature (ssh_namespace, ssh_unlisted, bad_signature, flags)
//  10. nonce: not already spent (replayed)
//
// Verify only reads the nonce store. Once Verify returns, the executor
// claims the warrant from Seamless with its hash (Verified.HashHex), records
// the nonce (NonceStore.Spend) and acts only if both succeed. An error that
// is not a *Refusal (CodeOf returns "") is a local failure: an unusable
// Verifier or a nonce store that could not be read. Never act on any error.
func (v *Verifier) Verify(ctx context.Context, r Request) (*Verified, error) {
	if err := v.check(); err != nil {
		return nil, err
	}
	if r.Now.IsZero() {
		return nil, fmt.Errorf("%w: Request.Now is not set", ErrVerifier)
	}
	// 1 and 3. ParseWarrant reports check 1 before check 3, and check 2
	// needs nothing but the bytes.
	w, err := ParseWarrant(r.Canonical)
	if err != nil {
		return nil, err
	}
	// 2.
	out := &Verified{Warrant: w, Hash: Hash(r.Canonical), KeepNonceUntil: w.KeepNonceUntil(v.skew())}
	// 4.
	action, err := v.action(w)
	if err != nil {
		return nil, err
	}
	// 5.
	if err := shape(w, action); err != nil {
		return nil, err
	}
	// 6.
	if err := v.inTime(w, action, r.Now); err != nil {
		return nil, err
	}
	// 7.
	if w.Tier == TierAutomatic {
		if !action.Accepts(TierAutomatic) {
			return nil, refuse(CodeTierNotAccepted, "%s/%s does not accept automatic warrants (its tiers: %s)", w.Catalog, w.Action, strings.Join(action.Tiers, ", "))
		}
	} else {
		if err := v.signed(w, action, r, out); err != nil {
			return nil, err
		}
	}
	// 10.
	spent, err := v.Nonces.Spent(ctx, w.Nonce)
	if err != nil {
		return nil, fmt.Errorf("warrant: the nonce store: %w", err)
	}
	if spent {
		return nil, refuse(CodeReplayed, "the nonce %s is already spent", w.Nonce)
	}
	return out, nil
}

func (v *Verifier) check() error {
	switch {
	case v == nil || v.Audience == "":
		return fmt.Errorf("%w: no Audience", ErrVerifier)
	case len(v.Catalogs) == 0:
		return fmt.Errorf("%w: no catalog", ErrVerifier)
	case v.Nonces == nil:
		return fmt.Errorf("%w: no NonceStore", ErrVerifier)
	}
	for _, c := range v.Catalogs {
		if c == nil {
			return fmt.Errorf("%w: a nil catalog", ErrVerifier)
		}
		if c.Executor != v.Audience {
			return fmt.Errorf("%w: catalog %s is for executor %q, and this verifier is %q", ErrVerifier, c.Name, c.Executor, v.Audience)
		}
	}
	return nil
}

func (v *Verifier) skew() time.Duration {
	if v.Skew <= 0 {
		return DefaultSkew
	}
	return v.Skew
}

// action is check 4: the audience, then the catalog and action by name,
// then the catalog version by hash.
func (v *Verifier) action(w *Warrant) (*Action, error) {
	if w.Audience != v.Audience {
		return nil, refuse(CodeWrongAudience, "the warrant is for %q, and this executor is %q", w.Audience, v.Audience)
	}
	named := false
	for _, c := range v.Catalogs {
		if c.Name != w.Catalog {
			continue
		}
		if _, ok := c.Action(w.Action); ok {
			named = true
		}
	}
	if !named {
		return nil, refuse(CodeUnknownAction, "no local catalog %q holds an action %q", w.Catalog, w.Action)
	}
	for _, c := range v.Catalogs {
		if c.Name == w.Catalog && c.HashHex() == w.CatalogHash {
			a, ok := c.Action(w.Action)
			if !ok {
				return nil, refuse(CodeUnknownAction, "catalog %s at %s holds no action %q", w.Catalog, w.CatalogHash, w.Action)
			}
			return a, nil
		}
	}
	return nil, refuse(CodeCatalogMismatch, "catalog %s at %s is not a version this executor accepts", w.Catalog, w.CatalogHash)
}

// shape is check 5.
func shape(w *Warrant, a *Action) error {
	if w.Kind != a.Kind {
		return refuse(CodeParamsInvalid, "the warrant's kind is %s, and %s's is %s", w.Kind, a.Name, a.Kind)
	}
	if err := a.ValidateParams(w.Params); err != nil {
		return refuse(CodeParamsInvalid, "%v", err)
	}
	for _, f := range []struct {
		field string
		got   map[string]string
		want  []string
	}{{"target", w.Target, a.Target}, {"objects", w.Objects, a.Objects}} {
		got := slices.Sorted(maps.Keys(f.got))
		want := slices.Sorted(slices.Values(f.want))
		if !slices.Equal(got, want) {
			return refuse(CodeParamsInvalid, "%s has keys [%s], and %s declares [%s]", f.field, strings.Join(got, " "), a.Name, strings.Join(want, " "))
		}
	}
	if want := a.PreconditionIDs(); !slices.Equal(w.Preconditions, want) {
		return refuse(CodeParamsInvalid, "preconditions are [%s], and %s declares [%s]", strings.Join(w.Preconditions, " "), a.Name, strings.Join(want, " "))
	}
	return nil
}

// inTime is check 6.
func (v *Verifier) inTime(w *Warrant, a *Action, now time.Time) error {
	skew := v.skew()
	if w.IssuedAt.After(now.Add(skew)) {
		return refuse(CodeNotYetValid, "issued at %s, later than now (%s) plus %s", FormatTime(w.IssuedAt), FormatTime(now), skew)
	}
	if !now.Add(-skew).Before(w.ExpiresAt) {
		return refuse(CodeExpired, "expired at %s; now is %s, past it by more than %s", FormatTime(w.ExpiresAt), FormatTime(now), skew)
	}
	life := w.ExpiresAt.Sub(w.IssuedAt)
	if life > time.Duration(a.MaxTTLSeconds)*time.Second {
		return refuse(CodeExpired, "the warrant lives %s, longer than %s's max_ttl_s %d", life, a.Name, a.MaxTTLSeconds)
	}
	// A scope warrant lives its renewal period plus the action's grace, and
	// no longer: the owner signed a period, so bytes that claim more are
	// refused here even within max_ttl_s.
	if w.Kind == KindScope && w.Scope != nil {
		// In seconds: renewal_period_s may be as large as 2^53-1, which no
		// time.Duration holds.
		if most := w.Scope.RenewalPeriodS + a.RenewalGraceSeconds; int64(life/time.Second) > most {
			return refuse(CodeExpired, "the scope warrant lives %s, longer than its renewal_period_s %d plus %s's renewal_grace_s %d",
				life, w.Scope.RenewalPeriodS, a.Name, a.RenewalGraceSeconds)
		}
	}
	return nil
}

// signed is checks 7 (for tier signed), 8 and 9.
func (v *Verifier) signed(w *Warrant, a *Action, r Request, out *Verified) error {
	if len(bytes.TrimSpace(r.Proof)) == 0 {
		return refuse(CodeTierNotAccepted, "the warrant's tier is signed and it came with no proof")
	}
	p, err := ParseProof(r.Proof)
	if err != nil {
		return err
	}
	if !a.Accepts(p.Kind) {
		return refuse(CodeTierNotAccepted, "%s/%s does not accept %s proofs (its tiers: %s)", w.Catalog, w.Action, p.Kind, strings.Join(a.Tiers, ", "))
	}
	if p.Covers == CoversBatch && !a.Batchable {
		return refuse(CodeTierNotAccepted, "%s/%s is not batchable, and the proof signs a batch", w.Catalog, w.Action)
	}
	out.Proof, out.Covers = p.Kind, p.Covers
	// 8.
	challenge, message := out.Hash, r.Canonical
	if p.Covers == CoversBatch {
		b, err := ParseBatch(p.Batch)
		if err != nil {
			return err
		}
		if !b.Contains(out.HashHex()) {
			return refuse(CodeNotInBatch, "batch %s does not list this warrant's hash %s", b.ID, out.HashHex())
		}
		out.Batch, out.BatchHash = b, Hash(p.Batch)
		challenge, message = out.BatchHash, p.Batch
	}
	// 9.
	if p.Kind == ProofPasskey {
		return v.passkey(p, challenge, out)
	}
	return v.sshsig(p, message, out)
}

// passkey is check 9 for a WebAuthn assertion over challenge.
func (v *Verifier) passkey(p *Proof, challenge [32]byte, out *Verified) error {
	// a.
	pk, ok := v.Keys.passkey(p.CredentialID)
	if !ok {
		return refuse(CodeUnknownCredential, "credential %s is not a pinned passkey", b64(p.CredentialID))
	}
	// b.
	cd, err := jcs.Parse(p.ClientDataJSON)
	if err != nil {
		return refuse(CodeClientData, "clientDataJSON does not parse: %v", err)
	}
	c, ok := cd.(map[string]any)
	if !ok {
		return refuse(CodeClientData, "clientDataJSON is %s, not an object", jsonKind(cd))
	}
	if typ, _ := c["type"].(string); typ != "webauthn.get" {
		return refuse(CodeClientData, "clientDataJSON's type is %s, not \"webauthn.get\"", describe(c["type"]))
	}
	got, _ := c["challenge"].(string)
	if raw, err := unb64(got); err != nil || !bytes.Equal(raw, challenge[:]) {
		return refuse(CodeWrongChallenge, "the assertion was made over challenge %q, not %s", got, b64(challenge[:]))
	}
	origin, _ := c["origin"].(string)
	if !slices.Contains(v.Keys.Origins, origin) {
		return refuse(CodeWrongOrigin, "the assertion came from %s, which is not a pinned origin", describe(c["origin"]))
	}
	if co, present := c["crossOrigin"]; present && co != false {
		return refuse(CodeClientData, "clientDataJSON's crossOrigin is %v, not false", co)
	}
	if _, present := c["topOrigin"]; present {
		return refuse(CodeClientData, "clientDataJSON carries topOrigin: the ceremony ran in a frame of another site")
	}
	// c.
	ad := p.AuthenticatorData
	if rp := sha256.Sum256([]byte(v.Keys.RPID)); !bytes.Equal(ad[:32], rp[:]) {
		return refuse(CodeWrongRP, "the authenticator data names another relying party than %q", v.Keys.RPID)
	}
	if flags := ad[32]; flags&flagUserPresent == 0 || flags&flagUserVerified == 0 {
		return refuse(CodeFlags, "the authenticator data's flags are 0x%02x; user presence (0x01) and user verification (0x04) are both required", flags)
	}
	// d.
	cdHash := sha256.Sum256(p.ClientDataJSON)
	signed := append(append([]byte(nil), ad...), cdHash[:]...)
	if !verifyAssertion(pk, signed, p.Signature) {
		return refuse(CodeBadSignature, "the assertion's signature does not verify with passkey %s (%s)", pk.Fingerprint, pk.Name)
	}
	out.Signer, out.SignerName, out.SignCount = pk.Fingerprint, pk.Name, binary.BigEndian.Uint32(ad[33:37])
	return nil
}

// verifyAssertion checks sig over signed with the pinned key, by its
// algorithm.
func verifyAssertion(pk *Passkey, signed, sig []byte) bool {
	switch pub := pk.pub.(type) {
	case *ecdsa.PublicKey:
		digest := sha256.Sum256(signed)
		return pk.Alg == AlgES256 && ecdsa.VerifyASN1(pub, digest[:], sig)
	case ed25519.PublicKey:
		return pk.Alg == AlgEdDSA && ed25519.Verify(pub, signed, sig)
	case *rsa.PublicKey:
		digest := sha256.Sum256(signed)
		return pk.Alg == AlgRS256 && pub.N.BitLen() >= MinRSABits && rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig) == nil
	}
	return false
}

// sshsigPolicy is what an SSHSIG proof must meet: namespace seamless-warrant
// and, from a security key, flags 0x05 (touched and verified).
var sshsigPolicy = sshsig.Policy{
	Namespace:        Namespace,
	SecurityKeyFlags: sshsig.FlagUserPresence | sshsig.FlagUserVerification,
}

// sshsig is check 9 for an SSHSIG signature over message.
func (v *Verifier) sshsig(p *Proof, message []byte, out *Verified) error {
	sig, err := sshsig.ParseSignature([]byte(p.SSHSignature))
	if err != nil {
		return refuse(CodeBadSignature, "the SSHSIG signature does not parse: %v", err)
	}
	if sig.Namespace != Namespace {
		return refuse(CodeSSHNamespace, "the SSHSIG signature is for namespace %q, not %q", sig.Namespace, Namespace)
	}
	if v.Signers == nil {
		return refuse(CodeSSHUnlisted, "no SSH signer is pinned, and the proof is signed by %s", sig.Key.Fingerprint())
	}
	ok, err := sshsig.Verify(v.Signers.signers, sshsigPolicy, message, []byte(p.SSHSignature))
	switch {
	case errors.Is(err, sshsig.ErrUnlisted), errors.Is(err, sshsig.ErrNamespace):
		// The signature's own namespace is right (checked above), so this
		// is a key the file does not allow for it.
		return refuse(CodeSSHUnlisted, "%v", err)
	case errors.Is(err, sshsig.ErrFlags):
		return refuse(CodeFlags, "%v", err)
	case err != nil:
		return refuse(CodeBadSignature, "%v", err)
	}
	out.Signer, out.SignerName, out.SignCount = ok.Fingerprint, strings.Join(ok.Signer.Principals, ","), ok.Counter
	return nil
}
