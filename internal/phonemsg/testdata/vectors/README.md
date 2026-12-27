# Vectors for a paired phone

What a phone is handed, what it must build from it, and what it must refuse. The server's own code wrote these files, and a Go
test holds them byte for byte. A phone's tests read them. Nothing here is a real deployment's.

Rebuild them, once a change is meant (phones in use hold the old form):

    PHONE_VECTORS=write go test ./internal/phonemsg -run TestPhoneVectors_AreTheGenerators -count=1

`internal/phonemsg/vectors_client_test.go` is a client of these files, written as a phone's would be. Read it first.

## How values are written

- The files are plain JSON in ASCII. Every other character is a `\u` escape, so none is invisible.
- `bytes`, `message`, `signature`, keys and `der` are binary: base64url without padding.
- A hash is `sha256:` and 64 lowercase hex digits. Two facts inside items are bare hex instead: a warrant's `warrant_hash` and a
  plan's `sum`. So is the `digest` of a request's facts. A leaf is bare hex.
- Both keys are on P-256, in two forms. The transport `public_key` is a DER SubjectPublicKeyInfo, 91 bytes. The approver `public_key`
  is the bare point, 65 bytes: `04`, x, y. A `private_key` is the 32 bytes of the number.
- A key's `fingerprint` is the first 80 bits of the SHA-256 over those same `public_key` bytes: 16 symbols of Crockford's base32
  (`0-9` and `A-Z` without I, L, O and U), in groups of four.
- A signature is ECDSA over the SHA-256 of `message`, in ASN.1 DER. The pairing has two over one message: `signature` by the approver
  key, `transport_signature` by the transport key. The session's is the transport key's, a decision's and an unlock's the approver key's.
- `reads`, `members` and `body` are for reading and comparing. The bytes decide.

## The files

| File | Holds | A client |
|---|---|---|
| `keys.json` | the two test keys, their fingerprints, a certificate's leaf | computes both fingerprints and the leaf |
| `items.json` | sealed items, one of every kind and more | hashes `bytes` to `hash`, parses them strictly, compares with `reads` |
| `facts.json` | the facts of a request of every kind; `item` names its item | the same |
| `entries.json` | sealed entries of the proposals review | the same; `hash` is the entry's sum |
| `digests.json` | the sum over members, and an approval batch's hash | computes each |
| `decisions.json` | what a phone does with each decision, and the members its message has | compiles the table in, and tests its copy against this one |
| `messages.json` | all four messages, a decision for every row a phone signs | encodes `members` to `body` and `message`, verifies the signatures |
| `refuse.json` | bytes with one fault each | refuses each whole, showing none of it |
| `pairing.json` | the text a phone scans or is given to find its server, and lines that are none | reads each of `reads` to its `origin` and `leaf`, and refuses each of `refuse` whole |

**The keys are test keys.** Both private keys are printed in public documents (RFC 6979 A.2.5, RFC 7515 A.3) and protect nothing.
Never use one outside a test. The signatures use RFC 6979's nonces so that the files rebuild. A phone's keystore draws its own: a
client verifies these signatures and never reproduces them.

## What a client does

1. **Parse strictly.** Refuse a second member of one name (also one spelled with an escape), invalid UTF-8, a lone surrogate, anything
   before or after the object, and whatever RFC 8259 does not allow. Many platform parsers accept some of these.
2. **Know the form.** Refuse a version (`v`) it does not know, a member it does not know, a missing one, and a value of another type.
   An item's and an entry's `v` is the number 1, a request's facts' the string `"1"`. An entry's `payload` is the one part without a
   fixed list of members: it depends on the entry's `kind`, and it may hold numbers.
3. **Hash the bytes it was handed,** never a copy it wrote again. An answer's own `hash` field is no evidence.
4. **Match the facts to the item:** the facts' `id` is the item's `thing`, and their `project` the item's.
5. **Draw what is signed from the parsed bytes alone.** Text is as stored, but for an item's lines marked `words`: a reason, a session, a
   folder, a repository, a model and a program are what an agent wrote or chose. Draw each such value as one isolated left-to-right run,
   and draw a mark in place of every character that shows nothing or steers: control and format characters, line and paragraph
   separators, everything Unicode calls default-ignorable (fillers, joiners, variation selectors) and U+2800. A line break is a mark too,
   but in a block that is labeled as somebody's words. `cut` says there is more than is shown, `altered` that control and format
   characters were dropped, and of no other kind. A line with a `sum` and neither mark differs from the stored text too.
6. **Build the message itself:** the tag, one zero byte, and the object with its members in the order of their names. Only `"`, `\` and
   the characters below U+0020 are escaped (`\b \t \n \f \r`, else `\u00xx` in lowercase). Values are strings, lists of strings and
   objects. No member is left out.

`decisions.json` says where each member of `bind` is from. `phone`: the phone computes it from what it showed, and stops when the answer
to `decide/begin` says otherwise. `answer`: the server alone knows it. Those are a request's `challenge` (32 random bytes), a
conversation's `open`, and a device's `key`. Hold a relay's `key` to the `fingerprint` the item shows: the fingerprint is the first 80
bits of that hash, 16 symbols of Crockford's base32. Only a device whose `device` line says `key` has a `key` of `""`: refuse it for a relay.

The batch hash is over `{"tasks":[{"hash","id"},...],"v":1}`, the one place a phone writes a number. `hash` is the item's `content_hash`,
`id` its `thing`.

## The pairing text

`seamless-pair:1?url=<the server's https origin, percent-encoded>&leaf=<its certificate's leaf>` is what the server shows, as a code to
scan and as a line. The lines under `reads` are the server's own. Nothing in the text is secret, and nothing in it is trusted: it says
where to connect and which certificate to insist on.

- Space, tabs and line ends around the text are dropped, for one that was pasted. Nothing else is forgiven.
- The two members stand in this order, each once, and there is no third.
- The origin is `https://`, a host in lower case (a name, an IPv4 address, or an IPv6 address in brackets), and where it is not left out a
  port. No user, no path, no query, no slash at the end.
- One meaning has one spelling. Percent-encoding leaves letters, digits and `-_.~` as they are and writes every other byte as `%` and two
  hex digits in upper case. Build the text again from what was read: it is the line, or the line is refused.

`why` says a line's one fault, for a person. It is not a word to match on.

## The forms of the facts

Frozen under `"v":"1"`. Every value is a string, a list or an object.

- A time is `2026-12-26T12:00:00.000000000Z`: UTC, always nine digits. (An item's times are to the second, without a fraction.)
- A flag is `yes` or `no`. A number is its decimal digits. Nothing to say is `""`, `[]` or `{}`.
- `carry` is `{}` when the request states none. A `home` of `""` inside one is the global scope, and so is `from` for a move.
- `access` is what an approval opens unless `access_choices` offers others: then the owner chooses, and nothing is chosen for them.
- `locked` is `yes` when a grant or a move opens the project's lock as well. A lock's own request (`request`, `refresh`) says `no`: it is
  nothing but the lock.
- An item's `access` line is what the agent asked for, on a grant alone. Draw the access an approval opens from the facts.
- A move is for good. With `locked` `no` there is no duration to choose: say so, and sign `session`; the server refuses any other. With
  `locked` `yes` the duration is the opened lock's alone, and the move itself is for good all the same.

The signed values use the same forms: `through` is a time, `release` and `in_place` are flags.

## What no signature covers

Everything an answer says outside the bytes: an item's detail, a decision's proof as another field, an entry's preview. Detail the server
calls bound is bound for the server. A phone can hold three of them to a digest inside the item, with the sum of `digests.json`:

- a proposed task's whole body: `sum` of the `body` line;
- everything a gate holds: `sum` of the `holds` line, over the titles in order;
- a lock's aliases and projects: the item's `sum`, over kind, name, host, the sum of the refs, the slots (`1` when the item names none),
  the sum of the aliases (kind and alias in turn) and the sum of the projects.

Mark all other detail as unsigned. Texts written by the server (a warning's `text`) are not frozen: compare, show, and never match on
them. Match on a warning's `code`.
