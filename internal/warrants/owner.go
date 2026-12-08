package warrants

// The owner's side (WR3's console calls these): decline and revoke, batches,
// the two proof kinds, and the switch of an automatic action back to the
// signed tier. None of them checks a principal -- the console is the owner's,
// behind its own sign-in -- and each refuses what the lifecycle (WR1 section
// 3) does not allow, in its own words.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/warrant"
)

// ErrBadProof is a proof Seamless will not store: it does not parse, is for
// another namespace or other bytes, its key is not one warrants.ssh_signers
// allows, or its kind is not one the warrant accepts. The message says which,
// and carries warrant's bad_proof code where the record itself is at fault.
var ErrBadProof = errors.New("warrants: proof refused")

// Owner is the owner's actor on a transition; by names how the owner acted
// (a passkey credential's id, an SSH key's fingerprint, "console").
func Owner(by string) store.WarrantActor {
	return store.WarrantActor{Kind: store.WarrantByOwner, ID: by}
}

// Decline declines a requested warrant: the owner will not sign it. Its
// requester is told.
func (s *Service) Decline(ctx context.Context, id, by string) (store.Warrant, error) {
	w, err := store.TransitionWarrant(ctx, s.cfg.DB, id, []string{store.WarrantRequested}, store.WarrantDeclined, Owner(by), "", s.now())
	if err != nil {
		return w, s.stateWords(err, w, "decline", "a requested warrant")
	}
	s.record(ctx, core.EventWarrantDeclined, w, nil)
	return w, nil
}

// Revoke revokes a signed warrant before any claim: its executor will find
// it no longer claimable. Its requester is told. A claimed warrant cannot be
// revoked; its executor may already be acting on it.
func (s *Service) Revoke(ctx context.Context, id, by string) (store.Warrant, error) {
	w, err := store.TransitionWarrant(ctx, s.cfg.DB, id, []string{store.WarrantSigned}, store.WarrantRevoked, Owner(by), "", s.now())
	if err != nil {
		return w, s.stateWords(err, w, "revoke", "a signed warrant no executor has claimed")
	}
	s.record(ctx, core.EventWarrantRevoked, w, nil)
	return w, nil
}

func (s *Service) stateWords(err error, w store.Warrant, verb, only string) error {
	switch {
	case errors.Is(err, store.ErrWarrantNotFound):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case errors.Is(err, store.ErrWarrantState) && w.ClaimedBy != "":
		return fmt.Errorf("%w: warrant %s was claimed by %s: once claimed, no one changes it", ErrInvalid, w.ID, w.ClaimedBy)
	case errors.Is(err, store.ErrWarrantState):
		return fmt.Errorf("%w: warrant %s is %s: only %s can be %s", ErrInvalid, w.ID, w.State, only, pastTense(verb))
	}
	return err
}

func pastTense(verb string) string {
	switch verb {
	case "decline":
		return "declined"
	case "revoke":
		return "revoked"
	}
	return verb + "ed"
}

// Target names what one proof covers: one warrant, or one batch (exactly one
// of the two).
type Target struct {
	Warrant string
	Batch   string
}

// target is a proof's target resolved: what it covers, the bytes a signature
// is over (the warrant's or the batch's canonical bytes), and the warrants it
// would sign.
type target struct {
	covers  string
	message []byte
	batch   []byte // the batch's canonical bytes, for a batch proof
	members []store.Warrant
}

// resolve loads t and checks every warrant it covers is waiting for a
// signature and accepts kind.
func (s *Service) resolve(ctx context.Context, t Target, kind string) (target, error) {
	if (t.Warrant == "") == (t.Batch == "") {
		return target{}, fmt.Errorf("%w: a proof covers one warrant or one batch", ErrInvalid)
	}
	var out target
	if t.Warrant != "" {
		w, ok, err := store.WarrantByID(ctx, s.cfg.DB, t.Warrant)
		if err != nil {
			return target{}, err
		}
		if !ok {
			return target{}, fmt.Errorf("%w: %s", ErrNotFound, t.Warrant)
		}
		out = target{covers: warrant.CoversWarrant, message: w.Canonical, members: []store.Warrant{w}}
	} else {
		b, ok, err := store.WarrantBatchByID(ctx, s.cfg.DB, t.Batch)
		if err != nil {
			return target{}, err
		}
		if !ok {
			return target{}, fmt.Errorf("%w: no batch %s", ErrNotFound, t.Batch)
		}
		parsed, err := warrant.ParseBatch(b.Canonical)
		if err != nil {
			return target{}, fmt.Errorf("warrants: stored batch %s: %w", b.ID, err)
		}
		out = target{covers: warrant.CoversBatch, message: b.Canonical, batch: b.Canonical}
		for _, h := range parsed.Warrants {
			w, ok, err := store.WarrantByHash(ctx, s.cfg.DB, h)
			if err != nil {
				return target{}, err
			}
			if !ok {
				return target{}, fmt.Errorf("warrants: batch %s lists %s, which is no warrant", b.ID, h)
			}
			out.members = append(out.members, w)
		}
	}
	now := s.now()
	for _, w := range out.members {
		if err := s.signable(ctx, w, now, kind); err != nil {
			return target{}, err
		}
	}
	return out, nil
}

// signable checks that w waits for a signature (requested, signed tier,
// unexpired) and that its action accepts a proof of kind under the owner's
// tier ("" checks no kind).
func (s *Service) signable(ctx context.Context, w store.Warrant, now time.Time, kind string) error {
	switch {
	case w.State != store.WarrantRequested:
		return fmt.Errorf("%w: warrant %s is %s: only a requested warrant is signed", ErrInvalid, w.ID, w.State)
	case w.Tier != store.WarrantTierSigned:
		return fmt.Errorf("%w: warrant %s is at the %s tier, which takes no signature", ErrInvalid, w.ID, w.Tier)
	case !now.Before(w.ExpiresAt):
		return fmt.Errorf("%w: warrant %s expired at %s", ErrInvalid, w.ID, core.FormatTime(w.ExpiresAt))
	}
	if kind == "" {
		return nil
	}
	a, err := s.actionOf(ctx, w)
	if err != nil {
		return err
	}
	tier, err := s.configTier(ctx, w.Catalog, w.Action)
	if err != nil {
		return err
	}
	if kinds := proofKinds(a, tier); !slices.Contains(kinds, kind) {
		return fmt.Errorf("%w: %s/%s (warrant %s) accepts proofs of kind [%s], not %s", ErrBadProof, w.Catalog, w.Action, w.ID,
			joinOr(kinds), kind)
	}
	return nil
}

// actionOf is w's action in the catalog version it was made against.
func (s *Service) actionOf(ctx context.Context, w store.Warrant) (*warrant.Action, error) {
	row, ok, err := store.WarrantCatalogByHash(ctx, s.cfg.DB, w.CatalogHash)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("warrants: warrant %s names catalog version %s, which is not recorded", w.ID, w.CatalogHash)
	}
	cat, err := warrant.ParseCatalog(row.Canonical)
	if err != nil {
		return nil, fmt.Errorf("warrants: stored catalog %s: %w", row.Name, err)
	}
	a, ok := cat.Action(w.Action)
	if !ok {
		return nil, fmt.Errorf("warrants: catalog %s declares no action %s", row.Name, w.Action)
	}
	return a, nil
}

func joinOr(kinds []string) string {
	if len(kinds) == 0 {
		return "none"
	}
	out := kinds[0]
	for _, k := range kinds[1:] {
		out += ", " + k
	}
	return out
}

// CreateBatch makes a batch of the requested signed-tier warrants ids, for
// one signature over them all (WR1 section 6): 1 to warrants.max_batch of
// them, each batchable in its catalog, none a renewal, no duplicates. It
// answers the batch, whose canonical bytes the owner signs (its hash is the
// passkey challenge; an SSHSIG signs the bytes themselves).
func (s *Service) CreateBatch(ctx context.Context, ids []string) (store.WarrantBatch, error) {
	if len(ids) == 0 || len(ids) > s.cfg.Warrants.MaxBatch {
		return store.WarrantBatch{}, fmt.Errorf("%w: a batch holds 1 to %d warrants (warrants.max_batch), not %d", ErrInvalid,
			s.cfg.Warrants.MaxBatch, len(ids))
	}
	now := s.now()
	hashes := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return store.WarrantBatch{}, fmt.Errorf("%w: warrant %s is listed twice", ErrInvalid, id)
		}
		seen[id] = true
		w, ok, err := store.WarrantByID(ctx, s.cfg.DB, id)
		if err != nil {
			return store.WarrantBatch{}, err
		}
		if !ok {
			return store.WarrantBatch{}, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		if err := s.signable(ctx, w, now, ""); err != nil {
			return store.WarrantBatch{}, err
		}
		if w.Renews != "" {
			return store.WarrantBatch{}, fmt.Errorf("%w: warrant %s renews a scope warrant: a renewal is signed alone", ErrInvalid, id)
		}
		a, err := s.actionOf(ctx, w)
		if err != nil {
			return store.WarrantBatch{}, err
		}
		if !a.Batchable {
			return store.WarrantBatch{}, fmt.Errorf("%w: %s/%s (warrant %s) is not batchable in its catalog: sign it alone", ErrInvalid,
				w.Catalog, w.Action, id)
		}
		hashes = append(hashes, w.Hash)
	}
	id, err := core.NewID()
	if err != nil {
		return store.WarrantBatch{}, err
	}
	b := &warrant.Batch{ID: id, IssuedAt: now.Truncate(time.Second), Warrants: hashes}
	canonical, err := b.Canonical()
	if err != nil {
		return store.WarrantBatch{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	row := store.WarrantBatch{ID: id, Hash: warrant.HashHex(canonical), Canonical: canonical, CreatedAt: now}
	if err := store.InsertWarrantBatch(ctx, s.cfg.DB, row); err != nil {
		return store.WarrantBatch{}, err
	}
	return row, nil
}

// sshsigPolicy is what an SSHSIG proof must meet before Seamless stores it,
// the same an executor requires (warrant's verifier): namespace
// seamless-warrant and, from a security key, flags 0x05 (touched and
// verified).
var sshsigPolicy = sshsig.Policy{Namespace: warrant.Namespace, SecurityKeyFlags: sshsig.FlagUserPresence | sshsig.FlagUserVerification}

// AttachSSHSig stores an external SSHSIG proof -- `ssh-keygen -Y sign -n
// seamless-warrant` over the warrant's (or the batch's) canonical bytes --
// and signs what it covers, all or nothing (WR1 section 6). The signature
// must parse, name the namespace, and verify over those bytes; with
// warrants.ssh_signers set, its key must be one the file allows (the proof is
// then recorded verified), and without it the proof is recorded as checked
// for format only. Executors verify every proof themselves either way.
func (s *Service) AttachSSHSig(ctx context.Context, t Target, armored []byte) ([]store.Warrant, error) {
	armored = bytes.TrimSpace(armored)
	sig, err := sshsig.ParseSignature(armored)
	if err != nil {
		return nil, fmt.Errorf("%w (%s): the SSHSIG signature does not parse: %w", ErrBadProof, warrant.CodeBadProof, err)
	}
	if sig.Namespace != warrant.Namespace {
		return nil, fmt.Errorf("%w (%s): the signature is for namespace %q; sign with ssh-keygen -Y sign -n %s", ErrBadProof,
			warrant.CodeSSHNamespace, sig.Namespace, warrant.Namespace)
	}
	tg, err := s.resolve(ctx, t, warrant.ProofSSHSIG)
	if err != nil {
		return nil, err
	}
	// The signature over these bytes, under its own key: a signature of
	// another file, or of altered bytes, is refused here and not stored.
	if _, err := sshsig.Verify([]sshsig.Signer{{Key: sig.Key}}, sshsigPolicy, tg.message, armored); err != nil {
		return nil, fmt.Errorf("%w (%s): the signature does not verify over %s's canonical bytes: %w", ErrBadProof,
			warrant.CodeBadSignature, coversWords(tg), err)
	}
	checked := store.WarrantProofFormat
	if len(s.signers) > 0 {
		if _, err := sshsig.Verify(s.signers, sshsigPolicy, tg.message, armored); err != nil {
			return nil, fmt.Errorf("%w (%s): warrants.ssh_signers does not allow the signing key %s: %w", ErrBadProof,
				warrant.CodeSSHUnlisted, sig.Key.Fingerprint(), err)
		}
		checked = store.WarrantProofVerified
	}
	p := &warrant.Proof{Kind: warrant.ProofSSHSIG, Covers: tg.covers, Batch: tg.batch, SSHSignature: string(armored)}
	return s.sign(ctx, t, tg, p, sig.Key.Fingerprint(), checked)
}

// PasskeyAssertion is a WebAuthn assertion's raw parts, as the browser
// returned them (PublicKeyCredential.toJSON(), base64url decoded).
type PasskeyAssertion struct {
	CredentialID      []byte
	AuthenticatorData []byte
	ClientDataJSON    []byte
	Signature         []byte
}

// AssertionFromJSON reads a browser's assertion response, the JSON of
// PublicKeyCredential.toJSON(), into its raw parts (warrant.ProofFromAssertion's
// reading of it).
func AssertionFromJSON(responseJSON []byte) (PasskeyAssertion, error) {
	p, err := warrant.ProofFromAssertion(responseJSON, warrant.CoversWarrant, nil)
	if err != nil {
		return PasskeyAssertion{}, fmt.Errorf("%w (%s): %w", ErrBadProof, warrant.CodeBadProof, err)
	}
	return PasskeyAssertion{CredentialID: p.CredentialID, AuthenticatorData: p.AuthenticatorData,
		ClientDataJSON: p.ClientDataJSON, Signature: p.Signature}, nil
}

// Challenge is the WebAuthn challenge the owner's passkey signs for t: the
// SHA-256 of the warrant's (or the batch's) canonical bytes. WR3's ceremony
// asks for an assertion over exactly these 32 bytes.
func (s *Service) Challenge(ctx context.Context, t Target) ([32]byte, error) {
	tg, err := s.resolve(ctx, t, warrant.ProofPasskey)
	if err != nil {
		return [32]byte{}, err
	}
	return warrant.Hash(tg.message), nil
}

// AttachPasskeyProof stores a passkey proof and signs what it covers, all or
// nothing. The caller -- the console's warrant ceremony (WR3) -- has already
// verified the assertion against the enrolled approver credential
// approverCredential (its signature, rpId, origin, flags and counter), so
// the proof is recorded verified. This checks what it can without the key:
// the assertion is a webauthn.get over the target's hash (Challenge), its
// shape is a proof record's, and every warrant it covers accepts passkey
// proofs.
func (s *Service) AttachPasskeyProof(ctx context.Context, t Target, approverCredential string, a PasskeyAssertion) ([]store.Warrant, error) {
	if approverCredential == "" {
		return nil, fmt.Errorf("%w: a passkey proof names the approver credential that verified it", ErrBadProof)
	}
	tg, err := s.resolve(ctx, t, warrant.ProofPasskey)
	if err != nil {
		return nil, err
	}
	var cd struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(a.ClientDataJSON, &cd); err != nil {
		return nil, fmt.Errorf("%w (%s): the client data does not parse: %w", ErrBadProof, warrant.CodeBadProof, err)
	}
	want := warrant.Hash(tg.message)
	got, err := base64.RawURLEncoding.DecodeString(cd.Challenge)
	switch {
	case cd.Type != "webauthn.get":
		return nil, fmt.Errorf("%w (%s): the client data's type is %q, not webauthn.get", ErrBadProof, warrant.CodeBadProof, cd.Type)
	case err != nil || !bytes.Equal(got, want[:]):
		return nil, fmt.Errorf("%w (%s): the assertion was made over another challenge than %s's hash", ErrBadProof,
			warrant.CodeWrongChallenge, coversWords(tg))
	}
	p := &warrant.Proof{Kind: warrant.ProofPasskey, Covers: tg.covers, Batch: tg.batch, CredentialID: a.CredentialID,
		AuthenticatorData: a.AuthenticatorData, ClientDataJSON: a.ClientDataJSON, Signature: a.Signature}
	return s.sign(ctx, t, tg, p, approverCredential, store.WarrantProofVerified)
}

// sign stores proof p for tg and moves what it covers to signed.
func (s *Service) sign(ctx context.Context, t Target, tg target, p *warrant.Proof, credential, checked string) ([]store.Warrant, error) {
	record, err := p.Marshal()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadProof, err)
	}
	// The record as an executor will read it: what does not parse back is
	// not stored.
	if _, err := warrant.ParseProof(record); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadProof, err)
	}
	ids := make([]string, len(tg.members))
	for i, w := range tg.members {
		ids[i] = w.ID
	}
	signed, err := store.SignWarrants(ctx, s.cfg.DB, store.WarrantProof{Warrant: t.Warrant, Batch: t.Batch, Kind: p.Kind,
		Credential: credential, Proof: record, Checked: checked, AddedAt: s.now()}, ids, Owner(credential))
	if err != nil {
		return nil, fmt.Errorf("warrants: sign: %w", err)
	}
	for _, w := range signed {
		payload := map[string]any{"tier": w.Tier, "executor": w.Executor}
		if w.Batch != "" {
			payload["batch"] = w.Batch
		}
		s.record(ctx, core.EventWarrantSigned, w, payload)
	}
	s.recordRenewals(ctx, signed) // WR5: warrant.renewed (renewal.go)
	return signed, nil
}

func coversWords(tg target) string {
	if tg.covers == warrant.CoversBatch {
		return "the batch"
	}
	return "the warrant"
}

// SignedActions lists the "catalog/action" names the owner moved back to the
// signed tier from the console.
func (s *Service) SignedActions(ctx context.Context) ([]string, error) {
	return store.WarrantSignedActions(ctx, s.cfg.DB)
}

// SwitchToSigned moves catalog/action back to the signed tier (WR1 Q1): it
// stays signed whatever warrants.tiers says until the owner clears the switch
// (ClearSignedSwitch), and every requested warrant of it at the automatic
// tier that no executor has claimed is reissued at the signed tier
// (Reconcile). It answers the reissued warrants.
func (s *Service) SwitchToSigned(ctx context.Context, catalog, action string) ([]store.Warrant, error) {
	if !config.ValidWarrantName(catalog) || !config.ValidWarrantAction(action) {
		return nil, fmt.Errorf("%w: %s/%s is not a catalog and action name", ErrInvalid, catalog, action)
	}
	list, err := store.WarrantSignedActions(ctx, s.cfg.DB)
	if err != nil {
		return nil, err
	}
	if key := catalog + "/" + action; !slices.Contains(list, key) {
		if err := store.SetWarrantSignedActions(ctx, s.cfg.DB, append(list, key)); err != nil {
			return nil, err
		}
	}
	return s.Reconcile(ctx)
}

// ClearSignedSwitch undoes SwitchToSigned for catalog/action: warrants.tiers
// decides its tier again, for warrants filed from now on.
func (s *Service) ClearSignedSwitch(ctx context.Context, catalog, action string) error {
	list, err := store.WarrantSignedActions(ctx, s.cfg.DB)
	if err != nil {
		return err
	}
	key := catalog + "/" + action
	return store.SetWarrantSignedActions(ctx, s.cfg.DB, slices.DeleteFunc(list, func(k string) bool { return k == key }))
}

// Reconcile reissues at the signed tier every unclaimed requested warrant at
// the automatic tier whose action the owner's tier no longer runs unsigned
// (a console switch, or warrants.tiers changed since it was filed): a new
// warrant with the same request, a new id, nonce and issue time, and the
// same expiry, superseding the old (reason tier_switched; its requester is
// told). serve runs it at startup. It answers the reissued warrants.
func (s *Service) Reconcile(ctx context.Context) ([]store.Warrant, error) {
	rows, err := store.ListWarrants(ctx, s.cfg.DB, store.WarrantFilter{States: []string{store.WarrantRequested}, Limit: -1})
	if err != nil {
		return nil, err
	}
	var out []store.Warrant
	now := s.now()
	for _, old := range rows {
		if old.Tier != store.WarrantTierAutomatic || old.ClaimedBy != "" {
			continue
		}
		tier, err := s.configTier(ctx, old.Catalog, old.Action)
		if err != nil {
			return out, err
		}
		if tier == config.WarrantTierAutomatic {
			continue
		}
		if !now.Add(time.Second).Before(old.ExpiresAt) {
			continue // about to expire: the sweep settles it
		}
		w, err := s.reissue(ctx, old, now)
		if errors.Is(err, store.ErrWarrantState) {
			continue // claimed or settled meanwhile: nothing to reissue
		}
		if err != nil {
			return out, err
		}
		out = append(out, w)
	}
	return out, nil
}

// reissue writes old again at the signed tier and supersedes old with it.
func (s *Service) reissue(ctx context.Context, old store.Warrant, now time.Time) (store.Warrant, error) {
	w, err := warrant.ParseWarrant(old.Canonical)
	if err != nil {
		return store.Warrant{}, fmt.Errorf("warrants: stored warrant %s: %w", old.ID, err)
	}
	id, err := core.NewID()
	if err != nil {
		return store.Warrant{}, err
	}
	nonce, err := newNonce()
	if err != nil {
		return store.Warrant{}, err
	}
	if w.Chain == old.ID {
		// A chain's first warrant names itself; its reissue takes its place.
		w.Chain = id
	}
	w.ID, w.Nonce, w.Tier, w.IssuedAt = id, nonce, warrant.TierSigned, now.Truncate(time.Second)
	canonical, err := w.Canonical()
	if err != nil {
		return store.Warrant{}, fmt.Errorf("warrants: reissue %s: %w", old.ID, err)
	}
	rec := old
	rec.ID, rec.Hash, rec.Canonical, rec.Tier, rec.Chain = id, warrant.HashHex(canonical), canonical, warrant.TierSigned, w.Chain
	rec.State, rec.CreatedAt, rec.Batch, rec.ClaimedBy, rec.ClaimedAt = store.WarrantRequested, w.IssuedAt, "", "", nil
	rec.ReissueOf, rec.UpdatedAt = old.ID, w.IssuedAt
	by := store.WarrantActor{Kind: store.WarrantBySeamless, ID: "tier"}
	if _, err := store.ReplaceWarrant(ctx, s.cfg.DB, old.ID, []string{store.WarrantRequested}, rec, by,
		store.WarrantReasonTierSwitched); err != nil {
		return store.Warrant{}, err
	}
	s.record(ctx, core.EventWarrantSuperseded, old, map[string]any{"warrant_reason": store.WarrantReasonTierSwitched})
	s.record(ctx, core.EventWarrantRequested, rec, map[string]any{"tier": rec.Tier, "executor": rec.Executor,
		"state": rec.State, "warrant_reason": store.WarrantReasonTierSwitched})
	return rec, nil
}
