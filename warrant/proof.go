package warrant

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/jcs"
)

// MaxProofBytes bounds a proof record. A batch proof carries the batch's
// canonical bytes in base64url, so it is the larger kind.
const MaxProofBytes = 256 << 10

// Proof is a proof record (seamless.warrant-proof/1): what an executor
// receives beside a signed warrant's canonical bytes. It is transport, not
// signed itself: every part of it is checked against the warrant, the
// pinned keys and the signature it carries.
type Proof struct {
	Kind   string // ProofPasskey or ProofSSHSIG
	Covers string // CoversWarrant or CoversBatch
	// Batch is the batch's canonical bytes, when Covers is CoversBatch.
	Batch []byte

	// A passkey assertion's raw parts.
	CredentialID      []byte
	AuthenticatorData []byte
	ClientDataJSON    []byte
	Signature         []byte

	// An SSHSIG signature, armored as ssh-keygen -Y sign writes it.
	SSHSignature string
}

var proofFields = map[string]map[string]bool{
	ProofPasskey: {"type": true, "kind": true, "covers": true, "batch": false,
		"credential_id": true, "authenticator_data": true, "client_data_json": true, "signature": true},
	ProofSSHSIG: {"type": true, "kind": true, "covers": true, "batch": false, "signature": true},
}

// minAuthenticatorData is the shortest authenticator data: the rpIdHash
// (32 bytes), the flags (1) and the signature counter (4).
const minAuthenticatorData = 37

// ParseProof parses a proof record strictly; the error is a *Refusal with
// CodeBadProof.
func ParseProof(data []byte) (*Proof, error) {
	if len(data) > MaxProofBytes {
		return nil, refuse(CodeBadProof, "the proof record is %d bytes, over %d", len(data), MaxProofBytes)
	}
	v, err := jcs.Parse(data)
	if err != nil {
		return nil, refuse(CodeBadProof, "the proof record does not parse: %v", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse(CodeBadProof, "the proof record is %s, not an object", jsonKind(v))
	}
	if t, _ := m["type"].(string); t != TypeProof {
		return nil, refuse(CodeBadProof, "the proof record's type is %s, not %q", describe(m["type"]), TypeProof)
	}
	kind, _ := m["kind"].(string)
	spec, ok := proofFields[kind]
	if !ok {
		return nil, refuse(CodeBadProof, "the proof's kind is %s, not passkey or sshsig", describe(m["kind"]))
	}
	o := openObj(m, "proof", CodeBadProof, spec)
	p := &Proof{Kind: kind, Covers: o.oneOf("covers", CoversWarrant, CoversBatch)}
	if o.err != nil {
		return nil, o.err
	}
	binary := func(field string) []byte {
		s := o.str(field)
		if o.err != nil {
			return nil
		}
		b, err := unb64(s)
		if err != nil {
			o.fail("proof.%s is %v", field, err)
		}
		return b
	}
	switch {
	case p.Covers == CoversBatch && !o.has("batch"):
		o.fail("a proof that covers a batch carries the batch's bytes (batch)")
	case p.Covers == CoversWarrant && o.has("batch"):
		o.fail("a proof that covers the warrant carries no batch")
	case p.Covers == CoversBatch:
		p.Batch = binary("batch")
	}
	if kind == ProofPasskey {
		p.CredentialID = binary("credential_id")
		p.AuthenticatorData = binary("authenticator_data")
		p.ClientDataJSON = binary("client_data_json")
		p.Signature = binary("signature")
		if o.err == nil && len(p.AuthenticatorData) < minAuthenticatorData {
			o.fail("the authenticator data is %d bytes, shorter than %d", len(p.AuthenticatorData), minAuthenticatorData)
		}
		if o.err == nil && len(p.CredentialID) == 0 {
			o.fail("the credential id is empty")
		}
	} else {
		p.SSHSignature = o.str("signature")
	}
	if o.err != nil {
		return nil, o.err
	}
	return p, nil
}

// ProofFromAssertion builds a passkey proof record from a browser's
// assertion response, the JSON of PublicKeyCredential.toJSON() after
// navigator.credentials.get: its rawId, authenticatorData, clientDataJSON
// and signature, kept as they are. covers is CoversWarrant, or CoversBatch
// with batch the batch's canonical bytes. It checks the record's shape
// only; Verify judges it.
func ProofFromAssertion(responseJSON []byte, covers string, batch []byte) (*Proof, error) {
	var r struct {
		RawID    string `json:"rawId"`
		Response struct {
			AuthenticatorData string `json:"authenticatorData"`
			ClientDataJSON    string `json:"clientDataJSON"`
			Signature         string `json:"signature"`
		} `json:"response"`
	}
	if err := json.Unmarshal(responseJSON, &r); err != nil {
		return nil, fmt.Errorf("warrant.ProofFromAssertion: %w", err)
	}
	p := &Proof{Kind: ProofPasskey, Covers: covers}
	switch covers {
	case CoversWarrant:
	case CoversBatch:
		p.Batch = slices.Clone(batch)
	default:
		return nil, fmt.Errorf("warrant.ProofFromAssertion: covers %q: valid values are %s and %s", covers, CoversWarrant, CoversBatch)
	}
	for _, f := range []struct {
		name string
		in   string
		out  *[]byte
	}{
		{"rawId", r.RawID, &p.CredentialID},
		{"authenticatorData", r.Response.AuthenticatorData, &p.AuthenticatorData},
		{"clientDataJSON", r.Response.ClientDataJSON, &p.ClientDataJSON},
		{"signature", r.Response.Signature, &p.Signature},
	} {
		// toJSON() writes base64url without padding; a library that pads is
		// read the same.
		b, err := unb64(strings.TrimRight(f.in, "="))
		if err != nil || len(b) == 0 {
			return nil, fmt.Errorf("warrant.ProofFromAssertion: %s is not base64url", f.name)
		}
		*f.out = b
	}
	if len(p.AuthenticatorData) < minAuthenticatorData {
		return nil, fmt.Errorf("warrant.ProofFromAssertion: the authenticator data is %d bytes, shorter than %d", len(p.AuthenticatorData), minAuthenticatorData)
	}
	return p, nil
}

// Marshal writes the proof record as compact JSON.
func (p *Proof) Marshal() ([]byte, error) {
	m := map[string]any{"type": TypeProof, "kind": p.Kind, "covers": p.Covers}
	if p.Covers == CoversBatch {
		m["batch"] = b64(p.Batch)
	}
	switch p.Kind {
	case ProofPasskey:
		m["credential_id"] = b64(p.CredentialID)
		m["authenticator_data"] = b64(p.AuthenticatorData)
		m["client_data_json"] = b64(p.ClientDataJSON)
		m["signature"] = b64(p.Signature)
	case ProofSSHSIG:
		m["signature"] = p.SSHSignature
	default:
		return nil, fmt.Errorf("warrant.Proof.Marshal: kind %q", p.Kind)
	}
	return json.Marshal(m)
}

// SSHSigners is a parsed allowed_signers file (ssh-keygen(1), ALLOWED
// SIGNERS): the keys an executor accepts SSHSIG proofs from, for namespace
// seamless-warrant, e.g.
//
//	owner namespaces="seamless-warrant" sk-ssh-ed25519@openssh.com AAAA...
type SSHSigners struct {
	signers []sshsig.Signer
}

// ParseSSHSigners parses an allowed_signers file. It refuses an option
// other than namespaces (cert-authority, valid-after and valid-before
// among them), a key type it cannot verify, and a file that allows no key
// in namespace seamless-warrant.
func ParseSSHSigners(data []byte) (*SSHSigners, error) {
	signers, err := sshsig.ParseAllowedSigners(data)
	if err != nil {
		return nil, fmt.Errorf("warrant: %w", err)
	}
	for _, s := range signers {
		if s.AllowsNamespace(Namespace) {
			return &SSHSigners{signers: signers}, nil
		}
	}
	return nil, fmt.Errorf("warrant: %w: no key is allowed for namespace %s", sshsig.ErrSigners, Namespace)
}

// Keys describes each key allowed for namespace seamless-warrant, one
// "principals SHA256:..." line per key.
func (s *SSHSigners) Keys() []string {
	var out []string
	for _, sg := range s.signers {
		if sg.AllowsNamespace(Namespace) {
			out = append(out, fmt.Sprintf("%v %s", sg.Principals, sg.Key.Fingerprint()))
		}
	}
	return out
}
