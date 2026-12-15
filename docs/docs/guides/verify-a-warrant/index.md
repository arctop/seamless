# Verify a warrant (for executors)

> The offline verification spec for programs that carry out owner-approved warrants - the objects, their RFC 8785 form, passkey and SSHSIG proofs, the pinned keys, every check in order with its refusal code, and the test vectors.

A **warrant** is a structured request that an agent files in Seamless: "run
action `create_change` of catalog `code-host` on repository R, head at commit H,
before time E". The owner approves it with a passkey in the console, or signs it
with an SSH key (often a hardware security key) in a terminal, or the owner's
configuration lets that action run unsigned (the **automatic** tier). Seamless
records the warrant and its proof and never carries anything out.

An **executor** is the program that does: it holds the credentials for the code
host, the deploy target or the release process, and it acts only on a warrant
it verified itself, against keys it pinned beforehand. A compromised Seamless
cannot forge a signed warrant, cannot turn a signed-only action into an
automatic one, and cannot replay a warrant an executor already ran: each of
those is a check below, made by the executor, offline.

This page is the specification, complete enough to write an executor in any
language. Seamless ships three ways to use it:

- the Go package [`github.com/arctop/seamless/warrant`](#the-go-package), whose
  build uses the standard library only;
- [`seam warrant verify`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_warrant_verify), the same
  checks from a shell, reading files and nothing else;
- [test vectors](#test-vectors), one file per case, for any implementation.

Filing, approving and claiming warrants is Seamless's `warrants` feature, which
is optional, off by default, and needs [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/). This
page covers what an executor does with what it receives; the owner's side -
the config, signing, the automatic tier, decline, revoke and renewal - is
[Approve actions with warrants](https://thereisnospoon.org/docs/guides/warrants/).

## What an executor pins {#what-an-executor-pins}

Set up once, never fetched while verifying:

| What | Where it comes from |
|---|---|
| Its own name | The executor's configuration. Every warrant names one `audience`; a warrant for any other is refused |
| Its catalog | The catalog document the executor declared: its actions, each with a parameter schema and the ways it may be approved. A warrant carries the catalog's hash |
| The owner's passkeys | The [pinned-keys document](#the-pinned-keys-document), from **Export for executors** on the console's [Approvers](https://thereisnospoon.org/docs/reference/console/#approvers) page, or printed by `seamlessd approvers export --warrants` |
| The owner's SSH keys | An OpenSSH `allowed_signers` file, for example `owner namespaces="seamless-warrant" sk-ssh-ed25519@openssh.com AAAA...` |
| A spent-nonce store | The executor's own record of the warrants it has claimed, kept across restarts |

Before pinning the passkeys, check each `fingerprint` in the document against
[`seamlessd approvers list`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_approvers), run
as the daemon's account: each line there shows its key's fingerprint. When a
passkey is added or removed in Seamless, export again and re-pin: removing a
credential in Seamless does not reach an executor that still pins it. Seamless
records each export, so the Approvers page and `seamlessd doctor`
(`warrants.keys_export`) say when the passkeys changed since the last one.

## The objects

Every object is JSON. A warrant and a batch are hashed and signed over their
**canonical bytes**: [RFC 8785](https://www.rfc-editor.org/rfc/rfc8785) (the
JSON Canonicalization Scheme, JCS). In that form there is no whitespace, members
sort by their names' UTF-16 code units, strings escape only `"`, `\` and
U+0000 to U+001F (`\b \t \n \f \r`, else `\u00xx` in lowercase hex), and
everything else, `<`, `>`, `&`, U+2028 and U+2029 included, is written as itself.
A general-purpose JSON encoder does not produce it (Go's `encoding/json`
escapes `<`, `>` and `&`, keeps the last of two duplicate names and replaces
invalid UTF-8); use a JCS implementation and check it against the
[JCS vectors](#test-vectors).

A warrant's **hash** is SHA-256 of its canonical bytes. It is written as 64
lowercase hex digits, and its 32 raw bytes are the WebAuthn challenge the
owner's passkey signs.

### The warrant (`seamless.warrant/1`) {#the-warrant}

The fields are fixed for the version. An optional field is left out when it is
absent, never `null`, and a field this table does not list is refused: a new
field means a new type version.

| Field | Type | Required | Meaning |
|---|---|---|---|
| `type` | string | yes | `"seamless.warrant/1"` |
| `id` | string | yes | A ULID: 26 characters, `[0-7][0-9A-HJKMNP-TV-Z]{25}` |
| `kind` | string | yes | `action` or `scope`, as the catalog action declares |
| `audience` | string | yes | The executor's name, `[a-z][a-z0-9-]{0,63}` |
| `catalog` | string | yes | The catalog's name, `[a-z][a-z0-9-]{0,63}` |
| `catalog_hash` | string | yes | SHA-256 of the catalog's canonical form when the warrant was made, 64 lowercase hex digits |
| `action` | string | yes | `[a-z][a-z0-9_]{0,63}`, an action of the catalog |
| `params` | object | yes, may be `{}` | Valid against the action's parameter schema |
| `target` | object of string to string | yes, may be `{}` | Exactly the keys the action's `target` lists |
| `objects` | object of string to string | yes, may be `{}` | Exactly the keys the action's `objects` lists; each value `sha1:` and 40 lowercase hex digits, or `sha256:` and 64 |
| `preconditions` | array of string | yes, may be `[]` | The action's precondition ids, in catalog order |
| `scope` | object | when `kind` is `scope`, and only then | `accounts`, `projects`, `plans` (arrays of string), `session_budget` (integer, at least 0), `urgent` (boolean), `renewal_period_s` (integer, at least 0), all six present |
| `chain` | string | when `kind` is `scope`, and only then | A ULID: the first warrant of a renewal chain (its own id for the first) |
| `renews` | string | no; scope warrants only | A ULID: the warrant this one renews |
| `attachments` | array | no; at least one entry when present | Objects `{"note": <ULID>, "sha256": <64 hex>}`: notes the owner was shown, bound by the SHA-256 of their body |
| `tier` | string | yes | `automatic` or `signed` |
| `issued_at` | string | yes | UTC to the second, exactly `2026-12-07T23:15:00Z` |
| `expires_at` | string | yes | The same form, later than `issued_at` |
| `nonce` | string | yes | 32 random bytes in base64url without padding (43 characters) |
| `requester` | object | yes | `principal` (1 to 256 characters: an account, `owner`, or `account@relay`), `session` (1 to 256 characters), and optionally `mission` (1 to 128 characters, self-reported). No other member |
| `justification` | string | yes, may be `""` | Up to 2,000 characters: the requester's own words |

"Characters" are Unicode code points.

**Value rules,** over the whole object:

- Every number is an integer within ±(2^53−1): no fraction, no exponent.
- Every member name, at every depth (`params` included), is non-empty
  printable ASCII (U+0020 to U+007E).
- No string carries a control character (U+0000 to U+001F, U+007F to U+009F)
  or a bidirectional override or isolate (U+202A to U+202E, U+2066 to U+2069).
  The one exception is `\n` in `justification`.
- The canonical bytes are at most 64 KiB, and the canonical form of `params`
  at most 16 KiB.

A warrant, pretty-printed here only to read (its canonical bytes have no
whitespace and sort `action` first):

```json
{
  "type": "seamless.warrant/1",
  "id": "01M9AWR4V00000000000000001",
  "kind": "action",
  "audience": "code-host",
  "catalog": "code-host",
  "catalog_hash": "0c4f...e9a1",
  "action": "create_change",
  "params": {"title": "Fix the flaky retry test", "draft": false},
  "target": {"repo": "example-org/example-repo"},
  "objects": {"head": "sha1:5f3c...", "base": "sha1:a81e..."},
  "preconditions": ["head_unchanged"],
  "tier": "signed",
  "issued_at": "2026-12-07T23:15:00Z",
  "expires_at": "2026-12-08T23:15:00Z",
  "nonce": "Kq0b...43 characters",
  "requester": {"principal": "_example_dispatcher", "session": "cc/example-session", "mission": "example-mission"},
  "justification": "The retry test fails one run in ten.\nThis change fixes its clock."
}
```

The `type` is inside the hashed bytes, so a warrant can never pass for a batch,
and no other Seamless ceremony's challenge (each hashes a `seamless ... v1`
prefix and a zero byte) can pass for either.

### The batch (`seamless.warrant-batch/1`) {#the-batch}

When the owner approves several warrants at once, the passkey or SSH key signs
a batch instead of each warrant. Its canonical form and hash work as a
warrant's do.

| Field | Type | Meaning |
|---|---|---|
| `type` | string | `"seamless.warrant-batch/1"` |
| `id` | string | A ULID |
| `issued_at` | string | UTC to the second |
| `warrants` | array of string | The member warrants' hashes, 64 lowercase hex digits each: at least one, no repeats |

A warrant is signed when its hash is in a signed batch. Only an action whose
catalog entry says `"batchable": true` may be approved this way.

### The proof record (`seamless.warrant-proof/1`) {#the-proof-record}

What an executor receives beside a signed warrant's canonical bytes. It is
transport, not signed itself, and every part of it is checked. Binary fields are
base64url without padding (RFC 4648 section 5).

| Field | Kind | Meaning |
|---|---|---|
| `type` | both | `"seamless.warrant-proof/1"` |
| `kind` | both | `passkey` or `sshsig` |
| `covers` | both | `warrant`: the proof signs this warrant. `batch`: it signs a batch |
| `batch` | both, when `covers` is `batch` and only then | The batch's canonical bytes |
| `credential_id` | passkey | The passkey's credential id (non-empty) |
| `authenticator_data` | passkey | The assertion's authenticator data, at least 37 bytes |
| `client_data_json` | passkey | The assertion's clientDataJSON, as the browser wrote it |
| `signature` | passkey | The assertion's signature |
| `signature` | sshsig | The armored signature `ssh-keygen -Y sign` wrote, `-----BEGIN SSH SIGNATURE-----` to `-----END SSH SIGNATURE-----` |

No other member is allowed.

```json
{"type":"seamless.warrant-proof/1","kind":"passkey","covers":"warrant",
 "credential_id":"9a0yIfO-Yqi6IDIoPyWhhA","authenticator_data":"SZYN5YgO...",
 "client_data_json":"eyJ0eXBlIjoid2ViYXV0aG4uZ2V0Ii...","signature":"MEUCIQD..."}
```

A passkey proof is the browser's assertion, kept as it came: the console runs
the WebAuthn ceremony with the warrant's hash (or the batch's) as the challenge
and user verification required. An SSHSIG proof signs the canonical bytes
themselves (or the batch's), never the hex hash:

```bash
ssh-keygen -Y sign -n seamless-warrant -f ~/.ssh/id_ed25519_sk warrant.json
```

A security key signs with user verification only when it was made with
`ssh-keygen -t ed25519-sk -O verify-required`: `-Y sign` takes no such
option, and a signature without the flag is refused (check 9).

### The pinned-keys document (`seamless.warrant-keys/1`) {#the-pinned-keys-document}

```json
{"type":"seamless.warrant-keys/1","generated_at":"2026-12-07T23:30:00Z",
 "rp_id":"localhost","origins":["http://localhost:8081"],
 "passkeys":[{"name":"example-laptop","fingerprint":"WV2S-930V-77KC-HMF4",
   "credential_id":"9a0yIfO-Yqi6IDIoPyWhhA","alg":-7,"cose_key":"pQECAyYgASFYIPYo...",
   "spki":"-----BEGIN PUBLIC KEY-----\n...\n-----END PUBLIC KEY-----\n"}]}
```

| Field | Meaning |
|---|---|
| `rp_id` | The WebAuthn relying party every listed passkey was enrolled under |
| `origins` | The console origins an assertion may come from, each `scheme://host[:port]`, `http` or `https` |
| `passkeys[].name` | The owner's label, 1 to 64 characters |
| `passkeys[].credential_id` | base64url |
| `passkeys[].alg` | The COSE algorithm: -7 (ES256), -8 (EdDSA) or -257 (RS256) |
| `passkeys[].cose_key` | The public key as the authenticator gave it at enrollment (a COSE_Key, RFC 9052), base64url |
| `passkeys[].spki` | The same key as a PEM `PUBLIC KEY` block (SubjectPublicKeyInfo), the form most crypto libraries load |
| `passkeys[].fingerprint` | The fingerprint Seamless shows for the key |

A loader checks that each entry agrees with itself before trusting it: the COSE
key parses as one of the three below, `alg` is the COSE key's algorithm, `spki`
holds the same key, and `fingerprint` is the COSE key's. No credential id
appears twice.

| COSE key | Labels |
|---|---|
| ES256 | `1` (kty) = 2, `3` (alg) = -7, `-1` (crv) = 1 (P-256), `-2` (x) and `-3` (y), 32 bytes each, a point on the curve |
| EdDSA | `1` = 1, `3` = -8, `-1` = 6 (Ed25519), `-2` (x), 32 bytes |
| RS256 | `1` = 3, `3` = -257, `-1` (n), `-2` (e): big-endian, no leading zero, n at least 2,048 bits, e odd and at least 3 |

Labels 2, 4 and 5 (kid, key_ops, Base IV) may appear and are ignored; any other
label, a private key part among them, is refused. The encoding is plain CBOR:
definite lengths, integer labels, no tags or floats.

**The fingerprint** of a key's bytes (for a passkey, its COSE key): take the
first 80 bits of their SHA-256, write them as 16 symbols of five bits each from
the alphabet `0123456789ABCDEFGHJKMNPQRSTVWXYZ` (Crockford base32: no I, L, O or
U), most significant bits first, and group them `XXXX-XXXX-XXXX-XXXX`. The
fingerprint of zero bytes is `WERC-8GMR-ZGE1-96QV`.

### The catalog (`seamless.warrant-catalog/1`) {#the-catalog}

The executor's own document. Its hash, SHA-256 of its canonical form, is what a
warrant's `catalog_hash` must name; the file itself may be indented.

```json
{"type":"seamless.warrant-catalog/1","name":"code-host","executor":"code-host",
 "description":"Opens and merges change requests on the code host.",
 "actions":[{"name":"create_change","kind":"action","title":"Open a change request",
   "description":"Opens a change request from head onto base.",
   "params":{"type":"object","required":["title"],"additionalProperties":false,
     "properties":{"title":{"type":"string","maxLength":200},"draft":{"type":"boolean"}}},
   "target":["repo"],"objects":["head","base"],
   "preconditions":[{"id":"head_unchanged","description":"head is still at the signed commit"}],
   "tiers":["automatic","passkey","sshsig"],"batchable":true,"max_ttl_s":86400}]}
```

| Field | Rule |
|---|---|
| `name`, `executor` | `[a-z][a-z0-9-]{0,63}`; `executor` is the executor's own name |
| `description` | Up to 2,000 characters; `\n` allowed |
| `actions` | At least one, names unique |
| `actions[].name` | `[a-z][a-z0-9_]{0,63}` |
| `actions[].kind` | `action` or `scope` |
| `actions[].title` | 1 to 200 characters |
| `actions[].description` | Up to 2,000 characters; `\n` allowed |
| `actions[].params` | A parameter schema of type `object` (below) |
| `actions[].target`, `actions[].objects` | Key names, `[a-z][a-z0-9_]{0,63}`, no repeats |
| `actions[].preconditions` | Objects `{"id", "description"}`, ids as key names, no repeats |
| `actions[].tiers` | At least one of `automatic`, `passkey`, `sshsig`, no repeats: the ways the executor accepts the action. Only an action that lists `automatic` may run unsigned |
| `actions[].batchable` | Whether a batch proof is accepted |
| `actions[].max_ttl_s` | 1 to 604,800 (seven days): the longest life a warrant for it may have |
| `actions[].renewal_grace_s` | Optional, and only on a `scope` action: 0 to 604,800. A scope warrant for it lives at most its `renewal_period_s` plus this grace, which lets a renewal be signed a little late without a gap. Absent is 0 |

Every member but `renewal_grace_s` is required and no other is allowed; numbers
are integers; strings follow the warrant's value rules.

**Parameter schemas** are a closed subset of JSON Schema. Each schema has a
`type` and exactly the keywords its type allows:

| `type` | Keywords |
|---|---|
| `object` | `properties` (required; names as key names), `required` (optional; declared names, no repeats), `additionalProperties` (required, `false`) |
| `string` | `maxLength` (required, 1 to 4,096, counted in characters), `pattern` (optional), `enum` (optional, non-empty, no repeats) |
| `integer` | `minimum`, `maximum` (optional, within ±(2^53−1), minimum not above maximum) |
| `boolean` | none |
| `array` | `items` (required, a schema), `maxItems` (required, 0 to 1,024) |

Schemas nest at most eight deep. A `pattern` is an RE2 expression that must
match somewhere in the string, as in JSON Schema: anchor it with `^` and `$`.

## The checks, in order {#the-checks}

The first check that fails refuses the warrant, with the code in brackets.
Report that code in the refused receipt. With the canonical bytes B, the proof
record P (absent for an automatic warrant) and the executor's clock `now`:

1. **Bytes.** B is at most 64 KiB. Parse it strictly: valid UTF-8, no member
   name twice in one object (compared after unescaping), no lone surrogate in a
   `\u` escape, nothing after the value. Re-encode it with JCS and require
   byte equality with B. Every number is an integer within ±(2^53−1).
   [`noncanonical`]
2. **Hash.** h = SHA-256(B). Use this h, never a hash something else carries.
3. **Type.** B is an object, its `type` is `seamless.warrant/1`, it has no
   unknown or missing field, and every field and value meets the
   [warrant's rules](#the-warrant). [`bad_type`]
4. **Audience and catalog.** `audience` is the executor's own name
   [`wrong_audience`]. A local catalog named `catalog` holds `action`
   [`unknown_action`]. `catalog_hash` is the hash of a local version of that
   catalog the executor accepts (usually only the current one)
   [`catalog_mismatch`], and that version holds the action
   [`unknown_action`].
5. **Shape.** `kind` is the action's; `params` is valid against its schema;
   `target` and `objects` have exactly the keys it declares; `preconditions`
   equals its precondition ids in order. [`params_invalid`]
6. **Time.** With a skew of 120 seconds: `issued_at` is at most now + 120 s
   [`not_yet_valid`]; now − 120 s is before `expires_at` [`expired`];
   `expires_at` − `issued_at` is at most the action's `max_ttl_s`
   [`expired`], and for a `scope` warrant at most its
   `scope.renewal_period_s` plus the action's `renewal_grace_s` [`expired`].
7. **Tier.** If `tier` is `automatic`, the action's `tiers` must list
   `automatic` [`tier_not_accepted`]; check no proof and go to step 10.
   Otherwise (`signed`) a proof must be present [`tier_not_accepted`] and meet
   [the proof record's rules](#the-proof-record)
   [`bad_proof`]; its `kind` must be one the action's `tiers` lists, and a
   proof that covers a batch needs `"batchable": true` [`tier_not_accepted`].
8. **What was signed.** If `covers` is `batch`: apply step 1 to the batch's
   bytes BB [`noncanonical`]; BB is a `seamless.warrant-batch/1` with no unknown
   field [`bad_type`]; hex(h) is among its `warrants` [`not_in_batch`]. Then the
   challenge c is SHA-256(BB) and the message M is BB. Otherwise c = h and
   M = B.
9. **The proof.** For a passkey:
   1. `credential_id` is a pinned passkey's; take its key and `alg`.
      [`unknown_credential`]
   2. `client_data_json` (C) parses strictly as a JSON object, and its `type`
      is `"webauthn.get"` [`client_data`]; its `challenge`, base64url-decoded,
      equals c [`wrong_challenge`]; its `origin` is one of the pinned origins
      [`wrong_origin`]; `crossOrigin` is absent or `false`, and `topOrigin` is
      absent [`client_data`]. Any other member is ignored.
   3. In `authenticator_data` (A): A[0:32] is SHA-256 of the pinned `rp_id`
      [`wrong_rp`]; the flags byte A[32] has both user presence (0x01) and user
      verification (0x04) [`flags`]. A[33:37] is the signature counter,
      big-endian: an executor may require it to increase per credential when
      it is not zero (synced passkeys always report 0).
   4. The signature verifies over A followed by SHA-256(C): ES256 is ECDSA
      P-256 with SHA-256 and an ASN.1 DER signature; EdDSA is Ed25519 over the
      bytes themselves; RS256 is RSASSA-PKCS1-v1_5 with SHA-256 and a modulus
      of at least 2,048 bits. [`bad_signature`]

   For an SSHSIG signature, in this order: it parses as an armored SSHSIG
   (OpenSSH's PROTOCOL.sshsig: version 1, hash `sha256` or `sha512`)
   [`bad_signature`]; it was made for namespace `seamless-warrant`
   [`ssh_namespace`]; its key is in the allowed_signers file and allowed for
   that namespace [`ssh_unlisted`]; it verifies over M [`bad_signature`]; and a
   security key's signature (`sk-ssh-ed25519@openssh.com`,
   `sk-ecdsa-sha2-nistp256@openssh.com`) carries flags with both 0x01 and 0x04
   [`flags`]. The flags are read only from a signature that verified. The
   supported key types are those, plus `ssh-ed25519` and `ecdsa-sha2-nistp256`,
   `-nistp384` and `-nistp521`. `ssh-keygen -Y verify -n seamless-warrant`
   makes every check here but the flags: allowed_signers has no way to say
   verify-required.
10. **Nonce.** `nonce` is not in the spent store. [`replayed`]

Then, outside verification:

11. **Claim** the warrant in Seamless with its id and hex(h). Seamless refuses
    unless the warrant is claimable and its hash is h; never act on a refused
    claim. A claim is final: there is no lease and no reclaim, so a warrant runs
    at most once. Then record the nonce in the spent store, atomically (of two
    racing writes of one nonce, one fails), and keep it until `expires_at` +
    120 s. Seamless's single claim is a second layer; the nonce store is the
    one to rely on.
12. **Check the preconditions** and the `objects` hashes against the live
    target immediately before acting. On a mismatch send a refused receipt with
    reason `precondition:<id>` or `object_mismatch`.
13. **Act, then send the receipt**, executed or refused, and keep a log of your
    own.

## Scope warrants and the validity read {#scope-warrants}

A `scope` warrant is not one action but a standing permission: the accounts,
projects and plans its `scope` names, a session budget, and a renewal period.
An executor that enforces one (a broker starting sessions, say) never claims
it - Seamless refuses the claim - and never spends its nonce: it asks
Seamless which warrant of the chain is in force, verifies that warrant itself,
and asks again later.

**The chain.** The first scope warrant's `chain` is its own id. The owner keeps
it in force by signing a **renewal**: a new scope warrant with the same
`chain`, `catalog`, `action` and `audience`, `renews` naming the warrant it
renews, a fresh `nonce`, and a life of its `renewal_period_s` plus the action's
`renewal_grace_s`, counted from when the owner readied it for the signature. Its
`scope` is the same or narrower; a wider one is flagged to the owner before
signing. Its `attachments` bind the digest notes the owner read with it. Once
signed, the renewal supersedes the warrant it renews in Seamless, and the older
warrant's bytes still verify offline until their own `expires_at`.

**The validity read** is `warrant_list chain=<id>` (or
[`seam warrant list --chain`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_warrant_list)), open to
the executor the chain is addressed to and to the requesters listed for its
catalog. It answers the chain's newest signed warrant:

```json
{"chain": "01M9...", "status": "valid", "valid_until": "2026-12-09T01:00:00Z",
 "warrant": {"id": "01M9...", "state": "signed", "hash": "9f2c...", "canonical": "eyJh...",
             "expires_at": "2026-12-09T01:00:00Z", "renews": "01M8...",
             "proof": {...}, "proof_kind": "passkey"}}
```

| `status` | Meaning |
|---|---|
| `valid` | The newest signed warrant is in force until `valid_until`. Verify `canonical` and `proof` with checks 1 to 9 before relying on it |
| `expired` | Its newest signed warrant expired and no renewal was signed in time. The bytes and proof still come, for the record |
| `revoked` | The owner revoked its newest signed warrant: stop at once. No bytes come, and a revoked chain is never renewed |
| `none` | No signed warrant in a chain this caller may read, or no such chain |

**What became of a request.** With `pending=true` (`seam warrant list --chain
<id> --pending`), the read also answers `request`: what became of the chain's
newest request that was never signed and is newer than its newest signed
warrant, a first request or a renewal, and `request_id`, that warrant's id,
unless `request` is `none`. A program that tells someone a request waits for
the owner can stop telling them once it no longer does. Nothing else is added:
no bytes, no proof, no requester and no reason. Without `pending` the answer
has exactly the keys above.

```json
{"chain": "01M9...", "status": "none", "request": "declined", "request_id": "01M9..."}
```

| `request` | Meaning |
|---|---|
| `requested` | It waits for the owner |
| `declined` | The owner declined it |
| `withdrawn` | Its requester withdrew it |
| `expired` | Its expiry passed before the owner signed it |
| `superseded` | It was replaced before the owner acted: changed by a requester (a changed first request starts a chain of its own, under the new warrant's id) or dropped when the executor's catalog changed |
| `none` | No such request: the chain's newest warrant is signed, the caller may not read the request (a requester is held to the fence on the request's project, as for the signed warrant), or the chain reads `none` to this caller |

The executor the chain is addressed to reads it whatever its `cleared_for`.

A revocation cannot be proven offline: honor `revoked` on Seamless's word
alone. A `valid` answer, though, is only Seamless's claim until its proof
verifies against your pinned keys, and a warrant whose `expires_at` has passed
is expired whatever the answer says. Check 10 only reads the nonce store, so
verifying the same scope warrant on every read passes as long as you never
spend its nonce.

## Refusal codes {#refusal-codes}

| Code | Check | Meaning |
|---|---|---|
| `noncanonical` | 1, 8 | Not one strict RFC 8785 form, a number that is not a safe integer, or over 64 KiB |
| `bad_type` | 3, 8 | Not a version 1 warrant (or batch): another type, an unknown or missing field, a value outside its rules |
| `wrong_audience` | 4 | Addressed to another executor |
| `unknown_action` | 4 | No local catalog of that name holds the action |
| `catalog_mismatch` | 4 | Made against a catalog version the executor does not accept |
| `params_invalid` | 5 | The kind, params, target or objects keys, or preconditions do not match the action |
| `not_yet_valid` | 6 | Issued more than the skew in the future |
| `expired` | 6 | Past its expiry by more than the skew, or claiming a longer life than `max_ttl_s` (for a scope warrant, than its renewal period plus the action's grace) |
| `tier_not_accepted` | 7 | Automatic for an action that does not list it, signed with no proof, a proof kind the action does not list, or a batch for an action that is not batchable |
| `bad_proof` | 7 | The proof record is not a version 1 record (a field missing or unknown, invalid base64url, authenticator data under 37 bytes) |
| `not_in_batch` | 8 | The signed batch does not list this warrant |
| `unknown_credential` | 9 | The passkey is not pinned |
| `client_data` | 9 | clientDataJSON does not parse, is not `webauthn.get`, or is cross-origin |
| `wrong_challenge` | 9 | The assertion was made over another warrant's or batch's hash |
| `wrong_origin` | 9 | The assertion came from an origin that is not pinned |
| `wrong_rp` | 9 | The authenticator data names another relying party |
| `flags` | 9 | User presence and user verification were not both reported |
| `bad_signature` | 9 | The signature does not verify, or an SSHSIG signature does not parse |
| `ssh_namespace` | 9 | The SSHSIG signature was made for another namespace |
| `ssh_unlisted` | 9 | The SSH key is not allowed for `seamless-warrant` |
| `replayed` | 10 | The nonce is already spent |

## Test vectors {#test-vectors}

The repository's
[`warrant/testdata/vectors/`](https://github.com/arctop/seamless/tree/main/warrant/testdata/vectors)
holds one JSON file per case, each complete on its own:

| Field | Meaning |
|---|---|
| `name`, `description` | The case, and what is wrong with it |
| `audience`, `now` | The executor's name and clock |
| `keys` | The pinned-keys document |
| `allowed_signers` | The allowed_signers file's text |
| `catalog` | The catalog document (the local catalog) |
| `canonical` | The warrant's bytes in base64url: what is verified. `canonical_text` is the same bytes as text, for reading |
| `proof` | The proof record; absent for an automatic warrant |
| `spent` | Nonces already in the spent store |
| `expect` | `ok` or the refusal code |
| `then` | When present, the result of verifying the same inputs again after recording the first run's nonce: the replay pair |

They cover passing ES256, EdDSA and RS256 passkeys, a batch approved by a
passkey and by a security key, `sk-ssh-ed25519` and `ssh-ed25519` SSHSIG
signatures, an automatic warrant, a scope warrant and its renewal (with a
digest note attached); at least one refusal for
every code; and the stateful replay pair. Each refusal's proof is a real
signature by a pinned key over the bytes it is given, unless the forgery is the
point, so an implementation that skips a check passes a vector it must refuse.
[`warrant/testdata/jcs.json`](https://github.com/arctop/seamless/blob/main/warrant/testdata/jcs.json)
holds RFC 8785's examples, its Appendix B numbers and inputs a strict parser
refuses.

## The Go package {#the-go-package}

```go
import "github.com/arctop/seamless/warrant"

catalog, err := warrant.ParseCatalog(catalogFile)
keys, err := warrant.ParseKeys(keysFile)            // the export
signers, err := warrant.ParseSSHSigners(signersFile) // optional
v := &warrant.Verifier{Audience: "code-host", Catalogs: []*warrant.Catalog{catalog},
	Keys: keys, Signers: signers, Nonces: myNonceStore}

got, err := v.Verify(ctx, warrant.Request{Canonical: canonical, Proof: proof, Now: time.Now()})
if err != nil {
	// warrant.CodeOf(err) is the refusal code, or "" for a local failure.
	// Act on neither.
}
// Claim with got.HashHex(), then myNonceStore.Spend(ctx, got.Warrant.Nonce,
// got.KeepNonceUntil), then check the preconditions, act, and send the receipt.
```

`Verify` runs checks 1 to 10 and only reads the nonce store. `NonceStore` is
an interface the executor implements over durable storage; `MemoryNonces` is
an in-memory one for tests. The package's build uses the standard library,
`github.com/arctop/seamless/jcs` (RFC 8785, cross-tested against the RFC
author's implementation) and Seamless's own SSHSIG verifier, itself standard
library only.

## From a shell {#from-a-shell}

[`seam warrant verify`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_warrant_verify) makes the
same checks over files, without a config or a daemon:

```bash
seam warrant verify --audience code-host --catalog catalog.json --keys keys.json \
  --signers allowed_signers --canonical warrant.json --proof proof.json \
  --spent spent-nonces --json
```

It exits 0 when every check passed, 3 when the warrant was refused (with
`--json`, the code is `"code"` on stdout), and 1 when it could not judge the
warrant. Act only on 0.

## Reading task readiness {#control}

A broker that starts agents on Seamless tasks needs to know whether a task is
ready before it starts one: its status, whether it waits on a gate, whether
its dependencies are done, and whether the owner approved it. An executor
reaches no project, so its configuration names the projects whose tasks it
may read this way, under `control`:

```yaml
warrants:
  executors:
    - account: _example_broker
      name: example-dispatch
      catalogs: [example-dispatch]
      cleared_for: []
      control: [example-app, example-ledger]
```

`control` takes project slugs, each once: plain members of a fenced family,
standalone fenced projects and open projects alike, never the global scope or
a family label. Only an executor has it. A restricted account's own control
list is a separate key under `peer_auth.restricted`, and a requester has none.
`seamlessd doctor` shows the list beside the executor's catalogs.

For those projects, and only while the owner has not locked one, the executor
reads one fixed row a task, through `tasks_list` and `tasks_ready`, and is
offered no other tool besides the warrant tools:

```json
{
  "id": "01K7ABCDEFGHJKMNPQRSTVWXYZ",
  "project": "example-app",
  "plan": "example-launch",
  "status": "open",
  "kind": "step",
  "gate": {"open": false},
  "depends_on": [{"id": "01K7BCDEFGHJKMNPQRSTVWXYZA", "status": "done"}],
  "approval": {"state": "approved", "hash": "5d41402abc4b2a76..."},
  "updated_at": "2026-12-08T10:00:00.000000000Z",
  "withheld": {
    "fields": ["title", "body", "gate.who", "gate.what", "gate.decision",
               "gate.ready_when", "claimed_by", "created_by", "commits"],
    "reason": "..."
  }
}
```

- `plan` is the task's plan slug, `""` for a task outside a plan. `kind` is
  `step` or `gate`. `status` is `open`, `in_progress`, `done` or `dropped`.
- `gate.open` says whether the task waits on a person. The gate's words are
  never shown.
- `approval.state` is `native` (written where it lives, which needs no
  approval), `proposed` (held for the owner) or `approved`, and `hash` is the
  content hash it was approved at (`""` unless approved).
- `depends_on` lists the dependencies in projects the control list names, each
  with its status. A dependency elsewhere is left out, as if it did not exist.
  `tasks_ready` still judges every dependency, so a task such a dependency
  blocks is never in its `ready` list.
- The row never holds a title, a body, a note, a memory, an account label or a
  message, and reading it changes nothing. The executor writes nothing.

The answers:

| Call | Answer |
|---|---|
| `tasks_list id=<id>` | `{"project": P, "tasks": [row]}` |
| `tasks_list project=<P> [plan=<slug>] [status=<s>]` | `{"project": P, "tasks": [row, ...]}`: the tasks outside a plan, or the plan's steps |
| `tasks_ready project=<P> [plan=<slug>]` | `{"project": P, "plan": slug, "ready": [...], "blocked": [...], "gated": [...], "gates": [...], "proposed": [...]}`, each a list of rows; `agent=true` answers `ready` with the other groups' sizes under `omitted` |

A project the list does not name, a project that does not exist, a task in
either and a call that names no project are refused in one text, which names
no project. `who=` is refused too: the executor reads whether a gate is open,
never who it waits on.

From a shell, run as the executor's account:

```bash
seam task meta 01K7ABCDEFGHJKMNPQRSTVWXYZ --json
seam task meta --project example-app --plan example-launch --json
seam ready --project example-app --plan example-launch --json
```

`seam task meta` prints `tasks_list`'s answer as-is with `--json`
([reference](https://thereisnospoon.org/docs/reference/cli-seam/#seam_task_meta)).

## Filing tasks {#filing-tasks}

An executor whose entry has a `file_tasks` block
([Filing tasks for a requester](https://thereisnospoon.org/docs/guides/warrants/#filing-tasks)) makes one
write: the task a warrant it claimed asks for. Its connection is then offered
`tasks_file` beside the warrant tools, while warrants are on; no other account
is ever offered it.

**The warrant.** The filing action's params are the task, and only the task:

| Param | Rule |
|---|---|
| `project` | Required: the destination's slug, one `file_tasks.into` lists |
| `title` | Required: 1 to 200 bytes, one line, a title any task takes |
| `body` | Optional: one line (a warrant's strings hold no line breaks), at most `file_tasks.max_body_bytes` bytes |
| `body_lines` | Optional, instead of `body`: an array of lines the task's body joins with `\n` |
| `plan` | Optional: a plan slug, lowercase letters and digits in runs joined by single hyphens, at most 80 characters |

Your catalog's schema for the action should take these keys and no others
(`additionalProperties: false`), with the tightest `maxLength` and `pattern`
your content allows. A warrant with any other param is refused at filing.

**The call.** Claim the warrant, run your own content check, then send its id
and nothing else:

```bash
seam call tasks_file '{"warrant":"01K7ABCDEFGHJKMNPQRSTVWXYZ"}'
```

Seamless reads the task's project, title, body and plan from the warrant's own
params, byte for byte. An argument beside `warrant` is refused as unknown, so
you can file or refuse a request, never change it. The answer names the task,
never its words:

```json
{
  "id": "01K7BCDEFGHJKMNPQRSTVWXYZA",
  "project": "example-tracker",
  "plan": "example-launch",
  "status": "open",
  "approval": "native",
  "hash": "sha256:5d41402abc4b2a76b9719d911017c592...",
  "warrant": "01K7ABCDEFGHJKMNPQRSTVWXYZ",
  "filed_via": "example-co guard",
  "filed_for": "01K7CDEFGHJKMNPQRSTVWXYZAB",
  "next": "send warrant_receipt id=01K7ABCDEFGHJKMNPQRSTVWXYZ outcome=executed refs={\"task\":\"01K7BCDEFGHJKMNPQRSTVWXYZA\"}: filing sends no receipt"
}
```

- `plan` is `""` for a task outside a plan. `approval` is `native`, or
  `proposed` in a `file_tasks.proposed` destination: the task waits for the
  owner's approval, and a proposed filing needs no plan.
- `hash` is the task's content hash, the one an owner's approval binds to.
- `filed_for` is the requesting session's id, read from the warrant's record:
  never the session's name, which the requester chooses.

**The receipt.** Filing does not receipt the warrant. Send `warrant_receipt`
yourself, `executed` with the task's id in its refs. To turn a request down,
send no filing and a `refused` receipt instead: its reason and detail are how
the requester learns why. Its session is told the warrant was refused, and
`warrant_list id=<id>` shows it the receipt.

**Refusals.** Each refused call is an error whose text starts
`tasks_file: refused (<code>):` and says why in its own words. The codes are a
closed set, and each refusal is recorded as `access.refused` with surface
`tasks_file`, the code and, when your `warrant` names a stored warrant, its id.
Never the sentence, and never your argument as you sent it:

| Code | Meaning |
|---|---|
| `not_claimed` | No warrant of that id is addressed to you, or you have not claimed it |
| `receipted` | You already sent its receipt: a filing comes before the receipt |
| `expired` | The warrant's `expires_at` has passed: a claim files its task before then or not at all, so send a `refused` receipt and the requester asks again |
| `not_filing_action` | Its `catalog/action` is not one of `file_tasks.actions` |
| `already_filed` | A task was filed for it already: a warrant files one task, once. The error names that task, and it answers before `expired`, so a retry after a lost answer learns the task it filed even past the expiry |
| `destination` | Its `project` is not one `file_tasks.into` lists, is the global scope, or at this request is locked, confidential or sealed, a fenced family's member, or not a registered project |
| `size` | The title is empty or over 200 bytes, or the body over `max_body_bytes` |
| `params` | Its params are not a task: a missing or mistyped field, a field a task does not take, `body` with `body_lines`, a title with a character no task title takes, or a plan that is no plan slug |
| `no_valid_chain` | `file_tasks.under` is set, and no valid signed scope warrant of that action lists the project (or `*`) in its `projects` |
| `converse` | The requesting session has since talked with a project through its restricted entry's `converse` list: that tab has nothing filed for it, so send a `refused` receipt |

The destination is judged at the call, not at the claim: a project the owner
fences or locks in between refuses the filing. So is the expiry: file soon
after you claim. Right after setup,
`no_valid_chain` usually means the standing warrant `under` names is not signed
yet.

## Clocks and keys

- **Skew** is 120 seconds each way. Run NTP on the executor's host.
- **Key loss or compromise:** remove the credential in Seamless
  (`seamlessd approvers remove`), export again, and re-pin every executor, or
  remove the line from its allowed_signers file. Until an executor re-pins, it
  still accepts that key.
- **A compromised Seamless** can still withhold or delay warrants, and can file
  automatic warrants for the actions the owner made automatic: make automatic
  only actions whose misuse is cheap, such as opening a change request but not
  merging it. It cannot change what a signature covers, and the executor's own
  catalog bounds every action's tiers.
