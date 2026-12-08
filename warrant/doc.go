// Package warrant verifies Seamless warrants offline, for executors: the
// programs outside Seamless that carry out an action once the owner has
// approved it.
//
// A warrant is a structured request ("run action A of catalog C on target
// T, objects at hashes H, before time E") that an agent files in Seamless.
// The owner approves it there with a passkey, or signs it in a terminal with
// an SSH key (often a hardware security key), or the owner's configuration
// lets the action run unsigned (the automatic tier). Seamless records the
// warrant and its proof and never executes anything; the executor verifies
// both against keys it pinned beforehand, claims the warrant, acts, and
// reports a receipt.
//
// What an executor needs, set up once and never fetched while verifying:
//
//   - its own name, the warrants' audience;
//   - its catalog document (ParseCatalog), whose hash warrants carry;
//   - the owner's passkeys (ParseKeys over the seamless.warrant-keys/1
//     document `seamlessd approvers export --warrants` prints), and/or an
//     allowed_signers file for SSHSIG proofs (ParseSSHSigners);
//   - a store of spent nonces (NonceStore) that survives restarts.
//
// Verifier.Verify runs the verification spec's checks 1 to 10 in order and
// refuses with the first failure's Code. The spec itself, complete enough to
// write an executor in another language, is the documentation page "Verify
// a warrant (for executors)"; `seam warrant verify` runs these same checks
// from a shell for an executor that cannot link Go. The test vectors under
// testdata/vectors hold every case the spec names.
//
// The canonical form is RFC 8785 (package github.com/arctop/seamless/jcs);
// a warrant's hash is SHA-256 of its canonical bytes, and those 32 bytes are
// the WebAuthn challenge the owner's passkey signs. SSHSIG proofs sign the
// canonical bytes themselves, in namespace seamless-warrant.
//
// The package imports the standard library, jcs, and Seamless's own SSHSIG
// verifier, which is itself standard library only; a test pins that set.
package warrant
