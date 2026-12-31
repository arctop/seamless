# AGENTS.md

Coding conventions for AI agents working in the Seamless repository. For the
project overview, structure, and commands, see `CLAUDE.md`.

## Go style rules

### General

- Go 1.27+. No CGO. Pure-Go SQLite driver (`modernc.org/sqlite`).
- Never use emojis in code or comments. Never include attribution/credit lines
  in commits, PRs, or code: turn your harness's own attribution off. `make
  attribution-check` (in `check` and `check-fast`), `.githooks/commit-msg` and
  CI's attribution workflow (a pull request's commits, title and body) refuse
  one; the patterns live in `scripts/attribution-check.sh`.
- Format with `gofmt`. No exceptions. Prefer modern stdlib (`slices`, `maps`,
  `strings.SplitSeq`, iterators) in new code.

### Package structure

Each domain package under `internal/` follows a consistent layout:

- `service.go` -- business logic (the public API of the package)
- `store.go` -- SQLite data access
- `handler.go` -- HTTP handlers (only for packages with an HTTP surface)
- `{feature}.go` -- pure functions (parsers, ranking, frontmatter, etc.)
- `*_test.go` -- tests alongside source

Strict layering, no circular imports. `cmd/` wires everything; no package imports
`cmd/` and no domain package imports another's HTTP layer:

```
cmd/seamlessd, cmd/seam, cmd/seambench, cmd/demoseed, cmd/docsgen
  -> internal/{mcp,hooks,console}         (API surfaces)
    -> internal/{retrieve,lifecycle,gardener,files,capture,bench,demokit,update,screening,feed,commitfeed,approval,backup,transcripts,diary,notify,push} (domains)
      -> internal/{store,events,llm,core,config,validate,access}   (foundations)
```

(`access` imports only `config`; `store` and `events` import `access`.
`passkey` imports nothing internal; `approval` imports `store` and `passkey`.
`board` imports only the public `jcs` package; `mcp` and `cmd/seam` import it.
`ownerneeds` is a leaf of the domain layer: it imports `store`, `config`,
  `core`, `features`, `plans` and `screening`; `console` and `retrieve` import
  it, and it imports neither.
`needs` is a domain package over `ownerneeds`: it adds `jcs`, `events` and
  the public `warrant` package to those imports, the console imports it, and
  it imports no API surface.
`notify` is a domain package over `needs` and `ownerneeds`, `store`, `events`
  and `core`; it imports no API surface.
`push` is a domain package over `notify`, `devices`, `store`, `capture`, `files`
  and `core`; it imports no API surface, and only `cmd/seamlessd` and the phone's
  own routes import it. `push/pushcfg` is a leaf (standard library only), so that
  `config` can validate the two keys `push` goes by.
`phonemsg` is a leaf: it imports only the public `jcs` package, so that both
  `devices` and `approval` can build on it.
`qr` is a leaf: it imports the standard library alone. The console draws the
  Devices page's pairing text with it.
`devices` imports `store`, `events`, `config`, `access`, `core` and `update`;
  `approval` and the API surfaces import it. `relay` imports `devices`,
  `access`, `config`, `files`, `shellcmd` and `update`; only `cmd/seamlessd`
  imports it. `update` imports `config`, `core` and `shellcmd` alone.
  The two public packages at the root import nothing that pulls in a
  third-party module: `jcs` imports the standard library alone, and
  `warrant` adds only `jcs` and `internal/sshsig`; a test in each pins it.)

(The dependency-aware ready-queue and lease-based claiming live in
`internal/store/tasks*.go`; there is no `internal/tasks` package.)

### Naming

- Interfaces: role nouns (`Store`, `Recorder`, `Embedder`), not `IStore`.
- Constructors: `New{Type}(deps) *Type` (or `(*Type, error)` when it can fail).
- Domain errors: package-level `var Err{Condition} = errors.New(...)` sentinels,
  checked with `errors.Is`.
- Tests: `Test{Unit}_{Scenario}` or table-driven with `t.Run`.
- IDs: ULID everywhere (`github.com/oklog/ulid/v2`) via `core.NewID()`. Never UUID.

### Error handling

- Wrap with context and `%w`: `fmt.Errorf("pkg.Service.Method: %w", err)`.
- Sentinel errors via `errors.New`; reserve `fmt.Errorf` for wrapping (with `%w`).
- Either log or return an error, never both. Fatal to the operation -> return it;
  non-fatal (graceful degradation) -> `slog.Warn`/`Debug` and continue.

### Logging & context

- `log/slog` (stdlib). INFO for lifecycle, WARN for recoverable, ERROR for
  failures, DEBUG for per-request. Never log memory/note bodies -- IDs only.
- All service/store methods take `context.Context` first. Thread it through.
  Never `context.Background()` in a handler or a goroutine spawned by one; derive
  from the request ctx, or `context.WithoutCancel` for work that outlives it.

### Database

- SQLite with WAL mode and foreign keys ON, set by Go on connection open (never
  in migration SQL). Single `seam.db` at `{data_dir}/seam.db`. `SetMaxOpenConns(1)`.
  Reads that must not wait for that connection go through `readHandle(db)`: a
  read-only pool beside the writer, opened on first use and closed with the
  handle (internal/store/hookread.go). They are every
  lookup Bash's pre-tool-use makes within its 500 ms, from the peer_auth edge
  on (hookread.go lists them), and the TCP edge's reads of a paired device's
  row (`devices.Config.ReadBound` bounds them, and one that runs out refuses
  the request), and the reads a prompt's and a turn end's hook make before
  they answer. A read that is long at an owner's size (the event-log walks,
  usage totals, a backup's fingerprint) goes through `walkHandle(db)`, a second
  pool of two, so that no number of them holds the connection a command's rules
  check needs. Only a store function that takes the `*sql.DB`
  and runs outside any transaction may use it: it sees the last commit, never
  a caller's open transaction. A new read on that hook's path goes through it,
  and `TestReadHandle_PreToolUseLookupsDoNotWaitForTheWriter` and
  `TestPreToolUse_AHeldWriterDoesNotHoldTheMatch` hold the writer to prove it.
- The writer is one line that every write stands in, and a flooded disk can
  freeze it for a second or more. So nothing holds it long, and nothing an
  agent waits on joins it without need: a bulk delete goes in batches
  (`events.pruneBatch`), a write that would change nothing is not made
  (`heartbeatDue`, `SetSessionModel`, `lqStillWaits` for a waiting lock ask),
  a hook writes its records behind its answer (`Handler.recordBehind`), and a
  tool call answered as the caller's last same one was is counted and not logged
  (`internal/mcp/repeats.go`: a read by its `hintRead`, or a call whose handler
  marks it, `onlyReads` or `stillStands`; never an error, never a write).
  `internal/store/writer_line_test.go` and `internal/hooks/writer_line_test.go`
  hold the writer to prove it.
- A live caller (per request, per assembly, per pass) reads the optional
  features through `store.LiveFeaturesConfig`, never `store.FeaturesConfig`
  with its own fall back to the file/env base: a failed read keeps the
  handle's last good override (the last read that succeeded, or the last save
  through the handle), so it never turns off a feature the owner turned on only
  in the console (internal/store/features_live.go). The one exception fails
  closed: peer_auth's family_fences check (`storeLeasesWith`), where on opens a
  family-shaped restricted account's reach, reads `FeaturesConfig` and answers
  its error, on which the edge refuses the request (503). A new caller where a
  remembered on would open a fence does the same, and says so at the call.
- Migrations: numbered SQL files under `internal/store/migrations/`, embedded via
  `go:embed` and registered in the `Migrations()` list. Each runs once, inside a
  transaction, tracked in `schema_migrations`. NEVER edit an applied migration;
  append a new numbered one, and keep it additive (see "Release discipline"
  below). Adding a `.sql` file requires a matching `go:embed` line and
  `Migrations()` entry, or it silently never runs.
- Files are the source of truth for durable knowledge (memory/, notes/). The
  `*_index` tables and FTS are rebuildable mirrors kept in sync by the files
  watcher + startup reconciliation; use `content_hash` to skip unchanged files.
- Embeddings live in the `embeddings` table as little-endian float32 BLOBs.
  Similarity is brute-force cosine in Go -- do NOT add a vector database.
- Unified FTS5 (`fts`) spans both halves of the corpus, with `fts.kind` naming
  which (`core.ItemKind*`). It is maintained by explicit INSERT/DELETE, not
  triggers, because it is not external-content -- and each half is maintained
  next to its own writer: the file-backed knowledge kinds (memory, note) from
  the files layer, the DB-native work record (task, trial, session findings)
  from `store/index_work.go`. A new writer of an indexed column must refresh the
  mirror; a new indexed KIND must also appear in `recallScopeKinds`, or it is
  indexed and unreachable.
- The work record carries no embeddings. There is no `content_hash` reconcile
  loop behind a DB row, so vectorizing one would mean a provider round-trip
  inside `tasks_add`/`trial_record`/`session_end` with no way to backfill. Those
  kinds are lexical-only on purpose; do not "complete" them by embedding them.

### Testing

- `testify/require` (fail fast), table-driven for multi-case functions. (This
  overrides the global "stdlib testing only" preference -- the ported v1 code and
  this plan standardize on testify; stay consistent.)
- SQLite tests use a fresh on-disk DB in `t.TempDir()` or a named in-memory DB
  (`file:{t.Name()}?mode=memory&cache=shared`) -- never the unnamed shared-cache URI.
- Migrations are exercised against a fresh DB in tests.
- External services (Ollama, OpenAI, Fireworks) are mocked with `httptest.NewServer`. Never
  hit a real network service in a unit test.
- No `time.Sleep` for synchronization. Use channels, `sync.WaitGroup`, or polling
  with a deadline.
- A latency bound of the daemon's is never a test's pass condition: under
  `make check`'s parallel race suites anything can take seconds. A hook past
  its budget (2 seconds; pre-tool-use's half second) answers fail-open, so
  `internal/hooks`' TestMain raises both defaults and a rig elsewhere sets
  `hooks.Config.Timeout` and `ToolRulesTimeout` (`cmd/seamlessd`'s
  `paHookTimeout`); a test of a bound sets its own. A real-clock duration
  a command prints is matched loosely (`\d+s`), never as `0s`.
- `make test` and `make test-race` shard each package's top-level tests across
  several processes (`cmd/testshard`), so two tests of one package can run at
  the same moment. Each still has its own process, globals and environment,
  so `t.Setenv`, `t.Chdir` and swapped package hooks stay safe; what is shared
  is everything outside `t.TempDir()`. A test that reads or counts something
  in the machine's temp dir, home or a fixed path gives itself its own first
  (`t.Setenv("TMPDIR", t.TempDir())`, as
  `TestConsoleOpen_PasskeySignInOpensTheSignInPage` does).
- `cmd/seamlessd`, `internal/update` and `internal/agentproc` also run on macOS
  and Windows in CI (`os-smoke`), so keep their tests portable: a test that
  fakes a home sets `USERPROFILE` beside `HOME` (`os.UserHomeDir` reads it on
  Windows, and a test that sets only `HOME` writes the real profile there);
  file-mode assertions go behind `if runtime.GOOS != "windows"` (Windows
  reports `0666`); POSIX fixture paths go through `absFixture`
  (`desktop_mcp_test.go`); expected paths use the OS separator.

### Security invariants

- Path traversal: reject any relative path with `..`, absolute paths, or null
  bytes (`internal/validate.Path`). Names that become filenames go through
  `validate.Name`; human titles through `validate.Title`.
- Auth: a single static bearer key guards `/api/mcp` and the console. Bind
  `127.0.0.1` by default. No JWT, no registration. The other credentials are the
  kernel's: with `peer_auth` on, a Unix-socket request is authenticated by its
  peer uid (see "Peer-user auth" below), and the TCP key is the owner; and, on a
  server that serves other computers, a paired device's own (a relay's client
  certificate, a key device's key; "A paired device is the owner, and no more"
  below), which every bearer check accepts through `devices.Bearer`.
- SSRF: URL capture must reject private IPs, localhost, and `file://`. Any other
  request to an address somebody else chose (a phone's push endpoint) dials
  through the same guard, `capture.GuardedDialer`, with no proxy; only a host
  the owner listed in the config file may be on the owner's own network.
- Every JSON/body handler starts with `http.MaxBytesReader`.

## Domain invariants

Rules that plausible-looking code breaks. Each is enforced somewhere specific;
the pointer is where to look, not a substitute for reading it.

### Supersession (`internal/lifecycle`)

- `invalid_at` is the ONLY authoritative "has left the indexes" predicate
  (`core.Memory.Active()` is `InvalidAt == nil`; SQL filters `WHERE invalid_at
  IS NULL`). Never infer live-ness from an empty `superseded_by` -- an archived
  memory has `invalid_at` set and `superseded_by` empty, and is equally gone.
- `lifecycle.Supersede`/`Archive`, and `Restore`/`Unarchive`/`Unsupersede` on
  the way back, are the only writers of `invalid_at`/`superseded_by` in
  non-test code; MCP, gardener, and console all route through them. Do not
  stamp those fields by hand.
- `valid_from` is never touched by supersession: `[valid_from, invalid_at)` is
  the memory's bi-temporal record.
- Stamped exactly once, guarded on the way in: already-invalid `old` ->
  `ErrAlreadyInvalid`, `old.ID == replacement.ID` -> `ErrSelfSupersede`,
  invalid/empty replacement -> `ErrInvalidReplacement`. Acyclicity falls out of
  those guards (an edge starts only at a memory going invalid and points at an
  active one); there is no cycle traversal to lean on.
- The way back is `lifecycle.Restore` (the console's Restore; the gardener's
  undo calls `Unarchive`/`Unsupersede` itself). It clears `invalid_at` only on a
  memory left with no edge: an archived memory has none, and `Unsupersede` drops
  the edge with it. So a memory with an outgoing edge is always invalid, and the
  guards above still rule out a cycle. `Restore` brings a superseded memory back
  only while nothing along its chain is active (`ErrLiveSuccessor`); otherwise
  two versions of one claim would answer at once.
- Pass the FULL body. Both functions append a tombstone to `old.Body` and
  rewrite the whole file, so handing them an index row -- which carries no body
  -- truncates the memory to just the tombstone. Re-read the file first.
- A superseded name stays occupied: reviving it is `ErrPathOccupied`, never a
  silent clobber. `memory_delete` is the only escape hatch, and it drops history.
- A supersede that fails after the new memory is written is a tool ERROR naming
  the still-active target, never a success payload with an error inside it (F9).

### Mutating a corpus file (`internal/files`)

- Every read-modify-write of a memory or note goes through
  `files.Manager.Mutate(path, fn)` / `MutateMemory` / `MutateNote`. Reading an
  item, editing the struct, and writing the whole file back is a lost update:
  two racers read the same starting content and the second rename wins, with no
  error anywhere -- the index upserts by id, so even `UNIQUE file_path` stays
  quiet and the loser is told it succeeded.
- The invariant is not "the write is locked", it is that **the read feeding the
  write happens inside the same lock**. Wrapping only the write fixes nothing
  and looks exactly like a fix.
- The lock is per path and NOT reentrant. `WriteMemory`/`WriteNote`/`Remove`
  deliberately take no lock, so calling them from inside `fn` is the point.
  `MutatePaths` locks several files in sorted order for a mutation spanning two
  of them (a note changing project); sorted order is the deadlock discipline.
- A callback returning `files.ErrNoChange` skips the write and reports the
  loaded item -- that is how an already-correct favorite flip avoids rewriting
  and re-indexing the file.
- `expect_hash` is compared against the FILE's hash read inside the lock, never
  the index row: the watcher re-indexes on a 300ms debounce, so the index
  confirms the stale hash for exactly the window the precondition exists to
  refuse.
- Edit vs supersede is a LIFECYCLE boundary, not a convenience call. `memory_edit`
  is for changes carrying no new claim (typo, formatting, stale path, stage
  `Status` flip, metadata); a changed MEANING goes through `memory_write`
  `supersedes` so the old memory retires into readable history. Both edit tools
  and `MCPInstructions` render `agentguide.EditVsSupersede` so the rule cannot
  drift into two versions.

### Session binding and scope (`internal/mcp`)

- Never read `project` from tool args directly. Route it through
  `resolveReadScope` (nothing to infer -> global) or `resolveWriteScope`
  (nothing to infer -> `errNoScope`). They apply `validateProjectArg`, which is
  the path-traversal defense: a project slug becomes a directory under
  `memory/`/`notes/`, and the data-dir boundary check alone does not catch
  `../notes/_global`.
- A durable create uses `resolveWriteScope` -- it fails closed. Reaching for
  `resolveReadScope` on a write silently lands it in global.
- Precedence: explicit `project` -> the bound session's project -> the sole
  unambiguous ambient. Ambients spanning more than one project are
  `errAmbiguousScope`, not a guess.
- A connection is bound two ways, and `getBinding` is the one reader of both.
  An explicit `session_start` binding (in memory, keyed by the MCP client
  session id; evicted on `session_end` and by the opportunistic sweep) wins over
  the process binding: the single active ambient session stamped with the agent
  process the request names in `X-Seamless-Agent-Process`
  (`agent_binding.go`). The process binding is identification, not inference --
  it lives in the session row and on every request, survives restarts and
  reconnects, and counts as a binding for the isolation fence.
- Two active sessions stamped with one process are a host running several
  sessions at once: leave the call unbound. Never pick between them by recency
  or cwd -- that is the cross-agent bleed in a new place.
- With `isolation.requests` on, a call that identifies its conversation (its
  agent-process identity names its own ambient row: `mcp.identify`,
  `access.Grants.HomeKnown`) is judged from the conversation's home whatever it
  is bound to (`callerScope`). A `session=` handle, a `session_id=` argument
  (`namedActor`) or an earlier `session_start` binding acts as a session outside
  the home only where the home may read and write (`speakAs`), else the call is
  refused before its handler. The session a `session_start` `name=` resumes is
  judged by its own project before anything is written or bound (`mayResume`),
  and a `session_start` binding by its session's own project as well as the
  recorded one (`boundInto`); a family-shaped account's are judged so by its
  process tree. `session_start` binds it only to
  its home, or to an open project while its label is empty; into a fenced
  project it files the move or grant its home and the project call for
  (`sessionStartReach`), and into an open project or the global scope it is
  refused once the label holds anything. A client that sends no identity binds
  as before. On such a server `session_start`'s description says so
  (`sessionStartToolFor`).
- A caller that named its process is never inferred into a session stamped
  with a different one: `store.AmbientScope.Caller` filters every ambient
  fallback lookup. Once such a caller's own session has ended, the sole live
  ambient is by construction another agent's.
- The process binding revives a session the idle reaper EXPIRED (a call from the
  same live process is proof of life), never one that was COMPLETED on purpose.
- Revival, the active lookup before it, and the session an owner's access or
  grant request falls back on see only the caller's own principal's sessions
  (`store.ReviveExpiredAgentSession` reads the account from ctx;
  `mcp.ownProcessSessions`; `approval.ownAgentSessions`), filtered BEFORE
  counting: a restricted account revives its own expired session as the owner
  does, and another principal's row stamped with the same process is neither
  reopened nor a second candidate. The revived session must be `access.Writable`
  or `access.Locked`: a restricted account's session in a project it no longer
  reaches stays expired; the owner's in a locked project revives as before.
- `session_start` adopts only the caller's OWN session when the request names a
  process. The sole-same-cwd adoption heuristic is for callers that name none;
  for one that does, a sole same-cwd ambient that is not its own belongs to
  another agent.
- What waits for a session (claim notices, board messages, the once-only
  lease, grant and move notices) is handed only to a call of that session's
  own (`ownCall`, `own_session.go`): one this connection bound with
  `session_start` or another connection of the same agent process did
  (`agentBound`), the session of the agent's own process, or one with the
  conversation's identity, in every project. `addNotices` is the one place a
  layer adds to a result and asks it, and `markPendingNotices` asks the same
  for the `seam` CLI's counts, and marks a result that leaves them out
  (`NoticesWithheldMetaKey`), since an absent count reads as zero; never read `attribution` to decide who is
  handed something. A call that names no session is never handed what waits
  for the session it was inferred into, and a family-shaped account's is
  inferred only into its own process tree's session (`inferable`), in open
  projects too: `familyCovers` judges a project, not whose session it is.
  Ask which process a call comes from through `callerIsProcess` only.
- A call refused for its binding is filed under the caller's own session or
  nobody and moves no other session's heartbeat, and what `session_start`
  writes to a session that was already there waits for its judgment
  (`onceStartStands`).
- Agent process identities (`internal/agentproc`) are opaque tokens: validate
  with `agentproc.Valid` at every boundary (the header, the hook query) and
  compare for equality. Never parse one for its pid or start time.
- A lost binding does NOT error -- the call degrades to the ambient fallback.
  Never assume the binding you started with is still there.
- Stamp provenance with `s.boundSession(ctx)`, not the raw binding.
- A new tool must be registered in `registerTools` AND bump `ToolCount`, or
  `doctor` fails its tool-count assertion.
- The warrant tools (`tools_warrants.go`, the `warrants` optional feature) are
  the one exception, and on purpose: they register only with a warrants
  service (`Config.Warrants`, set under peer_auth), stay out of `Catalog()`
  and `ToolCount`, and are counted by `ToolCountFor(locked, warrants)`; both
  doctors leave them out of the feature arithmetic. `warrantFilter` hides them
  while the feature is off and offers an executor's connection nothing else
  but, for an executor with a `control` list, `tasks_list` and `tasks_ready`
  (`executorTaskReads`), and, for one whose entry has `file_tasks`,
  `tasks_file` (`tools_tasks_file.go`), which registers only with
  `Config.OfferTasksFile` and stays out of `Catalog()` and every count, so a
  daemon without `file_tasks` serves exactly what it did.
  `features.Warrants` therefore lists no `Tools`: its gate is that filter.
- A tool whose words change with an optional feature is registered through a
  `*ToolFor` method (`sessionStartToolFor`, `tasksUpdateToolFor`,
  `accessRequestToolFor`) that returns the Catalog's tool word for word while
  the feature is off. `Catalog()` keeps the default text, which the docs site
  renders and the defaults golden (`tools_list.json`) pins: never edit a catalog
  constructor's words for an opt-in feature; the docs page explains the
  feature's words by hand.

### Peer-user auth (`internal/access`)

With `peer_auth` on, every request carries a `View`: the owner's on TCP
(`ownerHandler`), the kernel-named peer's on the socket (`peerConnContext` +
`peerHandler`, cmd/seamlessd/peerauth.go), and through a relay
`peer_auth.relays` maps, the peer its relay's kernel named (`relayHandler`,
cmd/seamlessd/peerauth_relay.go). Off, no request carries one, and
every check below answers yes -- which is how "off is exactly the old
behavior" holds. Read the guide (docs-src/guides/peer-auth.md) before touching
any of it.

- **The policy lives in `internal/access` and nowhere else.** `View.Visible`,
  `View.Writable` and `View.SessionScope` are the rules; surfaces ask them (or
  `access.Visible(ctx, p)`) and never compare principal kinds or slugs
  themselves. `store.CanRead`/`CanWrite` consult the View FIRST -- including
  for the caller's own bound project -- so every isolation fence inherits it.
- **The peer_auth matrix and the defaults row.** `cmd/seamlessd`'s
  `TestPeerAuthMatrix_{Leases,Console,CLI,Proofs,Anchors,Grants,Advisory}`
  drive every `mcp.Catalog()` tool (a tool without a probe fails the
  coverage check), every console route, the hooks, A2A, the live feed and a
  real `seam` binary over a real socket, with secrets planted in every closed
  project. A new tool or route gets its probe there. The fenced-sessions rows
  are `TestFencedMatrix` (tier x target x conversation x action: rebind,
  session=, receipt, write grant, stamps, subagent, captures, harvest, resume,
  /clear) and `TestFencedExample_DataRoom` (the owner's data-room example on a
  throwaway `seamlessd serve`); a new `isolation.requests` surface gets a row
  there. `make defaults-golden`
  (build tag `defaultsgolden`, not in check) compares every surface with
  peer_auth and isolation.requests off against a golden written on main: run
  it before branch locked-projects merges. A difference the owner accepts as a
  change for every install (not part of the opt-in feature) goes in
  `dgAccepted` with the decision -- the branch's exact text, main's, and how
  many times it occurs, so a stale entry fails; never regenerate the golden
  on the branch.
- **A restricted local account (`peer_auth.restricted`, `access.KindRestricted`)
  reaches the open projects that exist, per request** (`internal/access/restricted.go`).
  `peerHandler` loads `store.ReachProjects` (open and fenced slugs) for every
  request and `View.WithReach` applies the entry's rule and drops the locked
  ones; a failed load answers 503. An entry may shape the reach
  (`config.RestrictedAccount`; memory restricted-account-reach-decisions):
  `exclude` subtracts, `only` names open projects or ONE confidential or sealed
  project alone. KEEP THE INVARIANT: a reach holding a fenced project holds
  nothing else -- that is why clearance never judges a restricted account, and
  a mixed reach needs clearance first. The rule lives in `WithReach` only, keyed
  on this socket's uid, or for a relay's account on the relay's enrolled name
  and its uid there (`View.rule`; a uid there may equal one here); an
  `exclude` slug that names no project disables that entry at serve start
  (`applyRestrictedReach`, `Policy.WithDisabled`, `Policy.WithRelayDisabled`),
  never the daemon. Shaped
  entries read the neutral texts (`access.ReachShaped`), bare ones today's
  word for word. It
  reads and writes those, reads global, and nothing else: one refusal text for
  a confidential, sealed, locked or unregistered slug, none listed, and it
  CANNOT CREATE a project (every creation path -- write scope, session_start,
  project_create, the repo map -- refuses it first). No requests, grants or
  leases. `access.AccountOf(ctx) != ""` is the one test for it, and the
  account name is the label every write carries: sessions, tasks (`account` at
  creation; `updated_account` only when a title or body changes,
  `store.taskTextAccount`) and trials are stamped by the store from ctx; memory
  and note content by the MCP and hook write paths (frontmatter `account`,
  `mcp.accountAfter`). A restricted account's change of the labeled text (a
  memory's body or description; a note's body, title or description; a task's
  title or body) stamps the label, and nothing else moves it: status, claims,
  releases, moves, tags, stars and tombstones keep it. The owner's write clears
  it only once every labeled field is the owner's (`textOwned`: replaced with
  new text in that write, or empty), so the owner's append, search/replace edit
  or one-field rewrite keeps it. The owner's writes carry no label.
- **The daemon is the account root pinned, else a system account.** Root pins
  the daemon's account in `access.DaemonAccountPath`
  (`/opt/seamless/etc/daemon-account`, one line `<name> <uid>`;
  `access.DaemonAccount`), believed only as a regular file owned by root
  under directories owned by root, none of them group- or world-writable; a
  pin that is there but fails that or does not parse refuses every daemon
  (`access.ErrDaemonPin`), never falls back. With a pin only its uid is the
  daemon (`access.DaemonUID`); with none, `access.SystemAccount` (macOS below
  uid 500, Linux below login.defs' UID_MIN, no range elsewhere). `seam`'s
  `verifyDaemon` (cmd/seam/daemon_peer.go), the Touch ID approver's
  `PeerGuard.admit` (Socket.swift, with DaemonPin.swift mirroring the pin;
  `< 500` alone, it is macOS only) serve's preflight (`filesystemProblems`, which doctor reports, refusing too a restricted account that is the pinned one) and, on a client computer, the relay's (`relay.Env.AccountProblems`, against that computer's own pin) apply it, so a restricted or other account serving a socket as itself is refused; keep the four in step. The same
  preflight judges the TLS pair like the config file: rewritable by no one but
  root or the daemon's account, and the key readable by no account but the
  daemon's (never world, group only the daemon's own) -- whoever reads it
  serves the console's own name.
- **A restricted account's binding rule is a proposal, never a write.** Any
  write, append, edit, overwrite, supersede or delete that touches a
  `screening.BriefingKinds` memory (constraint, convention, protocol, stage)
  goes to the held queue with `screening.ReasonRestrictedAccount` and
  `Detail["account"]`, whether or not write screening is on; no Screening
  service means the write is refused, never landed. Promote is the held
  queue's Release (console, `seam promote`, TTY only), the owner's alone. It
  may not star (favorite_set), apply gardener proposals, or file them
  (gardener_propose). It may not give a project memory the name
  of a live global briefing-kind memory (the shadow would answer by-name reads).
  One it wrote before such a global rule existed steps aside for the rule
  (`retrieve.ShadowedRule`): memory_read by a bare name, recall's link expansion
  and the console's wiki links answer with the rule, memory_read pointing at the
  other memory (`project_memory`, or `global_memory` on an explicit `project=`
  read), and a by-name write that names no project (memory_append, memory_edit,
  memory_delete, favorite_set, memory_write's supersedes) is refused, naming
  both (`refuseShadowedWrite`). Reads by id and calls with an explicit
  `project=` behave as before. A memory or note whose content it changes loses
  its star.
- **The owner's decisions are refused from an agent's process.** On the socket,
  bringing a fence down, deciding held writes, changing features and turning
  update checks or automatic updates off go through
  `refusedFromAgent`/`ownerHands` (`access.FromAgent`, the kernel's process chain,
  true when the chain cannot be read). The update switches are judged after the
  form is parsed (`ownerHandsIf`, `switchedOff`; a reset where it would turn
  checks off, `updatesResetTurnsOff`), so turning them on stays open. It stops ordinary tool calls and is not a
  wall: a detached process or the TCP key passes. The lock is the wall. A paired
  device's credential is refused there too (`refusedFromDevice`), but for the
  owner's own hands through a mapped relay (owner decision R-D3, below).
- **A session belongs to the principal that started it**
  (`core.Session.Account`, set once by `store.CreateSession`). Every surface
  that resumes, binds to, names or writes into a session checks
  `access.SessionAccountOK` -- MCP refuses a named one, implicit bindings and
  hooks treat a mismatch as foreign -- in both directions.
- **A restricted account's session names are a namespace of its own**
  (SEAL A2; `access.QualifiedSessionName`). Session names (and ambient
  identities) are unique instance-wide, so a name another principal holds
  would answer apart from a free one: an existence oracle. Every session it
  starts is stored as `<account>:<name>`, its agent's external session id
  too (`store.CreateSession` qualifies both); `store.SessionByName` reads a
  name inside the caller's namespace; the hooks qualify the client's
  `session_id` once, right after decoding (`namespacedExternalID`), and name
  its ambient session `<account>:cc/...` (`ambientNameIn`). Qualifying is
  idempotent, so the account may name its session either way. The owner's
  names are read as given; the owner names an account's session by its
  qualified name, and may not start one inside a listed account's namespace
  (`access.ReservedSessionName`). An OS account name never holds ":", so the
  first one ends the account. A new hook route that reads a session id from
  its body must qualify it the same way.
- **A lease is judged, never trusted** (`internal/access/lease.go`, migration
  031). A locked
  project is closed to the owner: `View.Listed` (name and counts) is true,
  `Visible`/`Writable` are false. A View opens it only through
  `View.WithLeases`, which keeps a lease only on the owner's socket view (this
  daemon's socket, or a mapped relay's) with a
  kernel-reported process token, and only one that names that process, a
  locked project and an expiry after now. A TCP view keeps none. Lease rows
  (`store.ActiveAccessLeasesFor`) are input to it and never a grant on their
  own. `store.ApproveAccess` is the only writer of a lease: it is single use
  and bound to the challenge, and it replaces a lease rather than extending
  one.
- **A lease covers the agent's process tree, as the kernel reports it**
  (`internal/access/proctree*.go`). `ReadPeer` pins the socket peer at accept
  (the audit token's pidversion on macOS; the start time under a pidfd on
  Linux, whose process must still be alive once that is read: signal 0
  through the pidfd answers EPERM for a live process of another account,
  the usual case for a relay or a peer_auth daemon, so only another error
  reads as gone, `pidfdGone`) and `Peer.Chain` walks its parents per request,
  verifying every link
  (a parent starts no later than its child; on macOS the parent's unique id
  is the one the child records). A link that does not verify ends the chain:
  an orphan, or a reused pid, reaches nothing above it. `peerHandler` attaches
  the chain and its leases (`leasedView`) and fails closed on every error. Its
  store reads for one request (requests on, the chain's leases, a restricted
  account's reach, family_fences and tab grants), and `relayHandler`'s, share
  one bound, `peerReadBound` (half of pre-tool-use's budget, which starts after
  them): one that runs out is a failed read, so no lease for the owner, and a
  503 for a restricted account whichever of its reads it was
  (`restrictedReachView`): served a smaller reach than it has, it would be told
  a declared lock or a project of its own does not exist. Test rigs raise it
  (`edgeReadBound`, TestMain). A
  lease names the AGENT process (claude/codex), never a shell, terminal or
  multiplexer above it -- one of those would lease every process under it --
  and the self-reported agent-process header is never part of the chain. That
  rule is enforced at filing (`approval.judgeAnchor`) and again in the approve
  core (`approval.storedAnchorRefusal`, for a row an older daemon filed);
  `internal/approval/anchor.go` is the one classifier, and it also yields
  `Facts.Agent`. The residual risk is a same-uid debugger attaching to a
  process in the tree; the guide states it.
- **Locked is not sealed.** Isolation (open / confidential / sealed) says what
  flows in and out of a project; the lock says whether
  even its own agents need a fresh owner approval. Two settings, two words:
  never call the lock "sealed" in code, text or config. A locked project is
  normally confidential. `Policy.ConsoleHidden` is the set no owner surface
  shows without a lease (the locked projects).
- **A lock comes from the file or the console, and only the console's can be
  removed there** (`peer_auth.force_locked`; `store/console_locks.go`, migration
  037; `approval/console_lock.go`; `console/lock.go`). The policy is
  `access.New` over the file plus `Policy.WithConsoleLocks` over the table, once,
  at startup, and stays immutable. A change is one passkey ceremony
  (`approval.lockChangeChallenge` binds the ceremony id, the project and the
  direction; a ceremony is single use), from a browser only, then a clean
  shutdown and an in-place re-exec (`errServeRestart`, `reexecSelf`), so the
  pid does not change. Never add a route that writes `console_locks` without
  that proof. A lock needs a fence, judged inside the write
  (`store.AddConsoleLock`), and a fence cannot drop to open under a lock of
  either kind (`store.LoosenProjectIsolation`). A reader of the locked set goes
  through the policy, or `lockedProjects` in cmd/seamlessd for a one-shot
  command; `peer_auth.force_locked` alone is not the whole set. `locked` is the
  key's earlier name and keeps loading (`foldLegacyLocked`).
- **A begin never waits for room.** Every ceremony a caller can begin in a loop
  waits under a cap per scope and one in all, and a begin past a cap displaces
  the oldest of its scope, or past the overall cap the oldest of the fullest
  scope, rather than refusing: a refusal let one burst hold the owner off until
  the entries expired. The in-memory ones go through `approval.makeRoom` (lock
  changes per project and direction, restore approvals per backup digest and
  mode, Approvers-page enrollments per stage, so a begin loop never reaches a
  passkey waiting for its code); console unlocks through `makeRoomForUnlock`
  (per project and kind; a paired phone's per phone, a kind of their own,
  `makeRoomForPhoneUnlock`); the Add a passkey page's rows through
  `peerSourceDisplaced` (per address, loopback apart), and so do terminal
  sign-ins' codes, deleting the row it names. Key a new cap on a scope the
  server controls, never on caller text a loop can vary.
- **A backup carries its locks, and an import never drops one silently**
  (`archive.Manifest.Locks`, `archive/locks.go`, `cmd/seamlessd/import_locks.go`).
  The manifest names every locked project, the config's force locks and a
  `--no-db` export's included, because no archive carries a config. An import
  either puts each lock back (`applyArchiveLocks`; on a merge before the corpus
  pass, so a merge stopped partway leaves no locked content unlocked) or, on the
  owner's explicit answer through `OnLocks`, leaves it off and records that.
  `LocksKeep` is the zero value. Any new import path keeps both properties.
- **Approver credentials are enrolled by the daemon's account, never by a
  route** (`store/approvers.go`, `internal/approval`, migration 032). Every
  passkey or Touch ID key needs a one-time code that only
  `seamlessd approvers enroll-code --key <fingerprint>` mints (it opens the
  database directly, so running it is the proof of being the daemon's account).
  `approvers`, `approve` and `console-open --unlock` open it through
  `openServedDB`, as do `family`, `unmap-repo`, `retire-project` and `map-repo`
  (which alone creates an absent database on a server install), and `doctor`
  reads what it finds without creating or migrating; `openServedDB` never
  creates or migrates: the schema is the daemon's to
  move, so a database behind the binary is refused, and `approvers` settles its
  arguments before opening anything.
  The code is minted for that one key: its stored hash binds
  `store.ApproverKeyFingerprint`, so a code read off the owner's terminal cannot
  enroll another, and the key exists before the code does (the helper's window
  and the console page show the command). An enrolled passkey never vouches
  for a new one, however many are enrolled: an enrolled key can take a
  console lock off with no one present, so one tricked touch must not add a
  key an agent holds (F2 of the console-lock review). Never add an
  enrollment path whose proof is an existing credential's assertion (the store
  has none: `store.EnrollApprover` takes a code and nothing else). Removing
  and resetting are that command's too.
  A passkey is bound for life to the RP ID it was enrolled under, and records it
  (`approver_credentials.rp_id`, migration 038; '' for Touch ID keys and for
  rows from before it). The relying party comes from `config.RelyingParty`
  alone -- configured, else derived from a TLS `server_url` host
  (`config.ServedRelyingParty`, exact host, never a parent domain), else
  localhost -- so serve, export, import and console-open agree; never derive it
  anywhere else. serve's log and doctor name the passkeys a changed RP ID
  strands (`store.StrandedPasskeys`) and judge every origin against the
  listener: TLS and port, the certificate naming the host, and the daemon
  holding EVERY address the host resolves to
  (`cmd/seamlessd/passkey_origin.go`), since an address it does not hold is one
  another local process can serve the origin from. serve listens beside a
  concrete IPv4 `addr` on its own interface's IPv6 addresses that reach no
  further (`pairedIPv6` in `cmd/seamlessd/listen_pair.go`: ::1 beside loopback,
  only unique local ones beside a private or tailnet address), and doctor's
  held set (`boundAddrs`) reads the same function, as setup's address step does
  when it picks the bind (`setupBindFor`), so the three cannot disagree. An
  address serve cannot listen on that another process may hold stops the start
  (`pairedNeed`, review M1): ::1, an address a name browsers and clients dial
  resolves to (server_url's host, with passkeys on the origins'), and under
  peer_auth any; only one no process can hold now (`addrUnheld`) is skipped
  everywhere. On Linux serve binds them with IP_FREEBIND (`pairedListen`,
  `listen_pair_linux.go`), so it holds an address still tentative (duplicate
  address detection running) before another process can bind it the same way;
  never pass a plain `net.Listen` there. serve judges its origins against its own listeners (`heldBy`);
  doctor's run dials what `boundAddrs` would infer (`withListenerProbe`,
  `doctor_net.go`). Never set the probe outside doctor, and never dial from
  setup.
  Never pair a private address with a global one: that widens a LAN bind to the
  internet.
  The one exception is a Touch ID re-enrollment: a credential whose own key
  signs `approval.TouchIDReplaceMessage` (the code's hash, the new key, its id)
  is retired in the enrollment's transaction (`store.EnrollTouchIDRetiring`).
  A key retires only itself, never a passkey or another Mac's key; one that
  does not sign is left for `seamlessd approvers remove`.
  No socket or TCP route may mint a code (the matrix asserts the table stays
  empty). A credential's sign counter is recorded with a compare-and-set
  (`store.RecordApproverUse`), so of two racing assertions only one counts.
- **Requests are filed at the refusal; approvals need a proof**
  (`internal/approval`, `access/request.go`). `access.Refusal(ctx, p)` and
  `access.SessionScope` call the `LockRequester` the surface planted (MCP:
  `lockRequestMiddleware`) and name the request in the refusal; a requester
  runs with none in its own context, so resolving the session cannot file
  again. The lease's anchor is the session's stamped agent process (else the
  agent-process header), and only when it equals `AgentID()` of a hop in the
  kernel chain. A request is filed only for an agent program (Claude Code,
  Codex, the Claude app's disclaimer), a process with one above it in the
  kernel chain, or a stamped node, bun or deno. Broad ancestors (shells,
  multiplexers, terminals, editor helpers, login processes, pid 1, other app
  executables) are never filed or approved (`anchor.go`). `approval.Approve` is the one approve core: a proof
  (`ProofDaemon` only from `seamlessd approve`, run as the daemon's account
  and checked by `approverAccountCheck`; a passkey assertion over
  `approval.PasskeyApproveChallenge` (the request's challenge, the facts
  digest, the access and the duration, as a Touch ID key signs them): the
  passkey page issues options only once the duration is chosen (`?for=`), and
  the core recomputes the binding from the submitted duration and the facts
  as they stand; a Touch ID signature over
  `TouchIDApproveMessage`) and the facts digest the owner saw. No route
  constructs `ProofDaemon`. An agent's socket connection may not deny (the
  owner's own hands through a mapped relay may: `relayOwnerHands`).
  An asker that already holds what it asks for (its tree's lease, or a read
  grant from the same project) more than `access.ExpiryWarning` from its end
  is answered with it (`approval.AccessLiveError`) and files nothing; from the
  warning on it files a new approval. A refusal (`approval.ViaRefusal`)
  whose asker's last request for the project (or the read grant's pair) the
  owner denied files nothing: it names the denial (`approval.DeniedError`,
  `access.DeniedRemedy`) and how to ask again (`access.AskAgain`). The
  agent's explicit request (`ViaRequest`: access_request, `seam access
  request`) always files, and its reason fills in a pending request's
  missing one (`store.FillAccessReason`, once, including a refresh filed
  with none: a refresh carries the reason it was given, and given none it
  shows "(no reason given)"). The reason is a fact, so an owner mid-review
  gets the facts-changed answer.
  `access_request` (`internal/mcp/access_request.go`) files one explicitly and
  is registered only while peer_auth locks a project, or while
  `isolation.requests` is on without peer_auth (`mcp.OffersAccessRequest`: the
  advisory tier's explicit ask; `Config.OfferAccessRequest`: the `offerCommits`
  pattern for a whole tool), so every other install's tools/list, `ToolCount`
  and doctor line are unchanged. `accessRequestToolFor` words it for its tier:
  the advisory tier's text (`advisoryAccessRequestTool`), the switch's under
  peer_auth with `isolation.requests` on (`grantsAccessRequestTool`), and the
  Catalog's, word for word, on every other server. `Catalog()` lists it last
  (`LockedOnlyTools`), `LockedToolCount`
  counts it, and both doctors assert `ToolCountWith(locked)` (seam doctor
  mirrors it as `expectedTools` + `lockedOnlyTool`, pinned by a test). Its
  `reason` never reaches a tool.call event. `seam access request` files one
  from a shell. With `isolation.requests` on, `access_request` (and `seam access
  request`, through `approval.Grants.RequestGrant`) asks for what the
  conversation's home and a project no lock covers call for: a read grant from a
  confidential home, a move from an open one or into a sealed project; a session
  that names no conversation keeps the legacy read grant.
- **The in-session approval dialog is a prompt, never a proof**
  (`internal/mcp/elicit.go`). A call on the peer_auth socket that files a
  request (refused at a lock; refused at a fenced project, or at
  `session_start`, with a read, read-and-write or move request; or
  `access_request`) shows the owner the request's facts as an MCP
  elicitation -- warnings first, every value stripped of control and format
  characters -- only when the client declared elicitation and a proof can
  finish in the dialog (an enrolled Touch ID key; or passkeys on, one
  enrolled, and a URL-capable client). It then polls the request's row until
  it leaves pending, up to `DialogWait` (110 seconds) from the start of the
  call. Any process of the owner's account, or a client hook, can answer an
  elicitation, so the answer only starts a proof: Touch ID sends
  `core.ApproverNotification` on the call's own reply, which the `seam
  mcp-proxy` bridge swallows and answers by opening the helper app; a passkey
  sends the request's page as a URL elicitation (with `?for=<duration>` when
  the form chose one). Only the approve core
  decides. Decline and cancel deny nothing. Without every precondition the
  call answers at once with the plain refusal, whose remedy offers only the
  paths that exist (a passkey URL only with a passkey enrolled, Touch ID only
  with a Touch ID key enrolled and a form-elicitation client), and there is
  at most one dialog per request per connection. A dialog that ends with the request
  still pending replaces the refusal's remedy with one saying how it ended
  and the paths left (`refusalAfterDialog`), never a second remedy after
  the first. mcp-go v1.1.1 drops a notification
  queued just before a handler returns, so the call stays open `notifyHold`
  after queueing one. The bridge reads stdin on its own goroutine for the same
  feature: the client's answer arrives behind the call that waits on it.
  The bridge watches the helper it launched through its stderr (`open
  --stderr` to a FIFO; the exit status never survives LaunchServices) and,
  when it exits having been seen there (it wrote, or held the FIFO's write
  end after the bridge closed its own, so a killed helper counts; one never
  seen is not reported), posts `core.ApproverEndedNotification` (request_id, outcome
  `cancelled|closed`) on its own MCP session -- a cancel is the helper's last
  stderr line beginning "SeamApprove: Not approved:", pinned on both sides
  (the app's FlowTests, cmd/seam's approverOutcome tests); the daemon takes it only
  on the socket, from a chain holding the request's process, while that
  dialog waits, and ends the wait at once. It grants and denies nothing.
- **In the advisory tier the dialog's answer decides** (`isolation.requests`
  without peer_auth; owner decision D7; `internal/mcp/advisory_dialog.go`,
  `approval/advisory.go`). A TCP call that files or finds a grant or move
  request (a refusal at a fenced project, `session_start` into one,
  `access_request`) shows a form-elicitation client the facts (warnings first,
  the carry, what read-only and read and write each let happen, the agent's
  reason as its own) with a Decision (Approve or Deny, no default), the access
  where offered (read-only by default) and, for a grant, the duration. Approve
  goes through `Grants.Approve`/`ApproveMove` with `approval.ProofDialog` over
  the digest the form showed; Deny through `Grants.DenyInDialog`; both record
  `decided_by = in-session-dialog` (`approval.DecidedByDialog`), never
  `bearer-key`. Declining, canceling, a form with no decision and `DialogWait`
  decide nothing. Only advisory Grants accept the proof: under peer_auth it is
  `approval.ErrDialogPeerAuth` (`ErrNoProof` in the lock core), and
  `advisoryCall` is false for any request carrying a View, so the 2026-11-06
  rule stands there. The tier keeps a TCP client's declared capabilities
  (`capsKept`), so the dialog survives a restart.
- **The Touch ID approver is opt-in, socket-only, and keychain-bound**
  (`macos/`, `cmd/seam/touchid*.go`, `cmd/seam/approver_app.go`; console
  `approversTouchIDEnroll`, `touchIDProof`). Nothing installs or launches
  Seamless Approve but `seam touchid enroll`, which holds the release's
  checksums.txt to its Sigstore bundle for seam's own tag (the updater's
  check, `internal/releasesig`), checks the zip against it
  (`update.VerifyChecksum`), then `codesign --verify --strict --deep`, the
  identifier `com.arctop.seamless.approve`, `spctl` for a release asset, and
  seam's own Developer ID team, pinned with a `-R=anchor apple generic ...
  certificate leaf[subject.OU]` requirement. An unsigned seam pins a release
  asset to the team that signed it (the Sigstore check vouches for the zip),
  and asks the owner y/N only for a local `--app` build or a kept install.
  `seam touchid enroll` opens the app at once; its code dialog does not hide
  on deactivate and floats, since the owner mints the code in another
  terminal and the LSUIElement app has no Dock or Command-Tab entry.
  Only the macOS seam links the verifier (`touchid_release_darwin.go`, about
  +12 MB); keep `internal/releasesig` out of every file without a darwin
  build tag, or the Linux and Windows seam grow by as much. The key is a Secure Enclave key in the
  data-protection keychain under an access group only the signed app may
  claim -- never a CryptoKit blob in a file, which any process of the owner's
  could load and sign with behind a prompt of its own wording. The helper
  takes no fact from its arguments: it reads the request and its challenge
  over the socket and refuses a socket whose peer is its own uid or not the
  daemon's account. A key is enrolled (`POST
  /console/approvers/touchid/enroll`) and a proof accepted (`POST
  /console/access/{id}/approve`, `proof=touchid`) only when
  `access.PeerAuthenticated`; a request's `challenge` appears in its JSON only
  when pending and read over the socket (a nonce, not a secret). Never put a
  team ID in source: the pin is read at run time from seam's own signature,
  and the build substitutes it from the environment. Every release ships the
  app: `scripts/release/macos.sh` builds it on the owner's Mac with the
  Developer ID identity that signs the darwin binaries (the team seam pins),
  from the local Developer ID provisioning profile for
  `com.arctop.seamless.approve` (Keychain Sharing on; the team id is read
  from the profile), notarizes and staples it (`notarize.sh` with a notarytool
  keychain profile), and uploads `seamless-approve_<version>_darwin.zip` to
  the tag's draft release with the darwin archives. The signed tag's manifest
  names it, and release.yml lists it in the cosign-signed checksums.txt like
  them. A renewed certificate needs a regenerated profile: build.sh refuses a
  profile that does not list the signing certificate.
- **The locked view at the agent surfaces** (`internal/mcp/locked.go`,
  `internal/hooks/locked.go`). The SessionStart hook in a locked project's
  repository records the session there, metadata only, files its access
  request and answers with the locked notice (`lockedStart`) -- unless the
  agent process it would stamp fails the anchor rule
  (`approval.Service.JudgeStart`, judged as filing judges a stamped session):
  then nothing is recorded and the notice says why. The notice offers Touch
  ID to Claude Code and, hedged, to Codex (`formDialogClient`, `touchIDIf`), as
  MCP offers it only to a form-capable client (`callWays`). Hooks treat that
  session as `reachLocked` (heartbeat, model, completion; no findings or
  captures). Over MCP it binds nothing (`getBinding`), but `lockedBinding`
  finds it: a call resolving its scope, session or actor through it is refused
  at the lock, never inferred elsewhere, and `recall` without `project=`
  answers from the rest of its scope and names it (`<project> (locked) may
  hold results`) without filing. project_list and scope errors list locked
  projects, marked. Every lock refusal is two lines, the rule then the remedy.
  A leased connection's first tool result carries the project's briefing once
  per lease, recorded on the lease row (`access_leases.briefed_at`), so a
  restart does not send it again, and from `access.ExpiryWarning` every tool result and
  hook injection says when the lease ends. The notices ride as extra text
  items outside `logMiddleware`, and a leased connection's tool.call events
  keep no arguments, result or error text: the event is filed under the bound
  session's project, and must never copy a locked project's content there.
- **Grants are judged, never trusted; every write meets the clearance rule**
  (`isolation.requests`, off by default; `access/grant.go`,
  `access/clearance.go`, `approval/grant.go`, `store/grants.go`,
  `store/clearance.go`, migrations 034 and 039). A grant request is an
  `access_approvals` row of kind `grant` (with `from_project`);
  `store.ApproveAccessGrant` and `store.GrantAccessApprove(With)` are the only
  writers of an `access_grants` row -- single use, bound to the request's
  challenge -- and `ApproveAccess(For)` refuses a grant request, so a grant is
  never a lease. The MCP edge (`grantsMiddleware`) and the hooks
  (`captureConfined`) load the state of the conversation the call speaks for
  (`store.ConversationClearance`): the owner's socket chain under peer_auth;
  else the conversation (client + external session id) the agent-process
  identity names (`mcp.conversationRef`) or the hook body names, plus every
  session of it as a session holder (grants filed before migration 039 name
  the session that asked); else, for a client that sends no identity, the
  session `getBinding` names -- never an ambient inference.
  `access.JudgeConversation` keeps only that holder's grants and carries its
  label, its flows into fenced projects and its home (the ambient row's
  project). `store.CanRead` honors a live grant (read or write) after the
  View, for a confidential target and only from its `from_project`; never a
  sealed project on either side. `store.CanWrite` asks, in order: the View;
  clearance (`access.WriteCleared`, which only refuses: every fenced project
  in the label is the destination or has an approved flow into it, and an open
  project or the global scope only while the label is empty -- the caller's
  own project included); the caller's outbound fence, which only a live
  read-and-write grant of the destination from the conversation's home opens
  (`access.WriteGranted`; a confidential caller that is the home); the
  destination's inbound fence, which nothing opens. A fenced home is cleared
  for its own sessions' fenced projects (`RecordDestinationOf`'s native-home
  rule). The MCP write funnel applies the clearance to an inherited scope too
  (`resolveWriteScope`: the binding, an ambient session or the peer's home),
  so a conversation that rebinds with `session_start` or names another session
  with `session=` still holds what it holds. `access.WriteConfined` is
  `!WriteCleared`; `access.JudgeGrants`/`store.HolderGrants` are the previous
  release's judge and no surface calls them. Receipts (`store/receipt.go`,
  `mcp/receipt.go`) are the one content-free write past the rule: a
  `tasks_update` that closes (done or dropped) a task whose claim, live or
  lapsed, a session the conversation left by a move holds
  (`store.ClaimedBeforeMove`), or that names `reference`, is a receipt.
  `store.JudgeReceipt` decides it -- never from a sealed home, nothing but the
  status and at most one `<home>:<id>` reference to an item that exists in the
  home, any other field refused with the rule -- and `store.SendReceipt` writes
  the status alone as the pre-move session, only while it still holds the claim
  (`TaskPatch.IfClaimedBy`), which releases it. Its task.transition goes under
  the task's project and that session with `receipt` and `reference`, never
  `claimed_by` or `released`. `reference` is registered only while
  isolation.requests is on (`tasksUpdateToolFor`); the catalog documents it.
  Requests are filed by `fenceRead` (an explicit `project=` or a by-ULID read)
  and, for an identified conversation, by `fenceWrite` (asking for read and
  write) and `session_start` (`askRefusal`, `sessionStartReach`); never by a
  filter (`fenceReadQuiet`) or the read half of a move or apply
  (`fenceReadNoAsk`). Without peer_auth the decision is the bearer
  key's (`approval.ProofKey`, accepted only by advisory Grants -- the docs call
  it advisory), or the in-session dialog's (`approval.ProofDialog`, likewise);
  under it, the approve core's proofs (`Service.prove`).
  Event slugs ride `from_project`/`target_project`, never a key in
  `feed.frameFields`. Off, no request carries grants and every check answers
  as before.
- **Moves and read-and-write grants are one approval each**
  (`isolation.requests`; `approval/ask.go`, `approval/carry.go`,
  `store/approvalkind.go`). The kind follows from the conversation's home and
  the target (`approval.KindFor`): an open or global home reaching a
  confidential project, or any home reaching a sealed one, is a move; a
  confidential home reaching a confidential project is a grant; nothing else
  is offered. A grant between confidential projects is read-only unless the
  owner chooses read and write (`Decision.Access`, which a passkey or Touch ID
  proof signs beside the facts digest). The facts state the carry (home, held
  projects, write destinations), and an approval records exactly the flows it
  lists. `store.MoveApproveWith` ends the pre-move ambient row (ambient = 0,
  completed, a metadata-only pointer, its task claims kept for receipts) and
  inserts the child (`parent_session_id`) as the conversation's one ambient
  row, plus a locked target's lease bound to the child, in one transaction.
  `ReactivateAmbientSession` never re-scopes a move's child. The lock core
  refuses a move (`ErrIsMove`), and Touch ID approves none until the helper
  words one (`ErrTouchIDMove`). A move's dialog never offers Touch ID: it is the
  passkey page or none, and its remedies name only the terminal and the page. An
  explicit ask without `write` is a lock request where a lock covers the
  project, else what the kind rule calls for. The first result after an approved
  move announces it and carries the new home's briefing once
  (`moveNoticeMiddleware`, `access_moves.briefed_at`, migration 040); into a
  locked project it is the lease's briefing too, sent once. The move's remedy
  and that notice offer the receipt for a task the pre-move session claimed,
  except into a sealed project, whose conversation sends none
  (`receiptAfterMove`, `afterMoveLines`); a move out of a fenced home -- always
  into a sealed project, since a confidential home reaches a confidential one by
  grant -- is told to write about that home in its new one, citing it in
  `core.CitationForm`. A `session_end`
  refused only by the clearance rule still ends the conversation's own session,
  its findings not recorded (`unrecordedEnd`). A restore adds today's grants,
  moves and flows to the backup's (`store.ApplyKeptState`), so it never shrinks
  a label.
- **The hooks file the record at the home** (`isolation.requests`,
  internal/hooks/home.go): the harvest, the Codex Stop and pushed findings, the
  captures and the prompt events go to `RecordDestination.Home` after P0's
  routing, and only where the clearance clears them (`captureConfined`,
  `homeRefused`, `store.UnrecordedFindings`). Recall and subagent briefings read
  the home plus live grant targets (`conversationScope`,
  `retrieve.ProjectPromptRecall`, `BriefingInput.Also`). A resume re-scopes only
  where `store.CanWrite(home, cwd)` holds, and a locked home goes to
  `lockedStart`. Off, every hook is P0's.
- **Provenance stamps are set from the conversation and never removed by a
  write** (`core.Stamp`, `access.Grants.Stamps`, `store/stamp.go`,
  `mcp/stamp.go`, `hooks/stamp.go`). The frontmatter `may_contain` is mirrored
  exactly into `item_provenance` by `files.Indexer` (the file wins); tasks,
  trials and findings live in the index only. Every content write stamps before
  it writes; supersession unions through `lifecycle.UnionStamps` (memory_write,
  the gardener, screening release); flag flips stamp nothing; reads name only
  `View.Listed` projects; a gardener write that folds stamped items carries
  their union (merge, consolidate with retired sources, and the two kinds no
  pass files any more: a digest records its findings' stamps under
  `may_contain`, an add_trigger those of the sessions its reports came from).
- **Source references are body text in one form, and the gardener reads them
  only from stamped memories** (`isolation.requests`; `core.Citations`,
  `gardener/copies.go`). An item names another project's item as
  `<project>:<ULID>` (`core.CitationForm`, the form
  `approval.CiteByReferenceLine` teaches); no tool takes an argument for it.
  stale-copy files an `archive` proposal (`basis: source_changed`,
  `changed_sources`) when a cited memory, note or task changed after the copy
  was last written; copy-relocate files a `relocate` (`basis: cited_sources`)
  for a copy whose stamps and citations all name one other project. Neither
  reads a source's content. A stale copy's scope spans its sources' projects
  (`ResolveProposalScope`). A reference that does not resolve in the project it
  names, or points into a project the copy may not read
  (`sourceJudge.readable`), is skipped without trace. The console warns before a
  stamped memory moves into a less fenced project (`console.moveWarning`) and
  blocks nothing.
- **A conversation is one console page, read through the request's handle**
  (`console/conversation.go`, `store/conversation.go`). Every session of a
  conversation (client + external session id) shows one card: the home chain
  (`access_moves`, `parent_session_id`), every project it reached with the
  approval and who decided it, and what its sessions wrote (their write events)
  with the stamps. Its rows are found by the sessions that asked, never by
  holder. Everything but the access tables is read through `s.db(ctx)` and
  `s.eventLog(ctx)`, so a locked project this request does not read shows its
  name, the approval and an unlock link, and no session, item, count or stamp;
  never read a conversation's sessions or items through `s.writeDB()`. The card
  shows only for a move, a grant, a grant's or move's request, or a stamped item
  (`convReached`). A project page's `?from=<project>` narrows Memories, Notes
  and Plans & tasks to the items whose stamp names it (`store.CameFromSources`
  and `CameFromItems`, joined with the items); nothing renders without a stamped
  item.
- **The identity comes from the transport, never the client.** A header, a
  `session=` handle, a body field or an agent-process identity can only ever
  narrow what the View allows. `getBinding` drops a binding to an unreachable
  project; `sessionByRef`/`sessionByID` report another account's session as not
  found; the process binding, ambient inference and `soleAmbientByCWD` skip
  sessions the caller may not reach; hooks blank a session id that names one
  (`foreignSession`).
- **A restricted account never writes the global scope** and has no home
  project: a write or session nothing places in a project it reaches is
  refused (`View.SessionScope`), never landed somewhere else. It never grows
  the repo map (`placeCWD`, `registerScope`).
- **A session_start registers after it is judged.** The project it names and
  the repository its cwd is in are only resolved first (`placeCWD`,
  `store.PlaceCWD`); `registerScope` writes the project row and the repo map
  once nothing is left that refuses the start for what it names.
- **A project-less session is no global item.** `""` on a session row says it
  never bound to a project (an unmapped directory, or older than binding), not
  that it was written for everyone, and its findings can be a fenced project's
  work. Only a project-less caller reads one, never a restricted account
  (`store.CanReadSession`, `store.ReadsUnboundSessions`, `View.SessionVisible`;
  owner decision 2026-12-03). A read that serves session rows applies it in its
  query, not after a limit: the fts leg (`FTSSearchSnippetsSince`'s caller),
  `RecentFindings`, recall's final guard; the gardener's memory-wanted probe
  names the project it asks for.
- **Lists filter.** Anything that enumerates projects or sessions applies
  `access.Visible` (project_list, scope-error project lists, ambient
  candidates). A project a restricted account cannot reach is not listed for
  it at all, and the owner's lists mark a locked project. A task answer is a read of every task it names: a blocker or a
  `depends_on` id in a project the caller may not read (`taskReader`, which is
  `store.CanRead` from `callerScope`) is withheld for every caller, the count
  kept (`internal/mcp/tools_tasks.go`; the store's `TaskBlockedError` carries
  the claim refusal's blockers for it). The exception is the owner at a locked
  project it holds no lease on (`mcp.lockedBlockerProject`): the blocker is
  still withheld, but the words name the locked project and the remedy, and
  the claim refusal ends in a `Remedy:` line (`TaskBlockedError.Remedy`).
  Restricted accounts, and blockers an isolation fence alone withholds, keep
  the generic words. The console does the same on Tasks, the task reader and
  peek ("Depends on"), and the Plans & tasks tab (`markLockedBlockers`,
  `taskDetailData`, `lockedBlockersOf`, `store.OpenBlockerProjects` on the
  write handle, slugs only); a template line for it must render nothing
  while nothing is locked (`make defaults-golden`). A console-backed CLI
  lookup of a locked item answers 403 `{error, locked, project}` in
  `access.View.Refusal`'s words (`answerLocked`), and lists carry `locked`;
  a browser page of a locked plan or session goes to the project's unlock
  page (`lockedItem`, `?item=` and a `safeNext` `?next=`), a fragment says
  so in place.
- **A blocker removal judges reach like an add.** `tasks_update
  remove_depends_on` applies the add path's rule inside the store
  (`store.removeDeps`, `access.Visible`): a blocker the caller may not reach is
  kept and named in `not_depends_on` exactly like an id that names nothing,
  behind the same holder lock, and a withheld answer carries neither
  `removed_depends_on` nor `not_depends_on`. Every `tasks_update` transition
  records `from` (the status before the call), so readers tell an edit from a
  status move; events without `from` read as before.
- **A task's body keeps its history** (migration 054,
  `store/task_revisions.go`). `store.UpdateTaskDetailed` keeps the body a
  patch replaces (`TaskPatch.Body`) or appends to (`TaskPatch.AppendBody`,
  tasks_update `body_append`) as the task's newest revision, in the update's
  own transaction, with when and the acting session; nothing else keeps one (a
  status, title, gate, dependency, commit or project change, a receipt), nor
  does replacing an empty body. An append is read and written inside that
  transaction: never read a task's body in a surface and send it back as
  `body` to add a line, which is the lost update. A task keeps
  `store.TaskBodyRevisionsKept` (20); past it the oldest revision an append
  made goes first (the body after it still holds its text), then the oldest
  replaced one, never the newest. A revision is as visible as its task and no
  more: the console's view hides it with its task (`viewTables`), MCP answers
  it only in `tasks_list id=<id> body_revisions=true` after the task's own
  lookup and fence, and a merge carries it only with the tasks the row pass
  inserts itself (the archive's riders). A restricted account's append stamps
  `updated_account`; the owner's append never clears it, and each revision
  keeps the label its text had.
- **The console reads through `store.OpenView`**: TEMP VIEWs that shadow every
  project-scoped table on a read-only handle. While a project is locked it
  reads through a `store.Views` pool instead (one handle per hidden set),
  chosen per request (`console/reach.go`): the socket View's leases, plus --
  for a cookie-authenticated browser only -- the live rows behind its
  `seamless_unlock` cookie and browser key. Console reads go through `s.db(ctx)` and
  `s.eventLog(ctx)`, never `s.cfg.DB`. A console unlock is a browser's, never a
  lease: it never reaches an agent. A paired phone's unlock is that phone's
  alone, under a token hash of its own (`store.HashPhoneUnlock`), read only by
  `WithPhone` (`console/phone_reach.go`). Console writes go to
  `s.writeDB()`, after reading their target through `s.db(ctx)`, the handle
  the request's reach chose; a gardener action by id checks `proposalReachable`
  first. A store function that both
  reads and caches takes both handles (`CaptureStreakWith` and its siblings).
  A new table must be classified in `viewTables` or `viewExempt`
  (`TestViewCoversEveryTable`), and the one table a view cannot shadow -- `fts`
  -- is filtered by the request's View in its only reader (`accessFilter`).
  Work done for no caller (the gardener, the reaper, milestones) is hidden by
  what it is about: an event recorded without a project is still hidden by its
  session, its item, or -- for the gardener's own events, whose payload carries
  the proposal key -- the proposal it concerns.
- **A cookie never names a browser alone** (`console/browserproof`,
  `static/browserkey.js`, `static/sw.js`). A browser sends its cookies to every
  port of the host, so a program running as the owner can open the owner's
  browser on its own port and read them. An unlock's `token_hash` is
  `store.HashBrowserUnlock(cookie, key)`. The key is a non-extractable P-256 key
  in the console origin's IndexedDB, and `withReach` counts an unlock only for
  a request whose `Seamless-Browser-Proof` that key signed within
  `browserproof.Window`. Every unlock route takes the key from the proof
  (`browserKeyOf`) and refuses without one. The service worker signs same-origin
  page fetches and GET or HEAD navigations, and never re-sends any other
  navigation: re-sent from the worker, a form posted from another site would
  pass `sameOriginRequest` as same-origin. A new grant of console access that
  lives in the browser binds the same key.
- **A console sign-in is bound like an unlock, and the key signs no browser in
  under it** (`console.sign_in: passkey`, off by default; console/signin.go,
  approval/signin.go, store/signin.go, migration 041). `classify` counts the
  cookie only when `store.HashConsoleSignIn(cookie, key)` names a live
  `console_signins` row and the proof verifies under that key; a key-derived
  cookie is nothing. The ceremonies are stateless until they succeed (an HMAC'd
  ticket; a sign-in ticket works once; the challenge binds the browser key).
  Sign-out needs the cookie alone and the origin check. A passkey is added only
  through `store.ApprovePasskeyEnrollment`, which `seamlessd approvers approve`
  runs as the daemon's account: the Add a passkey page is public and enrolls
  nothing, its code names a waiting row and carries no key, and no route
  approves. Its waiting rows record the address each came from (`remote_addr`,
  migration 049, handed from the console through `approval.WithEnrollmentFrom`)
  and are capped by it as a terminal sign-in's codes are (`peerSource`, 4 per
  address, 32 from every address but loopback, whose 4 are its own), except
  that a new one displaces instead of being refused. Every sign-in route is a
  404 while the key signs browsers in, and
  refuses a restricted account first. A restore ends every sign-in and waiting
  passkey (`ResetRestoredAccess`); a merge carries neither.
- **The terminal sign-in is an unlock's terminal pattern, for the sign-in**
  (store/signin_terminal.go, console/signin_terminal.go, `console-open
  --sign-in`). The browser begins it under a fresh cookie bound to its key; the
  daemon's account approves its code (`store.ApproveTerminalSignIn`), which
  signs in that browser and no other. Anyone who reaches the console can begin
  one, so the begin records the request's peer address and User-Agent
  (`remote_addr`, `user_agent`, migration 044; `store.TerminalSignInBrowser`,
  kept and read back as bounded printable ASCII, each run of spaces as one, by
  `Clean`), handed from the
  console through `approval.WithTerminalSignInBrowser` (`SignInView` is
  unchanged). The begin caps the waiting codes per address
  (`maxWaitingTerminalSignInsFrom`, 4; `peerSource`: IPv4 by itself,
  IPv6 by its /64, every loopback address one, anything else by its text) and
  from every address but loopback (`maxWaitingTerminalSignIns`, 32): loopback is
  held to its own 4 alone, so hosts that fill the 32 never reach a code a browser
  on the server showed. A begin past a cap deletes the address's oldest code, or
  past the 32 the fullest address's (`peerSourceDisplaced`, shared with the Add a
  passkey page), rather than refusing; that page's poll then finds nothing
  waiting. `console-open --sign-in`
  shows them with the begin time
  (`store.TerminalSignInByCode`) and asks y/N before it approves exactly the row
  it showed (`ApproveTerminalSignIn` takes the id and the code). It runs only at
  a terminal; no flag approves a code unseen. A waiting row lives in
  `console_signins` with `credential` `terminal-code:<code hash>` and `expires_at` equal to
  `created_at`, so no reader of a live sign-in counts it; approval is its one
  transition, a compare-and-set to `SignInByDaemon`. `endSignIns` ends waiting
  rows too (sign-out, restore, reset). `PasskeySignInsSince`, setup's proof,
  counts a passkey's sign-ins only.
- **A paired device is the owner, and no more** (plan networked-relay;
  `internal/devices`, `approval/devices.go`, `store/devices.go`, migration 042,
  `console/devices.go`, `cmd/seamlessd/devices.go`, `cmd/seamlessd/peerauth_relay.go`, migration 043). Pairing exists only on a
  server that serves other computers (`pairingOn`: TLS, a bind beyond loopback,
  or a `server_url` naming another host); off, there is no Devices page, no
  `/api/pair` and no client-certificate request. A pairing travels over TLS or
  never leaves the server's computer: the edge refuses `/api/pair` and its
  status over plain http from a peer that is not loopback, unread (403, reason
  `tls`, review L5), and where the address clients dial is plain http to
  another host (`ServerFacts.PairingNeedsTLS`) the Devices page and `seamlessd
  devices code` mint no code (`ErrPairingNeedsTLS`), nor where that address
  names a user (`ServerFacts.PairingNamesUser`, `ErrPairingNamesUser`: refused,
  never handed out without the user; `ServerFacts.PairingRefusal` joins the two,
  and MintCode, the page, `devices code`, setup's closing and `client-config`
  ask it or refuse alike), and no surface prints, logs or shows server_url but
  through `config.RedactedURL` (`DaemonAddress` does), which drops the user
  whole; `pairingOn` stays on
  there, so the devices paired before keep the edge, the list and revoke. Where
  that address is this computer's loopback (`ServerFacts.PairingLoopbackOnly`:
  no `server_url` on a wildcard bind) they mint one, for a client on this
  computer, and every surface showing the one-liners (the page, `devices code`,
  setup's closing, doctor) says another computer cannot use them. A
  one-time code (80 bits, 10 minutes, one computer, only its hash stored)
  comes from the console or `seamlessd devices code`, with one-liners that
  carry the server certificate's fingerprint (`devices.ClientCommands`,
  `SEAMLESS_SERVER_FINGERPRINT`). Without peer_auth the code is the approval; under it
  the pairing waits until the owner approves it with a passkey on the Devices
  page, whose challenge binds the device's id, kind, name, fingerprint and key,
  and `store.ApproveDevice` compares the fingerprint inside its write: the code
  alone opens nothing. A relay is matched by the key of the client certificate
  its TLS connection presented (`devices.WithRelayClientAuth` asks only a client
  offering `devices.RelayALPN`; no chain is ever verified, the handshake's
  CertificateVerify proves the key); a key device by its key's hash.
  `devices.Service.Edge`, in front of the TCP routes, marks a matched request
  (`devices.WithCredential`) and makes it speak for the enrolled name (the host
  header and a hook's `host`); every bearer check asks `devices.Bearer`, so a
  new surface never compares the key by hand. A device key never signs a browser
  in. Under peer_auth a key device is a TCP caller, and a relay
  `peer_auth.relays` does not map is refused (403, review H1): the owner's view,
  no lease, so it never opens a locked project. The `X-Seamless-Relay-*` headers
  (wire v1: version, uid, chain; v2 adds programs, one canonical percent-encoded
  entry per hop, `devices.EncodeRelayProgram`) are read only under an active
  relay
  `Credential` (`devices.ParseRelayAttributes`; present but malformed is 400)
  and never reach a route raw (routes read `devices.RelayAttributesOf`); every
  other request has them stripped unread. A mapped relay (its enrolled name to
  the owner's uid there, file only) is judged as the socket is (`relayHandler`,
  `Policy.RelayChainView`): owner_uid is the owner on a socket
  (`Principal.Relay`), any other uid 403, nothing forwarded 400, a relay no
  passkey approved 403 until the owner approves it in place on the Devices
  page (owner decision R-D6: `devices.Service.InPlace`, the pairing approval's
  ceremony over a challenge of its own, `store.ApproveDeviceInPlace` one
  compare-and-set keeping the device id and certificate and refusing a revoked
  relay); `/healthz` is not judged. Every
  token of a relay's chain names the relay (`ProcessToken.Relay`, key
  `relay/<id>/<boot>:<pid>:<version>`), so leases, grants and requests match on
  (relay, process) wherever keys are compared, and
  `access_leases`/`access_grants.relay_id` (migration 043) record it, written
  from the key by their one writer each. A v2 relay's programs
  (`Principal.Programs`) name its processes for the anchor rule and `JudgeStart`
  (`approval.programNamer`); no request is filed for a v1 relay's process or an
  anchor its relay did not name (`approval.ErrRelayUnnamed`). The approve core
  refuses a stored relay row with no program in `prove`, so grants and moves are
  covered too. A relay's restricted map (`PeerRelay.Restricted`, each value a
  uid or a `config.RelayRestricted` shape) makes a uid
  there `KindRestricted`, labeled `access.RelayAccountLabel`, and the approve
  core refuses a stored relay row with
  no program. A relay's chain is the owner's own hands only by
  `approval.JudgeRelayHands` (owner decision R-D3), carried as
  `access.WithRelayHands` and answered by `FromAgent`: under peer_auth a
  mapped, passkey-approved relay; owner_uid AND the pairing's recorded uid
  (none or another refuses); wire v2, every program named; no hop
  `approval.IsAgentProgram` (the socket's `chainHasAgent` predicate); whole by
  its evidence (shorter than `access.MaxChainHops`, ending at a session root:
  never a shell, su/sudo/doas or an unknown program). Any other relay chain
  counts as an agent's. A device's credential never makes the owner's
  decisions (review H1) but for those hands: `refusedFromDevice`
  (console/unlock.go) answers 403 for a key device always, and for a relay
  unless `access.OwnerHandsThrough` holds (`relayOwnerHands`), saying why,
  inside `ownerHands`, `refusedFromAgent` and `ownerDecision`, on a deny and a
  passkey's enrollment (`notThroughDevice`) and on an approval with no proof
  (`deviceNeedsProof`, which then reaches the approve core: hands are no
  proof). Those hands also pass `ownerDecision`'s and `accessDeny`'s socket
  refusal; this machine's socket keeps it. Each decision they make records
  `access.relay_decision` (console/relay_decision.go). Its reads, and the
  writes an agent may make, stay open: `seam` on a client reads console JSON
  through the relay, and `seam approve` there builds no sudo line
  (`decideOnClient`): d posts the console's deny route, judged as above, and
  y opens the passkey page. "A client computer" is `onClientComputer`
  (cmd/seam), never `role: client` alone: the owner's config on a peer_auth
  server is `role: client` on the daemon's own socket, the very path a relay
  serves (`config.RelaySocketURL`), so a socket config is a client computer's
  only when the relay's data directory (`config.RelayDataDir`) is there. seam
  approve, seam touchid enroll, the bridge's Touch ID launch (`--role client`,
  never given to an app older than v0.10.4, which refuses it:
  `approverTakesRole`) and a session start's client update
  (`decideClientFollow`) all ask it.
  Revoking refuses the credential from its next request, ends the requests it is making and, in the same transaction, a relay's live leases, grants and waiting requests (`store.RevokeDeviceEndingAccess`); the edge registers a request (`track`) before it reads the device's status a last time, so no revocation slips between its lookup and its registration (review I1). Under peer_auth doctor warns for each key device a code alone paired (`peer_auth devices`, review I2). A merge carries no device, a fresh import revokes the snapshot's,
  and a backup restore keeps today's (`keptTables`). A relay's report of its
  own build (`update.RelayBuildHeader`) reaches a route only on a request an
  active relay's certificate authenticated: the edge keeps it there alone and
  only once (`relayBuildOf`), and `devices.RelayBuildGuard`, around the routes
  of every listener (the peer_auth socket and TCP without pairing too), removes
  it from every request whose context carries no relay `Credential`. The edge
  records each device's relay and seam builds (migration 059,
  `store.RecordDeviceBuilds`, at most once a minute each, on stamps of their
  own) as a release's version, `source` or none, never the header's text; a
  relay's request that forwards no caller and names no build records no relay
  build, so its own probes never read as an earlier release's.
- **A paired phone is no device key** (plan:phone-app; `internal/devices`
  phone.go and phone_handler.go, `store/devices_phone.go`,
  `store/approvers_phone.go`, migration 082, `config/phones.go`,
  `cmd/seamlessd/devices_phone.go`, `console/devices_phone.go`). The phones
  feature (`features.phones`: file and env only, outside the features
  registry, so no console switch and no stored override) starts only on a
  daemon that serves TLS itself (`phonesOn`, `phonesWhyOff`); off, nothing
  under `devices.OwnerAPIPrefix` exists. Anyone who reaches the listener may
  ask to pair, so a waiting phone is nothing: it holds no name, counts in no
  queue (`ownerneeds.DeviceAwaits`), and only `seamlessd devices phone`, at a
  terminal on the server, pairs it (`devices.ApprovePhone`,
  `store.ActivatePhone`: one compare-and-set over the phone the owner was
  shown, which enrolls its approver key, a `phone` row in
  `approver_credentials`, in the same transaction). No passkey, console route
  or MCP tool does (`devices.ErrPhoneApproval`). The edge reads a session
  token (`seamless_ps_`, its hash in memory, 15 minutes, gone at a restart)
  only under the owner API and never over plain http, loopback included; a
  route there asks `devices.PhoneOf`, never `Bearer`. `Bearer` refuses a
  request marked as a phone's, a `Credential` of kind phone and a bearer of a
  session token's shape, and `CredentialOf` answers for neither of the first
  two, so MCP, the hooks, A2A and the console stay closed to one.
  `ListDevices`, `ApproverCredentials` and
  `CountApprovers` leave phones and their keys out (`ListPhones`,
  `PhoneApprovers` have them): a reader that should see them asks by name. A
  phone's key is never enrolled as a passkey or a Touch ID key, nor an
  enrolled key paired as a phone's (`store.ErrKeyOfAPhone`,
  `enrolledPointTx`, inside the enrolling transactions). Revoking a phone
  ends its sessions and, in one transaction, its approver credential and the
  leases and read grants that credential approved (`endPhoneAccessTx`:
  whatever else hangs on a phone ends there); `approvers reset` and a fresh
  import revoke every phone. A computer it approved stays paired and keeps its
  id (`devices.approved_by_phone`, migration 084, written with the approval,
  which the same statement refuses once the phone's key is gone): the Devices
  page and `devices revoke` offer to revoke those too (`Service.RevokeWith`),
  also after the phone has ended, since it can unpair itself. Requests without a credential are limited per
  source address, never per phone, and refusals record `access.phone_refused`
  coalesced (`Service.NotePhoneRefusal`), with ids and fixed words only.
- **The relay forwards and judges nothing** (plan networked-relay;
  `internal/relay`, `cmd/seamlessd/relay.go`, `doctor_relay.go`). `seamlessd
  relay serve` serves the socket agents dial beside a peer_auth daemon on a
  macOS or Linux client, as the account root pinned (else a system account,
  never root); `relay.Env.Problems` holds its binary, the socket's directory,
  its 0700 data dir (`/opt/seamless/relay`: `relay.json` 0600, the pairing and
  key) and every directory above them to serve's preflight rules, and makes no
  data dir for an account that fails them. Per connection it reads the caller's
  uid and process from its own kernel (`relay.ConnContext`; the chain walked per
  request), removes every `X-Seamless-Relay-*`, `X-Seamless-Build-Relay` and
  `Authorization` header a local client sent, sets the wire contract's four
  (version 2) and its own build (`Forwarder.ReportingBuild`), and forwards over
  its client certificate (`devices.RelayTransport`: `config.HTTPClient`'s trust, the
  server's certificate pinned on top). It interprets and caches nothing: an
  unnamed caller is 403, a protocol switch is refused (400) and a server's 101
  is a 502 (review L2), and with `RefusingAccount` its own account is no caller,
  an unreachable or re-certified server 502 with the
  reason, and the server's answer goes back as it came. Without peer_auth on the
  server a relayed request is the owner's whatever uid it names, so the socket's
  mode and group (`--socket-mode`, `--socket-group`) keep other accounts out;
  doctor says who may connect (`relay.access`).
- **Events reach the console through the filtered handle.** The console's live
  feed re-reads each event through it (`liveEventVisible`) and the event log's
  reads go through `events.ReadingFrom`, so an event about a locked project
  reaches no page without a lease. The one exception is `access.requested`:
  it reaches the page as its kind, id and time alone
  (`reducedAccessRequestRow`), so an open page refreshes the owner's Access
  requests queue, which reads unfiltered. Never insert into `events` anywhere
  but the recorder.
- **A family-shaped restricted account's reads are marked before they are
  answered, on the daemon's word alone** (`approval.Marks`, `store.MarkTree`,
  migration 080; `internal/hooks/tree.go`, `internal/mcp/restricted_family.go`).
  Its label is what its process tree read, so whatever answers a fenced
  project's text to it calls `Marks.Read` first (`ReadAll` with every project an
  answer was drawn from: a grant's target read beside the home is in the label
  only while the tab that holds the grant is there) and answers nothing on an
  error. The one exception is a tool-time rule that refuses
  (`Handler.treeAnswer`): the refusal stands, and an agent that holds the
  rules' projects already, with every process above it (`Marks.AgentHolds`), is shown
  the rule while the mark is written behind the answer; any other tree gets the
  rule's id alone. A new hook that injects text goes through `Handler.mayRead`, a new
  MCP path that places a session through `familyClearance`, where every tool
  call marks its whole tree with what its clearance holds (`holdForCall`)
  before it runs, so a tool needs nothing of its own. The processes come
  from the kernel's chain and program names (`approval.TreeFor`); the agent
  process a client names chooses among them only where no program name does,
  and at the MCP edge `callerAgentProcess` is already the daemon's pick
  (`withAgentProcess`): a claim that differs (`claimedProcess`) binds a call
  only to be judged, never to be handed what is a session's own.
  A request the kernel gives no chain for reaches nothing
  (`access.View.WithReachStates`).
  A mark is only ever added: never delete one, never read a label from a
  session row alone, and never clear or replace a stamp but through
  `Marks.Stamp`, which marks the process the row named first. A SessionStart is
  recorded (`Marks.Start`) before anything else it does, also when it gets no
  session. Its sessions are its trees': `familyReach` judges every hook by the
  stamped process, by whether that process has ended and never by the row's
  status, and only `useSend` -- a detached sender's write-only route, and the
  asks for it -- skips the tree. The owner's side, bare restricted accounts and
  installs without peer_auth read and write nothing of this.
- **No agent-disk reads under peer_auth; the client pushes the captures.**
  `localDiskOK` answers no for every hook: the daemon runs as its own account,
  so every path a hook names was chosen by another account, and the daemon
  could be made to read its own data directory on a caller's behalf. Do not
  "restore" transcript harvest by opening caller-supplied paths. The five disk
  captures (session-end findings and token totals, the model sniff, plan and
  subagent capture, the git stamp) are made by `seam hook` with the daemon's
  own parsers (`internal/harvest`, a leaf both sides import) and pushed under
  `harvest.Field`: only when server_url names the peer_auth socket
  (`cmd/seam/hook_capture.go`), and read only on a request carrying a View
  (`internal/hooks/pushed.go`). A push is the caller's claim and lands through
  `sessionReachOf` and `fenceNotePush`: a locked session takes the model only;
  a session in a project locked to the caller is the caller's own only when
  its stamped agent process is in the caller's kernel chain
  (`sessionInChain`), so another tree's hook -- or a TCP hook, which has no
  chain -- that names it is foreign, and can neither end it nor revoke its
  lease;
  a family-shaped restricted account's sessions are its process trees'
  (`familyReach`, below);
  a refused capture gets the one-line `harvest.RefusedHeader` notice and is
  never retried; a note lands where `View.SessionScope` places it; a leased
  locked project takes a note only from a session recorded in it. A field that
  does not validate refuses the whole push, and the format is additive.
  A flagged session's transcript is the one capture that rides a request of
  its own (`internal/hooks/transcript.go`): only a flagged session's
  SessionEnd or Stop answer carries `harvest.TranscriptWantedHeader`, and
  only an answer to a caller with a pending flagged session (its end signal
  never sent it) carries `harvest.TranscriptPendingHeader`; `seam hook` hands
  the upload to a detached `seam hook-transcript` (`transcriptJobs`), which
  sends only to the socket, and the upload route takes it only from
  `access.PeerAuthenticated`, for a `reachOK` session that is flagged. A path
  the daemon named is read only inside the agent client's own transcript
  folder (`openNamedTranscript`). Never put a wanted or pending marker in a
  default answer.
  The usage backfill (`seam usage backfill`, `internal/hooks/usage_backfill.go`)
  is the owner's one command that reads agent files on the client on every
  transport: its listing (`GET /api/hooks/usage-backfill`: the caller's own
  conversations recorded on the host the request speaks for, in projects it
  reads, locked ones named) is the probe, so it needs no hook-time guess, and
  each fill (`POST`) lands only where a SessionEnd push would
  (`sessionReachOf`), never in a live session, a Codex one or another
  computer's. A restricted account is refused at both halves, before anything
  is read. The daemon opens no file for it.
  The Diary's mid-session usage harvest (`internal/hooks/usage_live.go`) is
  the one hook cost an optional feature adds, and it runs only while
  `features.Diary` is on, read live (`Handler.featureOn`): at most once per
  `usageLiveInterval` for a conversation (the daemon's throttle), a Claude
  Code prompt, a turn's end (Stop), a subagent's start or stop, or an edit's
  usage nudge (`askLiveUsageDuring`) has its conversation's ledger and run time
  refreshed after the answer -- by the daemon's own read where
  `localDiskOK`'s rule holds, never recording a skip once a hook; on the
  socket by an answer carrying `harvest.UsageWantedHeader` and a detached
  `seam hook-usage` push to `POST harvest.UsageEndpoint`, taken only for an
  open ask, once, from a `reachOK` session. Every write is
  `store.RefreshConversationRead`, which never moves a ledger back (rows
  counting fewer messages than it holds write nothing). The nudge is the one
  piece of client state (`cmd/seam/hook_nudge.go`): PostToolUse drops every
  non-plan edit before the network but, at most once per
  `harvest.UsageNudgeInterval` a session (a marker file under the user cache
  dir, mtime = next allowed), sends a body of session_id, transcript_path and
  hook_event_name alone -- never the tool, the file or its content -- dialed
  once with `hookNudgeDeadline`. A marker the hook cannot keep sends nothing.
  The daemon's `usageNudge` heartbeats nothing and captures nothing; an answer
  for a conversation it keeps no usage of carries `harvest.UsageLiveHeader`
  off, holding that session's next nudge back for
  `harvest.UsageNudgeOffInterval`. Off, there is no ask, read, write or
  throttle state, every hook that existed before answers and writes
  byte-identically, and a session's edits nudge at most once an hour.
- **Prove it in the matrix.** The `TestPeerAuthMatrix_*` tests above drive
  every tool in `mcp.Catalog()` (a tool without a probe row fails the coverage
  check), every console route (read from console.go), the hooks, A2A and the
  live feed, and check state after every write. A new surface gets a row
  there.

### Family fences (`internal/store/fences.go`, `family_change.go`, `internal/access/fences.go`)

A fenced family (migration 064) isolates several projects as one unit; open
families stay in the `project_families` setting and only add sibling
briefings. Plan family-fences-board-warrants; design note FF1.

- **A member's role is its own isolation column**: open is a plain member,
  confidential or sealed a compartment at that level. `store.FenceOf` derives
  Inner and Outer, and `IsolationOf` (with `IsolatedSlugs`) returns Outer, the
  level a project presents to the outside. So `SetProjectIsolation`,
  `TightenProjectIsolation` and `LoosenProjectIsolation` refuse a member
  (`ErrFamilyMember`), and the open-family writers refuse a fenced name or
  member: membership, roles, levels and standing flows change only through
  `PreviewFamilyChange`/`ApplyFamilyChange`.
- **The matrix judges each side by `Fence.Facing`** (Inner inside one
  family, Outer otherwise), in `readsFence`/`writesFence`, which the
  family-change preview shares. With no fenced family every fence is the
  project's own state and the matrix is the old one; enforcement never reads
  the `family_fences` switch.
- **A write names its item kind where a standing flow could carry it**
  (`CanWriteKind`, `access.WriteClearedKind`; `resolveWriteScope` passes its
  tool's kind). `CanWrite` is kind "", which no flow carries.
- **Labels are normalized at the request** (`access.Topology`): a plain
  member's slug becomes `family:<name>`, a compartment adds its family's
  label. History rows (sessions, grants, moves) keep naming projects; only a
  recorded flow's `from_project` may hold a family label.
- **A family change is applied with a decision bound to its preview hash**
  (SHA-256 over the effects' RFC 8785 form, built as an explicit tree for
  `jcs.Encode`, never from `encoding/json` output). A release is the owner's,
  with the passkey under peer_auth; a pure tightening takes a confirm from
  whoever the surface allows. The store verifies no assertion and records no
  event: the surface does both.
- **The surfaces judge each side by `Fence.Facing` too** (FF4; FF1's leak
  inventory, one `TestFamilyFence_*` test per channel). The approval kind
  (`approval.KindFor`), `session_start`'s reach and every refusal's copy
  (mcp `fenceSubject`/`fenceBound`) read it, so a plain sibling is no request
  and no refusal; `IsolationOf` (Outer) stays the word for what a project
  presents outside its family. Sibling briefings are pull-only inside a
  fenced family (`familyPeers`), and `RecordDestinationOf` counts isolated
  projects by unit.
- **Metadata crosses only inside a family** (`CanReadMeta`): a dependency
  edge into a compartment shows its id and status (`taskMetaReader`), and a
  family member reads a compartment's plan steps as `{id, status}`
  (`familyPlanSteps`), with fixed fields whatever a step sets.
- **A relocation out of a compartment or out of a family is a release**
  (`store.RelocationReleases`, `gardener.ReleasesFromFence`): the owner's
  alone, refused to an agent's `gardener_apply`. A write a standing flow
  carries out of the family is stamped with the family's label and the flow
  (`core.StampViaFlow`); a write inside one family carries no stamp.
- **The message board's edge is `store.BoardEdge`** (`board_edge.go`): the
  two homes' relation (`FenceRelation`'s fences) plus the sender's clearance
  (`SessionClearance`), nothing else, and no owner edge. Every board surface
  asks it through `internal/mcp/tools_board_edge.go`; none writes `if
  relation == ...`. Typed messages (`internal/board`, control in and status
  out) are the metadata class, which the clearance never narrows; a channel
  post is the meet of the sender's edges to its home and every live member,
  refused whole, never delivered in part.
- **The control view answers the existing task tools in one fixed row**
  (FF5, `internal/mcp/tools_tasks_control.go`; no new tool, `ToolCount`
  unchanged). For a project `access.Controls` holds, `tasks_list project=`
  and `id=` and `tasks_ready project= [plan=]` answer `controlRows`
  whatever a task sets: the gate's words, dependency ids, `updated_at`,
  `approval {state, hash}`, an HMAC `plan_ref` (`store.OpaquePlanRef` under
  the `plan_ref_secret` setting) and a fixed `withheld` list. `plan=` takes a
  `plan_ref`, or only a slug the caller's account filed under
  (`controlPlan`), so the view is no oracle for slugs. Every other call into
  the project is refused as outside the reach. `Server.controlView` is the
  one place the tools ask; an executor's principal joins there. A gate set in
  a project a control list names answers with `gate_notice`.
- **A warrant executor's `control` list reads its own fixed row** (FF5b,
  `executorRows`): id, project and plan slugs, status, kind, `gate {open}`
  (never the gate's words), `depends_on [{id, status}]` for dependencies it
  may read (others drop out), `approval {state, hash}`, `updated_at` and a
  fixed `withheld`. `access.Controls` holds the list's projects that are not
  locked, and `store.CanReadMeta` admits an executor without a caller scope.
  Every task read the list does not answer -- an unlisted, missing, global or
  implicit project, a task in one (`taskByIDFor` answers not found) -- is
  refused in the View's one text that names no project
  (`executorReadRefusal`), so an unlisted project reads as one that does not
  exist; never let an executor fall through to `resolveReadScope`, whose
  implicit scope is the global one.
- **A filing executor's one write is `tasks_file warrant=<id>`** (plan
  dispatcher-hub S2, migration 074, `warrants/filing.go` over
  `store/task_filing.go`): the task comes from the claimed warrant's params,
  never from an argument. `store.FileTask` judges, in the insert's
  transaction, the claim (this executor, no receipt), once per warrant (the
  unique index on `tasks.filed_warrant`), the destination through
  `fenceOfTx` (registered, open, in no fenced family) and the `under` chain's
  validity; the service judges `file_tasks` and the lock
  (`access.ExecutorFilesInto`). Every refusal carries a code from
  `store.FilingRefusalCodes`, a closed set the feed and the guides list: add
  one in all three. `CreateTask` refuses a `Filed` task. The stamp comes from
  the conversation label recorded on the warrant at its request
  (`warrants.held`), via `warrant`.
- **A sign page's re-check is a hint, never a gate** (`warrants/recheck.go`,
  `console/warrants_recheck.go`): the page's script holds its own buttons for
  `RecheckWait`, and no route refuses a signature for want of an answer. The
  mark lives in the service's memory, shows as `recheck_asked_at` in its
  executor's list alone, and is answered only by prechecks posted after a list
  handed it over (`handed`), so an older look never counts. A page asks by
  POST, never by being drawn, and only where the executor has posted prechecks
  before (`Recheckable`), so nobody waits for one that posts none. Which checks
  outlast the hold is the owner's to say (`warrants.slow_prechecks`), never an
  action's name in the code: such a page keeps the same hold, listens for
  `RecheckPace`'s longer lapse, and never words a missing answer as a fault.
- **R5: whether a requested warrant reaches its executor unsigned is the
  clearance rule** (`warrants.DefaultCleared` over
  `access.Grants.ClearsExecutor`): the conversation's label cleared into
  `executor:<name>` for kind warrant, the executor's `cleared_for` read as
  standing flows into it (a family label as its family's, a slug as a flow
  out of that project). A plain member clears only through `family:<name>`.
- **A proposal is a real task held for the owner's approval** (migration
  067: `tasks.approval_state` '' native, `proposed`, `approved`, with
  `approved_hash/at/by`; `store/task_approval.go`). The four queue predicates
  exclude a proposed task and `sqlProposed` is its own group; `ClaimTask`'s
  compare-and-set refuses it (`ErrTaskProposed`, "waiting for the owner's
  approval"), and so does a move to in progress. `store.CanPropose` admits a
  proposal into the caller's family's compartments under its clearance, and
  into a standalone fenced project only through an open standing flow of
  kind task. The control view adjusts or drops only its own proposals before
  any approval. `store.ApproveTasks` binds each task to `TaskContentHash`
  (RFC 8785 of `{"v":1,"project","title","body","depends_on"}`, an explicit
  tree for `jcs.Encode`) and accepts only the console's owner write path
  (`store.AsOwnerConsole`): the owner's account runs ordinary agents (M2), so
  "no session" or "no restricted account" is never the owner, and
  `TestApproveTasks_OnlyTheConsoleReachesIt` keeps every package but the store
  and the console from calling either. A later title, body, dependency or
  project change, or a line appended by anyone but that console path or a
  session homed in the project (an unnamed MCP caller, a seam command with
  no session and the gardener all demote), returns it to proposed (F4).
  Status, gate, claim and commit changes never do. An archive merge returns
  a merged approval to proposed.
- **The console is the owner's surface for both** (FF6: `console/families.go`,
  `console/proposals.go`, `approval/hash_approval.go`). A family change
  previews first and applies with the preview's hash; a hash that moved
  answers a fresh preview (409). The topology and the hash are read on the
  main handle, but the preview's info (live conversations, a detach's
  copies, ended grants) is shown through `shownFamilyInfo`, which leaves out
  a locked project the request does not read (`lockedHere`) and says so with
  no number. A release takes, under peer_auth, a passkey
  whose challenge is the change's canonical hash
  (`approval.BeginHashApproval`/`FinishHashApproval`: single-use, bound to a
  purpose and a hash, a cookie browser only, `ownerHands` on both routes),
  and without it `refusedFromAgent` plus the confirm; a pure tightening takes
  a confirm, an agent's process included (`decided_by: agent`). A batch of
  proposed tasks is approved with one passkey over `TaskApprovalBatchHash`,
  or a confirm. Each records `family.changed` or `task.approved`, ids and
  hashes only, allowlisted in the feed. The family routes take no
  `RoutePrefixes`: switched off, a fence that exists still shows read-only
  (`familiesShown`), and every change answers the switched-off page
  (`familiesWritable`). The Tasks list's Waiting for your approval is
  `store.FilteredProposedTasks` (`sqlProposedHeld`, TaskCounts.Proposed's
  rule: a proposed step in progress stays in progress), ranked
  `taskRankProposed` in `TaskPlace`; Home's `step-approval` items and
  the Tasks badge count every proposed task while the switch is on.
- **A family-shaped restricted account's record is placed under its
  clearance at the hooks** (`Handler.judgesClearance`), whatever
  `isolation.requests` says: a conversation homed in a plain member that also
  held a compartment session never harvests or captures into its home.
- **Doctor's `families` rows** (`cmd/seamlessd/doctor_families.go`, FF7): one
  per fenced family (level, plain members, compartments, open flows), then the
  switch, `isolation.requests` and the release proof. No row while the switch
  is off and nothing is fenced; a fence with the switch off WARNs, never FAILs,
  since it holds either way. A family-shaped entry's row stays in the
  peer_auth section (`familyReachRow`). Guide: docs-src/guides/family-fences.md.

### The session flag (`internal/transcripts`)

`session_update`/`session_end`'s `verdict` and `reason` (fields, not a tool:
`ToolCount` does not move). Guide: docs-src/guides/data.md#flagged-transcripts.

- **A flag is metadata.** `store.SetSessionFlag`/`ClearSessionFlag` never bump
  `updated_at` (a star's rule), and a flag alone stamps nothing. One flag per
  session, last write wins; `none` clears it and is never stored.
- **Only a flagged session is copied, and the flag owns the copy.** Every copy
  is recorded (`store.SetTranscriptCopy`) only while the session is still
  flagged, under the service's per-session lock; clearing is the database
  first, then the file. Readers judge a copy by the file (`Service.Kept`),
  never the record alone: a restored or merged database names copies this
  disk may not hold.
- **The daemon reads an agent's transcript only where `Service.Readable` (or
  the hooks' `localDiskOK`) says so**: no peer_auth View and no peer_auth on
  the daemon (`Config.PeerAuth`, which background work such as the reaper has
  no View to say), the agent's own computer. Everywhere else the copy is the
  client's push or is recorded as not made, with the word for why.
- **A flagged session whose end signal never came stays pending**
  (`transcripts/pending.go`): the reaper's pass (`KeepEnded`) and the same
  caller's next SessionStart, SessionEnd or Codex Stop (`keepPending`) make up
  for it. Under peer_auth a pending session is asked of the same agent
  client, account and computer only, a few an answer, each ask waiting out a
  doubling wait, until a copy, a reported path, or `core.TranscriptAskLimit`
  unanswered asks (`not_sent`). The asks live in migration 052's table
  (`session_transcript_asks`, not columns every session read scans; only
  `store.PendingTranscriptSessions` fills `Session.TranscriptAsks`); a new
  flag starts them over. One upload of a session at a time
  (`Service.BeginUpload`).
- **Keeping one by hand is the owner's route** (`transcriptKeep`, `POST
  /api/hooks/transcript/{id}`, `seam sessions <id> --keep-transcript`): it
  refuses the callers `refusedTranscriptReader` refuses, and under peer_auth
  it names the path for the owner's own account to read and send, never
  reading it itself.
- **Reading a copy is the owner's alone** (`refusedTranscriptReader`): never a
  restricted account, a relay's caller or a paired device. It is not fenced
  per project; a locked project's session answers as locked because the
  session is read through `s.db(ctx)`.
- **Copies ride with the database in archives** (`internal/archive`,
  `transcripts/<session ULID>.jsonl.gz` after the markdown). Export takes only
  the copies its snapshot records as kept, opened before the manifest is
  written and streamed (never read whole: `TestTranscripts_AreStreamedNotBuffered`);
  a NoDB export carries none, and the extractor refuses a copy beside no
  database, any other name under `transcripts/`, and one over
  `maxTranscriptEntryBytes`, on its header. An older release refuses such an
  archive before its first entry because the copy record arrives with
  migration 051 (schema too new), so `FormatVersion` stays 1. A replace restore
  swaps `transcripts/` with the database (`swapEntries`); a merge writes a copy
  only for a session whose row afterwards holds the archive's own copy record
  (`mergeableCopies`), never replacing a file. The flagged rows are in
  `store.ContentFingerprint`, so a new copy is never skipped as unchanged.

### Write screening (`internal/screening`)

The `screening` optional feature (off by default; off is exactly the previous
behavior). Guide: docs-src/guides/write-screening.md.

- **A held write never touches the corpus.** It lives in the `held_writes`
  queue, not under `memory/` or `notes/`, and that is the whole exclusion:
  briefings, recall, prompt injection and the gardener read only those trees,
  so no reconcile or rebuild can un-hold it. Never "hold" by writing the file
  and filtering it out of readers.
- **Judge right before the files layer.** Every MCP tool that lands content
  asks `screeningOn` and, inside the same lock as its read, calls
  `judgeMemoryWrite`/`judgeNoteWrite` just before `WriteMemory`/`WriteNote`; a
  `heldError` aborts the mutation. A new content-writing tool joins them.
  Deletes and gardener applies of a constraint are held by reason, not screen.
- **A held call is held whole.** A `memory_write` that supersedes a constraint
  writes neither half; the release applies both. A release refuses a stale
  target (`ErrStale`) rather than undo a later write.
- **Events carry codes, never text.** `memory.screened`, `memory.held`,
  `memory.released` and `memory.discarded` hold verdict and reason codes, ids,
  kinds and sizes; never a body, a description, or the matched substring.
- **Clearing a taint mark is the owner's.** The session-taint hook only sets
  it; only the console's Held writes screen clears it. Do not add an MCP or hook path
  that clears one.
- **Provenance names a session only inside the memory's own scope**
  (`retrieve.MemoryProvenance`): a global memory written from a project must
  not carry that project's session name into other briefings.

Part 2 of the same feature (migration 029, `internal/screening/corpus.go`,
`refused.go`, `internal/feed`):

- **One corpus record.** `corpus_records` (keyed by file path) holds the hash
  Seamless last wrote, the review's verdict and the digest it judged, and the
  drift quarantine. `files.Manager.WriteMemory`/`WriteNote`/`Remove` record
  every write, but only while the watch is ARMED (the `screening_corpus_armed`
  setting, checked in the same statement): the record never claims a write
  nobody recorded. A new corpus writer goes through the Manager, or its writes
  read as drift.
- **The review runs at the first turn-on, never in a migration.** Migrations
  are SQL; the review reads files and runs the screens. Arming the first time
  runs it (`Service.Sync`); re-arming after the feature was off resyncs hashes
  and leaves trust marks alone. Only the owner re-runs it.
- **Trust is a digest, never a flag.** A memory is trusted while
  `core.MemoryDigest` of its current content equals the review's digest
  (status safe) or its owner confirmation. Never mark an item trusted without
  stamping the digest it was judged at.
- **Drift is quarantine in place.** Never move, rewrite or delete a drifted
  file: the owner may have edited it in an editor, and its only copy is on
  disk. Only the owner's Accept (or the bytes returning to `drift_base`) lifts
  a quarantine; a Seamless write over it does not, and an edit of it is
  screened against no baseline (`Server.drifted`).
- **Withholding is at injection only.** `retrieve` drops drifted memories
  (feature on) and untrusted ones (lockdown) from briefings and prompt recall
  (`withholding`). Recall and memory_read are not narrowed.
- **Lockdown only reduces.** It holds writes of briefing-injected kinds
  (`ReasonLockdown`) and narrows injection; the flag file
  (`screening.lockdown_file`) cannot be lifted from the console, and a file
  that cannot be checked counts as present.
- **access.refused carries codes.** Fence refusals are recorded in
  `fenceRead`/`fenceWrite` (a caller using the fence as a filter calls the
  `...Quiet` variant); a 401 anywhere and a reason noted with
  `access.NoteRefusal` are recorded by `refusalWatch` (cmd/seamlessd).
  Rate-limited; never arguments.
- **The feed is an allowlist.** `feed.frameFields` lists every payload key a
  frame may carry, each checked against its type's pattern; nothing else in an
  event reaches a frame, and `TestFrames_CarryNoContent` scans for content. A
  new event payload key reaches the feed only by being listed there. The feed
  tails the event log by rowid (not by time, not through the lossy live
  fan-out) from a cursor in its spool.
- **A restricted account is the actor's, never a field.** `events.Recorder.Record`
  and `RecordOnce` stamp `events.PayloadAccount` from `access.AccountOf(ctx)` on
  every event a restricted account's request records, on every surface, unless
  the payload already names one (a copy; the caller's map is never written); the
  feed reads it, or the event's session account, into `actor.account`. Record
  with the request's ctx (`context.WithoutCancel` keeps it), never a fresh
  `context.Background()`, or the account is lost. A refusal recorded outside the
  handler that made it (`refusalWatch`) takes the account from the
  `access.RefusalNote` (`Refusal.Account`). The owner's events and frames never
  carry it (`TestFrames_OwnerGolden`).

### Commit records (`internal/commitfeed`)

The `commits:` option (off by default; off is exactly the previous behavior).
Guide: docs-src/guides/security-monitor.md.

- **Off, the argument does not exist.** While `commits.record` is off,
  `registerTools` registers session_end and tasks_update without `commits`
  (`offerCommits`), so tools/list and the unknown-parameter refusal are the old
  ones word for word; `Catalog` keeps it for the docs. An argument behind an
  option follows this pattern, never a handler that accepts and drops it.
- **Recording is an update.** A session's commits are recorded after
  session_end's fence and before the session completes; a task's ride in
  `TaskPatch.AddCommits`, inside UpdateTask's transaction and holder lock. A bad
  id refuses the whole call (`validate.CommitIDs`: full 40- or 64-digit hex,
  lowercased, deduped, at most `store.MaxCommitsPerCall`), and no owner holds
  more than `store.MaxRecordedCommits`, the snapshot contract's per-entry bound.
- **The snapshot is identifiers and times.** Never a finding, title, body,
  path or project slug; a fenced project's repository is null. `CheckJSON`
  mirrors the consumer's contract, and the writer never replaces the file with
  a snapshot that fails it.
- **A session ended at its row's updated_at.** The reaper stamps its
  session.ended at reap time, up to the idle threshold after the last sign of
  life it leaves in updated_at; a time window must not stretch to the reap. A
  row still active but idle past `gardener.session_idle_minutes` has ended
  there too (`settleIdle`), so a dead agent's session never reads as open
  while the reaper is off.
- **The owner's entries are byte-identical.** `account` (a session's starter; a
  task's `taskAccount`: recorder, then creator, then text author) and the
  qualified `<account>:<name>` id appear only for a restricted account; an
  owner's session is held to the bare pattern (`sessionNamed`).
  `TestBuild_OwnerGolden` pins the shape.

### The day model (`internal/diary`)

The Diary's facts (plan:diary). The console renders them; the package knows no
URLs and no feature state.

- **The usage ledger is the token record, and it is not the Diary's.**
  `session_usage` (migration 053) is the single source of a session's token
  totals: `store.setUsageTotalsTx` is the one writer of the sessions token
  columns, and it sets them to the sum of the session's rows inside the
  ledger write's own transaction (`ReplaceConversationUsage`,
  `RefreshConversationUsage`, `CreditConversationUsage`, and the Claude Code
  reads' `ReplaceConversationRead`/`RefreshConversationRead`, which write the
  session's run time, `session_run` (migration 060, `core.RunBucket`), in the
  same transaction, split among a moved conversation's sessions by the
  ledger's own `usageOwner`; a read with `Run` nil, from a client before run
  time, leaves it as it is). The harvests that
  write it (Claude Code's SessionEnd and each Codex Stop,
  `internal/hooks/usage.go`; `seam usage backfill`'s fill,
  `usage_backfill.go`; the owed-usage reads of a Claude Code conversation
  ended without its SessionEnd -- the upkeep's,
  `internal/gardener/owed_usage.go`, which reads only where the daemon may
  read an agent's files and so takes `Config.PeerAuth` as the transcripts
  service does, and under peer_auth the answer to an ask,
  `internal/hooks/usage_owed.go`) check no feature: never put a ledger write,
  or a totals write beside it, behind `features.Diary`, or turning the Diary
  on would show a history that was never kept. The feature gates what the owner
  sees and the one hook cost it adds, the mid-session harvest
  (`usage_live.go`, above). A row holds no text; a merge carries rows only
  with the sessions it inserts (`archive/merge.go`'s riders), so totals stay
  the sum.
- **Read through the handle you are given.** Day, Month and Usual take the
  console's filtered handle (`store.OpenView`), so a locked project's work is
  simply absent. A new read goes in `internal/store/diary.go` with a test
  through the view.
- **One tally.** Every number comes from the per-day tally in `facts.go`, which
  Day, Month and Usual share (`TestMonth_AgreesWithEveryDay`). Month reads a
  bounded number of queries for the whole month, never one per day.
- **Tokens follow `plan-token-attribution-contract`.** A day's totals are the
  sum of its ledger rows, so each session counts once (the tally in
  `facts.go` adds each session-day's usage once). A session in two threads
  counts in full in each, so never compute a day's figure, or the month's, by
  summing threads or cards. A session with totals and no rows predates the
  ledger: it counts only on the day it ended, marked approximate.
- **Busy time leads the time figures; agent time classifies.** A
  session-day's busy time (`busyOf` in `facts.go`) is its run time in turns
  (`core.RunTotal.Turns`: seconds less background), or where it recorded none
  (Codex, a harvest from before run time), its agent time, marked
  `BusyFromAgent` -- never a zero for a missing record. The background-only
  part never counts (owner, 2026-12-08): a background command that ends on its
  own is as often a wait (a deploy poll, `seam task wait`) as work, and three
  such waits once drew a flat 3h in every hour of a night. Never add it back
  into a busy figure, the rhythm or `busyHours`; it stays in the ledger and in
  the tooltips, named as not counted. The tiles, the rhythm, the session
  and thread figures, the projects' order, the headline and the rail read
  busy time; the character, `TopShare`, the spotlight's score and the agent
  colors (`agentWeight`) stay on agent time, which their thresholds were
  calibrated against. The minor test reads both: a long run of commands is
  never a short session.
- **Evidence is the agent's own work:** ledger rows, credited events, or a
  start or end on the day. A flag is not evidence (the owner may flag long
  after), and the transport events (tool.call, tool.repeated, hook.prompt,
  retrieval.injected) are left out on purpose.
- **Shipping is derived** from the tasks per (project, slug), never from the
  momentum `plan.shipped` event, which exists only for plans whose last step
  closed while the milestone layer recorded: an install that upgraded from
  momentum switched off has none for the plans it shipped before.
- **The significance consts are calibrated.** Change a weight, the floor, the
  cap or the minor test only together with the `TestCalibration_*` tests.
- **The span since a moment is the task and plan half alone.** `diary.Since`
  (`since.go`) tells what moved between the owner's last-seen stamp and now:
  each moved task (`TaskChange`: its status at the stamp, replayed as a day
  replays it, against its row now, and its last gate change) and each moved
  plan with its line (`SinceLine`). It starts from the tasks that moved
  (`store.MovedTasksBetween`), takes each task's status at the stamp from the
  one transition that decides it (`store.TransitionsDeciding`), and replays a
  whole history only for a moved plan that is complete, to tell whether it
  shipped; `TestSinceIn_SaysWhatTheWholeReplaySays` holds it to the full
  replay. A page asks `SinceIn` for what it shows (`store.SinceScope`: plans,
  projects or tasks), never for everything. It never reads the usage
  ledger, the sessions or what was kept (`TestSince_ReadsNoUsage` drops the
  ledger's tables first), so the console asks with the Diary off. A claim
  that was only renewed, a task claimed and released again, and an edit are
  not moves. The line's wording changes only with `TestSinceLine_Composition`
  and the docs' examples. `Briefing` (`briefing.go`) tells such a span as at
  most `BriefingMax` sentences for Home: it reads nothing, knows no address and
  no feature state, and ranks what moved with `score`, so a briefing and a day
  lead with the same plan.
- **`Ref.Href` is the console's slot.** The day model leaves it empty; the
  console fills every Ref's href from what the day resolved
  (`internal/console/diary.go`, `linkEntry`): empty for an item that no longer
  resolves or whose feature is off, so the page and `?format=json` carry one
  href per item. `MonthView.Agents` totals the month by agent, held to its
  days by `TestMonth_AgentsAgreeWithEveryDay`; the screen picks each agent's
  color from it, so an agent keeps one color for the month.
- **The Diary screen (the `diary` optional feature).** `diaryPage` reads Day,
  Month and Usual through `s.db(ctx)`, the request's handle, never
  `s.cfg.DB`: a locked project's work is absent from the read, not filtered
  out afterwards (`TestDiary_LockedProjectIsAbsent`, and the peer_auth
  matrix's Diary targets). A link is built only from an id the day resolved
  through that handle (`refHref`: a plan's page only with `HasPage`, else its
  project's Plans & tasks tab when the project resolved; a commit through its
  owner); an item that does not resolve is text titled "No longer exists",
  never a link that answers 404, and never a link built from a title.
  `TestDiary_LinkIntegrity` GETs every href a seeded day renders, page and
  JSON. With research off a trial appears nowhere (`withoutTrials`). The page
  owns its liveness: only today refreshes, throttled, from the one SSE stream
  (`static/diary.js`), and an open peek survives the morph. The day opens
  with the work: what it took is one `<details id="dy-took">` under the
  headline that holds the tiles and the rhythm, a card shows its three
  busiest sessions (`topSessions`), and a list of more than ten rows its
  first eight (`folded`), the rest behind a `<details class="dy-fold">`.
  Never render a fold `open`: the morph keeps a DETAILS open that the answer
  draws closed, and would reopen one drawn open
  (`TestDiary_TheDayOpensWithTheWork`). A list fold's id names its day, so
  it starts closed on the next day; every row a fold moves carries an id
  (`TestDiary_RowIDsAreUnique`). A plan thread ends with `threadNext`: what
  the plan says of itself when the page is read (`planAnswers`, the words of
  `plans.AnswerFor` that its card and its page show), linked through
  `refLinkAs`, the title's own rule, never a second address. Its g-chord is
  `d`; Devices moved to `c` (`TestScreenChords_AreUniqueAcrossEveryScreen`).

### Tool-time rules (`internal/hooks/toolrules.go`, `internal/retrieve/toolrules.go`)

The `tool_rules` feature (off by default; off is exactly the previous
behavior). Docs: docs-src/reference/hooks.md#tool-time-rules and
docs-src/concepts/memory.md#triggers.

- **Off, nothing exists.** `/api/hooks/pre-tool-use` answers the plain ack
  before it reads or writes anything; `memory_write` and `memory_edit` have no
  `triggers`/`triggers_clear` (the switch is live: `offerTriggers` strips them
  from tools/list and `liveToolSchema` from validation, so the
  unknown-parameter refusal is the old one; `Catalog` keeps them for the
  docs); `memory_read` says nothing about triggers.
- **The hook row follows the feature.** `PreToolUse` lives in its own
  `toolRulesHook`, never in `seamlessHooks` or `codexHooks`: a `seam` spawn
  measured above 15 ms median, too much to add to every command of every
  install. `install-hooks` writes it only while the effective feature is on
  (`installFeatures`, the stored override included, read once with the
  skills') and removes it otherwise; uninstall removes it always; doctor's
  `tool rules hook` warns while the two disagree. `seam hook pre-tool-use`
  dials once (`hookNoDialRetry`) within 1s, and the daemon's work is bounded by
  `hooks.ToolRulesHookTimeout`, half that (pinned by cmd/seam's hook test).
- **A shell line is judged alike whichever tool carries it.** The matcher goes
  by name (`Bash|Monitor`), the daemon by the call's input
  (`preToolPayload.shellLine`: `tool_input.command`, an MCP tool's left out),
  so a trigger's `tool: Bash` stands for every line and another tool that runs
  one needs only the matcher. `rule.matched` names the tool that carried it.
- **A refuse takes effect only on owner-confirmed content.** Each refusing
  hit asks `retrieve.MemoryProvenance(...).OwnerConfirmed`, whatever write
  screening's state; `core.MemoryDigest` covers the triggers, so an edit to
  one lapses the confirmation. Anything else warns and says so. An
  agent-written memory never refuses a command.
- **Only write screening records a confirmation, so it holds what would
  lapse one.** With screening and tool rules both on, `judgeMemoryWrite`
  holds a write that leaves a memory carrying a refuse trigger with a
  digest other than the file it replaces (`screening.LeavesRefuseTrigger`,
  reason `trigger.refuse`); the owner's release stamps `ConfirmedViaRelease`.
  A write that removes the refuse, or changes only what the digest leaves
  out (tags, the star), lands. A memory with nothing held for it is
  confirmed on its console page (`screening.ConfirmContent`, via `page`),
  against the digest the page showed, never a re-read. With screening off a
  refuse trigger never gains a confirmation and only warns: say so in any
  text that tells the owner how to make one refuse.
- **A gardener rewrite settles the confirmation.** Every apply or undo that
  rewrites a memory (add_trigger, rekind, reproject, relocate) writes
  through `rewriteMemory` (`internal/gardener/confirmation.go`) inside the
  file's lock: the owner's decision re-stamps a confirmation the memory
  still read as (`store.ConfirmedViaGardener`), any other decider's lets it
  lapse, and none gives one, except the owner's release of an agent's apply
  that `judgeGardenerApply` held for `trigger.refuse` (judged on the file,
  since the index holds no body or triggers). That hold pins the memory's
  digest (`screening.DetailRefuseBase`, unset for a file in drift
  quarantine), and its release confirms what the apply wrote
  (`ConfirmedViaRelease`, through `gardener.WithConfirmation`) only while
  the memory still read that way. A new kind that rewrites a memory goes
  through both.
- **A match is re-checked at match time.** The per-scope rule cache
  (`toolRulesTTL`) only decides what may match; every hit is re-read from the
  index (active, in scope, its trigger still there) and checked against
  `access.Visible`, so the fences hold as recall's do
  (`TestPeerAuthMatrix_ToolRules`).
- **The command is never recorded.** `rule.matched` carries `item_ids`, the
  lowercased tool, the mode and the outcome; the injection record holds the
  text the agent saw, under hook `pre-tool-use`, with no utility weight.
- **A bad hand-edited trigger skips the trigger, never the memory.** The files
  layer parses tolerantly (`triggersField`), the indexer mirrors every entry
  into `memory_triggers` with its problem, only rows with none apply, and
  doctor's `triggers` check names the active ones.
- **Carry-over.** A `memory_write` that does not name `triggers` keeps the
  file's; a supersede copies none to the replacement; a gardener merge keeps
  the survivor's (`lifecycle.UnionStamps` never unions them).
- **The gardener applies a warn trigger, never a refuse, and proposes none**
  (`internal/gardener/add_trigger.go`). The pass that raised add_trigger had a
  chat model draft the pattern and went with it; the kind stays, so a proposal
  filed before still applies, undoes and goes moot from its payload alone.
  Apply runs only while the feature is on (`toolRulesOn`; off, the proposal
  stays pending), writes that one trigger as `warn` whatever the payload says,
  with the payload's `why` as its `message`, and settles as moot when the
  memory's file holds any trigger by then (`hasAnyTrigger`: an invalid entry or
  a raw value counts); the owner's apply or undo re-stamps a confirmation the
  memory still read as (`store.ConfirmedViaGardener`), and an agent's lets it
  lapse.
- **A proposed move is judged by its rows, not by its key**
  (`gardener/propose_standing.go`, `moveLog`): a pending move blocks every
  other move of that memory, a dismissed or hidden one the same destination,
  an applied one nothing. An applied split or consolidation cannot be undone,
  so what it would destroy is refused at filing and again before its first
  write (`checkSplitLinks`, `applyConsolidate`).
- **What that pass computed is a signal, not a proposal**
  (`internal/gardener/mishap_unruled.go`). `UnruledMemories` lists the active
  memories without a trigger that at least 3 mishap reports of the last 30 days
  name, counting only reports whose project may write into the memory's
  (`store.CanWrite`; a project-less report counts for nothing). The Gardener
  shows it as one line while the feature is on, read through the request's
  handle; the rule itself is suggested by the impact review on Mishaps
  (`internal/console/mishaps_impact.go`) and written by whoever knows the
  command.
- **A trigger's message is part of what the owner confirmed.**
  `core.MemoryDigest` digests an entry's `message` after its other fields,
  marked so no text shifts between entries, and only when it has one: a
  trigger without a message digests as it did before messages existed.

### Research labs (`internal/mcp/labs.go`, `internal/store/trials.go`, `internal/retrieve/prior.go`)

- A lab is no row: it is the label its trials carry, and so is its goal
  (`trials.goal`, migration 086), on the first trial recorded after `lab_open`
  named it. The lab's goal is the newest in the reader's reach
  (`store.LabGoals`), so it needs no fence, archive rule or project move of its
  own. Do not add a labs table for one more word about a lab.
- **A trial cannot be corrected, so nothing guesses its lab.** A call that names
  no lab inherits the one opened on its connection only while it is the only one
  (`inheritedLab`): an agent and its subagents share a connection. A new tool
  that takes a lab goes through it.
- **What a connection remembers of its labs stays behind the fence.** It
  outlives the session bound to it, and a lab's name and goal are content of the
  project they were given in. Each entry keeps that scope (`labKey`), and
  `labsTold` judges it against the caller's present one on every call:
  `store.CanRead`, less what only a read grant opens. Read the memory through
  `knownLabs` and change it through `editLab`, never `binding.labs` itself, and
  ask the lock (`trialsLocked`) before either.
- **Every count is of what the caller may read.** `trialReach` judges the
  projects before the query and `TrialFilter.Projects` carries them, so limits,
  totals, outcome tallies, goals and lab names are all inside the fence. nil is
  every project: never hand a caller's empty reach on as nil.
- **An experiment starts with the prior-work check**: `lab_open` for the goal,
  `trial_query about=` for one trial. It is `retrieve.PriorWork`, recall's own
  search and scope asked once per half of the corpus and grouped, so it shows
  nothing recall would not. Its event's source is `lab-prior`, never `recall`:
  it runs unasked, so it is exposure and not demand. A failed check answers
  `unavailable`, never an empty list, and never fails the call it rides on.
- The seam-research skill teaches these answers by field name
  (`similar_labs`, `prior`'s groups, `trial_record`'s note): change both together
  (`TestResearchSkill_TeachesTheCheck`).

### FTS5 and LIKE escaping (`internal/store`)

- User text reaching `MATCH` goes through `ftsQuery` (`fts.go`): it splits on
  non-alphanumerics, drops single-rune tokens, quotes each term and ORs them, so
  `chroma-boot-race` is three literal terms rather than a subtraction. Never
  build a MATCH expression by concatenation.
- `ftsQuery` returning `""` means "no usable token"; callers treat that as no
  results, never as an unfiltered query.
- User text in `LIKE` goes through `escapeLikePrefix` (`\`, `%`, `_`, in that
  order, with `ESCAPE '\'`). Never LIKE-escape a value compared with `=`.
- The console's finder (`store/search.go`) reads a query through `SearchWords`
  and matches the work record per word: each word through `ftsQuery`, or
  through LIKE over the row's own columns, so a row the FTS mirror never held
  is still found. A new console search box uses `SearchWords` and those
  helpers rather than a phrase LIKE.

### LLM degradation: remote vs local (`internal/llm`, `internal/retrieve`)

- Remote -- `ErrUnavailable`, `ErrAuth`, `ErrRateLimited`: the provider answered
  badly or not at all and may recover. DEGRADE; `recall` drops to lexical-only,
  which is honest.
- Local -- `ErrConfig`: the request never got built. No provider was contacted,
  no retry helps, it will not clear. SURFACE it -- degrading trades one loud
  failure for quietly worse recall for the life of the daemon.
- Classify at the `do` call sites via `doErr(op, err)`. Never hand-wrap a
  request-build failure as `ErrUnavailable`.
- `base_url` is validated in `NewEmbedder` (the single construction point)
  because `url.Parse` accepts a bare host:
  `"api.openai.com/v1"` builds a perfectly valid request and only fails inside
  `Do` as an opaque transport error indistinguishable from an outage. That
  validation is why `ErrConfig` should be unreachable at request time -- which
  is exactly why it must not hide when reached.
- `DedupHint` and `files.embedItem` swallow every embed error on purpose (dedup
  is advisory and must never block `memory_write`; indexing is best-effort with
  a hash-retry). Leave them. `memory_write` asks `DedupHint` only after
  `screensHold`: text the screens would hold is sent to no provider.

### Background update check and automatic updates (`internal/update`)

The daemon asks GitHub which releases exist and tells the owner. It never
installs in-process. On an install the installer made (`update.Detect` kind
`installer`), with an updater spawner wired (`cmd/seamlessd/update_spawn*.go`,
on a release build only: `updateSpawnerFor`) and `update.auto` allowed, the
checker picks the release (`update.Target`: soaked by GitHub's clock, carrying
the signed checksums bundle, not blocked or held) and the moment
(`update.Decide`: idle; else past `max_defer` at a 90s lull, forced at 1.5x,
overdue at 2x). It then hands one attempt to `seamlessd update --auto`, which
verifies and runs the release's own installer, confirms the new daemon by
observation and rolls back when it does not come up. The checker folds
`attempt.json` into blocks, backoff, a hold and a pause, and never writes
attempt files. Every other install only notifies. Owner decisions: memory
`auto-update-architecture-and-policy`.

- **Only a release build counts.** `main.distribution` is stamped `release` by
  `.goreleaser.yaml` alone (`buildinfo_test.go` fails if another build script
  stamps it; the darwin build reads it from there), and
  `update.IsReleaseBuild` also wants a clean X.Y.Z version. A
  source build -- `make run`, `make install`, the fixtures, seambench, CI --
  never asks GitHub unless `update.check: true`, never writes
  `<data_dir>/update/state.json`, gets no updater spawner, and is never an
  installer install (constraint `dev-and-fixture-daemons-never-self-update`).
- **A release is built in two places, from one config.** goreleaser builds
  linux and windows in release.yml; the darwin binaries and the Touch ID
  approver are built, Developer ID-signed and notarized on the owner's Mac
  (`scripts/release/macos.sh`, through `cmd/releasekit`, which builds and packs
  `.goreleaser.yaml`'s own builds and archive and refuses any key it does not
  implement, so a config change cannot make darwin differ silently). They
  reach the release as the tag's draft; release.yml holds every draft asset
  to the sha256 manifest in the signed tag (`releasekit check-darwin`) before
  `checksum.extra_files` lists it, behind the owner's approval of the `release`
  environment. goreleaser leaves the release a draft; the owner signs its
  `checksums.txt` with a hardware key (`scripts/release/sign.sh`,
  `checksums.txt.sshsig`), and release.yml's publish job, behind a second
  approval, publishes only once `releasekit verify-owner -require` accepts it.
  CI holds no secret, and the Homebrew cask is pushed
  by the owner (`scripts/release/cask.sh`). The site is published from a tag
  too (`pages.yml`: the release's own, or an admin-only `site-*` tag), never
  from a main push, so main alone cannot change the installers it serves, and
  every deploy waits for the owner's approval of the `github-pages`
  environment, which admins cannot bypass.
  Keep the darwin assets' names and layout goreleaser's: the installers, the
  updater and `seam touchid enroll` read them
  (`TestDarwinArchive_IsLaidOutAsV082`, `TestRenderCask_IsGoreleasersCask`).
  Steps: `scripts/release/README.md`.
  The phone app's APK joins the same manifest: `scripts/release/android.sh`,
  run before `macos.sh`, builds and signs it, and `releasekit
  android-handover` hands it over (`android/RELEASE.md`).
- **Owner-signed releases (`checksums.txt.sshsig`, `internal/sshsig`).** The
  owner's SSHSIG over `checksums.txt` (namespace `seamless-release`), which
  lists every archive, the macOS assets and both installer scripts. Which keys
  may sign is `release_signers` at the repository root: the publish job, cask.sh
  and `releasekit owner-keys` require a key listed at both the previous
  release's tag (the newest plain `vX.Y.Z` below this one) and this tag, so a
  key added in a release signs from the next one on and a removed key stops at
  once; the bootstrap (no file at the previous tag) is decided by this tag's
  file alone, loudly. `docs/install` and `docs/install.ps1` carry a copy, which
  `site-check` assertion 14 and
  `TestInstallers_CarryTheRepositorysReleaseSigners` hold to the file, and
  require the signature for every release after `OWNER_SIGNED_AFTER`; an
  ssh-keygen that fails the embedded self-test only warns. On the client the pin
  is opt-in: `update.release_signers` makes every update verify it in-process
  (`releasesig.VerifyOwner`) -- automatic, Update now, `seamlessd update`, the
  rollback target and the system updater -- and the installer it runs must be
  one `checksums.txt` lists. Verification is `internal/sshsig`, Go only: never
  shell out, never honor or require `verify-required` on a line (ssh-keygen
  rejects it), refuse `cert-authority`, `valid-*` and unknown options, and
  require sk flags 0x05 from the signature, which ssh-keygen does not (it
  accepts flags 00). Under peer_auth the pin file must be root's through root's
  directories (`filesystemProblems`). The workflow is read from the tag it
  releases, so the release-side gate keeps the path honest; the guarantees
  against a hostile tag pusher are the pin and the installers.
- **Text from parsed versions only.** Every notice, banner, row and event
  payload is built from `update.Version` values, `update.ReleaseURL` and the
  fixed `update.Hint` for the install kind -- never from the release API's
  `tag_name`, `name`, `html_url` or `body` (constraint
  `update-surfaces-render-parsed-versions-only`). The briefing line is worded
  as an owner action and must survive `sanitizeField` unchanged; the status
  tests pin both. The same holds for a build header's value: it is read only
  through `update.ParseBuild`, and a notice, row or record prints the parsed
  version, never the header's text.
- **A client computer follows its server, never GitHub** (plan:client-updates;
  `update/headers.go`, `update/client.go`, `cmd/seam/client_update.go`,
  `cmd/seamlessd/update_client.go`). The build headers carry
  `update.BuildToken`: `X-Seamless-Build-Seam` on every `seam hook` request,
  `X-Seamless-Build-Relay` on every request a relay forwards,
  `X-Seamless-Build-Server` on a session start's answer. `seam` is stamped as
  seamlessd is (`cmd/seam/build.go`), since a release cannot read its version
  from the toolchain. After a session start's reply, `sessionStartJobs` starts
  at most one detached follow-up: `seamlessd update --follow-server X.Y.Z`
  (`decideClientFollow`: a release seam, a newer server release, a client
  computer by `onClientComputer`, `update.ClientFollows`, not Windows, an
  installer's layout, `update.ClientWait`), else `seam touchid update --auto`.
  Both deciders run inside the hook's deadline: no network, no writes. The
  follower checks every gate again, asks the server's `/healthz` so it never
  passes the server, verifies as the attended update does, and records each run
  under the user cache dir (`update.UserClientStateDir`), never a data dir;
  `uninstall --purge` deletes those records (and `seam touchid update`'s) file
  by file (`cacheRecords`), nothing else there. Doctor's `client.update` row
  and `update --check`'s client rows read the same gates (`followOff`:
  `configRefusal`, `layoutRefusal`), so they never disagree with the follower.
  The relay's root copy is never updated unattended: `seamlessd relay upgrade`
  is the owner's, at a terminal. The one exception is the owner's opt-in: a
  relay whose own account owns `/opt/seamless/bin` and its `seamlessd`
  (`relayBinOwners.selfUpdating`) follows the server itself
  (`relay_self_serve.go`, `internal/update/relay_self.go`): hourly
  `/healthz` through its pinned client, forward only, verified as the
  peer_auth updater verifies, a smoke run of the new binary as itself, a
  rename, and a clean exit for the service manager; the new process confirms
  or puts the old binary back. Nothing of it outlives the relay, root runs
  nothing, and no other account runs a relay-writable binary
  (`relayRootsAloneProblem`).
- **One home for the words.** Automatic-update wording lives in
  `internal/update/words.go` (`BlockWords`, `PauseWords`, `SpanWords`,
  `Plural`, `HeldBack`). The console, doctor and `update --check` frame those
  words and never keep their own copy; new wording goes there.
- **The more restrictive setting wins.** `update.Effective` merges the
  file/env `update:` block with the console's `update_config` row the other
  way round from the briefing and features rows: an explicit file/env
  `check: false` is final and locks the console toggle; the console may always
  turn checking off. `check: false` means no update traffic at all.
  `auto: false` is final the same way; `Settings.Auto` is false whenever
  `Check` is (`SourceCheck`), and it is a permission, not a promise: only an
  install with `Install.NotifyOnly()` false acts on it. The updater re-reads it
  before an automatic attempt (`autoUpdateAllowed`).
- **One writer.** The checker's loop goroutine owns the state; `CheckNow`,
  `Refresh`, `ApplyNow` and `Resume` are commands it serves, and readers get a
  copied `Status`. It schedules on wall-clock deadlines saved in the state (a
  1-minute tick compares them), so sleep cannot stall it, and it saves a
  pessimistic `next_check_at` BEFORE each request, so a crash loop cannot
  hammer GitHub.
- **Wall time only.** The checker strips the monotonic reading from every
  `Now()` (`update.New`; the monotonic clock stops during sleep). The soak and
  the `max_defer` deadline run on GitHub's clock (`serverClock`) once a check
  has carried a `Date`, and a spawn always rests on a release list fetched
  within the last minute (`recheckFresh`).
- **Never spawn without the record on disk.** `State.Spawn` is saved before
  `Spawner.Spawn` (`Checker.spawn`), and `update.started` is recorded between
  the two. A state file that cannot be saved means no spawn (`WaitSave`).
- **Manual attempts are shown, never acted on.** Only `WhyAuto` and `WhyNow`
  attempts feed blocks, backoff and the pause (`spawnedByDaemon`); only
  `WhyAuto` rollbacks count toward the two-rollback pause. A `seamlessd update`
  run by hand (`WhyManual`) is folded as the last attempt and nothing more.
- **Attempt files are a frozen, additive format.**
  `<data_dir>/update/attempt.json` and `attempts.jsonl`
  (`internal/update/attempt.go`) are read by every release from the floor
  (v0.7.0, the first with automatic updates) on, in both directions: add a
  field, never rename, retype or repurpose one, and there is no schema number
  to bump. Writers validate strictly (`ErrInvalidAttempt`); readers ignore
  unknown fields and skip a history line that does not decode. Only the holder
  of `update.LockPath` writes them; the daemon only reads. The Codex
  `hooks.json` fingerprint (`codexHooksFingerprint`) is frozen the same way.
- **Act on typed reasons, never on error text.** An attempt's `Error` is the
  updater's free text for the owner's eyes; no surface branches on it. A gate
  refusal is `Attempt.Refusal`, a fixed word `gates()` sets through
  `refusalError`; surfaces read it with `AttemptResult.Refused()` and render
  `update.RefusalWords`/`update.RefusalAction`, which return "" for a word this
  release does not know (a plain failure). A release-signers refusal is
  `Attempt.Signature` (`update.Signature*`, set only at StageVerify, attended
  runs too): surfaces read it with `AttemptResult.SignatureRefused()` and render
  `update.SignatureWords`; the fold blocks the release as `BlockSignature` and
  keeps `State.SignatureRefusal`, and `update.failed` carries it as `signature`.
  An unusable pin file is the gate refusal `release_signers`.
- **The updater runs outside the service, per OS.** The daemon starts
  `seamlessd update --auto` only through its `update.Spawner`
  (`update_spawn_<os>.go`): a Setsid child on darwin, a `systemd-run --user`
  transient unit on Linux, a detached `CREATE_NO_WINDOW` child on Windows with
  the on-demand Scheduled Task `SeamlessUpdate-<SID>` as the fallback, and no
  spawner elsewhere. Never spawn it as a plain child, never tie it to the
  daemon's context, and never hold `update.lock` in the daemon
  (`updaterLockHeld` only try-locks it and lets go). The updater refuses to run
  inside the service (`outsideServiceCheck`), and `seamlessd uninstall`
  removes what the spawners leave (`serviceTeardown`).
- **Not `config.HTTPClient`.** The release fetcher is an anonymous request to
  a public host: default TLS, proxy from the environment, https-only
  redirects, fixed User-Agent, never a token. `config.HTTPClient` stays the
  constructor for dials to a Seamless daemon.
- **Startup order.** `runServe` binds the listener, THEN starts the checker,
  THEN serves: the checker records this process as the running daemon, which
  must never describe one that lost the port. `/healthz` serves the process's
  `instance` id for the same reason.
- **Detection is a pure function.** `update.Detect` classifies from an
  `update.Probe`. `cmd/seamlessd/install_probe.go` gathers it through an
  injected `installProbeEnv`, and its parsers (plist, systemd unit, Task
  Scheduler XML, cgroup) are tested on Linux with fixtures. The Windows system
  calls behind gate 9 (`parentImageName`, `isCurrentUser`) live in
  `update_selfcheck_windows.go`, with stubs in `update_selfcheck_unix.go`.
  Compare paths with `os.SameFile`, never strings.

### Backups and restore (`internal/backup`)

Settings > Backups and `seamlessd backups`/`restore`. Guide:
docs-src/guides/data.md; owner decisions: memory
`console-backups-owner-decisions`.

- **A restore never reduces the locked set or loosens a fence.**
  `store.ReadKeptState` reads today's state before anything moves, and
  `store.ApplyKeptState` writes it into the restored database before the swap:
  `RestoreKeptSettings` and the `keptTables` (approvers, enrollment codes,
  repo_map) become exactly today's, console locks are the backup's plus
  today's (today's verbatim), and each project keeps the stricter of its two
  isolations. Fenced families follow the same rule (`applyKeptFences`):
  today's families, members and open standing flows stay (no other flow
  comes back open), a family in both keeps its stricter level and each member
  its stricter role, a family dissolved or a member detached since does not
  come back sharing, and a family only the backup holds comes back only for
  the members it tightens (open and standalone today, or absent today).
  A new settings key goes into `RestoreKeptSettings` or
  `restoredSettings`, or `TestSettingsKeys_EveryKeyIsClassifiedForRestore`
  fails.
- **No route stages a restore under a peer_auth lock without
  `approval.FinishRestore`** (`restoreGated`: a force lock, a lockable project,
  or a console lock; an unreadable lock table counts as locked). `/restore/begin`
  is cookie-only, and the digest is the server's own read of the file, read
  again at finish. The CLI's proof is the daemon's account, never root.
- **The live data dir changes only through the recorded swap.** Staging runs
  while serving and writes only under `restore/<id>/`. `applyPendingRestore`
  (`backup.Applier`) runs in `runServe` after `lockDataDir` and before
  `store.Open`; renames happen only
  after `pending.json` says `swapping`, `applied` is the commit point, and a
  rollback that cannot complete is serve's error. Nothing under `restore/` is
  deleted before its data is verified elsewhere. While `pending.json` exists,
  the updater refuses (`restore_pending`) and the checker holds.
- **Pruning touches only this install's `-auto` backups** (manifest
  `InstallID`), never manual, before-restore, pre-update or another install's
  files. Startup sweeps only `.staging-*` and the service's own partials, never
  the updater's `.export-*`.
- **One writer, bounded shutdown.** The service's loop goroutine owns
  `.schedule.json` and serves commands; a run never holds a live database
  handle while it writes to the destination, so `Wait` (bounded) can abandon a
  stalled cloud or network write.
- **Under peer_auth a backup is the daemon's alone**: `0600`, owned by its
  uid, in a folder only it and root can change (`backup.Guard`). The folder
  check answers "inside Seamless's data folder" before any other probe for any
  path in the data dir but `backups/`, so it is no oracle into the corpus.

### The setup front door (`cmd/seamlessd/setup*.go`)

`seamlessd setup` decides how a computer uses Seamless -- Standalone, or
Networked: the Server or a Client of it (plan networked-relay). The installers
run it on the release they just verified, before they install anything, and
act on its answer; the binaries, the hooks, the per-user service and the
health check stay theirs.

- **Unattended means unchanged.** Setup asks only a person at a terminal with
  no `SEAMLESS_*` set but `SEAMLESS_CONFIG` (`setupRun.asks`). The installers
  apply the same rule (`scripted_run`, `Test-ScriptedRun`) and do not even run
  setup unless a setup knob (`SEAMLESS_SETUP`, `SEAMLESS_PAIR_CODE`,
  `SEAMLESS_SERVER_FINGERPRINT`, `SEAMLESS_PAIR_AS`, `SEAMLESS_IMPORT`,
  `SEAMLESS_IMPORT_LOCKS`, `SEAMLESS_SERVER_NAME`,
  `SEAMLESS_TLS_CERT`, `SEAMLESS_TLS_KEY`) is set or that person is there.
  Every updater run sets
  `SEAMLESS_VERSION` and `SEAMLESS_INSTALL_DIR`, so no update starts it; never
  add a setup knob to `installerKnobs`. `TestSetupInstaller_UnattendedRunsAreUnchanged`
  runs docs/install for real and holds its `seamlessd` calls to the old ones.
- **Setup only adds an answer.** The installers keep their own client decision
  (`SEAMLESS_SERVER_URL`, a config's `role: client`) and stop if setup's
  state disagrees; its `role=client` counts only where they had none -- a
  Client set up at the terminal, whose config setup wrote with
  `config.EnsureClientConfig`, so the key never rides in argv.
  `installerConfigValue` reads the config as `config_value` does
  (`TestInstallerConfigValue_IsTheInstallersRead` runs the sh).
- **The kinds' words live in `setupWords`.** Messages spell a kind only
  through `setupText`'s `{standalone}`, `{networked}`, `{server}` and
  `{client}`, and the installers never spell one; `TestSetupWords_OnePlace`
  renames every kind and fails on a stray spelling.
- **A branch step plugs in as a `setupSteps` entry** (its `run`, phase and
  knob); the question tree, the state file (`setupStateHeader`) and the
  hand-off (`setupProtocolLine`, `--state`, `--finish`) stay as they are. An
  unbuilt step's knob refuses the run. A built step that changes the daemon's
  config must not run inside `seamlessd update`, whose confirmation dials the
  config it loaded before the install.
- **The import step restores only into an empty data dir, and first**
  (`setup_import.go`). It is a first install's before step, Standalone and
  Server only: the backup `SEAMLESS_IMPORT` names, or the one a person at the
  terminal picks, is read whole by `archive.Verify`, then imported with
  `seamlessd import`'s own options (`archiveImportOptions`) and lock gate,
  which asks only the person setup may ask; with no one to ask, locks no
  passkey can open stop the run until `SEAMLESS_IMPORT_LOCKS` answers, as the
  flags answer the command. It refuses a re-run, a Client, a data dir
  `archive.DetectMode` does not call fresh, a daemon answering where the new
  one will, and `SEAMLESS_DATA_DIR`. With peer_auth the import comes first and
  locked projects after: the engine's (or the guide's) data-dir move carries
  what it restored. Its tests inject the config (`setupRun.loadConfig`) and
  never dial (`setupRun.daemonUp`); the installer helper refuses a data dir
  outside the world's home.
- **The address step writes a first install's config, and no other**
  (`setup_address.go`). The Server's before step: the name (this computer's
  MagicDNS name when the tailnet issues it a certificate, via `tailscale cert`;
  else a domain's or LAN name's own pair, checked as a pair for the name with a
  key no other account reads), and the bind that holds every address the name
  resolves to, picked by `boundAddrs` (serve's pairing, doctor's read): one IPv4
  address of the name with the IPv6 serve pairs beside it, else the wildcard;
  a name resolving to nothing, loopback, or an address this computer does not
  hold is refused. `config.EnsureServerConfig` writes it with the bearer key
  after every before step (`setupWriteServer`), so a stopped import leaves no
  config to make the retry a re-run, and only when nothing is installed, so
  never inside `seamlessd update`; every other run prints the lines, and under
  peer_auth root's step (`setupTLSRootCommands`, one AND-list): the owner's
  certificate and key are copied as `rootstepCopyCommands` copies any file of
  the owner's (root makes the staged copy empty and 0600, the owner's shell
  reads the file and root only tees it, the copy must match the SHA-256 setup
  took of the bytes it checked as a pair, then owner, mode and one rename), so
  root opens no file of the owner's and the key is readable by no other account
  at any step; a tailnet certificate root mints with `tailscale` named by its
  package's path (`shellcmd.Tools.Tailscale`). Knobs `SEAMLESS_SERVER_NAME`,
  `SEAMLESS_TLS_CERT`,
  `SEAMLESS_TLS_KEY` (not `SEAMLESS_TLS_*_FILE`, which the service never sees).
  Tests fake the resolver, interfaces and tailnet (`setupAddrArrange`): no test
  runs `tailscale` or resolves a name.
- **A Client pairs, holds no server key, and setup runs nothing as root**
  (`setup_client.go`, `relay_install.go`). Every Client gives the Server's
  address, sees its certificate fingerprint (compared at the terminal or with
  `SEAMLESS_SERVER_FINGERPRINT`; a certificate the system roots do not verify is
  trusted only once compared, as that certificate alone) and pairs with a code.
  macOS and Linux pair a relay (`SEAMLESS_PAIR_AS=key` opts out): setup writes
  the owner's socket config with no key (`config.EnsureSocketClientConfig`) and
  prints the relay's one root step (account, a socket group of the owner's and
  the relay's alone, root's copy of seamlessd (root opens no file the owner can
  write: the owner's shell reads the binary, root stages it in
  `/opt/seamless/bin` and checks it before it goes into place; a compared
  certificate is printed inline), the pin, the pairing
  as the relay's account with `--code -`, the service) and runs none of it;
  doctor's relay rows check the result. After an update, `seamlessd relay
  upgrade` (`relay_upgrade.go`), run by the owner as themselves at a terminal,
  runs block 2's copy, check and move again (`clientRelayUpgradeBlocks`, built
  from block 2's own builders, so setup's printed step stays byte-identical)
  through `/usr/bin/sudo`, restarts the relay and waits for its socket to
  answer. It refuses root, no terminal on stdin and stdout, no relay's service,
  a relay whose account owns the bin directory or its binary
  (`relayBinOwners.handedTo`) unless `--root-owned` takes them back
  (`clientRelayTakeBackBlocks`: root's directories again, the self-update's
  four files removed, the copy made even at the same SHA-256), a source build,
  and a release older than root's copy (`relayRootCopyRelease`: its `version`,
  run as the owner only while `relayRootsAloneProblem` finds the file and every
  directory above it root's and writable by no other account, else its build
  info, read from the file); no root timer or watcher does it. The opt-in is
  `clientRelaySelfUpdateCommand` (`chown -R` of `/opt/seamless/bin` to the
  relay's account, then a restart), which setup prints and doctor's
  `relay.binary` names; it reads the self-update's record (`relaySelfRow`).
  Windows and no-root computers pair a key
  device before anything is installed, its own key into a 0600 config
  (`config.EnsureDeviceClientConfig`), never where a config exists. The code
  never rides in a printed command or the state file; the installers drop
  `SEAMLESS_SERVER_URL` after setup in a pairing. Tests arrange the server
  (`clientArrange`) and never dial the machine's socket
  (`clientHost.relayServing`). Each block is one AND-list; every tool is named
  by its absolute path (`shellcmd.ToolsFor`) and every value goes through
  `shellcmd.PosixArg`; setup refuses a server host that is not a host name or an IP
  literal (`setupHostProblem`), and `parseSetupState` checks every value again.
- **Every command root or the daemon's account runs names sudo by its path**
  (owner decision 2026-11-18, task L4): whatever Seamless prints for the owner
  to paste, or runs itself (`seam approve`'s sudoArgv, the console's daemon
  commands, doctor's repairs, `update.SystemHint`, the Touch ID app's lines),
  starts with `shellcmd.Sudo`, the `env` that `sudo -u` runs is `shellcmd.Env`,
  and a fixed tool root runs comes from `shellcmd.ToolsFor`. Diagnostic hints
  the owner runs to look (`lsof`, `launchctl print`, `id -u`) stay bare, after
  sudo too. cmd/seamlessd's `l4_printed_commands_unix_test.go` scans the
  renderers; add a new one there.
- **Retiring the key judges every step from what is there**
  (`setup_retire.go`, the `retire-key` change, offered on a Standalone install
  with locked projects). It reads the daemon over the owner's socket (`GET
  /console/signin/state`), never the daemon's config; prints each root step
  and waits for its effect; removes nothing before a passkey sign-in recorded
  in this run (until the key is gone); and takes the key out of
  `console.yaml` only once the daemon serves without it. A retired key is
  `retiredKey` (peer_auth, `console.sign_in: passkey`, no `mcp.api_key`): MCP
  over TCP then answers 403 with the socket's address, and doctor reports it as
  meant. Bringing a key back mints a fresh one, written to `console.yaml`
  (marked, so a stopped run resumes the wait) and never printed. Tests fake the
  daemon (`retireEnv`): none dials, runs sudo, or reads the real home.
- **dash.** Debian's and Ubuntu's `/bin/sh` is dash, where a failed
  redirection on a special built-in (`: </dev/tty`) ends the script: probe in
  a subshell (`tty_available`). The installer tests run every scenario under
  `/bin/sh` and `/bin/dash`.

### Release discipline: the previous release must still run

An automatic update rolls back to the release it replaced when the new one does
not come up, and an owner can pin an older release (`SEAMLESS_VERSION`). The
rollback restores the database only when the new release had migrated it, and
never touches memories, notes or the config. A restored database -- the
rollback's or `seamlessd import`'s -- ends every live access lease, console
unlock and read grant it held (`store.ResetRestoredAccess`): a snapshot would
otherwise reopen what the owner closed after it was taken, so when that fails
the rollback puts the migrated database back instead of serving it. A rollback
also never reduces the set of locked projects: it puts the backup's database in
place only if the extracted snapshot holds every console lock the migrated one
does (both read before any file moves), and otherwise, or when either side's
locks cannot be read, the migrated database stays. These rules exist so a rollback
to the previous release keeps working; the last keeps an update from silently
disabling Codex's hooks.

- **Migrations stay additive.** Add tables, columns and indexes; never drop,
  rename or retype what the previous release reads. A rollback whose database
  restore fails, and every deliberate downgrade, leaves the previous release
  on the newer schema (`serve` and doctor's `schema version` row warn), and it
  must still work.
- **Startup file rewrites stay readable by the previous release.** A file a
  daemon rewrites at startup (`update/state.json` is one) only gains fields,
  and its readers ignore fields they do not know.
- **New frontmatter fields are optional.** The previous release reads files a
  newer one wrote and keeps unknown keys across a rewrite (`Extra` in
  `internal/files/frontmatter.go`), but writes new files without the field.
- **Config keys are only ever added.** The updater never edits the config and
  `config.LoadFrom` decodes with `KnownFields`, so a renamed or removed key makes
  the new release refuse a config the previous one accepted: its daemon never
  comes up, and every update to it rolls back.
- **A release that changes Codex hook definitions says so in its notes.**
  Codex runs a changed hook only once it is re-approved in Codex's `/hooks`;
  the updated daemon says so only on its own machine, after the fact.

### Benchmark scenarios and graders (`internal/bench`, `cmd/seambench`)

The agent-scenario benchmark produces a NUMBER the owner acts on, so its
invariants are about the number meaning the same thing on every arm and in six
months. Workflow and flags: `cmd/seambench/README.md`. (`make seambench`, not
`make bench` -- the latter is the unrelated ns/op micro-benchmarks.)

- **The run directory is the whole handoff.** `run` writes artifacts and grades
  nothing; `report` reads artifacts and runs nothing. A grader takes a
  `RunArtifacts` whose every path points inside one preserved run dir -- never a
  live arm, never the runner's process state. Keep it that way: it is what makes
  `report --regrade` re-apply a grader fix to runs that already cost their
  tokens, and what lets a run tree be graded on another machine. The layout is
  frozen in `internal/bench/artifacts.go`; adding a file is fine, repurposing one
  breaks the other half. Never read a run's coordinates out of its path -- the
  `run.json` manifest carries them (a version comparison nests one level deeper).
- **`Metrics` has two disjoint halves.** The runner owns turns/tokens/cost/
  duration; the grader owns everything derived from the artifacts.
  `MergeMetrics` recombines them FIELD-WISE, not "whichever is non-zero", so an
  agent that genuinely made no tool calls stays at zero.
- **Gate vs observed.** Every check reports; only a `gate: true` check can fail
  the run. Outcome checks (the repo-state assertions) gate on every arm. Of the
  event-log checks, only DEFECTS gate -- the mechanism failing to fire at all,
  or a durable write landing outside the scenario's project. "The agent read the
  memory / moved the plan step / left a finding" is recorded and measured but
  MUST NOT gate: gating it would fail a Seamless arm that solved the task while
  the vanilla arm doing the same thing passes, which understates the very uplift
  being measured. The LLM judge never gates; its absence degrades the run
  (constraint `llm-degradation-remote-vs-local`), it does not fail it. It holds
  the one chat client in the repository (`internal/bench/judge_client.go`, used
  only by `seambench report --judge`). `seamlessd` and `seam` never link
  `internal/bench` or name a chat endpoint; the test
  `TestNochat_TheBinariesHoldNoChatClient` holds that.
- **Only the condition dimension may run concurrently.** The N runs of a cell
  share an arm and re-establish its starting state (git-restore + wipe and
  re-seed) on every run, so overlapping them would reset each other mid-flight;
  scenarios stay serial so a systemic failure surfaces after one scenario rather
  than after the whole token-metered matrix. Condition arms own separate repos,
  data dirs, HOMEs and ports, which is why `--parallel-conditions` is safe --
  and why a run made under it is stamped `Concurrent`, since its wall clock
  carries contention the serial runs it would be compared against do not.
- **Three outcomes, never two.** `graded` / `failed to run` / `ungradeable`.
  Only graded runs enter a pass-rate or a trial verdict; an infrastructure flake
  recorded as a `fail` is how a later reader mistakes it for a regression. An
  unrecognized status falls to ungradeable, not to a verdict. Rates are
  `bench.Rate` (passed + graded) so a rate can never be quoted without its
  counts.
- **Never string-match briefing layout.** Not in a grader, not in a seed test.
  The briefing is the fastest-churning surface in the repo AND is itself prime
  regression surface for this benchmark, so a layout assertion both breaks
  constantly and measures the wrong thing. Assert DB rows, event-log entries,
  and stable markers instead: memory names, tool names, task ids, session
  findings, project scope. `internal/bench/eventlog.go` is the vocabulary, and
  the seed tests assert through store queries and files on disk.
- **Seeds write to the data dir, never into the demo repo working tree.** The
  repo must stay Seamless-free (memory `scene-demo-repo-must-be-seamless-free`)
  or the vanilla arm reads its way out of character; the `full` arm's CLAUDE.md
  block is the one deliberate exception and the harness writes it. A `SeedFunc`
  gets a `*demokit.Seeder` already opened on a throwaway dir -- never point
  `demokit.New` at a live instance.
- **Bench scenario fixtures are FORKED from `internal/demokit`'s scene specs, not
  imported.** The scene defs are branding surface that must stay stable while
  this suite churns. Reuse demokit's seeding PRIMITIVES; copy its data.
- **The arm env file is the only interface to the shell harness.** `harness.sh
  --mode bench` owns what an arm contains (throwaway HOME, demo-repo copy, data
  dir, config, key, port, `install-hooks --client claude` under the arm's own
  HOME); the runner reads that env file and reimplements none of it -- in
  particular it never runs `install-hooks` itself, which is what keeps the live
  `~/.claude`/`~/.codex`/`~/.seamless` out of reach (memory
  `fixture-install-hooks-needs-home-override`). The condition grammar
  `name[:profile[:client]]` is parsed on both sides on purpose; a mismatch
  between the requested and the built arm is fatal, not adaptive.
- **One live write, and it is the results trial.** Everything else seambench
  touches is throwaway. `results.json` is written BEFORE any trial, an
  unreachable instance is a warning with a retry line rather than an error, and
  recording is idempotent per run (the trial id is stamped into `grade.json`).
  Do not add a second live write, and pass `--no-trials` for dry runs -- fake-agent
  results in the live lab are indistinguishable from measurements later.

## Common pitfalls (checklist before declaring done)

### Meta-rules

1. **Propagate every fix.** When you fix a buggy pattern, grep the repo for other
   instances and fix them all in the same change.
2. **After any interface/store/schema/migration change, run `make build && make test`.**
   Update mocks/fakes for changed signatures in the same change.
3. **No fake results on error.** Never swallow an error and return a plausible
   dummy value; the LLM cannot distinguish it from a real result. Return the error.

### Forbidden APIs

| Pattern | Why | Use instead |
| --- | --- | --- |
| `ulid.MustNew` | Panics on entropy failure. | `core.NewID()` (`ulid.New(ulid.Now(), rand.Reader)` + return the error). |
| `os.WriteFile` on a `.md` file | Non-atomic; a crash mid-write corrupts the source-of-truth file. | `files.AtomicWrite` (temp file in same dir + fsync + rename). |
| `_, _ = time.Parse(...)` (discarded error) | Silently yields zero-value timestamps. | Capture the error, `slog.Warn`, do not emit zero times. |
| `err == ErrXxx`, `err == sql.ErrNoRows` | Breaks when wrapped. | `errors.Is(err, ErrXxx)`. |
| `_ = json.Marshal/Unmarshal(...)` | Marshal can fail; Unmarshal silently zeroes. | Check the error; warn and propagate. |
| Unchecked `RowsAffected()` on UPDATE/DELETE | Not-found looks like success, and a driver failure looks like not-found. | Check both: the error, then `if n == 0 { return ErrNotFound }`. (`errcheck`) |
| `close(ch)` outside `sync.Once` in `Close()` | Double-close panics. | `closeOnce.Do(func(){ close(done) })`. |
| `a + "/" + b` for filesystem paths | Breaks portability/traversal. | `filepath.Join`. |
| `context.Background()` in a handler/goroutine | Leaks request scope, disconnects shutdown. | Derive from request ctx / `WithoutCancel`. |
| `os.Stat`/`WalkDir` following symlinks across user data | Leaks files outside the tree. | `os.Lstat`; skip `ModeSymlink` in `WalkDir`. |
| `strings.Contains(err.Error(), ...)` for control flow | Fragile across message changes. | Typed sentinels + `errors.Is`. |
| Returning `(nil, nil)` when a row is missing | Callers forget the nil check. | Return `(nil, ErrNotFound)`. |
| New `migrations/NNN_*.sql` without a `Migrations()` entry | Silently never runs. | Add the `go:embed` + `Migrations()` entry; verify on a fresh DB. |
| `time.Sleep` for synchronization | Flaky tests, masks ordering bugs. | Channels / `WaitGroup` / deadline poll. |
| Bare `default:` in a switch over caller-supplied input | The unrecognized value silently becomes the default -- a plausible dummy the caller cannot tell from a real result (meta-rule 3). `recall{scope:"memoires"}` searched everything and reported success. | Validate at the boundary and name the accepted values: `invalid %q: valid values are %s`. A *library* may keep a permissive default where the zero value legitimately means "unset" -- only the boundary can tell absent from wrong. |
| `mcp.Enum(...)` / `mcp.Required()` as the only guard | Advertisement, not enforcement: mcp-go's `handleToolCall` looks the tool up and dispatches with no schema pass. The declaration reads like a check and is not. | Declare via `enumOf(canonicalSet)`; `validateMiddleware` (`internal/mcp/argspec.go`) is what enforces it. |
| Hand-transcribing a canonical set into a schema, help string, or prompt | Drifts in silence. `tools_gardener.go` once listed all of `store.ProposalKinds` but one, so `abandon_plan` was undiscoverable for months while working fine everywhere else. | Derive from the canonical slice (`core.MemoryKinds`, `core.TaskStatuses`, `core.SessionSources`, `store.ProposalKinds`, `retrieve.RecallScopes`) + a same-package test asserting schema == set (`catalog_test.go`'s `TestArgsEnumsDeriveFromCanonicalSets`). |

### Required patterns

- **A default is only legitimate when a parameter is ABSENT, never when it is
  present-but-uninterpretable.** Absent -> default; present but uninterpretable ->
  error. One sentence covering every finding in the input-boundary sweep: a typo'd
  enum, a wrong JSON type, a misspelled parameter name, and `limit:0` are all
  *present*, so none of them may quietly become the default. This is the owner's
  standing "no automatic fallbacks for ambiguous requests" directive applied to
  arguments, and it is why `resolveWriteScope` refuses to guess a project rather
  than picking one.
- **Atomic markdown writes**: every `.md` write goes through the files layer's
  atomic writer (temp + fsync + rename), including rollback paths.
- **DB-then-file ordering**: operations touching both commit the DB transaction
  first, then perform the filesystem mutation in a post-commit step; undo partial
  filesystem state on rollback.
- **`rows.Err()` after every `for rows.Next()`** (enforced by `rowserrcheck`).
- **FTS5 MATCH sanitization**: user text fed to `MATCH` is sanitized (strip
  operators, quote terms) to avoid SQLite errors and injection.
- **LIKE escaping**: user input in `LIKE` escapes `\`, `%`, `_` in that order, with
  `ESCAPE '\'`; never apply LIKE-escaping to `=` comparisons.
- **`filepath.Join` everywhere**, including tests.

## Verification before declaring done

1. **CI's `gate` decides**: the required check on every pull request into
   main, which runs `make check` on Linux (below) and more. Before you push,
   run `make check-fast` (the pre-commit hook runs it on every commit) and
   `go test -race -count=1` over the packages you changed -- with
   `./cmd/seamlessd ./cmd/seam` when you change console words, a hook or a
   tool's text, which their tests pin. Then push and let CI run the whole
   gate. Do not run the full `make check` and then wait for CI to repeat it
   (the owner's rule for releases since 2026-11-10, for every pull request
   since 2026-12-11): the wait doubles, and on a shared machine
   its 3,000 CPU-seconds slow every other agent's tests -- the load under
   which this repository's timing flakes have shown up.
   **`make check`** is the same gate on this machine: build, vet,
   cross-check, fmt-check, docs-check, installer-check, site-check,
   attribution-check, lint and vulncheck, all at once, then (once they are
   green) test-race with `-count=1`, its packages' tests sharded across
   processes by `cmd/testshard`. Run it for a tree no CI run will test as it
   stands: each commit of a stack that lands as several commits (CI tests a
   pull request's head), or work you cannot push. The individual targets
   exist for iterating. The test step (and `make test` or `make test-race`
   over more than two packages) runs under the host's `gate` lock, when one is
   declared, so it may wait its turn first (`scripts/host-lock.sh`; never in
   CI). `make seambench` is NOT part of it and must never be
   added: it spends real API tokens (see the benchmark section above).
2. Update `*_test.go` in the same change if a signature changed.
3. For any change touching a recurring pattern above, grep for siblings and fix
   them together.

CI (`.github/workflows/ci.yml`) runs `make check` on Linux, split over
runners: `static` runs `make check-static` (its first stage) and `test-race`
runs the second in three parts at once (`TESTSHARD_SLICE`), so a test must
pass in a process of its own whatever ran before it -- which the shards
already require. Two more jobs cover what `check` cannot stand in for:
`os-smoke` runs `go test -count=1` over
`./cmd/seamlessd ./internal/update ./internal/agentproc` on `macos-latest` and
`windows-latest` (`CGO_ENABLED=0`, no `-race`, `fail-fast: false`; Windows
skips the names in `known_windows_failures`, so delete a name when its fix
lands), and `config-lint` runs actionlint and `goreleaser check` with the
release workflow's goreleaser range. A tree passes the gate once: `changes`
skips every job of a run whose exact tree (`HEAD^{tree}`) an earlier green
run of this repository already passed (`gate` leaves a `ci-green-<tree>`
artifact, kept 7 days). `main` takes pull requests through a merge queue
(since 2026-12-11; it rebases): a queued pull request runs once more as a
merge group, its commits on `main`'s head and the entries ahead of it, and
lands only if that run's `gate` passes. When `main` has not moved since the
pull request's own run, the group's tree is the one that run passed, so the
group is skipped in seconds, and so is the push to `main` that follows.
Queue with `gh pr merge N` (no method flag; never `--admin`, which skips the
queue). The queue lands the branch's commits as they are, so fold fix-ups
into the commits you mean to land before queueing. A re-run, a
push to `main` that changes a workflow, and a push that finds `main` without
its Go caches run every job (only a push to `main` saves those caches: a pull
request's cache is that pull request's alone). A run that changes only
`docs-src/`, the files docsgen generates (`docs/docs/`, `docs/llms*.txt`,
`docs/.well-known/`) and `server.json`, on a base whose tree has a
`ci-green` record, runs `static`'s docs lane alone (docs-check, site-check,
vulncheck and the tests that read those files): the release's prep commit
and the changelog refresh after it carry the base's code, which the full
gate passed. A push to `main` is never cancelled by the next one. `gate` is
the run's one result, the check to require.

`.github/CODEOWNERS` names the owner as the code owner of the fence paths:
the code that decides who a caller is, what it reaches and writes, what
approves an exception (grants, leases, passkeys, the Touch ID approver),
warrants, and the release signatures and their checks, plus `.github/`
itself. It has no catch-all rule, so where the main ruleset requires review
from code owners, a pull request that touches one of those paths waits for
the owner's approval, whoever opened it. When you add a file that makes such
a decision, give it a line in CODEOWNERS in the same pull request: a file no
pattern matches is unowned. Hub files that only wire it in (`server.go`,
`tools_sessions.go`, the migrations) are left out on purpose.

`make install-git-hooks` (once per clone) enables `.githooks/pre-commit`, which
runs **`make check-fast`** -- `check` minus build, vulncheck, and test-race
(seconds against minutes). It is a
convenience, not the gate: git runs hooks against the working tree rather than
the index, so under partial staging it describes the tree you are in and not the
commit you are making. It catches gofmt/docs/lint drift early; CI's `gate`
still decides whether the work is done. Bypass with `git commit --no-verify`.

The target sets `core.hooksPath` to the main checkout's `.githooks` by its full
path, from whichever worktree it runs. Every linked worktree therefore runs the
main checkout's hook scripts, not its own branch's copy, and a change to one
takes effect once the main checkout has it. What pre-commit and commit-msg call
(`make check-fast`, `scripts/attribution-check.sh`) is still the worktree's own.
git skips a hooks folder that does not exist without a word, so run the target
again after moving the clone.

The same target enables `.githooks/reference-transaction` and
`.githooks/pre-push`, which run `seam lock check` (repo locks, plan
repo-locks): with repo locks on and a lock declared for the repository, a
commit, merge, reset, tag or push that moves a guarded ref is refused unless
the calling agent session holds the lock. `--no-verify` does not skip
reference-transaction. The scripts refuse only on exit 77, so a `seam` without
`lock check`, or none on PATH, warns and lets git through. An agent the daemon
binds to no session is told from the owner at a terminal by its environment
(`lcAgentMarker`: `CLAUDECODE`, vetoed by a `CLAUDE_PID` that is not an
ancestor; `CODEX_THREAD_ID`; `CODEX_SANDBOX`), so a test that runs git through
the hooks drops those variables (`lcCleanEnv`), and the unit tests read an
empty environment unless a row stubs one (`lcStubEnv`): an agent running
`make check` carries its own markers.

reference-transaction's first loop needs no `seam`: each branch named in
`hooks.followUpstream` (`git config --add hooks.followUpstream main`) may
point only at a commit its upstream has, so a commit, merge or cherry-pick on
it is refused and `git pull --ff-only` still moves it. arctop/seamless's main
takes changes only through pull requests, so a maintainer's clone sets it for
main: a commit made on local main there can never be pushed. Work in a
detached worktree, push a branch and open a pull request
(`TestLockCheckHooks_FollowUpstream`).

`make lint` catches `ulid.MustNew`, `time.Sleep`, missing `rows.Err()`,
`err ==` sentinel comparisons, and -- via `errcheck` with `check-blank` --
errors discarded into `_`. That last one is the guardrail for the meta-rule
above: `n, _ := res.RowsAffected()` in front of an `if n == 0 { return
ErrNotFound }` turns a driver failure into a confident "not found".

Every surviving discard is either listed in `.golangci.yml`'s
`exclude-functions` (structurally uninteresting: deferred `Tx.Rollback`, writes
to an already-committed HTTP response) or carries a `//nolint:errcheck` with a
reason at the site. There is no third category -- if you add a discard, say why
in one of those two places rather than reaching for a blanket exclusion.

Note for anyone touching gofmt: the go tool's `./...` skips dot-dirs, but gofmt
walks the filesystem, so a bare `gofmt -l .` descends into `.claude/worktrees/`
(other agents' checkouts) and reports their drift as yours -- and `gofmt -w .`
rewrites their files mid-edit. `make fmt` and `make fmt-check` scope to tracked
files; use them. They also run go.mod's toolchain gofmt, the one CI runs, not
the gofmt on PATH: gofmt's alignment changes between Go releases, and a newer
local go once passed a file that CI's then failed.

## Console (server-rendered)

The observability console is `html/template` + vanilla JS + SSE, served by
`internal/console` -- no node, npm, React, or build step. It is read-mostly:
every write is a `POST` route `Register` mounts (`internal/console/console.go`),
and `docs-src/reference/console.md`'s "What the console can change" table has
one row per route (`cmd/docsgen/console_routes_test.go` holds the two equal).

Look at a console change as it renders before it lands, on a throwaway
instance and never on a live one: `scripts/console-review/` builds the tree,
serves four seeded instances on ports of their own and drives a headless
Chrome over every page (`make console-review`, manual only; its README has
the traps and the review the owner expects at each model release).

The writes are the owner's overrides and curation actions:

- knowledge: archive or restore a memory, delete a note, star or unstar an
  item, approve a captured plan;
- tasks: release a claim, mark a task done, drop or reopen it, mark its gate
  as handled, say what it waits on (set its gate);
- the gardener: ask for proposals, plan a split, apply, dismiss, hide,
  unhide, retarget, swap or undo a proposal, apply a split plan whole,
  dismiss a section, apply a section of undoable proposals, run a pass now;
- with write screening on (Held writes): release or discard a held write, clear a
  session's mark, switch lockdown, re-run the review, mark a flagged item
  safe, accept a file changed outside Seamless;
- repo locks: force-release a lock, approve or discard a declaration;
- projects and access: set a project's isolation; under peer_auth or access
  requests, lock a project or remove its lock, unlock one in this browser
  (passkey or terminal), approve or deny an access request (the agent's own
  ask files it), revoke a lease or a grant, lock a console unlock again,
  enroll a passkey or a Touch ID approver; on a server that serves other
  computers, get a pairing code, approve or revoke a device;
- Settings, with a reset wherever a source chip offers one: the console
  level (and hiding Home's getting-started path),
  the optional features, the briefing knobs, a project's ranking by use, the
  embeddings switch and a re-embed, project families, update checks and
  automatic updates (check now, update now, resume), the gardener's switches,
  the backup schedule and folder (back up now, delete a backup, restore one --
  a passkey ceremony bound to the backup's digest and the mode while
  peer_auth locks a project -- cancel a staged restore or dismiss its result);
- sign-in: the key's login and logout, passkey sign-in, adding a passkey, a
  terminal sign-in;
- the last-seen stamp: **Caught up** marks the console as seen through now,
  for every browser (since.go);
- the mishaps: mark the agents' reported mishaps reviewed; take the impact
  review's ratings and analysis (`seam mishaps rate|analysis`, a JSON
  document in the form's `doc` field: the agent side of the `seam-mishaps`
  skill, which rates beside each `agent.mishap` event and never rewrites
  it); decide an analysis's suggested action (done, dismissed, open).

Keep pages self-contained and dependency-free so an agent can edit
them without a toolchain.

The console asks no other origin for anything. Its typefaces are files of the
binary: `internal/console/static/fonts/` holds the WOFF2 faces and their
license notice, `static.go` embeds them into `staticFiles`, `console.go`
routes each one, the `@font-face` rules at the head of `console.css` name each
by its versioned link (`?v=` its SHA-256, written out), and the layout
preloads the two every page shows above the fold. The sign-in pages have
heads of their own (`login.html`, `signin_add.html`) and carry the same two
links (`TestFirstrunSignIn_PagesPreloadTheTwoFaces`).
`TestConsoleRequestsNoOtherOrigin` (`external_origin_test.go`) reads every
template and static file, comments included, and fails on a URL of another
origin anywhere but the `href` of an `<a>` to the documentation site, an XML
namespace, or a listed text notice; it also holds the speculation rules to
this origin's paths. `fonts_test.go` holds the stylesheet, the preloads and
the files to one another. To add or replace a face: put the file in
`static/fonts/`, embed it and add it to `staticFiles`, add its route, declare
it in `console.css` under its digest, and record its digest and axes in
`fontsFiles`. Text an agent wrote is held to the same: `internal/markdown`
renders every image as a link to its address, never an `<img>`, and its
sanitizer empties any `src` (`image.go`, whose tests hold both), so opening an
item fetches nothing the text names.

A page gets its script from a file, never from its template. Every console
answer carries a Content-Security-Policy (`security.go`: `cspPolicy`, each
directive with its reason; report-only for one release, three directives
enforced) that runs script files of this origin alone: no inline block, no
nonce, no hash, no `eval`, no `<style>` block, no event-handler attribute. A
page's own code is `static/page-<name>.js` (`csp_pages.go` embeds every file
of that name; add its route in `console.go`), linked with
`<script src="{{static "page-<name>.js"}}"></script>` at the place where it
must run: in the page's `scripts` block, or earlier when it must act before
paint. A value the code needs travels as markup: a `data-` attribute on the
element it works on (or on its own tag, read through `document.currentScript`),
or a `<script type="application/json">` block, which a browser never runs. A
branch of the template becomes a file the template links or does not. There
is no nonce because a document's HTML is used again after it was served: the
in-place loads and the live refresh morph a later answer into it, and the
back-forward cache shows it again. Rules a script builds go into a constructed
sheet (`sky.js`), and a style attribute is allowed (`style-src-attr`).
`csp_test.go` holds the policy word for word, the headers on every answer, and
the templates, the served pages and the scripts to it; a test that reads a
script beside its markup reads the page through `cspInlined`.

A page script has a life (`static/navigation.js`, the instant shell). A link
from one opted-in screen to another keeps the document and swaps the view, so
a screen's script is started and stopped many times in one document. Its whole
body is `SeamConsole.page('<its file name>', function (main, life) { ... })`:
the function runs as the file loads on a whole-page load and again after every
swap into a view that links the file, and everything it starts goes through
`life`, which gives it back before the next view is drawn: `life.on(target,
type, fn, options)` for a listener, `life.after`, `life.every` and `life.frame`
for timers, `life.hold(x)` for an observer, a stream, a channel or a request,
`life.key` and `life.scope` for `SeamKeys`, `life.set(name, value)` for a
window name such as `SEAM_NO_LIVE_REFRESH`. `life.view()` is an AbortSignal
that ends when the view is left or another address of it is drawn: a fetch
that draws, and any wait that ends in a post, takes it. A function the page's
body returns is called first. A swapped view is drawn from new nodes, so a listener on a node of the
view needs nothing. The shell's own scripts run once a document and must not
assume the first view is the only one. A screen is opted in in
`internal/console/swap.go` (`swapPages` by template name, `swapPaths` by
address); `swap_test.go` refuses a listed page that links a script without a
life and a script with a life that holds anything bare, and
`scripts/console-review/swap-walk.mjs` counts what twenty swaps in and out
leave behind. Everything that is not such a view (a page that is not listed,
an error page, the sign-in, a page of another build, any failure) is a plain
navigation: only a link the owner pressed, a key that opens a screen
(`SeamConsole.go`), and Back or Forward ever navigate, never a data update.

Chart color does one job per chart (`internal/console/charts_marks.go`). A
series -- an agent -- wears a slot the caller picks once for the whole span it
shows (`assignSlots`: the span's five busiest, in order), never its position
on the day, so it keeps one color everywhere; the tail folds into Other's
neutral. A restricted account's agent (`AgentUsage.Account`, key
`harness/model@account`) is not a series of its own color: the Diary picks
slots per harness and model (`agentSlots`, the account's weight added), and the
account's agent wears its model's slot striped (`seriesTone`; `stripeDefs`
puts the pattern in the chart's own svg, painted by inline style). Other is
never striped. The slots are the `--series-1..5` tokens, declared in all three
theme blocks and checked with the dataviz palette validator on both surfaces:
change one only by re-running it. No series wears a status color, the single-hue
charts wear brand or ink and never a series color, and text is always ink.
The mishap severities (hazard low to critical, impact near-miss to severe)
share four distinct hues, `--sev-1..4` (blue, gold, orange, magenta; `sevTone`,
through `hazardTone` and `impactTone`), never a one-hue ramp: the owner asked
for levels told apart at a glance. They are checked as a categorical set with
the palette validator (`--pairs all`) on both surfaces of each theme, every
mark carries its level's label beside the color, a level keeps its hue on
every chart, tile, filter and row of the Mishaps screen, and the unrated
reports wear Other's neutral. A readout key takes only the tones
`static/charts.js`'s `TONE` allows, so a new tone class is added there too
(`TestMishapsCharts_ReadoutKeysTakeTheHazardTones`).
Every href a chart primitive renders goes through `safeHref` (a same-origin
path or an in-page `#anchor`, escaped; anything else renders as text).

A task or plan step prints its state through one vocabulary
(`internal/console/taskwords.go`): `wordFor` maps a row's facts (status, gate,
open blockers, claim) to ready, in progress, blocked, waiting on <who>, claim
lapsed, unclaimed, done or dropped, each with one tone ("waiting on" has two:
amber when `core.GateWhoMatches` finds the owner among the who, else neutral);
`taskBadge` and `taskChip` render it. No template prints a task's stored status as a label
(`TestRwTemplatesPrintNoRawTaskStatus`), and "in progress" is
`core.Task.ClaimLive`'s alone. A relative time a template shows is `agoTime`
(a `<time data-clock="title">` whose UTC title shell.js turns into the
browser's local time); a task claim is a claim, never a lock.

A status color has one meaning, decided in one place: `console.css`'s STATUS
ROLES table gives every `data-word`, `data-pill` and tone class one of the
`--role-*` colors (`wait` amber: it waits on the owner; `count` coral: a count
the owner acts on; `good` green; `broken` red; `active` indigo; `plain`). A new
status word takes its role there or `TestColorRoles_EveryStatusWordHasOneRole`
fails. A rule that wants amber or coral reads `--role-wait` or `--role-count`,
never `--warn` or `--pop`, and says in `crAmber` or `crCoral`
(`color_roles_test.go`) what waits; anything else is neutral or `--brand`. A
solid mark with no text in it (a square, a bar, a dot) takes
`--role-wait-mark` or `--role-good-mark`: brighter than the text shade in the
light theme, at 3:1 on the page. A page sets no width of its own: `.main` is
`--content-max` wide on every screen, so every title stands at one left edge,
and a page that is read caps its own block at `--content-read`. A
memory's kind is `memKind`: a colored dot and the word, never a chip.

The console's words are one table, `internal/console/words.go`: one name for
each idea a label says, its sentence, and the names it replaced. A label
that explains a canon word draws it with `{{term "reached"}}` (the word as
the kit's hint, so no script of its own); the docs glossary's "Words the
console uses" is generated from the table (`cmd/docsgen`, `console-words`);
and `words_test.go` refuses a retired name in a template's shown text, in a
Go string of the package and, for the names the table marks, in `docs-src/`.
Labels only: keys, routes, event kinds, tool names and the CLI keep their
words. A list with nothing in it draws the shared empty state
(`templates/empty_shared.html`; `emptyStates` and `emptyFor` in `kit.go`):
what appears here and how it gets here, a prompt for the agent where one
helps, and never the name of the tool that fills it.

What a gate holds and what a task unblocks are counted through the whole
chain, by one pass over one read, never a query per row
(`internal/plans/graph.go`, `internal/console/plan_graph.go`).
`plans.BuildGraph` is pure: steps and edges in; the layers, what can start
now, each task's whole-chain count, each gate's holds, the longest chain left
and the ready steps with no dependency path between them out. Its input is
one statement through the request's handle (`store.PlanGraph` for a plan,
`store.PlanGraphs` for many, `store.TaskGraph` for a set of tasks), so a
locked project is absent from the walk itself. A console surface asks
`planGraphsOf` (or `planGraphOf`) and then `graph(project, slug)`, or
`waitingBehind` for tasks that are no one plan. The pass never says two steps
are safe to run together, since a task records no files: the words are "no
dependency between them". `TestPgQueries_OneReadAndNonePerRow` and
`TestPgQueries_NowReadsItsReadyRowsOnce` count the statements. The ready lane
has an order of its own (`internal/console/ready.go`): a plan's last step,
stalled plans, what unblocks most, then age. The agents' queue
(`store.ReadyTasks`) stays oldest first; never reorder it for a screen.

What a plan says of itself has one author, `plans.AnswerFor`
(`internal/plans/answer.go`): one short text over the graph ("2 steps can start
now. No dependency between them."), the same on the card, the plan's page, the
reading panel and in the JSON. Reword it there, with a row in
`TestAnswerFor_Cases`, never in a template. `plans.Pace` states what closed and
in how long, and never a date to come. One function builds a card too,
`planCardOf`, for the board, a project's tab and the plan's page; its rows'
columns are the graph's (`plans.GraphFacts.Column`).

What a plan waits on the owner for is one list, `planGraphs.waitsOnOwner`: the
plan's approval, the gates that name the owner, proposed steps, loose claims.
The plan page's **Waits on you** draws it and `planStateOf` puts a plan under
Needs you exactly when it is not empty; a gate on somebody else is not in it
(`TestPlanWaits_TheHeadAndTheBoardSayTheSame`). A new way to wait goes into the
list, with a link to the place where it is acted on. What a gate holds is
counted as the answer counts it (steps and tasks elsewhere apart, no gate:
`TestPlanHolds_TheAnswerTheHeadAndTheRowAgree`).

Every form that clears a gate posts `mark` (`store.GateMark`, a hash of who,
what and decision), and the note field's id carries it. The store compares it
inside the clearing's transaction (`TaskGateClear.Mark`, `ErrTaskGateChanged`),
never a handler before it: an answer reaches only the question it was typed
under (`tasks_gatemark_test.go`).

The sidebar is six places (Home, Work, Diary, Agents, Library, System), and
`places` in `internal/console/places.go` is the one spot that says which screen
is in which, in what order: the sidebar, the phone's drawer, the `g` keys,
Help's Keys, the palette, the level cards and both tables of the guide take it
from there, and merging two screens is a change to their entries in
`screens.go` and to one line of it. The rule for what follows: a feature that
needs the owner adds a kind of item to Home, and a feature that shows work adds
a part to Work. Neither adds a sidebar row or a counted badge. A level only
removes rows, `Service.offered` is the one rule for the screens only some
deployments have, and a request that waits is reachable at every level because
Home lists it and its page answers, so no screen joins the sidebar for it. The
page's place is open in the HTML the server sends, the other lists are in it
`hidden`, and no open state is stored. `places_test.go` holds the map, the
guide's copy of it and the row counts that fit a 900px window.

A sidebar number is one of three kinds, never a total (`screens.go`'s
`badgeKind`), and only the first asks. The one queue is Home's: everything an
agent or a plan waits on the owner for, a pill drawn only while non-zero, which
lights the collapsed rail's dot and the phone bar's menu button. A tend
(Review, Mishaps) is housekeeping: its own number on its own row, drawn
quietly only while non-zero, and it lights nothing. The one pulse (Agents) is
drawn at every value. `ownerneeds.Kinds` is the table of what blocks,
`homeKinds` (`inbox.go`) names each kind's lane, and Home's head counts the
blocking rows alone, both lanes added up, in words that are neither lane's
("12 need you"), so the head is the badge (`TestNcHead_IsTheLanesAndTheBadge`,
`TestNcBadges_KindsFollowTheTable`, `TestPlaces_OnlyHomeIsCounted`). A new kind
that waits on the owner goes in that table, never on one surface.
The badge counts what Home's matching rows count, from the same rows, with the predicates of `internal/ownerneeds` (`GateOpen`,
`LooseClaim`, `PlanAwaits`; `console.go` names them beside `navCounts`), whose
`Reader.Count` is the count itself, through the request's handle, one kind at
a time: a read that fails costs its kind, never the page. A new badge names its kind
(`TestSbBadges_EveryBadgeHasAKindAndAField`), and
`TestSbQueues_EqualTheNeedsModel` holds the two surfaces equal. Warrants
waiting for a signature are counted over `store.WarrantsAwaitingSignature` and
its predicate `store.Warrant.AwaitsSignature`
(`TestWr6Needs_TheBadgeEqualsTheItem`); the owner briefing's `WARRANTS` line
(`internal/retrieve/warrants.go`) counts the same read through the caller's
view.

What waits on the owner is one model, `internal/needs`: each waiting thing is
an `Item` with a stable id (kind, a colon, the thing's id), who asks, since
when, whether it blocks, the evidence, the decisions with the proof each
route takes today (`DecisionsFor`: none, the owner's hands, a passkey, the
approver key) and a content hash over what it shows and, by digest, the
whole stored thing a decision acts on (`Seal`, RFC 8785 through `jcs`; a
gate's item also carries `store.GateMark`, which a clearing already
enforces). A fact that shows less than the stored value carries its digest
(`Fact.Sum`; `Cut` and `Altered` say why), and a kind whose decision writes
or grants more than its evidence names carries a `sum` fact (`heldSum`,
`accessSum`, `lockSum`, `conversationSum`, a plan note's content hash): the
comment above them in `reader.go` says, kind by kind, what the hash covers
and what stays outside, and a new stored member a decision acts on goes
into its sum. `Reader.One` builds one item with the list's hash and its
`Detail`, read for it alone; a detail fact is bound (a function of what the
hash covers through a digest, checked where the thing is read again) or
`Live`, and `ndDetail` in `detail_test.go` is the table of which. What comes
from outside the database (the approval service's facts, the held diff, a
note's file) reaches `needs` through `Outside`, which the console fills
(`needsOutside`). `List` takes a fixed number of statements and never reads
`Outside`. The count stays `ownerneeds.Reader.Count`, which builds no
evidence because every page reads it; `needs` reads the same rows through the
same predicates, and `TestList_TheCountIsTheBlockingItems` holds the count
equal to the blocking items over every kind. The package names things and
decisions, never an address: `internal/console/needs_items.go` maps an item to
its screen (`needScreen`) and a decision to its route (`needPost`), Home's
rows are views of the items (`homeRows`), and `GET /console/needs` and `GET /console/needs/{id}` answer them as JSON through the request's handle.
A new kind is added in `needs` with its evidence and its row in `DecisionsFor`,
then its screen and route, then its row in `needs_proof_test.go`, which holds
every proof to how `console.go` registers the route; a kind that counts also
goes into `ownerneeds.Kinds`, with its read in `Reader.Count`. An agent's own words are a `Fact` with `Words` set: plain text, one line,
bounded.

What a paired phone does with a decision is one table, `needs.PhoneRows`, which
`DecisionsFor` puts on its decisions (`Phone`, `Params`, `Bind`) outside the hash
and the JSON: a new decision gets its row there, and one without a row is the
page's. A phone draws what it signs from bytes it hashes itself: `Item.Sealed`
(what `Seal` hashes), `approval.CanonicalFacts` for an access request, and
`needs.SealProposal` for a proposal, so a new member of `approval.Facts` goes
into `CanonicalFacts` under a new version of its form. `digestOf` stays the
digest every other proof binds. The vectors a phone is tested against are
generated from this code (`internal/phonemsg/testdata/vectors`, its README has
the command), and phones in use hold the forms they state. The phone app's
`android/core` tests read those same files, so a changed form and a new vector
file both fail them until the app reads it.

That something began to wait is told outside the page by `internal/notify`
alone, to a consumer that resumes from the last id it saw; its package comment
is the contract. It compares the items with the log's own `need.began` and
`need.ended` rows, which alternate per item (`events.Recorder.RecordNeed`), and
takes an event only as the reason to look (`Recorder.Wake`, which loses none).
So a new kind that counts signals by being in `ownerneeds.Kinds`, and gets its
row in `wkKinds` (`notify_test.go`). If its thing can wait again under the id it
had, say in `endsWait` which events end its wait, or a settling and a new wait
between two looks are one. A new report of a failed read in
`needs.Reader.List` goes on one side of `costsNoItem`. A signal is an id, a kind,
an item's id and a time: never add a field, a project least of all. The two kinds
of row are never published, and the reads of `internal/events` that walk the log
without naming their kinds leave them out (`needKinds`): a new one does too.

`internal/push` is its consumer to the outside, and its package comment is the
contract. The message has four members and one length for every kind: never add a
member without a new `v`, and never let one be longer. An endpoint is a secret:
no log line, no event and no page shows more of it than `Registration.Host`, so
never log an error of `net/http` there (it quotes the URL) or the push service's
answer, and never put a `push.Subscription`, `push.Registration` or
`store.PhonePush` in an answer, an event or a page: what is shown is a
`push.State`. The registrations are the `phone_push` rows (migration 083), one a
phone and only an active phone's. A row ends in the transaction that revokes its
phone (`endPhoneAccessTx`), a restore keeps today's (`keptTables`) and a merge
brings none. A registration that a phone replaces keeps its cursor and gets a new
id, and every write about a push names that id, so an answer about the old
address changes nothing about the new one. Whatever registers or revokes a phone
calls `Worker.Changed`. The key pair the endpoints were made for
(`<data_dir>/push/vapid.pem`) is made when a phone first asks for it, never
exported and never moved by a restore: another one makes every endpoint useless
(403, `register-again`) until its phone registers again.

Home's badge is the one number for what waits on the owner, and
it is said in four more places, each from that count and none with one of its
own (`internal/console/attention.go`): the tab's title and icon
(`navigation.js`'s `waitingNow`), the toast and the notification
(`static/attention.js`, from the counts frame's `needs`), and the owner
briefing's `NEEDS YOU` line (`internal/retrieve/needsyou.go`, which leaves the
warrants to their own line). A new kind goes into `ownerneeds.Kinds` too, with
its words in `attention.js`'s `ASKS` and in `needsYouWords`
(`TestAttention_EveryKindHasItsWordsAndItsScreen`,
`TestNeedsYouWords_CoverEveryKind`). Fixed words and numbers only: the frame
carries no name, title or project. Only `tabTitle` writes `document.title`;
whatever wants the page's name asks `SeamConsole.title()`, which never holds
the count. A hidden tab holds no stream and no long poll. One hidden tab of a
browser, by the Web Lock `seamless-watch`, may ask `GET
/console/events?feed=counts` once a minute, a request that ends, and only
while no console tab is in sight; it stops when signed out, and must stay on
that path, which the updater's activity count leaves out
(`cmd/seamlessd/activity.go`).

Home (`homePath`, `/console/`) is that model drawn as a deck and decided in
place, at every level, and the console's first screen: one open card, the
first of everything that waits, with the next few under it
(`internal/console/home_deck.go`), and beside it the day
(`home_today.go`: what moved in the since view's span, who runs, what can
start, read from the models that say the same elsewhere). The order is the
page's point and lives in one place (`homeRanker.of`, `homeRankBefore`,
`TestHomeDeck_TheOrder`): what an agent waits on now, what ends by itself,
what was touched lately and frees the most, and what nobody touched last.
The open card leads with what is asked or the one sentence that decides it
(`homeDeckAsk`, `TestHomeDeck_EveryCardLeadsWithItsAsk`), never with a table
of fields, and is drawn whole: the first of what the decision rests on, and
the rest under one fold (`homeDeckFold`), with nothing cut by a height and
nothing that scrolls inside it. Not now is a link and no write: the address
carries what is set aside (`?later=`, `?card=`), so the browser's Back takes
it back, and the browser's session storage restores it
once the document is read whole (a page script that calls `SeamConsole.load`
from its start, while the document is still loading, ends its own life: the
in-place client does not yet name the page's scripts in what it asks).
The whole queue, in its lanes and decided in the same way, is
`/console/inbox` (`internal/console/inbox.go`, `homeQueuePage`); one item is
at `/console/inbox/{id}` (`homeItemHref`). A long lane is grouped by project
(`homeGroups`). What stands around Home (the getting-started path, the health
line) is `home_frame.go`'s, and nothing that only describes the system is
drawn on it: the events are Now's, the vitals and the star chart the
Knowledge sky's (`TestHomeFrame_IsTheSamePageAtEveryLevel`). `homePath` is also what `safeNext`
answers for an address it refuses, so a route with a page of its own to fall
back on asks `nextAddress`, which tells the two apart
(`TestHomeReturn_EveryRouteComesBackToHome`). Home decides nothing itself: it has no POST
route, and never gets one. Each button posts to the item's own route
(`needPost`), with `home_item`, `home_hash` and, from the queue, `home_next`,
from the deck, `home_deck`; `fromHome`, inside `post()`, reads the item again
and refuses a post whose hash is no longer the item's, then answers the
handler's redirect as Home's (`homeLanding`: the queue's next item after a
notice, the item itself after an error; `homeDeckLanding`: the deck again,
with what the decision set free). A kind whose route compares inside its
own write is named in `homeBoundInWrite`; a decision that takes a passkey or an
approver's key stays a link to the item's page (`homeDecisions`). The number
beside the card and in the queue's head is the queue's blocking rows and
equals every other count (`TestHome_TheHeadIsTheOneCount`). Both pages' keys
are registered in `static/inbox.js`, which adds no key listener; the deck and
the rail are held (`data-live-skip`) while they are aimed at, so a catch-up
after a hold is a whole redraw, never a live one: a live morph skips what the
server already said, and it said the rows while they were held. An answer
belongs to the item it was written on: its field carries that item
(`data-home-for`), and a field found on another item is emptied (`ownAnswers`),
because two gates that ask the same thing share a field name and a redraw
keeps a field by its name. What was typed is a draft of its item, held by the
page's life alone (`drafts`), never stored, and put back when the item is
drawn again. A decision
sent from the card leaves the focus on the card that took its place, never on
one of its buttons, and a card a refresh put first rests the keys a moment. `scripts/console-review/home-walk.mjs`
is the browser check: the deck's Not now, its way back and a card picked from
under the open one; then, on the queue, every blocking item by keyboard, the
briefing's ways to a row and back, and the live refresh under a half-typed
answer.

Above the queue, until the `welcomed` flag of the `console_level` row is set, is
the getting-started path (`internal/console/firstrun.go`): five lines, each
ticked by one stored fact, then the level and one line for each feature of the
registry. A new line reads one indexed statement and says what it waits for
while its fact is missing; it never guesses. The three extra reads
(`store/health_firstrun.go`) are made only while the path shows
(`TestFirstRun_HiddenItReadsNothing`), a page load writes nothing, and the
console runs none of the commands it offers to copy. `docs-src/quickstart.md`
tells the same five lines in the same words
(`TestFirstRun_TheQuickstartTellsTheSameFiveLines`), and
`scripts/console-review/firstrun-walk.mjs` is the browser check.

With no item named the queue's pane is the owner's briefing
(`internal/console/inbox_brief.go`), and no row is selected. `diary.Briefing`
composes the sentences from facts handed to it and reads nothing; the screen
hands it the models that say the same things elsewhere: what moved from the
since view (`sinceView.told`, so a plan's sentence and its line on Plans are
one read over one span), what waits from the rail's own items, who works and
what can start from `nowWork`. Do not give it a read of its own for something
one of these already says. Every plan's words come from `sinceText`, which
`SinceLine` words too. The page draws those facts and keeps the sentences for
the JSON answer (`Says`): the plans that moved are Home's own rows
(`homeMovedRows`), what waits longest is the rail's items
(`homeBriefWaitsOf`), a plan that stalled is the same row
(`homeBriefStalledOf`), and only what no row says stays a sentence (`Lines`).
The sentences carry no usage figure, so they are there
with the Diary off (`TestHomeBrief_TellsWithTheDiaryOff`); yesterday's figures
are `diaryTook`'s, behind the switch. The way back to the briefing is the
rail's `a[data-lib-rest]`, which `library.js` swaps in as it does a row and
`inbox.js`'s Esc presses.

A section that is most of its page is lazy, as the Knowledge sky's chart is
(`internal/console/sky_page.go`, `static/sky.js`): the page answers with the
section's frame, whose `data-live-v` is `none`; its script asks for the section
(`?part=`) after the first paint, once it is near the viewport or used, never
while it is folded, and morphs it in; the frame keeps the section's shape, so
nothing below it moves, and holds a link that draws the page whole for a
browser that runs no script. A live refresh of a page that holds the frame is
answered with the frame drawn against it, so an answer that crosses the
section's arrival does not apply (`TestSkyPage_RefreshOfAFrameStaysAFrame`).

"Since you caught up" is one stamp for the whole console
(`internal/console/since.go`, `store/last_seen.go`: one `settings` key, as the
mishaps-reviewed stamp is). Only `POST /console/since` moves it (**Caught
up**, the owner's hands), and never back; no page load writes it and no
browser keeps one. A press marks what its page showed: a page with the button
takes its view from `sinceShown` before it reads anything else, and its form
posts `at`, the newest counted record's moment (`sinceView.Shown`); the stamp
moves to now, or to the first thing recorded after `at`
(`store.FirstCountedAfter`), which so stays new. A new source of the six
counts goes into `sinceCounted` too. A page reaches what moved as `$.Since` (`pageData.Since`,
set for every page): the stamp is one settings read and what moved is read
once per request, the first time a template asks, through the request's
handle (`TestSince_OneReadAndNonePerRow`), without what the owner did last
themselves (`diary.Changes.News`). A row or a card gets its mark by
going through the view at its call site (`{{template "task-row" ($.Since.Task
.)}}`, `$.Since.Card`, `$.Since.Project`): the wrapper answers `SinceNew` or
`Since`, and the same row handed over as it is answers nothing, so a surface
that does not ask draws as before. Never put a moment of the render in the
markup (a hidden field with the time the page was drawn): it changes with
every render, so every live refresh would write
(`TestSince_TwoRendersAreTheSameBytes`); `at` is a record's moment for that
reason.

A confirmation asks in the page, never through a native `confirm()`: give the
submit button `data-confirm="<what happens>"` (and `data-confirm-label`, the
armed button's word, "Confirm" when absent), and `shell.js` arms it on the
first press and posts on the second. Without script the form posts on the
first press, so a route behind a confirm must still be safe to call. No
template calls `confirm()` (`TestSwNoNativeConfirm`). The second press posts
only the form, address and fields the first one armed: a refresh that changes
them disarms the button, so a row with a confirm carries a stable id.

A decision follows one contract (`internal/console/follow.go`). One that can
be taken back takes no confirm: its handler names what was decided in the
notice and calls `offerUndo` with the POST that takes it back, a route
registered through `post()`. The in-place clients read that from the answer
(`X-Seam-Undo`; `navigation.js`, and `panel.js` in the reading panel) and the
toast offers Undo for as long as a toast with an action stays; a request
without script gets no header, and its notice says where the undo is. Whether
a decision can be taken back is its domain's judgement, never the console's
(`gardener.CanUndoResolution`). One that cannot be taken back carries
`data-confirm` on every screen that draws it (Release claim: the store tells
the holder and nothing claims for a session again). After a decision the
focus goes to the row that took the decided row's place, never to `body`
(`library.js`), and a decision key acts only on the row in focus
(`rowHasFocus`). There is one toast and one owner of it, `navigation.js`: an
owner's act calls `SeamConsole.flash(message, tone, action)`, which shows at
once, and an event calls `SeamConsole.tell({text, href, label})`, which waits
while a toast is up, so it never takes an Undo away. No other script and no
template writes `#live-toast` (`decide_contract_test.go`,
`toast_owner_test.go`).

A live morph moves a keyed element that changed its place and never builds it
again (`morph_moves_test.go`): what is typed in it, open in it or in focus goes
along. So an id names one thing for as long as it is on the page, and a
question that changed gets a new one.


An item link reads in place: a plain click on a link to a memory, note, task,
plan, session, event or trial opens its `?peek=1` fragment in one panel over
the page (`static/panel.js`, `window.SeamPanel`), which sits outside `.main`,
so a live morph never touches it and the page behind is never reloaded. A
modified click, or a link from outside the console, opens the item's own
page. A link that must navigate carries `data-no-panel`. A script that
handles an item link in place loads before panel.js (layout.html's script
order) and calls `preventDefault`; one that closes something on Esc is a
scope (`SeamKeys.scope`, below), so one Esc closes only the innermost thing. A new `?peek=1`
kind gets a decision in panel.js's `ITEM` (`TestPnReadsTheItemKindsOnly`),
and its fragment's root names its project in `data-panel-project`.

Memories and notes are one list (`library_list.go`, `/console/library`), and
`templates/library_shared.html` is the one place its controls and rows are
drawn: for the screen, and with `libFixed` for a project's two tabs. The old
list addresses answer JSON as they did and lead there (`libraryMoved`). One
memory and one note are drawn by one template each (`library_item.html`, in
item_shared.html's `item-sheet`), in the panel and on their own page: `$.Panel`
leaves out what only a page has, and nothing else tells the two apart
(`TestItThePanelAndThePageAreOneSheet`).

A decision over selected rows is one decision (`library_decide.go`). A row's
box posts the item's id and the hash of what the page drew; the files are
locked together (`files.Manager.MutatePaths`), every item is read
again under the lock, and one that changed, one the decision does not fit or
one a project's isolation holds refuses all of them with its reason, before
anything is written. A write that fails puts back the ones before it. A new
decision over many rows is a case there with its inverse, never a loop of
posts. An Undo that would take something out of an isolated project is
allowed only for the move the event log records.

Help comes from the registries and the binary (`help.go`). A screen's
registry entry carries its `Purpose` (at most two sentences, the first of
which stands alone), its `Doc` (`"reference/console#mishaps"`, its section of
the guide) and its `Words` (glossary terms): the (i) is `{{about "mishaps"}}`,
and Help's This screen tab, the palette and the Experience cards read the same
fields, so a purpose is written nowhere else (`TestHelpRegistry_*`). The guide
is the pages `docs-src/docssrc.go` embeds, served at `/console/help/<page>`,
`?s=<anchor>` for one section; link one with `{{guide "guides/peer-auth#requests"}}`,
never the website, and add a page there only when something links it
(`TestHelpPages_*` render every page and hold its links and anchors). Help's
script and stylesheet load when it opens: a page carries the opener alone. No
link leads into a screen the level hides without the level's name
(`aboveLevel`, `TestHelpLevels_NoUnlabeledLinkIntoAHiddenScreen`), and the
palette names every hidden place (`hiddenPlaces`).

Keys go through one registry (`static/keys.js`, `window.SeamKeys`): a
page-level key is a `register({key, scope, label, when, page, run})` call,
never a `keydown` listener (`TestKeys_OneListenerReadsThePageKeys` lists the
widgets that keep their own), and whatever holds the keyboard while open is a
`scope({name, rank, kind, isOpen, close})`. Help's Keys tab and the palette's
Actions are drawn from the registry; a new key is added to
`TestKeys_TheSheetIsTheRegistry` and the reference page's Keyboard table. How
a new screen gets the row keys (`static/rows.js`):

1. Mark the list `data-rows`, and each row `data-row` with a stable `id` (a
   live refresh keeps the row and its focus by it).
2. Give a row that is not a link `tabindex="-1"`: the focus is the row's own
   (its ring is `:focus-visible`), or its `a[data-list-row]`, or its `summary`.
3. Enter reads the row's own link in place (the row itself, or its
   `a[data-list-row]`), else its `data-href`, else its first link; a row inside
   a row is its child (Right goes in, Left comes out).
4. A decision is the row's own `<button data-row-key="a|x|r|s"
   aria-keyshortcuts="...">` in a POST form; keep its `data-confirm`. No gate is
   cleared by one stray key: while the form's `note` is empty the key puts the
   caret there, and a gate drawn with no `note` asks as a Confirm does.
5. Nothing else: no script, no class. `c` copies the row's first `.copy-btn`,
   and `z` presses the toast's button.

An agent is drawn once, and called live once (plan:console-next S3):

- **The row and the card.** Every screen that lists agent sessions draws the
  block `agent-row` (`templates/agent_shared.html`, parsed for
  `agentRowPages`) from an `agentRow`, which `Service.agentRows` makes from
  the sessions a screen read, and `nowAgentVM.Row` from Now's model. Now draws
  the same model as `agent-card`: the row's facts (through the shared blocks
  `agent-when`, `agent-said` and `agent-claims`), then how the agent stands
  (`nowAgentVM.beat`: waits on you, blocked, working or quiet), its last
  interactions (`nowDid`, the Interactions feed's own rows) and its hour
  (`paceStrip`). A page that only reads (the Board) passes no `back`, and its
  rows carry no form. Add a fact to the row there, never to one screen's copy.
- **The face.** An agent has one avatar on every screen (`agent_face.go`; the
  blocks `agent-face` and `agent-face-sm`, whose look is the core's
  `.bd-avatar`): a pixel portrait (`internal/face`, twelve pixels a side) on a
  tile of one of the five identity colors. The face is a number stored on the
  session (`core.Session.Face`, migration 085): `store.CreateSession` chooses
  it once, unlike the faces of the sessions open then (`face.Pick`, its random
  numbers drawn from the session's id, so a fixture seeded twice draws the
  same faces), and no write changes it; a move's child takes the face of the
  session it continues (`MoveApproveWith`); a session with none stored wears
  the one its id picks (`face.FromString`). Draw an agent with `bdFaceOf`, never an identity one
  screen computes. The image is `GET /console/static/f/<number>`, made on
  request and named with the drawing's version (`faceArt`), so it is cached as
  a static file is. A change to the art is looked at on the contact sheet:
  `FACE_SHEET=/abs/sheet.png go test -run TestSheet ./internal/face`. An
  avatar's size is a whole multiple of twelve (24, 36, 48px), so its pixels
  stay square.
- **The title.** `sessionHeadlines` (agent_row.go) is the one order of what a
  session is titled by: the task it holds, its first prompt, its own finding,
  the task it closed last, its name. A row, the session's page, its panel and
  the tab take it from there; the name is the chip that copies.
- **Live.** `core.Session.LiveAsOf` is the rule and `sessionLive` its SQL form;
  read a session's state with `store.SessionStateAt`, list the live ones with
  `store.LiveSessions` (no cap) and count with `store.TallySessions` or
  `LiveSessionCount`. Never count `status = 'active'` as live: an open session
  that is not live is `idle`, and says so.
- **A feed says a thing once.** `collapseRepeats` (activity.go) folds the rows
  that say the same sentence from the same session, with `feed-times`.

The shared parts of Settings and the lock screens are built once (UX 33):
`{{hint "..."}}` and `{{hintFor "<name>" "..."}}` put an explanation one hover
away instead of a paragraph (ids stay unique per page through render's pass,
`uniqueHintIDs`); `{{timeLeft .End}}` is a lease's time left, which `shell.js`
counts down; `templates/kit_shared.html` holds `source-chip` and `steps`; and
`console.css`'s "UX 33: Shared parts" section styles `.set-row`, `.set-switch`,
`.set-seg`, `.set-unit` and `.door`. A form whose switches, radios or selects
save at once carries `data-autosave`: `shell.js` submits it through the shared
POST path (navigation.js, never a fetch of its own), and the toast offers Undo
or Try again. A `data-autosave-note` on the form, or on the control's row, adds
its sentence after the toast's words (Features: "Agents see it from their next
session."). Its action must be a route registered through `post()`
(`TestKtAutosave_FormsPostToRegisteredRoutes`); a form with a typed value keeps
its Save bar.

A list screen is built from the list kit (UX 43, `console.css`'s "Board,
Warrants and Families on one kit" section) rather than from classes of its
own: `.kit-page` holds the `.mv2-bar` head and one `.kit-sec` card per
section; a card is a `.kit-head` (an `h2` with its icon, a `.kit-gloss`, and a
`.kit-count` or a control at the end) over `.kit-rows` of `.kit-row`
(`.kit-main` with `.kit-title` and `.kit-sub`, and `.kit-end` for badges, the
time and the row's action), with `.kit-empty`
for an empty section and `.kit-add` for an "add one" form at the card's foot.
A work list in groups is one `.kit-sec.is-list` of `.kit-group`s, each under a
`.kit-head.is-group`, with a `.kit-foot.is-bar` under them (Tasks); a card
that is itself an item of a list wears `.kit-head.is-item` (a plan's card).
Its controls are `.kit-select`, `.kit-input`, a labeled `.kit-filter` and the
`.kit-check` pill; a choice of two or three is a `.set-seg`, never a select.
Board, Warrants and Families are the examples.

A screen with a sidebar row names its feature in `screen.Feature`, and
Settings > Features links it from that feature's row (`withFeatureScreens`)
whenever the sidebar offers it, so a new optional screen needs no link of its
own there. A screen whose visibility the registry's feature gate cannot say
(Warrants needs peer_auth) is an entry of its own, named in its place and in
`Service.offered` (`places.go`).

Settings is one list of sections (`settingsSections`,
`settings_sections.go`), and System, Privacy, Families, Devices and Approvers
are sections with a page of their own (`settings_frame.go`): each keeps its
handler, its template, its files, its POST routes, its ceremonies and its
level, and is drawn beside the list at `/console/settings?s=<id>`. Its old
address opens it with its query (`sectionAddress`) and still answers JSON
itself, and the pages below that address stay there. A new part of the setup
is a section, never a sidebar row: one entry (with a `Path` when it has a page
of its own, then `framedPage` and the frame's three template calls), one state
word for the list (`settingsSectionStates`), and `hasSection` when only some
deployments have it. `mergedScreens` (`screens.go`) keeps the name and level of
a screen that is part of another now. `partsInTrouble` (`system_trouble.go`)
is what the list and Home's health line say of the server; a part that
System's page can mark as needing attention goes in both
(`TestPartsInTrouble_AreWhatSystemMarks`), in one wording (`hookFailedWords`
is the hooks' on both, and `hookCost` says what the failed calls may have cost
an agent, by hook; both count calls, `store.HookFailuresSince`, never
`hook.error` events, of which one call leaves several). Home says a thing once (`homeSaidOnce`): backups in
trouble are the health line's, a backup that is only due is the upkeep
line's.

What a screen reader is told is markup, and `internal/console/a11y_test.go`
holds it for Home, the Knowledge sky, Plans, Tasks, a project's page and the
Diary: one `main`, one `h1`, a name on every `nav` and `aside`, a heading for every group
and every card with no level skipped, and a project's tabs as a tablist. The
sidebar link of the page shown carries `aria-current="page"`
(`navEntry.Current`); the links the event stream sends for their badges never
do, and `navigation.js` takes the state from a patch's nav alone
(`syncCurrent`, which writes only a change). A banner is drawn inside
`#banner-slot` and a notice inside `#flash-slot` (layout.html): both are always
in the page and keyed, so nothing unkeyed ever stands ahead of a page's root,
which a morph would then build again. A layer over the page (Help,
the phone drawer) makes what is behind it inert with `shell.js`'s `hold` and
keeps Tab inside; a morph leaves `inert` alone. The one line a live refresh
says aloud is the count of what waits, by `sayWaiting`, in `#live-say`. A
kind's name written as text takes the kind's ink (`--k-<kind>-ink`, carried as
`--lib-item-ink`), never its hue. Under `pointer: coarse` the controls named in
`console.css`'s Touch block are 44px and a field's text is 16px: a new
standalone control joins that list.

### The health ledger (`internal/console/ledger.go`, `internal/store/ledger_causes.go`)

The head of Review is the causes: why stored knowledge is not doing its
job, each a count and one decision, each count opening the rows it counts. It
replaced the Retrieval screen and reach as a headline. The ledger itself
decides nothing and draws no button.

- **One source a cause.** A cause a gardener pass computes (finished, quiet,
  duplicates) is counted from that pass's pending proposals, by the reason
  Review groups them under (`reviewReasonOf`): never a second predicate beside
  the queue. Its words say it is a suggestion: the memories going stale are
  Home's line, which opens the Library's going-stale list.
- **A proposed cause is said once, as its group.** The group's head in the
  queue is the cause's count and its one decision, in the group's own form
  (`rd-<reason>`), which names the rows shown and keeps the group's confirm
  and its one Undo. The ledger does not draw it a second time (`inQueue`); it
  draws it only while a link has narrowed the rail so that the group is not on
  the page, and then as a link to the group, never as a button outside the
  form.
- **A computed cause has one reader in `internal/store`**: one statement,
  windowed over an index (`idx_sessions_project`, `idx_events_kind`), whatever
  the number of memories, with its query plan pinned by
  `TestLedgerCauses_QueryPlans`. The head is four statements, after the three
  that read the flows below; what is dearer
  (a cause's rows, Retrieval's charts) is read only when the address asks
  (`?cause=`, `?charts=1`), and `ledgerQS` carries that through the rail.
- **Not checked is not zero.** A cause no pass looks for (duplicates without
  embeddings; all three while suggestions are off) says so, once, in the line
  under the lead (`ledgerView.Unchecked`); the head's status line then drops
  its own "dedup skipped" piece (`gardenerData.HeadLine`), which the JSON
  keeps. A cause at zero is not drawn.
- **The words of a search are data**: bounded and with secrets blanked
  (`ledgerQuery`) before they are shown or put in a prompt.
- **Whose session could have received a memory is the briefing's rule**, and is
  written once (`internal/retrieve/flows.go`): the parent, the siblings, the
  global scope, each through the isolation fence and the briefing knobs. The
  assembler asks it about one project; reach, passed over and waiting ask it
  about all at once (`retrieve.MemoryFlows`, over one `store.FamilyMap`), and
  the store's readers take the answer (`store.MemoryFlows`).
- **Reach has no target** (`ledger_reach.go`). It is a share of the memories
  that could have reached an agent, those a session in the window could have
  received (`store.ReachOver`), and every reach figure leads to the ledger. A
  new judged number names its next step or carries no judgment.

### Console stylesheets

The console's rules are one core file and one file per screen, in four cascade
layers (`internal/console/kit_styles.go`, `kit_styles_test.go`).

- **Where a screen's styles live.** `static/console.css` is the core, which
  every page links: the tokens, the base, the shell, the kit, and everything
  the reading panel can show on any page (the `peek_*` templates and the
  blocks they share). A rule only one screen uses is in
  `static/screen-<name>.css`. A rule two screens use stays in the core.
- **How a screen gets its file.** Create `static/screen-<name>.css` (it is
  embedded by name, like a `page-*.js`), add its route in `Register`, and link
  it from the screen's template with a `styles` block, which the layout draws
  in the head after the core, and the patch layout in its own:
  `{{define "styles"}}<link rel="stylesheet" href="{{static "screen-now.css"}}">{{end}}`.
  A load in place that lands on another screen adds the file the document
  lacks (`navigation.js`, `adoptStyles`), so no script of a screen needs to
  know about it. There is no build step: the file is served and versioned as
  it is.
- **Which layer.** Every file opens with `@layer tokens, legacy, kit, screen;`
  and every rule stands inside one of them; a later layer wins whatever the
  selectors weigh. `legacy` is every rule written before the kit, as it stood,
  the screens' moved rules too. A new rule for one screen goes in that
  screen's file inside `@layer screen`. A part two screens draw is a kit part:
  its rules go in the core's `@layer kit` and its markup in
  `templates/kit_shared.html`, with a comment that says what it is for, its
  variants and one example. So a rule belongs to the kit when a second screen
  would otherwise copy it; a screen's layer only places and sizes kit parts,
  and never redraws one. A part's model is a func of `kit_parts.go`, which
  refuses a variant the kit lacks, so a template mistake fails the render. A
  kit class keeps its look once screens use it: a new look is a new variant
  (`.kit-row.is-list`), never a change under the old name.
- **What layers change.** A rule outside every layer beats all four: write
  none (`TestStyles_EveryRuleStandsInALayer`). `!important` turns the order
  round, so it stays in `legacy` and its count only goes down. `@font-face`,
  `@property` and `@view-transition` are not ordered by layers and stand
  outside the blocks, in the core alone.
- **The guards read every file.** A test that reads "the stylesheet" reads
  `consoleCSS`, which in a test is every stylesheet in load order
  (`consoleStyles`): the core alone is `coreCSS`. A guard written against one
  file would stop seeing a screen the day its rules move.
- **Icons.** `{{icon "name"}}` draws `<svg class="ico ico-name"><use
  href=".../icons.svg?v=...#name"/></svg>`: the glyphs are symbols of
  `static/icons.svg`, one to a line, and a page carries no path. Add a glyph
  as a line of that file. Style the `.ico` (its size, its color through
  `color`, its `stroke-width`), never the shapes inside, which no selector
  reaches through a `<use>` (`TestIcon_NoRuleReachesInsideAnIcon`). A script
  that draws an icon the server did not (the Interactions client) keeps its
  own markup.

## Console budgets

What the console weighs and how it is drawn is held to numbers by tests in
`internal/console`, so growth is a decision a commit shows and never a side
effect: the stylesheet went from 92 KB to 802 KB in five months, and Mishaps
from 65 KB to 276 KB in 56 commits, with nothing to say so. Every ceiling and
every allowlist is in one file, `internal/console/budget_ceilings_test.go`,
and only goes down.

| Budget | Test | What it holds |
| --- | --- | --- |
| Static weight | `TestBudgetStaticWeight` | The bytes every page loads (the stylesheets and scripts the layout links, its page scripts among them), and the bytes under `static/` by kind: stylesheets, scripts, fonts, the rest. Fonts have a ceiling of their own and count in no other. |
| Page weight | `TestBudgetPages` | Each screen's first response, in bytes of HTML and in elements, over the review fixture (`demoseed -review`). The same rows hold the owner's scale (`demoseed -review -scale`), which takes too long to seed for the suite and is run by hand: `BUDGET_FIXTURE=scale go test -run TestBudgetPages -count=1 ./internal/console/`, when a step claims a win at scale and before every release (the first step of `scripts/release/README.md`). |
| Type size | `TestBudgetTypeSizes`, `TestType_*` | Text is 12px or larger and takes its size from the type scale (`var(--text-xs)` and up), which has eight: 12, 13, 14, 16, 22, 32, 36 and 52. No size is written out and none is under the floor; no template or script sets a font size. Weights are 400, 600 and 700, with 500 for Plex Mono and 560 for Fraunces. Every label, heading, state, kind and control is a word in sentence case; only a zone's name on the Privacy map is in capitals. Plex Mono is for ids, slugs, paths, commands and counts. |
| Color | `TestBudgetColorMix` | `color-mix()` outside the token definitions (the custom properties `:root` and the themes define), as distinct expressions and as uses. A rule takes a color token; a mix that is needed is defined once, on `:root`. |
| Motion | `TestMotion_NothingLoopsUnlessItSaysWhy`, `TestBudgetMotionLoopsOnlyShrink` | Nothing animates without end. The allowlist is empty and takes no new entry: an idle console draws nothing. |
| Entrance | `TestMotionEntrance_EverythingOnLoadEndsInTime` | What plays as a page loads ends within 250 ms, delays included, and no word fades in. Longer motion names the event it answers in `motionOnEvent`. |
| No other origin | `TestConsoleRequestsNoOtherOrigin` | No template or static file names a URL of another origin: the console loads nothing from a third party. |

- **Measuring.** `BUDGET_REPORT=1 go test -run TestBudget -count=1 -v
  ./internal/console/` prints every measured value as the line to paste into
  `budget_ceilings_test.go` (add `BUDGET_FIXTURE=scale` and `-run
  TestBudgetPages` for the scale columns).
- **Lowering a ceiling.** Make the thing smaller, run the report, paste the
  line. A ceiling left more than 2% above what it holds fails as stale (a
  small count is held exactly), so the room a step makes is taken away with
  it and cannot be filled again.
- **Raising a ceiling.** A step does it only when it must. It moves the number
  in the same commit as the growth, and that commit's message names the
  amount (the bytes, the elements, the count) and the reason, so the owner's
  review sees the increase. A ceiling is never raised to turn a red test
  green in a commit that says nothing about it, and the motion allowlist and
  the table of small type take a new entry only on the owner's decision.
- **Page measures move with the clock.** A fixture is anchored at the moment
  it is seeded, so a page has a few percent of room over its recorded measure
  (`budgetPageDriftPct`, and `budgetPageDrift` for the Diary). That is not
  room to grow into: a step that grows a page records the new measure. A row
  never measures a list over a rolling window, since what a fixture's last 24
  hours hold turns on the hour the test runs at (40 to 54 sessions over a
  week): the Sessions row is the all-time view, which lists the cap's 200
  rows at any hour.

Every console answer to a signed-in request also says how long its handler
took, in a `Server-Timing: handler;dur=<ms>` header
(`internal/console/servertiming.go`): the time from the handler's start to its
first byte, which for a page is the sign-in check, the queries and the
template. `Register`'s `handle` wraps every route in `serverTimed`, so a new
route is timed without knowing about it, and `auth` says which requests are
signed in: it calls `serverTimingSignedIn` where it passes a request on, with
the credential it already read. An answer to a request that is not signed in
carries no such header, and neither does a route registered outside `auth`
(the login and sign-in routes, the static files): another local account can
reach the port before sign-in, and a handler's time with nothing of the
network in it would be a timing oracle there
(`TestServerTiming_NothingForARequestThatIsNotSignedIn`). A new wrapper that
lets a request through without `auth` does not call `serverTimingSignedIn`
unless it has checked the same credential. A handler that streams must still
find `http.Flusher` on its writer
(`TestServerTiming_TheWriterKeepsWhatItCouldDo`).
