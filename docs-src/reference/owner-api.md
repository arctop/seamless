---
title: Owner API
description: The HTTP API a paired phone speaks - what waits on the owner, signed decisions, unlocks of a locked project, the Work board, the Diary and the wake stream - with every address, member and refusal.
generate: owner-api
---

The owner API is what the owner's phone speaks to a Seamless server: it reads
what waits on the owner, makes a decision the phone signed, opens a locked
project for that phone alone, and reads the Work board and the Diary. It is an
optional feature, off by default. With `features.phones` off no address under
`/api/owner/v1` exists, and a request to one is answered as any unknown path
is.

Everything below the first section is generated from the code that serves the
API: the addresses from the handler's own route table, the members from the
types it encodes, and each example from a file a test holds the handler to.

## The contract {#contract}

**Where.** Every address is under `/api/owner/v1`, over TLS only, on the
server's own listener. The phone pins the server's certificate when it pairs
and names it in every signature that opens a session.

**Who.** A phone's session is the only credential: the token `POST session`
answers, sent as `Authorization: Bearer`. It lasts 15 minutes and is never
renewed. The console's cookie, the daemon's key, a paired computer's key or
certificate and a caller on the Unix socket are refused on every address, and a
session is refused everywhere outside this prefix. `GET hello`, `POST pair`,
`POST session/begin` and `POST session` take no credential. Send them none: a
token of a session that is no longer open is refused there as everywhere.

**Answers.** JSON, UTF-8, one object. Every answer carries
`Cache-Control: no-store` and `X-Content-Type-Options: nosniff`, the refusals
too. A list is always present, empty when it has nothing; a member the tables
call optional is left out when it has nothing to say. Member names are frozen
for version 1: members are added, never renamed, retyped or removed. A client
ignores a member it does not know, with one exception: the bytes of a `sealed`
member are parsed strictly, and an item whose bytes hold a member the phone
does not know is shown as one this version of the app cannot decide.

**Requests.** Strict. A body is `application/json`, one object, with exactly
the members its address names: an unknown member, a member twice, a wrong type
and a body over the address's limit (4096 bytes unless its section says
otherwise) are `input`. So is a query parameter the address does not name, or
one given twice.

**Values.**

| Type | Form |
|---|---|
| time | RFC 3339 in UTC, to the second: `2026-12-26T12:00:00Z` |
| day | A local day of the server: `2026-12-24` |
| hash | `sha256:` and 64 lowercase hex digits |
| bytes | base64url without padding |
| cursor | Opaque. Send back what `next` gave, and nothing else |
| id | A thing's own id (a ULID), or for an item its kind, a colon and that id |

A project is named by its name. In a query `global` names the global scope; in
an answer the global scope is the empty string.

**Lists.** Every list is bounded and paged: `limit` says how many rows a page
holds at most, `next` is the cursor of the page after it, and `after` takes
it. A page without `next` is the last. A cursor whose row left the list is
answered `cursor` (410): start again without one. The needs list also carries
`state`, one digest of the whole list: when it differs between two pages, the
list moved while the phone read it. A list inside one answer (a plan's steps, a
day's threads, a task's blockers) is served up to a bound of its own, and the
answer then says how many entries it left out (`more`, or a member whose name
ends in `_more`): the console's page shows them.

**What is signed.** An item is served as `sealed`: exactly the bytes its
content hash covers. The phone hashes them, parses them, and draws what the
owner signs from that parse alone. Which decisions a phone signs, and the
`params` and `bind` members of each, is the phone's own table (the vectors
published with the message formats), never an answer's: the server judges
every decision by its own copy, and refuses one that is not a phone's with
`row`. What an answer carries beside the sealed bytes says, line by line,
whether the phone can hold it to them ([the detail checks](#detail-checks)) or
that no signature covers it.

**Locked projects.** A locked project is closed to a phone until the phone
unlocks it, with a signature of its own, for itself alone. Until then an
answer says of it only its name (`locked`), and of what waits in it only that
something of a kind waits (a wake row without an item). An access request, a
lock's declaration and a device pairing are the owner's own queues, which no
lock hides. An answer read through an open unlock lists it in `unlocked`: the
phone keeps such an answer in memory only, and drops it when the unlock ends.

**Versions.** `GET hello` answers which versions a server serves, and
outlives every one of them. A version ends in two releases: the first lists
it in `ending`, and an app built for it says that it needs an update; the
next stops serving it, and every address of it but `hello` answers `version`
(410). A change that is not additive is a new version under a new prefix.

**Limits.** One phone runs 8 requests at a time and holds 2 streams; a
request has 30 seconds; a session begins 120 decisions. Past a limit the
answer is `limit` (429) with `Retry-After`.
