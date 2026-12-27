# Owner API

> The HTTP API a paired phone speaks - what waits on the owner, signed decisions, unlocks of a locked project, the Work board, the Diary and the wake stream - with every address, member and refusal.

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

## Addresses {#addresses}

| Address | Credential | What it does |
|---|---|---|
| [`GET hello`](#hello) | none | Says which versions of the owner API this server serves, and nothing else: not its build, not its name. |
| [`POST pair`](#pair) | none | Begins this phone's pairing. |
| [`POST session/begin`](#session-begin) | none | Hands out a ticket and its challenge for a device id. |
| [`POST session`](#session-open) | none | Opens a session for a signature by the transport key over the session message (`seamless phone session v1`). |
| [`GET device`](#device) | a session | What the server holds of the phone that asks. |
| [`POST device/revoke`](#device-revoke) | a session | Unpairs the phone that asks: its sessions, its approver key, its unlocks and what its key approved end. |
| [`GET needs`](#needs) | a session | Everything that waits on the owner, as this phone may read it, in the console's order. |
| [`GET item`](#item) | a session | One item: the list's item with the list's hash, and what is read for it alone. |
| [`POST decide/begin`](#decide-begin) | a session | Begins a decision. |
| [`POST decide`](#decide) | a session | Makes a signed decision: the same items, decision and params again, the ticket, and the approver key's signature over the message. |
| [`POST unlock/{project}/begin`](#unlock-project-begin) | a session | Begins this phone's unlock of a locked project. |
| [`POST unlock/{project}`](#unlock-project-open) | a session | Opens the locked project for this phone alone, for the approver key's signature over the unlock message. |
| [`POST unlock/{project}/end`](#unlock-project-end) | a session | Locks the project again for this phone, at once. |
| [`GET unlocks`](#unlocks) | a session | What this phone has open now, and which locked projects it has not opened. |
| [`GET plans`](#plans) | a session | The Work board's plans: every plan still open by state, or the shipped ones. |
| [`GET plan`](#plan) | a session | One plan: its sentence, its steps in columns, and its dependency facts, from the one graph pass the console's card and page read. |
| [`GET tasks`](#tasks) | a session | The tasks outside a plan, and the plan steps that wait on the owner, in the list's groups and order. |
| [`GET task`](#task) | a session | One task: its body, its state, both directions of its dependencies and its history. |
| [`GET diary`](#diary) | a session | One local day of the Diary: what was worked on, by which agents, and what it took. |
| [`GET push`](#push) | a session | What the server holds of this phone's push registration. |
| [`POST push`](#push-register) | a session | Registers where this phone is woken, in place of the registration it had. |
| [`DELETE push`](#push-forget) | a session | Forgets this phone's registration. |
| [`GET stream`](#stream) | a session | One long answer of server-sent events (`text/event-stream`): something began to wait on the owner. |

## Refusals {#refusals}

Every refusal is a status and one JSON object, [Problem](#type-problem). Match on the status and on `reason`; show `error`.

| `reason` | Status | What happened, and what to do |
|---|---|---|
| `input` | 400 | The body, a query parameter or a path parameter is not what the address takes: a member missing, unknown or twice, a value of another type or form, a body over the limit, a Content-Type other than application/json. Fix the request. |
| `params` | 400 | The decision's items or params are not exactly the ones its row names, or a value among them is one the decision does not take: an access for good with another duration than session, a through past the newest report. A client's table is out of date, or wrong. |
| `session` | 401 | No session, or one that ended (15 minutes), was displaced, or belongs to a phone no longer paired. Open another; when that answers revoked, the phone is unpaired. |
| `tls` | 403 | The request did not come over TLS. |
| `row` | 403 | A phone does not make this decision: it is made on the item's page on the console. |
| `ticket` | 403 | The ticket or the begun unlock is malformed, past its deadline, used, another phone's, or from before the server restarted. Begin again. |
| `signature` | 403 | The signature does not verify over the message the server rebuilt. Five in ten minutes pause the phone. |
| `kept_out` | 403 | This server keeps phones away from its locked projects: no approval of access to one, no unlock. |
| `locked` | 403 | The request named a locked project this phone has not opened. The answer names the project and nothing of it. |
| `path` | 404 | The path is no address of this API. |
| `gone` | 404 | The item no longer waits, or this phone cannot see it: the two are not told apart. Load the list again. |
| `not_found` | 404 | No plan, task or day by that name is readable from this phone: one that does not exist and one a lock hides are not told apart. |
| `not_locked` | 404 | The project is not locked on this server, or does not exist. |
| `feature_off` | 404 | The address reads an optional feature that is off on this server (the Diary). |
| `method` | 405 | The address exists and takes another method: the Allow header names it. |
| `changed` | 409 | An item moved since the phone hashed it. Nothing was written. The answer carries the fresh items: draw them again, and let the owner decide again. |
| `held` | 409 | A well-signed decision the server will not carry out as things stand: a live claim holds the gate. Nothing was written; the item still waits. |
| `stale` | 409 | The held write's target changed after it was held: releasing it would undo that change. Nothing was written. Discard it instead. |
| `never` | 409 | A request no proof approves (a sealed project, a process that is no agent, a move that no longer fits). Nothing was written. Deny it. |
| `off` | 409 | The decision's service does not run on this server. Nothing was written. |
| `failed` | 409 | None of the review's entries named could be carried out. Nothing was written; the console's page says why. |
| `cannot` | 409 | A well-signed decision the server will not carry out, for a reason this version of the page does not name. Nothing was written. |
| `cursor` | 410 | The cursor names nothing in the list as it stands (the row it stood on left). Start the list again without one. |
| `version` | 410 | Reserved: what every address of a version but hello answers once a server stopped serving it. The app needs an update. |
| `limit` | 429 | A bound was reached: requests of this phone in flight, decisions begun in this session (120: open another session), streams, or requests from this address without a credential. Retry-After says when to try again. |
| `paused` | 429 | Five signatures of this phone failed within ten minutes: it decides and unlocks nothing until the time in until (fifteen minutes). Reads go on. |
| `server` | 503 | The server failed or ran out of time. Nothing is known to have been written by a read; after a decide, read the item again before deciding again. |

The addresses of pairing and sessions add four of their own: `certificate` (403: the connection presented a client certificate, which a phone never does), `leaf` (403: the certificate the phone names is not one this server serves), `key` (400 or 409: a key that is not a P-256 key in its one encoding, or one already paired or waiting), and a phone's status as the word (403: `pending`, `denied`, `expired`, `revoked`). They answer a wrong method with `input` and 405, and a failure of their own with `server` and 500.

The push address adds four: `kind` (400: a kind this server does not take), `endpoint` (400: no endpoint a push can be sent to), `host` (400: a host this server does not send to) and `key` (400: no web push key). It answers a failure of its own with `server` and 500.

Every address behind a session can answer `tls`, `session`, `path`, `method`, `input`, `limit`, `server`. Each address below lists what it adds.

## GET /api/owner/v1/hello {#hello}

Says which versions of the owner API this server serves, and nothing else: not its build, not its name. It is the one address that outlives its version: a server that stopped serving v1 still answers it.

No credential.

Answers [Hello](#type-hello):

| Member | Type | | What it holds |
|---|---|---|---|
| `versions` | list of number | always | The versions of the owner API this server serves, each under its own prefix (/api/owner/v1), lowest first. |
| `ending` | list of number | always | The versions among them that a later release of the server stops serving. An app built for one of them says that it needs an update. |

```text
GET /api/owner/v1/hello
```

```json
{
  "versions": [
    1
  ],
  "ending": []
}
```

## POST /api/owner/v1/pair {#pair}

Begins this phone's pairing. Nothing is active until the owner runs `seamlessd devices phone` in a terminal on the server, having compared the name and both fingerprints. Both signatures are over the pairing message (`seamless phone pairing v1`). At most 4096 bytes.

No credential. Limited by the address the request comes from, never by the phone it names.

| Body member | Type | | What it holds |
|---|---|---|---|
| `v` | number | required | The number 1. |
| `name` | string | required | The phone's name: lower case, as a device name. |
| `transport_key` | bytes | required | The transport key: a P-256 key as a DER SubjectPublicKeyInfo. |
| `approver_key` | bytes | required | The approver key: a P-256 key as a raw uncompressed point of 65 bytes. |
| `leaf` | string | required | The server certificate the phone saw: 64 lowercase hex digits of the SHA-256 of its DER form. |
| `sig_transport` | bytes | required | The transport key's signature over the pairing message. |
| `sig_approver` | bytes | required | The approver key's signature over the pairing message. |
| `app` | string | required | The app's application id, as it reports it. |
| `version` | string | required | The app's version, as it reports it. |
| `security` | string | required | Where the keys live, as the app reports it: `strongbox` or `tee`. |

Answers:

| Member | Type | | What it holds |
|---|---|---|---|
| `device` | string | required | The device id of the waiting phone. |
| `code` | string | required | The code the phone shows: it names the waiting row for the terminal step, and is no secret. |
| `pending_until` | time | required | Until when the pairing waits (10 minutes). |

Refusals of its own: `input`, `limit`, `leaf`, `signature`, `key`.

## POST /api/owner/v1/session/begin {#session-begin}

Hands out a ticket and its challenge for a device id. It answers for any id and stores nothing.

No credential. Limited by the address the request comes from, never by the phone it names.

| Body member | Type | | What it holds |
|---|---|---|---|
| `device` | string | required | The phone's device id. |

Answers:

| Member | Type | | What it holds |
|---|---|---|---|
| `ticket` | string | required | The ticket: good for 60 seconds, once. |
| `challenge` | bytes | required | The challenge the transport key signs with it. |

Refusals of its own: `input`, `limit`.

## POST /api/owner/v1/session {#session-open}

Opens a session for a signature by the transport key over the session message (`seamless phone session v1`). A phone that proved its key and is not paired is told its status as the word: `pending`, `denied`, `expired` or `revoked` (403).

No credential. Limited by the address the request comes from, never by the phone it names.

| Body member | Type | | What it holds |
|---|---|---|---|
| `device` | string | required | The phone's device id. |
| `ticket` | string | required | The ticket of session/begin. |
| `leaf` | string | required | The server certificate the phone saw on this connection. |
| `sig` | bytes | required | The transport key's signature over the session message. |

Answers:

| Member | Type | | What it holds |
|---|---|---|---|
| `token` | string | required | The session token, given once: `seamless_ps_` and 32 random bytes. Send it as `Authorization: Bearer`, on a connection with the certificate the phone signed, and never anywhere else. |
| `expires_at` | time | required | When the session ends (15 minutes). It is never renewed: open another. |

Refusals of its own: `input`, `limit`, `ticket`, `leaf`, `signature`.

## GET /api/owner/v1/device {#device}

What the server holds of the phone that asks.

Credential: a phone's session.

Answers:

| Member | Type | | What it holds |
|---|---|---|---|
| `device` | string | required | The device id. |
| `name` | string | required | The phone's name. |
| `fingerprint` | string | required | The transport key's fingerprint, as the server computed it. |
| `approver_fingerprint` | string | required | The approver key's fingerprint. |
| `credential` | string | required | The id of the phone's approver credential: a member of every message it signs. |
| `paired_at` | time | optional | When the terminal step paired it. |
| `app` | string | required | The application id the app reported. |
| `version` | string | required | The version the app reported. |
| `security` | string | required | Where the keys live, as the app reported. |
| `session_expires_at` | time | required | When this session ends. |

## POST /api/owner/v1/device/revoke {#device-revoke}

Unpairs the phone that asks: its sessions, its approver key, its unlocks and what its key approved end. It names no device.

Credential: a phone's session.

Body: No body, or `{}`.

Answers:

| Member | Type | | What it holds |
|---|---|---|---|
| `device` | string | required | The device id. |
| `status` | string | required | `revoked`. |

## GET /api/owner/v1/needs {#needs}

Everything that waits on the owner, as this phone may read it, in the console's order. Each item is its sealed bytes: the phone hashes them, parses them strictly, and draws what the owner signs from that parse alone.

Credential: a phone's session.

| Query | Type | | What it holds |
|---|---|---|---|
| `limit` | number | optional | How many rows the page holds at most: 1 to 200, 50 when absent. |
| `after` | cursor | optional | The `next` of the page before. Absent for the first page. |

Answers [Needs](#type-needs):

| Member | Type | | What it holds |
|---|---|---|---|
| `count` | number | always | How many items of the whole list block, on every page: the number the console's Home shows for the same reach, from the same call. |
| `state` | hash | always | One digest of the whole list as this phone may read it: every id and content hash, in order. The same on every page while nothing moved; when it moves between two pages, start again. |
| `items` | list of [ListedItem](#type-listeditem) | always | This page's items, in the console's order. |
| `next` | cursor | optional | The cursor of the next page. Absent on the last one. |
| `locked` | list of string | always | The locked projects this phone has not opened, by name. Nothing of them is in the list or the count, but for an access request, a lock's declaration and a device pairing, which no lock hides. |
| `unlocked` | list of string | always | The locked projects this phone has open now. An answer that names one may hold their content: keep it in memory only, and drop it when the unlock ends. |
| `wake` | [Wake](#type-wake) | optional | The wake rows as they stand. On the first page only, and absent when the server could not read them. |

Refusals of its own: `cursor`.

```text
GET /api/owner/v1/needs?limit=2
```

```json
{
  "count": 5,
  "state": "sha256:61d42a5ee55cc7ff44dcf8245ada59a2415d175ff0a65e4900b245a8af9eb706",
  "items": [
    {
      "id": "access:01JPH0NE0000000000000000A1",
      "blocks": true,
      "sealed": "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoidGhlIHJlcXVlc3QncyBkaWdlc3QiLCJwcm9vZiI6ImFwcHJvdmVyLWtleSIsInRha2VzIjpbImR1cmF0aW9uIiwiYWNjZXNzIl19LHsiYWxzbyI6IiIsIm5hbWUiOiJkZW55Iiwib3ZlciI6IiIsInByb29mIjoiaGFuZHMiLCJ0YWtlcyI6W119XSwiZXZpZGVuY2UiOlt7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJyZXF1ZXN0Iiwic3VtIjoiIiwidmFsdWUiOiJsb2NrIiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJwcm9qZWN0Iiwic3VtIjoiIiwidmFsdWUiOiJleGFtcGxlLWZpbmFuY2UiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9XSwiaWQiOiJhY2Nlc3M6MDFKUEgwTkUwMDAwMDAwMDAwMDAwMDAwQTEiLCJraW5kIjoiYWNjZXNzIiwibWFyayI6IiIsInByb2plY3QiOiJleGFtcGxlLWZpbmFuY2UiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0xMi0yNlQxMTowMDowMFoiLCJ0aGluZyI6IjAxSlBIME5FMDAwMDAwMDAwMDAwMDAwMEExIiwidGl0bGUiOiJleGFtcGxlLWZpbmFuY2UiLCJ2IjoxfQ"
    },
    {
      "id": "lock-declarations:01JPH0NE0000000000000000K1",
      "blocks": true,
      "sealed": "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoiIiwicHJvb2YiOiJoYW5kcyIsInRha2VzIjpbXX0seyJhbHNvIjoiIiwibmFtZSI6ImRpc2NhcmQiLCJvdmVyIjoiIiwicHJvb2YiOiJoYW5kcyIsInRha2VzIjpbXX1dLCJldmlkZW5jZSI6W3siYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImxvY2siLCJzdW0iOiIiLCJ2YWx1ZSI6InJlcG8iLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6Im5hbWUiLCJzdW0iOiIiLCJ2YWx1ZSI6ImFwcCIsInZhbHVlcyI6W10sIndvcmRzIjpmYWxzZX0seyJhbHRlcmVkIjpmYWxzZSwiYXQiOiIiLCJjdXQiOmZhbHNlLCJuYW1lIjoicmVmcyIsInN1bSI6IiIsInZhbHVlIjoiIiwidmFsdWVzIjpbIm1haW4iXSwid29yZHMiOmZhbHNlfSx7ImFsdGVyZWQiOmZhbHNlLCJhdCI6IiIsImN1dCI6ZmFsc2UsIm5hbWUiOiJzdW0iLCJzdW0iOiIiLCJ2YWx1ZSI6InNoYTI1NjozZmIzOGE2ZmJlNjY2Zjk3Y2U0YjAyOWRjMjg1ODRiMWI2NjRmMjhiN2UzYWNmOGNiOTY0ZTBkOGQzMGVhY2E1IiwidmFsdWVzIjpbXSwid29yZHMiOmZhbHNlfV0sImlkIjoibG9jay1kZWNsYXJhdGlvbnM6MDFKUEgwTkUwMDAwMDAwMDAwMDAwMDAwSzEiLCJraW5kIjoibG9jay1kZWNsYXJhdGlvbnMiLCJtYXJrIjoiIiwicHJvamVjdCI6IiIsInF1ZXN0aW9uIjp7fSwic2luY2UiOiIyMDI2LTEyLTI2VDExOjAwOjAwWiIsInRoaW5nIjoiMDFKUEgwTkUwMDAwMDAwMDAwMDAwMDAwSzEiLCJ0aXRsZSI6InJlcG8gYXBwIiwidiI6MX0"
    }
  ],
  "next": "c1.bG9jay1kZWNsYXJhdGlvbnM6MDFKUEgwTkUwMDAwMDAwMDAwMDAwMDAwSzE",
  "locked": [
    "example-finance"
  ],
  "unlocked": [],
  "wake": {
    "cursor": "01JPH0NE0000000000000000R2",
    "waiting": [
      {
        "id": "01JPH0NE0000000000000000R1",
        "kind": "gates",
        "ts": "2026-12-26T11:10:00Z",
        "item": "gates:01JPH0NE0000000000000000G1"
      },
      {
        "id": "01JPH0NE0000000000000000R2",
        "kind": "gates",
        "ts": "2026-12-26T11:20:00Z"
      }
    ]
  }
}
```

## GET /api/owner/v1/item {#item}

One item: the list's item with the list's hash, and what is read for it alone. `limit` and `after` page the entries of the proposals review.

Credential: a phone's session.

| Query | Type | | What it holds |
|---|---|---|---|
| `id` | string | required | The item's id. |
| `limit` | number | optional | How many rows the page holds at most: 1 to 100, 50 when absent. |
| `after` | cursor | optional | The `next` of the page before. Absent for the first page. |

Answers [Item](#type-item):

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The item's id. |
| `blocks` | boolean | always | Whether it blocks. |
| `sealed` | bytes | optional | The item's sealed bytes, as in the list: the same item with the same hash. |
| `unsealed` | boolean | optional | True in place of sealed for an item that has no canonical form. |
| `facts` | bytes | optional | An access request: the daemon's canonical facts (RFC 8785). Draw the request from these bytes and bind their hash. |
| `entries` | list of [Entry](#type-entry) | optional | The proposals review: one page of its entries, newest first. Page them with limit and after. |
| `next` | cursor | optional | The cursor of the next page of entries. |
| `detail` | list of [Detail](#type-detail) | always | What the one-item read adds. No part of the item's hash: each line says how it is held (check) or that it is unsigned. |
| `reports` | list of [Report](#type-report) | optional | The mishaps review: the reports not yet reviewed, newest first, at most 100. Unsigned. |
| `reports_more` | number | optional | How many older reports wait to be reviewed too: reports holds the newest 100. Say so before mark-reviewed is signed: it marks them all. The item's page on the console shows them. |
| `choices` | [Choices](#type-choices) | optional | What the server offers for the parameters the owner chooses. Unsigned. |
| `advisory` | boolean | optional | An access request on a server without peer_auth: the approval is advisory, since any process holding the server's key can make it too. Say so before it is signed. Unsigned. |
| `page` | string | optional | The item's page on the console, as a path under the origin this phone paired with: where a decision a phone does not make (a warrant's signature) is made, in the browser. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

Refusals of its own: `gone`, `cursor`.

```text
GET /api/owner/v1/item?id=step-approval%3A01JPH0NE0000000000000000T1
```

```json
{
  "id": "step-approval:01JPH0NE0000000000000000T1",
  "blocks": true,
  "sealed": "eyJhc2tlciI6eyJhY2NvdW50IjoiIiwibmFtZSI6IiIsInByb2dyYW0iOiIiLCJzZXNzaW9uIjoiIn0sImJsb2NrcyI6dHJ1ZSwiZGVjaXNpb25zIjpbeyJhbHNvIjoiIiwibmFtZSI6ImFwcHJvdmUiLCJvdmVyIjoidGhlIGJhdGNoJ3MgaGFzaCIsInByb29mIjoicGFzc2tleSIsInRha2VzIjpbXX1dLCJldmlkZW5jZSI6W3siYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0IjpmYWxzZSwibmFtZSI6ImNvbnRlbnRfaGFzaCIsInN1bSI6IiIsInZhbHVlIjoic2hhMjU2OmNkY2RjZGNkY2RjZGNkY2RjZGNkY2RjZGNkY2RjZGNkY2RjZGNkY2RjZGNkY2RjZGNkY2RjZGNkY2RjZGNkY2QiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6ZmFsc2V9LHsiYWx0ZXJlZCI6ZmFsc2UsImF0IjoiIiwiY3V0Ijp0cnVlLCJuYW1lIjoiYm9keSIsInN1bSI6InNoYTI1NjphMzc5NTBkYmY5NWQ3OGYzYWQyNjU5NDkwZTYwOGRlYWVlODA0ZjkzZTI5NjdmZDEyYTEyMzBkMWNkNjhiZjIyIiwidmFsdWUiOiJLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMgb2YgbG9ncywgdGhlbiBkcm9wIHRoZSByZXN0LiBLZWVwIDMwIGRheXMiLCJ2YWx1ZXMiOltdLCJ3b3JkcyI6dHJ1ZX1dLCJpZCI6InN0ZXAtYXBwcm92YWw6MDFKUEgwTkUwMDAwMDAwMDAwMDAwMDAwVDEiLCJraW5kIjoic3RlcC1hcHByb3ZhbCIsIm1hcmsiOiIiLCJwcm9qZWN0IjoiZXhhbXBsZS1vcHMiLCJxdWVzdGlvbiI6e30sInNpbmNlIjoiMjAyNi0xMi0yNlQxMTowMDowMFoiLCJ0aGluZyI6IjAxSlBIME5FMDAwMDAwMDAwMDAwMDAwMFQxIiwidGl0bGUiOiJUaWR5IHRoZSBsb2dzIiwidiI6MX0",
  "detail": [
    {
      "name": "body",
      "value": "Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. Keep 30 days of logs, then drop the rest. ",
      "check": "body"
    }
  ],
  "page": "/console/tasks/01JPH0NE0000000000000000T1",
  "unlocked": []
}
```

## POST /api/owner/v1/decide/begin {#decide-begin}

Begins a decision. The server reads each item now, compares its hash, checks that a phone makes this decision and that `params` has exactly the members its row names, and answers what the phone signs with: `seamless phone decision v1`, one zero byte, and the canonical JSON of `{bind, challenge, credential, decision, device, items, params, ticket}`. Nothing is stored. Call it when the owner presses the decision, then ask for the fingerprint. At most 65536 bytes.

Credential: a phone's session.

| Body member | Type | | What it holds |
|---|---|---|---|
| `items` | list | required | The items decided, each `{"id","hash"}` with the hash the phone computed over the sealed bytes it drew. One item; for the approval of proposed tasks 1 to 200, sorted by id. |
| `decision` | string | required | The decision's name, as the sealed item offers it. |
| `params` | object | required | Exactly the members the decision's row names, each a string; `entries` is a list of strings. `{}` for a decision that takes none. |

Answers [Ticket](#type-ticket):

| Member | Type | | What it holds |
|---|---|---|---|
| `ticket` | string | always | The ticket: sent back with the signature, and a member of the signed message. Nothing is stored for it. |
| `challenge` | bytes | always | The ticket's challenge, a member of the signed message. |
| `bind` | object of strings | always | What the decision's kind binds beside the item's hash, as the server computed it. A phone computes the members it can from what it showed, and stops when one differs. |
| `credential` | string | always | This phone's approver credential, a member of the signed message. |
| `device` | string | always | This phone's device id, a member of the signed message. |
| `expires_at` | time | always | When the ticket stops being good (5 minutes). |

Refusals of its own: `gone`, `changed`, `row`, `params`, `kept_out`, `paused`, `limit`.

```text
POST /api/owner/v1/decide/begin
{"items":[{"id":"gates:01JPH0NE0000000000000000G1","hash":"sha256:12118c5d41cf42f333edadd0e6c320690ea6fe18e462e6cec85bcb418cc5795f"}],"decision":"clear","params":{"note":"Go ahead."}}
```

```json
{
  "ticket": "v1.1798286700.AAECAwQFBgcICQoLDA0ODw",
  "challenge": "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY",
  "bind": {
    "mark": "sha256:abababababababababababababababababababababababababababababababab"
  },
  "credential": "01JPH0NE0000000000000000C1",
  "device": "01JPH0NE0000000000000000D1",
  "expires_at": "2026-12-26T12:05:00Z"
}
```

## POST /api/owner/v1/decide {#decide}

Makes a signed decision: the same items, decision and params again, the ticket, and the approver key's signature over the message. The server checks the ticket and that every item is still what the phone hashed (409, nothing written), rebuilds the message from its own state, verifies the signature with this phone's own credential, and only then applies the decision and records it.

Credential: a phone's session.

| Body member | Type | | What it holds |
|---|---|---|---|
| `items` | list | required | The items decided, each `{"id","hash"}` with the hash the phone computed over the sealed bytes it drew. One item; for the approval of proposed tasks 1 to 200, sorted by id. |
| `decision` | string | required | The decision's name, as the sealed item offers it. |
| `params` | object | required | Exactly the members the decision's row names, each a string; `entries` is a list of strings. `{}` for a decision that takes none. |
| `ticket` | string | required | The ticket of decide/begin. |
| `signature` | bytes | required | The approver key's signature: ASN.1 ECDSA P-256 over SHA-256 of the message. |

Answers [Done](#type-done):

| Member | Type | | What it holds |
|---|---|---|---|
| `kind` | string | always | The kind decided. |
| `decision` | string | always | The decision made. |
| `items` | list of string | always | The ids decided. |
| `at` | time | always | When it was recorded. |
| `result` | object of strings | always | What came of it, in fixed names (a lease's end, how many entries applied). Names may be added. |

Refusals of its own: `gone`, `changed`, `row`, `params`, `ticket`, `signature`, `kept_out`, `paused`.

```text
POST /api/owner/v1/decide
{"items":[{"id":"gates:01JPH0NE0000000000000000G1","hash":"sha256:12118c5d41cf42f333edadd0e6c320690ea6fe18e462e6cec85bcb418cc5795f"}],"decision":"clear","params":{"note":"Go ahead."},"ticket":"v1.1798286700.AAECAwQFBgcICQoLDA0ODw","signature":"MEQCIBtqWZ5c0vJYQ1p7m2Q3wq0c3V8hXyqk1F0s2nT4d6aLAiA7yZ3mK1p0Xb2c9dQe5fR8gH1jT4uW6vY0zA2bC3dE5g"}
```

```json
{
  "kind": "gates",
  "decision": "clear",
  "items": [
    "gates:01JPH0NE0000000000000000G1"
  ],
  "at": "2026-12-26T12:00:00Z",
  "result": {
    "cleared": "1"
  }
}
```

## POST /api/owner/v1/unlock/{project}/begin {#unlock-project-begin}

Begins this phone's unlock of a locked project. The phone signs `seamless phone unlock v1`, one zero byte, and the canonical JSON of `{challenge, credential, device, project, unlock}`.

Credential: a phone's session.

Body: No body, or `{}`.

Answers [UnlockTicket](#type-unlockticket):

| Member | Type | | What it holds |
|---|---|---|---|
| `unlock` | string | always | The unlock's id, a member of the signed message. |
| `project` | string | always | The project, a member of the signed message. |
| `challenge` | bytes | always | The unlock's challenge, a member of the signed message. |
| `credential` | string | always | This phone's approver credential, a member of the signed message. |
| `device` | string | always | This phone's device id, a member of the signed message. |
| `expires_at` | time | always | When the begun unlock stops being good (5 minutes). |

Refusals of its own: `not_locked`, `kept_out`, `paused`.

```text
POST /api/owner/v1/unlock/example-finance/begin
```

```json
{
  "unlock": "01JPH0NE0000000000000000W1",
  "project": "example-finance",
  "challenge": "ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA",
  "credential": "01JPH0NE0000000000000000C1",
  "device": "01JPH0NE0000000000000000D1",
  "expires_at": "2026-12-26T12:05:00Z"
}
```

## POST /api/owner/v1/unlock/{project} {#unlock-project-open}

Opens the locked project for this phone alone, for the approver key's signature over the unlock message. It is never a lease: no agent reads through it.

Credential: a phone's session.

| Body member | Type | | What it holds |
|---|---|---|---|
| `unlock` | string | required | The unlock's id, of begin. |
| `signature` | bytes | required | The approver key's signature over the unlock message. |

Answers [Unlock](#type-unlock):

| Member | Type | | What it holds |
|---|---|---|---|
| `unlock` | string | always | The unlock's id. |
| `project` | string | always | The locked project it opens, for this phone alone. |
| `expires_at` | time | always | When it ends by itself (3 hours, or peer_auth.max_lease when that is shorter). |

Refusals of its own: `not_locked`, `kept_out`, `paused`, `ticket`, `signature`.

```text
POST /api/owner/v1/unlock/example-finance
{"unlock":"01JPH0NE0000000000000000W1","signature":"MEQCIBtqWZ5c0vJYQ1p7m2Q3wq0c3V8hXyqk1F0s2nT4d6aLAiA7yZ3mK1p0Xb2c9dQe5fR8gH1jT4uW6vY0zA2bC3dE5g"}
```

```json
{
  "unlock": "01JPH0NE0000000000000000W1",
  "project": "example-finance",
  "expires_at": "2026-12-26T15:00:00Z"
}
```

## POST /api/owner/v1/unlock/{project}/end {#unlock-project-end}

Locks the project again for this phone, at once. It asks for no signature: it only takes the phone's own access away. The phone's streams end, and it drops what it held of the project.

Credential: a phone's session.

Body: No body, or `{}`.

Answers [Relocked](#type-relocked):

| Member | Type | | What it holds |
|---|---|---|---|
| `project` | string | always | The project locked again for this phone. |
| `locked` | boolean | always | Always true: the project is not open for this phone, whether or not it was. |

```text
POST /api/owner/v1/unlock/example-finance/end
```

```json
{
  "project": "example-finance",
  "locked": true
}
```

## GET /api/owner/v1/unlocks {#unlocks}

What this phone has open now, and which locked projects it has not opened.

Credential: a phone's session.

Answers [Unlocks](#type-unlocks):

| Member | Type | | What it holds |
|---|---|---|---|
| `unlocks` | list of [Unlock](#type-unlock) | always | What this phone has open, what ends first first. |
| `locked` | list of string | always | The locked projects it has not opened, by name. |

```text
GET /api/owner/v1/unlocks
```

```json
{
  "unlocks": [
    {
      "unlock": "01JPH0NE0000000000000000W1",
      "project": "example-finance",
      "expires_at": "2026-12-26T15:00:00Z"
    }
  ],
  "locked": []
}
```

## GET /api/owner/v1/plans {#plans}

The Work board's plans: every plan still open by state, or the shipped ones. What waits on the owner in a scope is the needs list's items of that project: the board keeps no second list.

Credential: a phone's session.

| Query | Type | | What it holds |
|---|---|---|---|
| `project` | string | optional | A project's name, or `global` for the global scope. Absent: every project this phone reads. |
| `lens` | string | optional | `plans` (every plan still open, the default) or `shipped`. |
| `window` | string | optional | With the shipped lens: `24h`, `7d` (the default), `30d` or `all`. |
| `limit` | number | optional | How many rows the page holds at most: 1 to 200, 50 when absent. |
| `after` | cursor | optional | The `next` of the page before. Absent for the first page. |

Answers [Plans](#type-plans):

| Member | Type | | What it holds |
|---|---|---|---|
| `plans` | list of [PlanRow](#type-planrow) | always | This page's plans, in the board's order: group by group. |
| `next` | cursor | optional | The cursor of the next page. |
| `counts` | object of numbers | always | How many plans each state holds under the filter, whole list: needs_you, in_progress, stalled, ready, shipped (the shipped ones the lens lists) and shipped_all. |
| `projects` | list of [ProjectCount](#type-projectcount) | always | The project menu: each project with a plan the board lists, and how many. |
| `locked` | list of string | always | The locked projects this phone has not opened: their plans are left out. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

Refusals of its own: `locked`, `cursor`.

```text
GET /api/owner/v1/plans?limit=2
```

```json
{
  "plans": [
    {
      "project": "example-ops",
      "plan": "ship-the-thing",
      "title": "Ship the thing",
      "source": "composed",
      "state": "needs_you",
      "answer": {
        "lead": "1 step waits on you."
      },
      "steps": {
        "total": 3,
        "done": 1,
        "dropped": 0,
        "in_progress": 0,
        "open": 2,
        "gates_open": 0
      },
      "note": "01JPH0NE0000000000000000N1",
      "updated": "2026-12-26T11:00:00Z"
    },
    {
      "project": "example-ops",
      "plan": "tidy-the-logs",
      "title": "Tidy the logs",
      "source": "composed",
      "state": "ready",
      "answer": {
        "lead": "2 steps can start now."
      },
      "steps": {
        "total": 2,
        "done": 0,
        "dropped": 0,
        "in_progress": 0,
        "open": 2,
        "gates_open": 0
      },
      "note": "01JPH0NE0000000000000000N1",
      "updated": "2026-12-26T11:00:00Z"
    }
  ],
  "counts": {
    "in_progress": 0,
    "needs_you": 1,
    "ready": 1,
    "shipped": 0,
    "shipped_all": 4,
    "stalled": 0
  },
  "projects": [
    {
      "project": "example-ops",
      "count": 2
    }
  ],
  "locked": [
    "example-finance"
  ],
  "unlocked": []
}
```

## GET /api/owner/v1/plan {#plan}

One plan: its sentence, its steps in columns, and its dependency facts, from the one graph pass the console's card and page read.

Credential: a phone's session.

| Query | Type | | What it holds |
|---|---|---|---|
| `project` | string | required | The plan's project, `global` for the global scope. |
| `plan` | string | required | The plan's slug. |

Answers [Plan](#type-plan):

| Member | Type | | What it holds |
|---|---|---|---|
| `plan` | [PlanRow](#type-planrow) | always | The plan, as its row on the board. |
| `pace` | string | optional | What closed and in how long, in the console's words. |
| `lead` | string | optional | A composed plan's narrative description. |
| `body` | string | optional | The narrative note's body, markdown as stored. Absent when the plan has no note or its file could not be read. |
| `body_cut` | boolean | optional | The body was longer than this answer carries. |
| `columns` | list of [Column](#type-column) | always | The plan's steps in columns: now, next, then (by the graph) and done. |
| `graph` | [Graph](#type-graph) | optional | The plan's dependency facts. Absent for a plan with no step. |
| `attached` | list of [NoteRef](#type-noteref) | always | The other notes of the composition. |
| `attached_more` | number | optional | How many further notes are attached: attached holds 200. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

Refusals of its own: `locked`, `not_found`.

```text
GET /api/owner/v1/plan?project=example-ops&plan=ship-the-thing
```

```json
{
  "plan": {
    "project": "example-ops",
    "plan": "ship-the-thing",
    "title": "Ship the thing",
    "source": "composed",
    "state": "needs_you",
    "answer": {
      "lead": "1 step waits on you."
    },
    "steps": {
      "total": 3,
      "done": 1,
      "dropped": 0,
      "in_progress": 0,
      "open": 2,
      "gates_open": 0
    },
    "note": "01JPH0NE0000000000000000N1",
    "updated": "2026-12-26T11:00:00Z"
  },
  "pace": "1 step closed in 2 days",
  "body": "# Ship the thing\n\nWhy, and in what order.\n",
  "columns": [
    {
      "key": "now",
      "steps": [
        {
          "id": "01JPH0NE0000000000000000G1",
          "title": "Decide the cutover day",
          "kind": "gate",
          "status": "open",
          "word": {
            "key": "waiting",
            "text": "waiting on the owner"
          },
          "waits": [
            {
              "who": "owner",
              "what": "the cutover day",
              "decision": "Friday or Monday?"
            }
          ],
          "unblocks": 1,
          "created": "2026-12-24T12:00:00Z",
          "item": "gates:01JPH0NE0000000000000000G1"
        }
      ]
    },
    {
      "key": "next",
      "steps": [
        {
          "id": "01JPH0NE0000000000000000T2",
          "title": "Cut over",
          "kind": "step",
          "status": "open",
          "word": {
            "key": "waiting",
            "text": "waiting on the owner"
          },
          "blocked_by": [
            {
              "id": "01JPH0NE0000000000000000G1",
              "title": "Decide the cutover day",
              "project": "example-ops",
              "status": "open",
              "gate": true
            }
          ],
          "created": "2026-12-24T13:00:00Z"
        }
      ]
    },
    {
      "key": "then",
      "steps": []
    },
    {
      "key": "done",
      "steps": [
        {
          "id": "01JPH0NE0000000000000000T1",
          "title": "Write the runbook",
          "kind": "step",
          "status": "done",
          "word": {
            "key": "done",
            "text": "done"
          },
          "created": "2026-12-23T12:00:00Z",
          "closed": "2026-12-25T12:00:00Z"
        }
      ]
    }
  ],
  "graph": {
    "edges": [
      {
        "task": "01JPH0NE0000000000000000T2",
        "depends_on": "01JPH0NE0000000000000000G1"
      }
    ],
    "layers": [
      [
        "01JPH0NE0000000000000000G1"
      ],
      [
        "01JPH0NE0000000000000000T2"
      ]
    ],
    "start": [],
    "no_dependency_between": [],
    "start_paths": [],
    "steps": [
      {
        "id": "01JPH0NE0000000000000000G1",
        "layer": 0,
        "column": "now",
        "ready": false,
        "unblocks": 1,
        "held_by": [
          "01JPH0NE0000000000000000G1"
        ]
      },
      {
        "id": "01JPH0NE0000000000000000T2",
        "layer": 1,
        "column": "next",
        "ready": false,
        "unblocks": 0,
        "held_by": [
          "01JPH0NE0000000000000000G1"
        ]
      }
    ],
    "gates": [
      {
        "id": "01JPH0NE0000000000000000G1",
        "holds": [
          "01JPH0NE0000000000000000T2"
        ]
      }
    ],
    "longest_chain": [
      "01JPH0NE0000000000000000G1",
      "01JPH0NE0000000000000000T2"
    ],
    "cycle": [],
    "outside": [
      {
        "id": "01JPH0NE0000000000000000K1",
        "title": "A task elsewhere",
        "project": "example-ops",
        "status": "open",
        "word": {
          "key": "ready",
          "text": "ready"
        }
      }
    ]
  },
  "attached": [],
  "unlocked": []
}
```

## GET /api/owner/v1/tasks {#tasks}

The tasks outside a plan, and the plan steps that wait on the owner, in the list's groups and order. A project's plans and tasks are this address and `plans`, each with `project`.

Credential: a phone's session.

| Query | Type | | What it holds |
|---|---|---|---|
| `project` | string | optional | A project's name, or `global` for the global scope. Absent: every project this phone reads. |
| `limit` | number | optional | How many rows the page holds at most: 1 to 200, 50 when absent. |
| `after` | cursor | optional | The `next` of the page before. Absent for the first page. |

Answers [Tasks](#type-tasks):

| Member | Type | | What it holds |
|---|---|---|---|
| `tasks` | list of [TaskRow](#type-taskrow) | always | This page's tasks, in the list's order: group by group. |
| `next` | cursor | optional | The cursor of the next page. |
| `counts` | object of numbers | always | The list's tally, whole list: open, in_progress, lapsed, unclaimed, ready, blocked, waiting, proposed, closed_recent. |
| `projects` | list of [ProjectCount](#type-projectcount) | always | The project menu: each project with unfinished tasks, and how many. |
| `locked` | list of string | always | The locked projects this phone has not opened: their tasks are left out. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

Refusals of its own: `locked`, `cursor`.

```text
GET /api/owner/v1/tasks?project=example-ops&limit=2
```

```json
{
  "tasks": [
    {
      "id": "01JPH0NE0000000000000000G1",
      "title": "Decide the cutover day",
      "project": "example-ops",
      "plan": "ship-the-thing",
      "group": "needs",
      "kind": "gate",
      "status": "open",
      "word": {
        "key": "waiting",
        "text": "waiting"
      },
      "gate": {
        "who": "owner",
        "what": "the cutover day",
        "decision": "Friday or Monday?",
        "open": true
      },
      "created": "2026-12-26T09:00:00Z",
      "updated": "2026-12-26T10:00:00Z",
      "item": "gates:01JPH0NE0000000000000000G1"
    },
    {
      "id": "01JPH0NE0000000000000000T2",
      "title": "Rotate the staging key",
      "project": "example-ops",
      "group": "ready",
      "kind": "step",
      "status": "open",
      "word": {
        "key": "ready",
        "text": "ready"
      },
      "created": "2026-12-26T09:00:00Z",
      "updated": "2026-12-26T10:00:00Z"
    }
  ],
  "next": "c1.MDFKUEgwTkUwMDAwMDAwMDAwMDAwMDAwVDI",
  "counts": {
    "blocked": 0,
    "closed_recent": 5,
    "in_progress": 0,
    "lapsed": 0,
    "open": 3,
    "proposed": 0,
    "ready": 2,
    "unclaimed": 0,
    "waiting": 1
  },
  "projects": [
    {
      "project": "example-ops",
      "count": 3
    }
  ],
  "locked": [
    "example-finance"
  ],
  "unlocked": []
}
```

## GET /api/owner/v1/task {#task}

One task: its body, its state, both directions of its dependencies and its history.

Credential: a phone's session.

| Query | Type | | What it holds |
|---|---|---|---|
| `id` | string | required | The task's id. |

Answers [Task](#type-task):

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The task's id. |
| `title` | string | always | Its title. |
| `project` | string | always | Its project, empty for the global scope. |
| `plan` | string | optional | The plan it is a step of. |
| `kind` | string | always | step or gate. |
| `status` | string | always | Its stored status. |
| `word` | [Word](#type-word) | always | Its state in the owner's words. |
| `body` | string | always | Its body, markdown as stored. |
| `body_cut` | boolean | optional | The body was longer than this answer carries. |
| `gate` | [Gate](#type-gate) | optional | Its own gate, open or handled. |
| `creator` | [Session](#type-session) | optional | The session that created it. |
| `holder` | [Session](#type-session) | optional | The session its claim names. |
| `claim_live` | boolean | optional | Whether that claim is live. |
| `lease_expires_at` | time | optional | When the lease ends, or ended. |
| `depends_on` | list of [TaskRef](#type-taskref) | always | The tasks it waits on. |
| `blocks` | list of [TaskRef](#type-taskref) | always | The tasks that wait on it. |
| `depends_on_more` | number | optional | How many further tasks it waits on: depends_on holds 200. |
| `blocks_more` | number | optional | How many further tasks wait on it: blocks holds 200. |
| `locked_blockers` | list of string | optional | The locked projects, once per blocker, that hold blockers this phone cannot read. |
| `account` | string | optional | The restricted account that created it. |
| `filed` | string | optional | The console's line for a task an executor filed for a requester. |
| `history` | list of [HistoryEntry](#type-historyentry) | always | What happened to it, oldest first. |
| `history_more` | boolean | optional | Older history was left out. |
| `created` | time | always | When it was created. |
| `updated` | time | always | When it last changed. |
| `closed` | time | optional | When it closed. |
| `item` | string | optional | The id of its item in the needs list, when one waits on the owner there: what GET item answers. A task has one at most. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

Refusals of its own: `not_found`.

```text
GET /api/owner/v1/task?id=01JPH0NE0000000000000000T2
```

```json
{
  "id": "01JPH0NE0000000000000000T2",
  "title": "Rotate the staging key",
  "project": "example-ops",
  "kind": "step",
  "status": "open",
  "word": {
    "key": "ready",
    "text": "ready"
  },
  "body": "Rotate it, then tell the on-call.\n",
  "creator": {
    "id": "01JPH0NE0000000000000000S1",
    "name": "planner"
  },
  "depends_on": [],
  "blocks": [
    {
      "id": "01JPH0NE0000000000000000K1",
      "title": "Update the changelog",
      "status": "open"
    }
  ],
  "history": [
    {
      "verb": "created",
      "at": "2026-12-26T09:00:00Z",
      "who": {
        "id": "01JPH0NE0000000000000000S1",
        "name": "planner"
      }
    }
  ],
  "created": "2026-12-26T09:00:00Z",
  "updated": "2026-12-26T10:00:00Z",
  "unlocked": []
}
```

## GET /api/owner/v1/diary {#diary}

One local day of the Diary: what was worked on, by which agents, and what it took.

Credential: a phone's session.

| Query | Type | | What it holds |
|---|---|---|---|
| `day` | day | optional | The local day. Absent: today. |

Answers [Diary](#type-diary):

| Member | Type | | What it holds |
|---|---|---|---|
| `day` | day | always | The local day. |
| `start` | time | always | Its first instant. |
| `end` | time | always | The next midnight. |
| `hours` | number | always | How many hours it has: 23, 24 or 25. |
| `utc_offset` | number | always | How far the server's clock is ahead of UTC when the day starts, in seconds (negative behind it). Tell the day's times by it, and by clock_change from that instant on. |
| `clock_change` | [ClockChange](#type-clockchange) | optional | The day the server's clock changes: when, and to what. Absent on every other day. |
| `today` | boolean | always | The day is still under way: every number is so far. |
| `earlier` | day | always | The day before. |
| `later` | day | optional | The day after, absent for today. |
| `first` | day | optional | The first day anything is recorded of, as this phone reads it: no day before it has anything. Absent when nothing is recorded, or when the server could not tell. |
| `headline` | string | always | The day's headline, computed. |
| `character` | string | always | The day's character: one word. |
| `character_rule` | string | optional | The rule that word met. |
| `use` | [DiaryUse](#type-diaryuse) | always | The day's usage, each session counted once. |
| `facts` | object of numbers | always | The day's counts: sessions, short_sessions, projects, tasks_closed, tasks_created, plans_shipped, plans_drafted, kept, unreported, output_tokens. Names may be added. |
| `spotlight` | list of [DiaryThread](#type-diarythread) | always | The day's meaningful work, most significant first. |
| `also` | list of [DiaryThread](#type-diarythread) | always | Every other thread. |
| `short` | [DiaryUse](#type-diaryuse) | always | The short sessions, folded into one line. |
| `short_sessions` | list of [DiarySession](#type-diarysession) | always | Those sessions, most busy first. They are in no thread. |
| `tasks_closed` | list of [DiaryMove](#type-diarymove) | always | Every task closed as done on the day, in the order they last changed: the ones facts counts. Each is among its thread's moved tasks too. |
| `kept` | list of [DiaryKept](#type-diarykept) | always | The memories, notes and trials written on the day. |
| `moments` | list of [DiaryMoment](#type-diarymoment) | always | The day's moments. |
| `agents` | list of [DiaryAgent](#type-diaryagent) | always | The day by agent, most busy first. |
| `projects` | list of [DiaryProject](#type-diaryproject) | always | The day by project, most busy first. |
| `by_hour` | list of [DiaryHour](#type-diaryhour) | always | The day by local hour. |
| `more` | object of numbers | optional | How many entries each of the day's lists left out, by the list's name: a list holds 100. The Diary's page on the console shows them. |
| `locked` | list of string | always | The locked projects this phone has not opened: their work is absent from the day. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

Refusals of its own: `feature_off`, `not_found`.

```text
GET /api/owner/v1/diary?day=2026-12-24
```

```json
{
  "day": "2026-12-24",
  "start": "2026-12-24T00:00:00Z",
  "end": "2026-12-25T00:00:00Z",
  "hours": 24,
  "utc_offset": 0,
  "today": false,
  "earlier": "2026-12-23",
  "later": "2026-12-25",
  "first": "2026-03-02",
  "headline": "One step of ship-the-thing closed.",
  "character": "steady",
  "character_rule": "one plan moved",
  "use": {
    "busy_seconds": 1860,
    "agent_minutes": 43,
    "tokens": 2000,
    "sessions": 2
  },
  "facts": {
    "kept": 1,
    "output_tokens": 800,
    "plans_drafted": 0,
    "plans_shipped": 0,
    "projects": 1,
    "sessions": 2,
    "short_sessions": 1,
    "tasks_closed": 1,
    "tasks_created": 0,
    "unreported": 1
  },
  "spotlight": [
    {
      "key": "plan:example-ops:ship-the-thing",
      "kind": "plan",
      "label": "ship-the-thing",
      "project": "example-ops",
      "plan": "ship-the-thing",
      "start": {
        "closed": 0,
        "total": 3
      },
      "end": {
        "closed": 1,
        "total": 3
      },
      "moved": [
        {
          "task": {
            "kind": "task",
            "id": "01JPH0NE0000000000000000T2",
            "title": "Rotate the staging key",
            "project": "example-ops",
            "resolved": true,
            "status": "done"
          },
          "from": "open",
          "to": "done",
          "at": "2026-12-24T15:00:00Z",
          "closed": true
        }
      ],
      "sessions": [
        {
          "session": {
            "kind": "session",
            "id": "01JPH0NE0000000000000000S1",
            "title": "planner",
            "project": "example-ops",
            "resolved": true,
            "status": "completed"
          },
          "harness": "claude-code",
          "model": "example-model",
          "about": "Rotated the staging key",
          "use": {
            "busy_seconds": 1800,
            "agent_minutes": 42,
            "tokens": 2000
          },
          "started": true,
          "ended": true
        }
      ],
      "use": {
        "busy_seconds": 1800,
        "agent_minutes": 42,
        "tokens": 2000,
        "sessions": 1
      },
      "kept": [
        {
          "kind": "memory",
          "id": "01JPH0NE0000000000000000M1",
          "title": "staging-key-rotation",
          "project": "example-ops",
          "resolved": true,
          "status": "active"
        }
      ],
      "commits": [],
      "reasons": [
        "tasks_closed"
      ]
    }
  ],
  "also": [],
  "short": {
    "busy_seconds": 60,
    "agent_minutes": 1,
    "tokens": 0,
    "sessions": 1
  },
  "short_sessions": [
    {
      "session": {
        "kind": "session",
        "id": "01JPH0NE0000000000000000S2",
        "title": "cc/2b3c",
        "project": "example-ops",
        "resolved": true,
        "status": "completed"
      },
      "harness": "codex",
      "about": "Asked what the runbook says",
      "use": {
        "busy_seconds": 60,
        "agent_minutes": 1,
        "tokens": 0
      },
      "unreported": true,
      "busy_from_agent": true,
      "started": true,
      "ended": true
    }
  ],
  "tasks_closed": [
    {
      "task": {
        "kind": "task",
        "id": "01JPH0NE0000000000000000T2",
        "title": "Rotate the staging key",
        "project": "example-ops",
        "resolved": true,
        "status": "done"
      },
      "from": "open",
      "to": "done",
      "at": "2026-12-24T15:00:00Z",
      "closed": true
    }
  ],
  "kept": [
    {
      "item": {
        "kind": "memory",
        "id": "01JPH0NE0000000000000000M1",
        "title": "staging-key-rotation",
        "project": "example-ops",
        "resolved": true,
        "status": "active"
      },
      "new": true,
      "at": "2026-12-24T15:00:00Z"
    }
  ],
  "moments": [
    {
      "kind": "mishap",
      "at": "2026-12-24T14:00:00Z",
      "text": "ran the wrong target once",
      "ref": {
        "kind": "event",
        "id": "01JPH0NE0000000000000000E1",
        "title": "ran the wrong target once",
        "project": "example-ops",
        "resolved": true
      },
      "session": {
        "kind": "session",
        "id": "01JPH0NE0000000000000000S1",
        "title": "planner",
        "project": "example-ops",
        "resolved": true,
        "status": "completed"
      }
    }
  ],
  "agents": [
    {
      "harness": "claude-code",
      "model": "example-model",
      "use": {
        "busy_seconds": 1800,
        "agent_minutes": 42,
        "tokens": 2000,
        "sessions": 1
      }
    },
    {
      "harness": "codex",
      "use": {
        "busy_seconds": 60,
        "agent_minutes": 1,
        "tokens": 0,
        "sessions": 1
      }
    }
  ],
  "projects": [
    {
      "project": "example-ops",
      "label": "example-ops",
      "use": {
        "busy_seconds": 1860,
        "agent_minutes": 43,
        "tokens": 2000,
        "sessions": 2
      }
    }
  ],
  "by_hour": [
    {
      "start": "2026-12-24T15:00:00Z",
      "busy_seconds": 1860,
      "agent_minutes": 43,
      "tokens": 2000
    }
  ],
  "locked": [
    "example-finance"
  ],
  "unlocked": []
}
```

## GET /api/owner/v1/push {#push}

What the server holds of this phone's push registration. A push wakes the app and carries nothing to show: its body is a wake row's id and kind, and the app reads the list. The address exists only on a server that sends pushes: elsewhere it answers `path`.

Credential: a phone's session.

Answers:

| Member | Type | | What it holds |
|---|---|---|---|
| `registration` | object | required | This phone's registration, or null: `kind`, and `host`, the host of the endpoint it registered. The endpoint itself is in no answer. |
| `last` | object | required | What became of the newest push to this phone, or null: `at` (a time, with a fraction of a second), `outcome` (`sent`, `gone`, `later`, `refused`, `register-again`, `not-sent`, `gave-up`), and where there is one the push service's `status` and a `why`. After `register-again` the push service refuses this server's key for good: the phone makes a new endpoint and registers it. |
| `public_key` | string | required | The key an endpoint has to be made for (a web push client's applicationServerKey). A phone whose endpoint was made for another key makes a new one and registers it. |
| `kinds` | list of string | required | The kinds of registration this server takes: `fcm`, `unifiedpush`. |

Refusals of its own: `kind`, `endpoint`, `host`, `key`.

## POST /api/owner/v1/push {#push-register}

Registers where this phone is woken, in place of the registration it had. At most 4096 bytes.

Credential: a phone's session.

| Body member | Type | | What it holds |
|---|---|---|---|
| `kind` | string | required | `fcm` or `unifiedpush`. |
| `endpoint` | string | required | The push endpoint: https, for `fcm` the push host of that service and no other. |
| `p256dh` | bytes | required | The phone's web push public key. |
| `auth` | bytes | required | The phone's web push auth secret. |

Answers:

| Member | Type | | What it holds |
|---|---|---|---|
| `kind` | string | required | The kind registered. |
| `host` | string | required | The endpoint's host. |

Refusals of its own: `kind`, `endpoint`, `host`, `key`.

## DELETE /api/owner/v1/push {#push-forget}

Forgets this phone's registration. It answers 204 and no body, also when there was none.

Credential: a phone's session.

## GET /api/owner/v1/stream {#stream}

One long answer of server-sent events (`text/event-stream`): something began to wait on the owner. It ends with the session and with the first of this phone's unlocks to end; open another. A phone holds two at most: a third ends the oldest.

Credential: a phone's session.

| Query | Type | | What it holds |
|---|---|---|---|
| `after` | string | optional | The id of the last wake row the phone handled, or the list's `wake.cursor`. Absent: the stream starts at now. A `Last-Event-ID` header is read in its place. |

Each event has a name (`event:`) and one JSON object (`data:`); a wake event's `id:` is its row's id. An event of a name a client does not know is skipped.

| Event | Data | When |
|---|---|---|
| `open` | [StreamOpen](#type-streamopen) | First, once. |
| `wake` | [Signal](#type-signal) | Something began to wait. Fetch the list or the item: a signal is a hint, never a fact to show. |
| `beat` | `{}` | Every 25 seconds, so a dead connection is told from a quiet one. |
| `reset` | [StreamReset](#type-streamreset) | The cursor was not one this server knows (another database, a backup restored). Load the list again. |
| `end` | [StreamEnd](#type-streamend) | Last, when the server ends the stream. A stream that ends without it lost its connection, or its phone was revoked. |

Refusals of its own: `limit`.

```text
GET /api/owner/v1/stream
```

```text
event: open
data: {"cursor":"0","beat":25,"until":"2026-12-26T12:15:00Z"}

event: wake
id: 01JPH0NE0000000000000000R1
data: {"id":"01JPH0NE0000000000000000R1","kind":"gates","ts":"2026-12-26T11:10:00Z","item":"gates:01JPH0NE0000000000000000G1"}

event: wake
id: 01JPH0NE0000000000000000R2
data: {"id":"01JPH0NE0000000000000000R2","kind":"gates","ts":"2026-12-26T11:20:00Z"}

event: wake
id: 01JPH0NE0000000000000000R3
data: {"id":"01JPH0NE0000000000000000R3","kind":"held","ts":"2026-12-26T11:59:00Z","item":"held:01JPH0NE0000000000000000H1"}

event: end
data: {"reason":"unlock"}
```

## What holds an item's detail {#detail-checks}

A line of [Detail](#type-detail) carries `check`, the rule by which a phone holds it to the sealed item, or `unsigned`. The sum is the one of the phone's vectors: SHA-256 over each member's length in bytes as a decimal number, a colon and its bytes, written `sha256:` and 64 hex digits. The server applies each rule before it names it, so a line that fails its rule on the phone is a fault: show nothing of it.

| `check` | Kind | The rule |
|---|---|---|
| `body` | `step-approval` | `value` is the task's whole body. It holds when the sum over the one member `value` is the `sum` of the sealed line `body`; when that line has no `sum`, when `value` is that line's `value`; when the item has no such line, when `value` is empty. |
| `content` | `held` | `value` is the write's whole content, nothing blanked. It holds against the sealed line `content` as a body does against `body`. A content with something blanked is served `blanked` and unsigned: it cannot match. |
| `holds` | `gates` | `values` is every title the gate holds, in order. It holds when the sum over the titles, each a member, is the `sum` of the sealed line `holds`; when that line has no `sum`, when `values` is that line's `values`. |
| `declaration` | `lock-declarations` | The lines `aliases` (each value an alias's kind, one space, the alias) and `projects` hold together, a missing one as an empty list: when the sealed line `sum` is the sum over the lines `lock`, `name` and `host`, the sum of `refs`, `slots` (`1` when the item has no such line), the sum over each alias's kind and alias in turn, and the sum of the projects. |
| `file` | `plan-approval` | `bytes` is the plan's note file. It holds when the lowercase hex of its SHA-256 is the `value` of the sealed line `sum`. |

Everything else is unsigned: a plan's steps, a gate's chain, a claim holder's state, a held write's diff, a warrant's parsed fields, the mishap reports, a conversation's counterparts and the durations offered with their cap.

## Types {#types}

### Hello {#type-hello}

| Member | Type | | What it holds |
|---|---|---|---|
| `versions` | list of number | always | The versions of the owner API this server serves, each under its own prefix (/api/owner/v1), lowest first. |
| `ending` | list of number | always | The versions among them that a later release of the server stops serving. An app built for one of them says that it needs an update. |

### Needs {#type-needs}

| Member | Type | | What it holds |
|---|---|---|---|
| `count` | number | always | How many items of the whole list block, on every page: the number the console's Home shows for the same reach, from the same call. |
| `state` | hash | always | One digest of the whole list as this phone may read it: every id and content hash, in order. The same on every page while nothing moved; when it moves between two pages, start again. |
| `items` | list of [ListedItem](#type-listeditem) | always | This page's items, in the console's order. |
| `next` | cursor | optional | The cursor of the next page. Absent on the last one. |
| `locked` | list of string | always | The locked projects this phone has not opened, by name. Nothing of them is in the list or the count, but for an access request, a lock's declaration and a device pairing, which no lock hides. |
| `unlocked` | list of string | always | The locked projects this phone has open now. An answer that names one may hold their content: keep it in memory only, and drop it when the unlock ends. |
| `wake` | [Wake](#type-wake) | optional | The wake rows as they stand. On the first page only, and absent when the server could not read them. |

### ListedItem {#type-listeditem}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The item's id: its kind, a colon, and the thing's own id. |
| `blocks` | boolean | always | Whether an agent or a plan waits on the owner for it. The count counts these. |
| `sealed` | bytes | optional | The item: exactly the bytes its content hash is over (RFC 8785). Hash them, parse them strictly, and draw the item from that parse alone. |
| `unsealed` | boolean | optional | True in place of sealed for an item the server could not put in canonical form (it holds invalid UTF-8). It waits and counts; a phone cannot draw or decide it. |

### Wake {#type-wake}

| Member | Type | | What it holds |
|---|---|---|---|
| `cursor` | string | always | The newest wake row's id (0 while there is none). Open the stream with after set to it and nothing is missed between this list and the stream. |
| `waiting` | list of [Signal](#type-signal) | always | The wake rows whose items still wait, oldest first. A reduced row (no item) is all this phone is told of something that waits where it cannot look. |
| `more` | number | optional | How many older wake rows were left out: waiting holds the newest 200. |

### Signal {#type-signal}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The row's own id: the cursor that resumes the stream after it, and the id a push notification carries. It says nothing of the item. |
| `kind` | string | always | The item's kind. |
| `ts` | time | always | When the wait was noticed. |
| `item` | string | optional | The item's id. Absent in a reduced row: the item is in a locked project this phone has not opened, or of a kind the stream never names (a board conversation, a thing whose id is not a ULID). |

### Item {#type-item}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The item's id. |
| `blocks` | boolean | always | Whether it blocks. |
| `sealed` | bytes | optional | The item's sealed bytes, as in the list: the same item with the same hash. |
| `unsealed` | boolean | optional | True in place of sealed for an item that has no canonical form. |
| `facts` | bytes | optional | An access request: the daemon's canonical facts (RFC 8785). Draw the request from these bytes and bind their hash. |
| `entries` | list of [Entry](#type-entry) | optional | The proposals review: one page of its entries, newest first. Page them with limit and after. |
| `next` | cursor | optional | The cursor of the next page of entries. |
| `detail` | list of [Detail](#type-detail) | always | What the one-item read adds. No part of the item's hash: each line says how it is held (check) or that it is unsigned. |
| `reports` | list of [Report](#type-report) | optional | The mishaps review: the reports not yet reviewed, newest first, at most 100. Unsigned. |
| `reports_more` | number | optional | How many older reports wait to be reviewed too: reports holds the newest 100. Say so before mark-reviewed is signed: it marks them all. The item's page on the console shows them. |
| `choices` | [Choices](#type-choices) | optional | What the server offers for the parameters the owner chooses. Unsigned. |
| `advisory` | boolean | optional | An access request on a server without peer_auth: the approval is advisory, since any process holding the server's key can make it too. Say so before it is signed. Unsigned. |
| `page` | string | optional | The item's page on the console, as a path under the origin this phone paired with: where a decision a phone does not make (a warrant's signature) is made, in the browser. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

### Entry {#type-entry}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The entry's id: what a decision's entries parameter names. |
| `sealed` | bytes | always | The entry: exactly the bytes its sum is over (RFC 8785, {v, id, kind, created, payload}). Hash them for the sum the decision binds. |

### Detail {#type-detail}

| Member | Type | | What it holds |
|---|---|---|---|
| `name` | string | always | The line's name within its kind. |
| `value` | string | optional | The line as text, as stored: lines kept, nothing made visible. Draw control and format characters so that they are seen. |
| `values` | list of string | optional | A list line's values, in order. |
| `at` | time | optional | A time line. |
| `bytes` | bytes | optional | A line that is bytes (a plan's note file). |
| `cut` | boolean | optional | There is more than the line holds. |
| `altered` | boolean | optional | Invalid UTF-8 was replaced: the line is not the stored bytes. |
| `blanked` | boolean | optional | What looks like a secret was blanked, as on the console. |
| `check` | string | optional | The rule by which a phone holds this line to the sealed item (the table below). A line with a rule a client does not know is unsigned. |
| `unsigned` | boolean | optional | No signature covers this line: mark it so. Every line has check or unsigned, never both. |

### Report {#type-report}

| Member | Type | | What it holds |
|---|---|---|---|
| `at` | string | always | When it was reported, in the form the through parameter takes (UTC, nine digits of fraction). The newest one shown is the value of through. |
| `type` | string | optional | The report's type word. |
| `project` | string | optional | The project it was reported in. |
| `session` | string | optional | The reporting session's name. |
| `text` | string | always | The report, in the agent's words. |

### Choices {#type-choices}

| Member | Type | | What it holds |
|---|---|---|---|
| `durations` | list of string | optional | The duration words this decision takes. |
| `cap` | string | optional | The longest time a chosen duration lasts on this server (peer_auth.max_lease), as a Go duration, when one is set. |
| `counterparts` | list of [Counterpart](#type-counterpart) | optional | The sessions a board conversation may be opened with. |
| `counterparts_more` | number | optional | How many further sessions there are: counterparts holds 200. |

### Counterpart {#type-counterpart}

| Member | Type | | What it holds |
|---|---|---|---|
| `session` | string | always | The session's id: the value of the counterpart parameter. |
| `name` | string | optional | Its name. |
| `project` | string | optional | Its project. |

### Ticket {#type-ticket}

| Member | Type | | What it holds |
|---|---|---|---|
| `ticket` | string | always | The ticket: sent back with the signature, and a member of the signed message. Nothing is stored for it. |
| `challenge` | bytes | always | The ticket's challenge, a member of the signed message. |
| `bind` | object of strings | always | What the decision's kind binds beside the item's hash, as the server computed it. A phone computes the members it can from what it showed, and stops when one differs. |
| `credential` | string | always | This phone's approver credential, a member of the signed message. |
| `device` | string | always | This phone's device id, a member of the signed message. |
| `expires_at` | time | always | When the ticket stops being good (5 minutes). |

### Done {#type-done}

| Member | Type | | What it holds |
|---|---|---|---|
| `kind` | string | always | The kind decided. |
| `decision` | string | always | The decision made. |
| `items` | list of string | always | The ids decided. |
| `at` | time | always | When it was recorded. |
| `result` | object of strings | always | What came of it, in fixed names (a lease's end, how many entries applied). Names may be added. |

### UnlockTicket {#type-unlockticket}

| Member | Type | | What it holds |
|---|---|---|---|
| `unlock` | string | always | The unlock's id, a member of the signed message. |
| `project` | string | always | The project, a member of the signed message. |
| `challenge` | bytes | always | The unlock's challenge, a member of the signed message. |
| `credential` | string | always | This phone's approver credential, a member of the signed message. |
| `device` | string | always | This phone's device id, a member of the signed message. |
| `expires_at` | time | always | When the begun unlock stops being good (5 minutes). |

### Unlock {#type-unlock}

| Member | Type | | What it holds |
|---|---|---|---|
| `unlock` | string | always | The unlock's id. |
| `project` | string | always | The locked project it opens, for this phone alone. |
| `expires_at` | time | always | When it ends by itself (3 hours, or peer_auth.max_lease when that is shorter). |

### Relocked {#type-relocked}

| Member | Type | | What it holds |
|---|---|---|---|
| `project` | string | always | The project locked again for this phone. |
| `locked` | boolean | always | Always true: the project is not open for this phone, whether or not it was. |

### Unlocks {#type-unlocks}

| Member | Type | | What it holds |
|---|---|---|---|
| `unlocks` | list of [Unlock](#type-unlock) | always | What this phone has open, what ends first first. |
| `locked` | list of string | always | The locked projects it has not opened, by name. |

### Plans {#type-plans}

| Member | Type | | What it holds |
|---|---|---|---|
| `plans` | list of [PlanRow](#type-planrow) | always | This page's plans, in the board's order: group by group. |
| `next` | cursor | optional | The cursor of the next page. |
| `counts` | object of numbers | always | How many plans each state holds under the filter, whole list: needs_you, in_progress, stalled, ready, shipped (the shipped ones the lens lists) and shipped_all. |
| `projects` | list of [ProjectCount](#type-projectcount) | always | The project menu: each project with a plan the board lists, and how many. |
| `locked` | list of string | always | The locked projects this phone has not opened: their plans are left out. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

### PlanRow {#type-planrow}

| Member | Type | | What it holds |
|---|---|---|---|
| `project` | string | always | The plan's project, empty for the global scope. |
| `plan` | string | always | The plan's slug. A slug is a plan per project. |
| `title` | string | always | The narrative note's title; the slug without a note. |
| `source` | string | always | capture (a plan-mode capture) or composed. |
| `status` | string | optional | A capture's status: draft, presented, approved, abandoned, shipped. |
| `state` | string | always | The board's group: needs_you, in_progress, stalled, ready, shipped. |
| `stalled_days` | number | optional | For how many days a stalled plan has not moved. |
| `answer` | [Answer](#type-answer) | always | What the plan says of itself. |
| `steps` | [Steps](#type-steps) | always | Its steps, counted. |
| `can_approve` | boolean | optional | A captured plan that waits for the owner's approval. The decision is the item plan-approval of the needs list. |
| `note` | string | optional | The narrative note's id. |
| `updated` | time | always | The composition's last activity: its notes' and its steps'. |
| `item` | string | optional | The id of the plan's own item in the needs list, when its approval waits there. What waits on its steps is in the steps. |

### Answer {#type-answer}

| Member | Type | | What it holds |
|---|---|---|---|
| `lead` | string | always | The plan's sentence: what it says of itself, computed from its graph. |
| `rest` | string | optional | The sentences after it. |

### Steps {#type-steps}

| Member | Type | | What it holds |
|---|---|---|---|
| `total` | number | always | Every step. |
| `done` | number | always | Closed steps, dropped ones included. |
| `dropped` | number | always | How many of the closed steps were dropped. |
| `in_progress` | number | always | Steps in progress. |
| `open` | number | always | Steps not started. |
| `gates_open` | number | always | Open gates: gate tasks, and steps whose own gate is open. |

### ProjectCount {#type-projectcount}

| Member | Type | | What it holds |
|---|---|---|---|
| `project` | string | always | The project's slug, empty for the global scope. |
| `count` | number | always | How many rows the board lists for it. |

### Plan {#type-plan}

| Member | Type | | What it holds |
|---|---|---|---|
| `plan` | [PlanRow](#type-planrow) | always | The plan, as its row on the board. |
| `pace` | string | optional | What closed and in how long, in the console's words. |
| `lead` | string | optional | A composed plan's narrative description. |
| `body` | string | optional | The narrative note's body, markdown as stored. Absent when the plan has no note or its file could not be read. |
| `body_cut` | boolean | optional | The body was longer than this answer carries. |
| `columns` | list of [Column](#type-column) | always | The plan's steps in columns: now, next, then (by the graph) and done. |
| `graph` | [Graph](#type-graph) | optional | The plan's dependency facts. Absent for a plan with no step. |
| `attached` | list of [NoteRef](#type-noteref) | always | The other notes of the composition. |
| `attached_more` | number | optional | How many further notes are attached: attached holds 200. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

### Column {#type-column}

| Member | Type | | What it holds |
|---|---|---|---|
| `key` | string | always | now, next, then or done. |
| `steps` | list of [Step](#type-step) | always | The column's steps, in its order: at most 200. |
| `more` | number | optional | How many further steps the column has. The plan's page on the console shows them. |

### Step {#type-step}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The task's id. |
| `title` | string | always | Its title. |
| `kind` | string | always | step or gate. |
| `status` | string | always | Its stored status. |
| `word` | [Word](#type-word) | always | Its state in the owner's words. |
| `claimable` | boolean | optional | An agent could claim it now. |
| `holder` | [Session](#type-session) | optional | The session that holds its claim. |
| `claim_live` | boolean | optional | Whether that claim is live. There whenever holder is. |
| `lease_expires_at` | time | optional | When the holder's lease ends, or ended. |
| `waits` | list of [Wait](#type-wait) | optional | The open gates it waits on: who, what and the question. |
| `blocked_by` | list of [TaskRef](#type-taskref) | optional | Its unfinished blockers, nearest first (the first two; blocked_by_more counts the rest). |
| `blocked_by_more` | number | optional | How many more blockers it has. |
| `unblocks` | number | optional | How many unfinished tasks wait on it through the whole chain. |
| `locked_blockers` | list of string | optional | The locked projects, once per blocker, that hold blockers this phone cannot read. |
| `created` | time | always | When it was created. |
| `closed` | time | optional | When it closed. |
| `item` | string | optional | The id of its item in the needs list, when one waits on the owner there: what GET item answers. A task has one at most. |

### Word {#type-word}

| Member | Type | | What it holds |
|---|---|---|---|
| `key` | string | always | The stable name: ready, in-progress, claim-lapsed, unclaimed, blocked, waiting, proposed, done, dropped, open. |
| `text` | string | always | What the console prints for it (waiting on the owner). Not frozen. |

### Session {#type-session}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | optional | The session's id. |
| `name` | string | always | Its name. |

### Wait {#type-wait}

| Member | Type | | What it holds |
|---|---|---|---|
| `who` | string | always | Who must act. |
| `what` | string | always | What must happen. |
| `decision` | string | optional | The question the gate asks, when it asks one. |

### TaskRef {#type-taskref}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The task's id. |
| `title` | string | always | Its title. |
| `project` | string | optional | Its project, global for the global scope. In a plan's answer it is there for every blocker and every task outside the plan. A task's own answer and the tasks list say it only when it is not the project of the task the line stands with. |
| `plan` | string | optional | Its plan, when the line is about a task outside the plan. |
| `status` | string | always | Its stored status: open, in_progress, done, dropped. |
| `word` | [Word](#type-word) | optional | Its state in the owner's words, where the read worded it. |
| `gate` | boolean | optional | It is a gate: a person's action. |

### Graph {#type-graph}

| Member | Type | | What it holds |
|---|---|---|---|
| `edges` | list of [GraphEdge](#type-graphedge) | always | Every dependency read, finished steps' included. |
| `layers` | list of list of string | always | The unfinished work in dependency order. |
| `start` | list of string | always | The steps an agent could claim now. |
| `no_dependency_between` | list of string | always | The steps of start with no dependency path between any two of them. It says nothing about the files they touch. |
| `start_paths` | list of [GraphPath](#type-graphpath) | always | The pairs of start that do have a dependency path between them. |
| `steps` | list of [GraphFact](#type-graphfact) | always | The facts of every unfinished task read. |
| `gates` | list of [GraphGate](#type-graphgate) | always | Every open gate that is a step of the plan or holds one. |
| `longest_chain` | list of string | always | The longest run of unfinished tasks that ends at a step of the plan. |
| `cycle` | list of string | always | The tasks on or behind a dependency cycle: not empty only when the graph is damaged. |
| `outside` | list of [TaskRef](#type-taskref) | always | The tasks the graph names that are no step of the plan. |
| `cut` | boolean | optional | The graph is larger than an answer carries (2000 dependencies or tasks): every list is empty, and the plan's page on the console shows it. |

### GraphEdge {#type-graphedge}

| Member | Type | | What it holds |
|---|---|---|---|
| `task` | string | always | The task that waits. |
| `depends_on` | string | always | The task it waits on. |

### GraphPath {#type-graphpath}

| Member | Type | | What it holds |
|---|---|---|---|
| `first` | string | always | The step the path leads back to. |
| `then` | string | always | The step that depends on it. |

### GraphFact {#type-graphfact}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The task's id. |
| `outside` | boolean | optional | The task is no step of the plan. |
| `layer` | number | always | Its index in layers, -1 for a task in none. |
| `column` | string | always | now, next or then. |
| `ready` | boolean | always | An agent could claim it now. |
| `unblocks` | number | always | The unfinished tasks that wait on it through the whole chain. |
| `held_by` | list of string | optional | The gates that hold it, by id. |

### GraphGate {#type-graphgate}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The gate: a task of kind gate, or a step whose own gate is open. |
| `own` | boolean | optional | A step's own gate. |
| `holds` | list of string | always | Every unfinished task that waits for it, nearest first. |

### NoteRef {#type-noteref}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The note's id. |
| `title` | string | always | Its title. |
| `agent` | boolean | optional | A planning subagent's cached note. |
| `updated` | time | always | When it last changed. |

### Tasks {#type-tasks}

| Member | Type | | What it holds |
|---|---|---|---|
| `tasks` | list of [TaskRow](#type-taskrow) | always | This page's tasks, in the list's order: group by group. |
| `next` | cursor | optional | The cursor of the next page. |
| `counts` | object of numbers | always | The list's tally, whole list: open, in_progress, lapsed, unclaimed, ready, blocked, waiting, proposed, closed_recent. |
| `projects` | list of [ProjectCount](#type-projectcount) | always | The project menu: each project with unfinished tasks, and how many. |
| `locked` | list of string | always | The locked projects this phone has not opened: their tasks are left out. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

### TaskRow {#type-taskrow}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The task's id. |
| `title` | string | always | Its title. |
| `project` | string | always | Its project, empty for the global scope. |
| `plan` | string | optional | The plan it is a step of. |
| `group` | string | always | The list's group it stands in, in the list's order: needs, proposed, inprogress, ready, blocked, waiting, closed. |
| `kind` | string | always | step or gate. |
| `status` | string | always | Its stored status. |
| `word` | [Word](#type-word) | always | Its state in the owner's words. |
| `gate` | [Gate](#type-gate) | optional | Its own gate. |
| `holder` | [Session](#type-session) | optional | The session its claim names. |
| `claim_live` | boolean | optional | Whether that claim is live. |
| `lease_expires_at` | time | optional | When the lease ends, or ended. |
| `blocked_by` | list of [TaskRef](#type-taskref) | optional | Its unfinished blockers. |
| `locked_blockers` | list of string | optional | The locked projects, once per blocker, that hold blockers this phone cannot read. |
| `created` | time | always | When it was created. |
| `updated` | time | always | When it last changed. |
| `closed` | time | optional | When it closed. |
| `item` | string | optional | The id of its item in the needs list, when one waits on the owner there: what GET item answers. A task has one at most. |

### Gate {#type-gate}

| Member | Type | | What it holds |
|---|---|---|---|
| `who` | string | always | Who must act. |
| `what` | string | always | What must happen. |
| `decision` | string | optional | The question it asks, when it asks one. |
| `ready_when` | string | optional | When it counts as handled. |
| `open` | boolean | always | Whether it still waits. |
| `cleared_at` | time | optional | When it was handled. |
| `note` | string | optional | The note left on handling it. |

### Task {#type-task}

| Member | Type | | What it holds |
|---|---|---|---|
| `id` | string | always | The task's id. |
| `title` | string | always | Its title. |
| `project` | string | always | Its project, empty for the global scope. |
| `plan` | string | optional | The plan it is a step of. |
| `kind` | string | always | step or gate. |
| `status` | string | always | Its stored status. |
| `word` | [Word](#type-word) | always | Its state in the owner's words. |
| `body` | string | always | Its body, markdown as stored. |
| `body_cut` | boolean | optional | The body was longer than this answer carries. |
| `gate` | [Gate](#type-gate) | optional | Its own gate, open or handled. |
| `creator` | [Session](#type-session) | optional | The session that created it. |
| `holder` | [Session](#type-session) | optional | The session its claim names. |
| `claim_live` | boolean | optional | Whether that claim is live. |
| `lease_expires_at` | time | optional | When the lease ends, or ended. |
| `depends_on` | list of [TaskRef](#type-taskref) | always | The tasks it waits on. |
| `blocks` | list of [TaskRef](#type-taskref) | always | The tasks that wait on it. |
| `depends_on_more` | number | optional | How many further tasks it waits on: depends_on holds 200. |
| `blocks_more` | number | optional | How many further tasks wait on it: blocks holds 200. |
| `locked_blockers` | list of string | optional | The locked projects, once per blocker, that hold blockers this phone cannot read. |
| `account` | string | optional | The restricted account that created it. |
| `filed` | string | optional | The console's line for a task an executor filed for a requester. |
| `history` | list of [HistoryEntry](#type-historyentry) | always | What happened to it, oldest first. |
| `history_more` | boolean | optional | Older history was left out. |
| `created` | time | always | When it was created. |
| `updated` | time | always | When it last changed. |
| `closed` | time | optional | When it closed. |
| `item` | string | optional | The id of its item in the needs list, when one waits on the owner there: what GET item answers. A task has one at most. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

### HistoryEntry {#type-historyentry}

| Member | Type | | What it holds |
|---|---|---|---|
| `verb` | string | always | What happened, in the console's word (created, claimed, released, closed). |
| `at` | time | always | When. |
| `who` | [Session](#type-session) | optional | The session that did it. |
| `owner` | boolean | optional | The owner did it, on the console or a phone. |
| `times` | number | optional | How many times in a row, when more than once. |

### Diary {#type-diary}

| Member | Type | | What it holds |
|---|---|---|---|
| `day` | day | always | The local day. |
| `start` | time | always | Its first instant. |
| `end` | time | always | The next midnight. |
| `hours` | number | always | How many hours it has: 23, 24 or 25. |
| `utc_offset` | number | always | How far the server's clock is ahead of UTC when the day starts, in seconds (negative behind it). Tell the day's times by it, and by clock_change from that instant on. |
| `clock_change` | [ClockChange](#type-clockchange) | optional | The day the server's clock changes: when, and to what. Absent on every other day. |
| `today` | boolean | always | The day is still under way: every number is so far. |
| `earlier` | day | always | The day before. |
| `later` | day | optional | The day after, absent for today. |
| `first` | day | optional | The first day anything is recorded of, as this phone reads it: no day before it has anything. Absent when nothing is recorded, or when the server could not tell. |
| `headline` | string | always | The day's headline, computed. |
| `character` | string | always | The day's character: one word. |
| `character_rule` | string | optional | The rule that word met. |
| `use` | [DiaryUse](#type-diaryuse) | always | The day's usage, each session counted once. |
| `facts` | object of numbers | always | The day's counts: sessions, short_sessions, projects, tasks_closed, tasks_created, plans_shipped, plans_drafted, kept, unreported, output_tokens. Names may be added. |
| `spotlight` | list of [DiaryThread](#type-diarythread) | always | The day's meaningful work, most significant first. |
| `also` | list of [DiaryThread](#type-diarythread) | always | Every other thread. |
| `short` | [DiaryUse](#type-diaryuse) | always | The short sessions, folded into one line. |
| `short_sessions` | list of [DiarySession](#type-diarysession) | always | Those sessions, most busy first. They are in no thread. |
| `tasks_closed` | list of [DiaryMove](#type-diarymove) | always | Every task closed as done on the day, in the order they last changed: the ones facts counts. Each is among its thread's moved tasks too. |
| `kept` | list of [DiaryKept](#type-diarykept) | always | The memories, notes and trials written on the day. |
| `moments` | list of [DiaryMoment](#type-diarymoment) | always | The day's moments. |
| `agents` | list of [DiaryAgent](#type-diaryagent) | always | The day by agent, most busy first. |
| `projects` | list of [DiaryProject](#type-diaryproject) | always | The day by project, most busy first. |
| `by_hour` | list of [DiaryHour](#type-diaryhour) | always | The day by local hour. |
| `more` | object of numbers | optional | How many entries each of the day's lists left out, by the list's name: a list holds 100. The Diary's page on the console shows them. |
| `locked` | list of string | always | The locked projects this phone has not opened: their work is absent from the day. |
| `unlocked` | list of string | always | The locked projects this phone has open now. |

### ClockChange {#type-clockchange}

| Member | Type | | What it holds |
|---|---|---|---|
| `at` | time | always | The instant it moves. |
| `utc_offset` | number | always | How far it is ahead of UTC from then on, in seconds. |

### DiaryUse {#type-diaryuse}

| Member | Type | | What it holds |
|---|---|---|---|
| `busy_seconds` | number | always | Busy time, in seconds: the Diary's leading time figure. |
| `agent_minutes` | number | always | Agent time, in minutes. Parallel agents add up. |
| `tokens` | number | always | Model tokens, cache reads included. Not a billing figure. |
| `sessions` | number | optional | How many sessions. |

### DiaryThread {#type-diarythread}

| Member | Type | | What it holds |
|---|---|---|---|
| `key` | string | always | Stable across reads: plan:&lt;project&gt;:&lt;slug&gt;, project:&lt;project&gt; or cwd:&lt;directory&gt;. |
| `kind` | string | always | plan or project. |
| `label` | string | always | The plan's slug, the project's slug, the directory's name, or global. |
| `project` | string | always | The thread's project. |
| `plan` | string | optional | A plan thread's plan. |
| `shipped` | boolean | optional | The plan's last open step closed as done on the day. |
| `start` | [DiaryCount](#type-diarycount) | optional | A plan thread: its steps at the day's start. |
| `end` | [DiaryCount](#type-diarycount) | optional | A plan thread: its steps at the day's end. |
| `moved` | list of [DiaryMove](#type-diarymove) | always | The tasks that changed on the day, in the order they last changed. |
| `sessions` | list of [DiarySession](#type-diarysession) | always | The thread's sessions. |
| `use` | [DiaryUse](#type-diaryuse) | always | Its sessions' usage on the day. A session in two threads counts in both: threads never add up to the day. |
| `shared` | number | optional | How many of its sessions are in another thread too. |
| `unreported` | number | optional | How many of its sessions have no token record: its tokens leave them out. |
| `kept` | list of [DiaryRef](#type-diaryref) | always | What its sessions wrote. |
| `commits` | list of [DiaryRef](#type-diaryref) | always | The commits its tasks and sessions recorded. |
| `reasons` | list of string | always | The facts that scored the thread, by name: plan_shipped, tasks_closed, tasks_started, items_kept, commits, findings, agent_minutes, output_tokens, flagged. Names may be added. |
| `pinned` | boolean | optional | A flagged session pins it into the spotlight. |
| `more` | object of numbers | optional | How many entries each of its lists left out, by the list's name: a list holds 50. |

### DiaryCount {#type-diarycount}

| Member | Type | | What it holds |
|---|---|---|---|
| `closed` | number | always | Closed steps. |
| `total` | number | always | All steps. |

### DiaryMove {#type-diarymove}

| Member | Type | | What it holds |
|---|---|---|---|
| `task` | [DiaryRef](#type-diaryref) | always | The task. |
| `from` | string | optional | Its status at the day's start, absent when it was created on the day. |
| `to` | string | always | Its status at the day's end. |
| `at` | time | always | When it last changed on the day. |
| `created` | boolean | optional | Created on the day. |
| `claimed` | boolean | optional | Claimed on the day. |
| `closed` | boolean | optional | Closed as done on the day. |

### DiaryRef {#type-diaryref}

| Member | Type | | What it holds |
|---|---|---|---|
| `kind` | string | always | task, session, memory, note, trial, event, plan, project or commit. |
| `id` | string | always | Its id, or a plan's or project's slug. |
| `title` | string | always | Its title. |
| `project` | string | always | The project it is in now. |
| `resolved` | boolean | always | False when the thing is gone, or hidden from this phone: the title is then what the day recorded. |
| `status` | string | optional | Its state now. |

### DiarySession {#type-diarysession}

| Member | Type | | What it holds |
|---|---|---|---|
| `session` | [DiaryRef](#type-diaryref) | always | The session. |
| `harness` | string | optional | Its client (claude-code, codex). |
| `model` | string | optional | Its model, as the provider names it. |
| `account` | string | optional | The restricted account that started it. |
| `about` | string | optional | What it was about. |
| `flag` | string | optional | The owner's verdict: good, bad, notable. |
| `use` | [DiaryUse](#type-diaryuse) | always | Its usage on the day. |
| `unreported` | boolean | optional | It has no token record at all: say so, its tokens are not known to be none. |
| `busy_from_agent` | boolean | optional | No busy time was recorded for it: its busy time is its agent time. |
| `shared` | boolean | optional | It is in more than one thread, and counts in full in each. |
| `started` | boolean | optional | It began on the day. |
| `ended` | boolean | optional | It ended on the day. |

### DiaryKept {#type-diarykept}

| Member | Type | | What it holds |
|---|---|---|---|
| `item` | [DiaryRef](#type-diaryref) | always | The memory, note or trial. |
| `new` | boolean | optional | Written for the first time on the day. |
| `at` | time | always | When it was last written on the day. |

### DiaryMoment {#type-diarymoment}

| Member | Type | | What it holds |
|---|---|---|---|
| `kind` | string | always | shipped (a plan), commit, flag (a session's verdict) or mishap. Kinds may be added: draw one a client does not know by its text. |
| `at` | time | optional | When. |
| `text` | string | always | The plan, the commit, the verdict and its reason, or the mishap as reported. |
| `ref` | [DiaryRef](#type-diaryref) | optional | What it is about. |
| `session` | [DiaryRef](#type-diaryref) | optional | The session it came from. |

### DiaryAgent {#type-diaryagent}

| Member | Type | | What it holds |
|---|---|---|---|
| `harness` | string | optional | The client. |
| `model` | string | optional | The model. |
| `account` | string | optional | The restricted account. |
| `use` | [DiaryUse](#type-diaryuse) | always | Its usage on the day. |

### DiaryProject {#type-diaryproject}

| Member | Type | | What it holds |
|---|---|---|---|
| `project` | string | always | The project's slug, empty for sessions in none. |
| `label` | string | always | Its name on the screen. |
| `use` | [DiaryUse](#type-diaryuse) | always | Its usage on the day. |

### DiaryHour {#type-diaryhour}

| Member | Type | | What it holds |
|---|---|---|---|
| `start` | time | always | The hour's start. |
| `busy_seconds` | number | always | Busy time in the hour. |
| `agent_minutes` | number | always | Agent time in the hour. |
| `tokens` | number | always | Model tokens in the hour. |

### Problem {#type-problem}

| Member | Type | | What it holds |
|---|---|---|---|
| `error` | string | always | What went wrong, in words for a person. Not frozen: show it, never match on it. |
| `reason` | string | always | The fixed word of the refusal. Match on it and on the status. |
| `until` | time | optional | With paused: when this phone decides and unlocks again. |
| `changed` | list of string | optional | With changed: the ids of the items that are not what the phone showed. |
| `items` | list of [Item](#type-item) | optional | With changed: those items as they are now, each as GET item answers it without its detail. One that no longer waits is left out. |
| `project` | string | optional | With locked: the locked project the request named. |

### StreamOpen {#type-streamopen}

| Member | Type | | What it holds |
|---|---|---|---|
| `cursor` | string | always | The cursor the stream goes on from. |
| `beat` | number | always | How many seconds pass between two heartbeats at most. A stream silent for twice as long is dead: open another. |
| `until` | time | always | When the stream ends at the latest: with the session, or with the first unlock to end. |

### StreamReset {#type-streamreset}

| Member | Type | | What it holds |
|---|---|---|---|
| `cursor` | string | always | The cursor the stream goes on from. What came before it cannot be told: load the list again. |

### StreamEnd {#type-streamend}

| Member | Type | | What it holds |
|---|---|---|---|
| `reason` | string | always | session, unlock, displaced or server. Reasons may be added: open another stream after any of them, with a new session when the reason is session. |
