package warrant

import (
	"errors"
	"fmt"
)

// Code is why Verify refused a warrant: one fixed word an executor can log,
// count and report in its refused receipt.
type Code string

// The refusal codes, in the order Verify's checks can produce them. The
// verification spec (docs: "Verify a warrant (for executors)") names the
// same words.
const (
	// CodeNoncanonical: the bytes are not one strict RFC 8785 form (invalid
	// UTF-8, a duplicate name, a lone surrogate, a number that is not an
	// integer within +-(2^53-1), whitespace, member order, an escape JCS does
	// not make), or are larger than MaxCanonicalBytes. Also a batch's bytes.
	CodeNoncanonical Code = "noncanonical"
	// CodeBadType: the bytes are canonical JSON but not a seamless.warrant/1
	// (or, under a batch proof, seamless.warrant-batch/1): another type, an
	// unknown or missing field, a field of the wrong JSON type, or a value
	// outside its rules.
	CodeBadType Code = "bad_type"
	// CodeWrongAudience: the warrant is addressed to another executor.
	CodeWrongAudience Code = "wrong_audience"
	// CodeUnknownAction: the executor has no catalog of that name holding
	// that action.
	CodeUnknownAction Code = "unknown_action"
	// CodeCatalogMismatch: the warrant was made against a catalog version
	// (catalog_hash) the executor does not accept.
	CodeCatalogMismatch Code = "catalog_mismatch"
	// CodeParamsInvalid: the warrant does not match its action: its kind,
	// params against the parameter schema, its target or objects keys, or its
	// preconditions.
	CodeParamsInvalid Code = "params_invalid"
	// CodeNotYetValid: issued_at is later than now plus the skew.
	CodeNotYetValid Code = "not_yet_valid"
	// CodeExpired: expires_at is not later than now minus the skew, or the
	// warrant claims a longer life than the action's max_ttl_s.
	CodeExpired Code = "expired"
	// CodeTierNotAccepted: the action does not accept this way of approving
	// it: automatic for an action that does not list automatic, a signed
	// warrant with no proof, a proof kind the action does not list, or a
	// batch proof for an action that is not batchable.
	CodeTierNotAccepted Code = "tier_not_accepted"
	// CodeBadProof: the proof record is not a seamless.warrant-proof/1 this
	// package reads: not JSON, an unknown or missing field, invalid
	// base64url, or authenticator data shorter than 37 bytes.
	CodeBadProof Code = "bad_proof"
	// CodeNotInBatch: the batch the proof signs does not list this
	// warrant's hash.
	CodeNotInBatch Code = "not_in_batch"
	// CodeUnknownCredential: the passkey that signed is not pinned.
	CodeUnknownCredential Code = "unknown_credential"
	// CodeClientData: clientDataJSON is not an assertion made for this
	// purpose: not JSON, type is not webauthn.get, crossOrigin is not false,
	// or topOrigin is present.
	CodeClientData Code = "client_data"
	// CodeWrongChallenge: the assertion was made over another challenge:
	// another warrant, or another batch.
	CodeWrongChallenge Code = "wrong_challenge"
	// CodeWrongOrigin: the assertion came from an origin that is not pinned.
	CodeWrongOrigin Code = "wrong_origin"
	// CodeWrongRP: the authenticator data names another relying party.
	CodeWrongRP Code = "wrong_rp"
	// CodeFlags: the authenticator did not report both user presence (0x01)
	// and user verification (0x04): a passkey's authenticator data, or a
	// security key's SSHSIG flags.
	CodeFlags Code = "flags"
	// CodeBadSignature: the signature does not verify over the message with
	// the pinned key, or an SSHSIG signature does not parse.
	CodeBadSignature Code = "bad_signature"
	// CodeSSHNamespace: the SSHSIG signature was made for another namespace
	// than seamless-warrant.
	CodeSSHNamespace Code = "ssh_namespace"
	// CodeSSHUnlisted: the SSHSIG key is not in the allowed_signers file, or
	// is listed only for other namespaces.
	CodeSSHUnlisted Code = "ssh_unlisted"
	// CodeReplayed: the warrant's nonce is already in the executor's spent
	// store.
	CodeReplayed Code = "replayed"
)

// Codes lists every refusal code, in check order.
var Codes = []Code{
	CodeNoncanonical, CodeBadType, CodeWrongAudience, CodeUnknownAction, CodeCatalogMismatch,
	CodeParamsInvalid, CodeNotYetValid, CodeExpired, CodeTierNotAccepted, CodeBadProof,
	CodeNotInBatch, CodeUnknownCredential, CodeClientData, CodeWrongChallenge, CodeWrongOrigin,
	CodeWrongRP, CodeFlags, CodeBadSignature, CodeSSHNamespace, CodeSSHUnlisted, CodeReplayed,
}

// Refusal is a warrant refused by one of the checks: its Code, and a detail
// for a person. An executor reports the code; the detail may quote parts of
// the warrant and is for its own log.
type Refusal struct {
	Code   Code
	Detail string
}

func (r *Refusal) Error() string {
	if r.Detail == "" {
		return "warrant refused: " + string(r.Code)
	}
	return "warrant refused: " + string(r.Code) + ": " + r.Detail
}

// refuse builds a Refusal.
func refuse(code Code, format string, args ...any) *Refusal {
	return &Refusal{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// CodeOf is the refusal code err carries, or "" when err is nil or not a
// refusal (a local failure, such as a nonce store that could not be read:
// the executor does not act on that either, but the warrant was not judged).
func CodeOf(err error) Code {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}
