# Console

> The read-mostly observability UI at /console - the complete list of what it can change, how sign-in works, the three experience levels, and what each page shows.

The console is the owner's window onto a system whose actual clients are agents.
It is `html/template` plus vanilla JS plus SSE, served by `internal/console` from
the same binary as everything else - no node, no npm, no React, no build step. It
is not how Seamless is driven; it is how you watch it.

Every file a console page loads comes from that binary too: the stylesheet, the
scripts, the icons and the typefaces (Fraunces, Instrument Sans and IBM Plex
Mono, under the SIL Open Font License). The console's own files name no other
host, so it draws the same with no network. A link to this documentation opens
it in the console ([Help](#help)), or, for a page that is not in the binary,
the website, and only when you click it. An image in text an agent wrote (a memory, a note, a
task body, a session's findings) is shown as a link too: nothing is fetched
until you click it.

The console's own words use no double hyphen and no em or en dash. A title an
agent wrote (a plan's, a task's, a note's, a trial's) shows its " -- " as a
colon wherever the console draws it. That is display only: the stored title,
what a copy button copies, the JSON answers and every body keep what the agent
wrote, so a command such as `git checkout -- path` in a body stays intact.

## What the console can change

The console is **read-mostly**. That is a design claim, so here is the whole
list - every write it is capable of, taken from the `POST` routes in
`internal/console/console.go`. There are no others. A few of those routes write
nothing, and their rows say so.

| Action | Route | Effect |
|---|---|---|
| Archive a memory | `POST /console/memories/{id}/archive` | Routes through `lifecycle.Archive`: the memory is stamped invalid and leaves briefings, recall and every index. Its file stays on disk with a line saying when it was archived, its history stays readable here, and **Restore a memory** brings it back. Records `memory.archived` with `by: console`. Returns to the Memories list or the memory's own page `next=` names, its filters kept; any other `next` returns to the plain list. An archived memory is left as it is. |
| Restore a memory | `POST /console/memories/{id}/restore` | Routes through `lifecycle.Restore`, under the file's lock: an archived memory, or a superseded one that nothing active replaced, comes back into briefings, recall and the indexes, and the line its retirement added to the body comes off. Refused (409), with nothing written, while a memory that replaced it is still active (the answer names that memory when you can read it), and while [Held writes](#held) holds it: with write screening on, its file is quarantined or the review flagged it, and, whenever the held queue is served, an agent's change to it waits there. An active memory is left as it is. Records `memory.written` with `restored`. Returns to the memory's own page `next=` names, its filters kept. |
| Confirm a memory's content | `POST /console/held/memories/{id}/confirm` | Only with [write screening](#held) on: **Confirm this content** on a memory's own page, offered while [tool-time rules](#optional-features) are on too for an active memory with a refuse trigger whose content you have not confirmed. `digest=` the fingerprint of the content the page showed. Under the file's lock, stamps the memory owner-confirmed as it reads now (`owner_confirmations.via` `page`) and marks it safe, as **Mark safe** does, so its refuse triggers refuse; records `corpus.confirmed` with `via: page`. Refused (409, nothing recorded) when the memory changed after the page showed it, is no longer active, or is quarantined as changed outside Seamless (**Accept** on Held writes confirms that). Refused from an agent's process and from a paired device. Returns to the memory's own page `next=` names. |
| Delete a note | `POST /console/notes/{id}/delete` | What `notes_delete` does, under the file's lock: the note's file and its index rows go for good, and `note.written` records it with `deleted`. A plan's narrative (the note a `plan:<slug>` composition leads with) also needs `narrative=<slug>` for each plan it narrates, the box beside **Delete**; without it the delete is refused (409), since a form posts on its first press without script. Refused too while [Held writes](#held) holds the note: its file is quarantined, or an agent's change to it waits there. Returns to the Notes list `next=` names, its filters kept. |
| Decide several rows of the Library | `POST /console/library/decide` | One decision over the rows [selected](#library-select): `do=` `archive`, `restore`, `star`, `unstar`, `move` (with `project=`, a slug or `global`), `kind` (with `kind=`) or `merge` (with `keep=`, the id of the memory that stays), and an `item=` for each row, its id and the start of its content's hash as the list wrote them (up to 200). Under every file's lock it reads each one again, and lands on all of them or on none: a row that changed since the list was drawn, a note among memories to archive, a name already taken in the project a move goes to, an [isolation fence](https://thereisnospoon.org/docs/concepts/project-isolation/) in the way, or [Held writes](#held) holding one refuses it whole (409), naming the row and the reason. A merge is supersession: each of the others is marked replaced by the one that stays, which gains their provenance stamps and is not rewritten otherwise. Records the event each change always records (`memory.archived`, `memory.moved`, `memory.superseded`, `memory.written`, `note.written`, `favorite.changed`) with `by: console`. |
| Undo it | `POST /console/library/undo` | What the notice's **Undo** posts: the opposite decision over the same rows, with the hashes the decision left. One that changed since refuses the Undo whole, and everything stays as it is. A row a move carried into a confidential project goes back across the fence only while the event log says that move was its last. |
| Force-release a task claim | `POST /console/tasks/{id}/release` | The owner override, **Release claim** on a task in progress, which asks in the page first wherever it is offered, since a release cannot be taken back: takes the task's claim from whoever holds it, live or lapsed, and tells the holder, or reopens a task marked in progress with no claim at all, so any agent may claim it. Records `task.transition` with `released` and `by: console`. A task no longer in progress has nothing to release: the page says so (a JSON caller gets 409). Not reachable from the agent MCP tools. |
| Mark a task done, drop it, or reopen it | `POST /console/tasks/{id}/status` | **Mark done**, **Drop** (which asks in the page first) or **Reopen** on a task: `to=done`, `dropped` or `open`, through the update `tasks_update status=` makes, so a closed task unblocks the tasks that depend on it, and the last step of a plan closed as done settles the plan as an agent's close does. Records `task.transition` with `by: console`. Refused, naming the holder, while a live claim holds the task: release the claim first. Reopen is for a done or dropped task (one in progress reopens through **Release claim**); a move to the status the task has writes nothing. |
| Mark a gate as handled | `POST /console/tasks/{id}/gate/clear` | **Send answer** on a task whose own gate is open and asks a question, **Mark as handled** on one that asks nothing, with an optional one-line `note=`: clears the gate as `tasks_update gate_clear` does, recording the owner as who cleared it and the note. A step's gate clears, and the step goes ahead once nothing else blocks it; a gate closes as done, which unblocks the tasks waiting on it. Records `task.transition` with `gate: cleared` and `by: console`. Refused (409) on a task with no gate, and refused while a live claim holds a gate (a step's gate clears over its holder's claim, which stays), from an agent's process on the peer_auth socket, and from a paired device. `mark=` names the question you answered: every form posts the one it shows, and a script reads it from the task (`gate.mark` with `?format=json`). When the gate asks something else by then, or waits on somebody else, nothing is stored and the answer (409) says what the task waits for now; a `note=` without a mark is refused the same way, and **Mark as handled** alone needs none. A gate already handled writes nothing: a second press says so, and an answer that comes after another one is refused (409), saying it was not stored. |
| Say what a task waits on | `POST /console/tasks/{id}/gate` | **Set a gate** on an open or in-progress task whose own gate is not open: `who=` and `what=` (one line each), with optional `decision=` and `ready_when=`. Sets the task's gate as `tasks_update gate_who` and `gate_what` do, so a ready step leaves the ready queue and waits on people until its gate is marked as handled; a gate already cleared opens again. Records `task.transition` with `gate: set` and `by: console`. Refused, naming the holder, while a live claim holds the task, and on a closed task; setting the gate the task already has writes nothing. |
| Force-release a repo lock | `POST /console/locks/{id}/release` | [Repo locks](#locks): ends the hold a lock carries, live or lapsed, whoever holds it; the lock stays declared. What `seam lock release --force` sends. Refused when nobody holds it (409), from an agent's process on the peer_auth socket, and from a paired device. |
| Approve a lock declaration | `POST /console/locks/{id}/approve` | Makes a restricted account's waiting declaration an active lock, which agents may then hold. With `next=` a console page (Home's, say), it returns there; a lock decision without one returns to Locks. Refused for a lock already active (409), from an agent's process on the peer_auth socket, and from a paired device. |
| Discard a lock declaration | `POST /console/locks/{id}/discard` | Deletes a restricted account's waiting declaration with its repository identities, so the repository may be declared again. An active lock is refused (409): no route removes one. Refused from an agent's process on the peer_auth socket, and from a paired device. |
| Approve a captured plan | `POST /console/plans/{slug}/approve` | The escape hatch for a Claude Code approval whose `PostToolUse` never fired: flips the `cc-plan` note to `plan-status:approved` and creates the tracking task, exactly as the hook would have. Only applies to a CC capture. `?project=<slug>` names the capture's project (every card's **Approve** sends it); without it the slug's only capture is approved, and a slug captured in two projects is refused (409) with both named. The button asks in the page first, since no route takes an approval back. Returns to the plan's page, or with `next=` a console page (a plan card's, Home's) there, with a notice. |
| Approve proposed tasks | `POST /console/tasks/approve` | Only with [family fences](#family-fences) on, and only without peer_auth (under it, approving takes your passkey: the two routes below). **Approve** on one proposed task (`only=<id>`), or **Approve selected** over the checked ones (`approve=<id>`, repeated, at most 200), each with `hash.<id>=` the content hash the page showed and `confirm=1`, the in-page confirm. Every task is read again first: one that is no longer proposed, or whose hash moved, refuses the whole batch (409) with a fresh preview, and nothing is approved. Approving records each task's hash (`store.ApproveTasks`, the console acting as the owner) and a `task.approved` event per task (item: the task; payload: its `hash`, the `batch` id, the `batch_hash`, the `proof`, `by: console`). Refused from an agent's process and from a paired device. |
| Begin a proposed tasks' passkey ceremony | `POST /console/tasks/approve/begin` | Only under peer_auth, from a signed-in browser, with family fences on: the selection and its hashes as above. Returns a WebAuthn challenge that is the batch's hash (`store.TaskApprovalBatchHash` over each task's id and hash), bound to that selection for five minutes. Writes nothing. Refused from an agent's process and from a paired device. |
| Approve proposed tasks with your passkey | `POST /console/tasks/approve/finish` | Verifies the assertion for that ceremony over the same selection and batch hash, records the passkey's use, then approves as the confirm route does, with `proof: passkey` and the passkey's credential in each `task.approved` event. A batch whose tasks moved since the begin is refused (409) with a fresh preview. |
| Star / unstar an entity | `POST /console/favorites/{kind}/{id}` | Toggles the same starred flag the `favorite_set` MCP tool sets: a starred memory pins into briefings and gets a post-fusion recall boost. For memories and notes the star lives in frontmatter; it never bumps `updated`. A plan's star is its narrative note's, in the project `?project=` names (`global` for the global scope); without it, the slug's earliest note in any project. |
| Apply one proposal | `POST /console/gardener/{id}/apply` | Carries out that proposal's effect. The answer names the proposal, and where the decision can be taken back the toast offers **Undo** for eight seconds (the same holds for dismiss and hide). While agents may not apply proposals (Settings, Gardener), this and every other Gardener decision - dismiss, hide, unhide, retarget, undo, dismissing a group, applying a plan - refuse (403) a request from an agent's process on the peer_auth socket and one from a paired device; your browser, your own terminal and the bearer key keep working. |
| Dismiss a proposal | `POST /console/gardener/{id}/dismiss` | Drops it without acting. The pattern is raised again if new evidence for it arrives after the decision. |
| Hide a proposal forever | `POST /console/gardener/{id}/hide` | Drops it without acting and blocks the pattern permanently - no recurrence re-raises it. Listed under **Hidden forever**. |
| Unhide a pattern | `POST /console/gardener/{id}/unhide` | Lifts a forever block. The proposal stays resolved; the gardener may propose the pattern again the next time it recurs. |
| Retarget a reproject proposal | `POST /console/gardener/{id}/retarget` | Rewrites a **pending** reproject's destination project before it is applied, and records a `gardener.action` event with the destination before and after. Reproject proposals only. |
| Apply a whole plan batch | `POST /console/gardener/plan/{slug}/apply` | Applies every pending proposal in a plan, split setup first so the child projects exist before the memories move. Best-effort: it applies what it can, reports how many landed, and leaves the rest pending. |
| Dismiss a Review group | `POST /console/gardener/group/dismiss` | Dismisses the proposals a group on [Review](#gardener) shows, named one `id=` each: those and no others, one at a time, so each keeps its own event and stays individually undoable. A proposal raised after the page rendered is never dismissed unseen, and one decided meanwhile is skipped and counted. With `group=` every id must sit in that section, or the batch is refused (400) before anything is dismissed. The answer offers one **Undo** for the group. Without an `id=` it dismisses every pending proposal of one section (`group=`; `src=you` or `src=auto` narrows it to the proposals asked for or the ones a pass found) or of one split plan (`plan=`). |
| Apply a Review group | `POST /console/gardener/group/apply` | Applies the proposals a group on [Review](#gardener) shows (`group=` names their section, and one `id=` each proposal shown; `reason=` only words the answer), one at a time, so each keeps its own event and its own Undo in the decision history. A proposal raised after the page rendered is never applied unseen, and one decided meanwhile is skipped and counted. Offered only on a group whose every proposal can be undone and none of which asks to be read first (it touches a project fenced since it was raised, or moves a stamped memory into a less fenced project); a batch holding any other is refused before anything is applied, and the answer names it and says why. A consolidation or a split never takes part. Past that check it is best-effort: it applies what it can, reports how many landed, and leaves the rest pending. The answer offers one **Undo** for what landed. |
| Undo a group's decision | `POST /console/gardener/group/undo` | Returns the proposals a group apply or a group dismiss just resolved to the queue, named one `id=` each (at most 200; past that, undo each from the decision history). Each goes through the single undo, one at a time, so each inverse keeps its own check and its own event: one the world moved past since (the memory was archived again by hand, the task was picked up) stays decided, whole, and the answer says how many came back, how many did not, and the first reason. An id that names no proposal refuses the batch (404) before anything is restored. |
| Swap which memory a merge keeps | `POST /console/gardener/{id}/swap` | Rewrites a **pending** merge so it keeps the other memory (`keep=` names it, one of the two) and retires the one it kept. Nothing changes until the merge is applied. Records a `gardener.action` event. Merge proposals only. |
| Undo a decision | `POST /console/gardener/{id}/undo` | Returns a resolved proposal to the queue from the toast's **Undo** right after the decision, from **Recently decided** or from the **decision history**, inverting whatever its apply did, for the kinds whose apply can be inverted. |
| Run a gardener pass now | `POST /console/gardener/run` | Runs the background proposal passes now instead of at the next pass, in the background. Like every pass they only propose, except that a new proposal of a kind you turned on under **Apply by themselves** (`gardener.auto_apply`, off by default) is applied by the pass that raised it. Refused while a pass runs, while `gardener.enabled` is false, and where the gardener's schedule is not running on this server. |
| Release a held write | `POST /console/held/{id}/release` | [Write screening](#held): lands a held agent write exactly as the agent sent it, and marks the memory owner-confirmed. Refused when its target changed after it was held. |
| Discard a held write | `POST /console/held/{id}/discard` | Lands nothing and erases the held text; the row stays as the record. |
| Clear a session's outside-text mark | `POST /console/held/sessions/{id}/clear` | The only way the mark comes off: the session's changes to binding rules land without a hold again. |
| Turn lockdown on or off | `POST /console/held/lockdown` | `on=1` or `on=0`. Your switch only: a lockdown the configured lockdown file holds stays on until that file goes. |
| Re-run the review | `POST /console/held/review` | Screens every memory and note again and marks the clean ones safe as they read now; your own marks on unchanged items stand. |
| Mark a flagged item safe | `POST /console/held/corpus/safe` | `path=` the item's file. Safe as it reads now; a memory is also stamped owner-confirmed. |
| Accept a file changed outside Seamless | `POST /console/held/corpus/accept` | `path=` the file. Records it as it stands, lifts its quarantine, and stamps a memory owner-confirmed. |
| Set a project's isolation | `POST /console/projects/{slug}/isolation` | Changes how far a project's knowledge travels. A tightening that would cut existing context first renders a confirmation step; nothing is written until it is confirmed. |
| Mark the mishaps reviewed | `POST /console/mishaps/reviewed` | [Mishaps](#mishaps): **Mark reviewed** stores when you reviewed the reports, through the newest one the page drew (`through=` its time; now when absent, never later than now). Home's mishap line then counts only the reports after it, and is gone until one arrives. The stamp never moves back: a mark through an older report writes nothing and says so. Records `mishaps.reviewed` with `by: console`. Refused from an agent's process on the peer_auth socket, and from a paired device. |
| Mark the console caught up | `POST /console/since` | [Since you caught up](#since-you-caught-up): **Caught up**, on Home and on Plans, moves the last-seen stamp to now, or, when something was recorded that the page you pressed it on had not shown, to that moment, so it stays new. The stamp is the server's, one for every browser and device, and nothing else moves it. `at=` is the moment the page showed everything through (a time; the console's forms post it, and without one everything up to now is seen); a value that is no time, one in the future, and one that would leave a stamp more than 90 days old are refused. The stamp never moves back: a press for a moment before the stamp writes nothing and says so. Refused from an agent's process on the peer_auth socket, and from a paired device. |
| Rate mishap reports | `POST /console/mishaps/ratings` | `seam mishaps rate`'s route, for the [impact review](#mishaps), never a form: `doc=` a JSON document of ratings, each a report's `impact` (`near-miss`, `minor`, `major` or `severe`), a one-line `why`, its `cause` key and, for an untyped report, a `suggestedType`, with the rating `session` and `model`. Every rating is checked first and every problem answered at once; nothing is written unless all pass, and only a report the caller can read is rated. Writes one row per report beside its `agent.mishap` event, replacing an earlier rating; the event itself is never changed. Records `mishaps.rated`. |
| Save a mishap analysis | `POST /console/mishaps/analyses` | `seam mishaps analysis`'s route, never a form: `doc=` the analysis an agent wrote over the rated reports of a window (`since`, `until`, an optional `project`): a headline, a summary, the recurring causes, the suggested actions and the memory verdicts, each checked (a trigger as a memory's `triggers` entry is). The server adds the counts from the ratings in the window and stores the whole as a new analysis that the Insights tab draws; nothing else changes. Refused (400) when the window holds no report. Records `mishaps.analyzed`. |
| Decide a suggested action | `POST /console/mishaps/actions` | **Mark done**, **Dismiss** and **Open again** on an Insights action, and `seam mishaps action`: `key=` the action, `state=` `done`, `dismissed` or `open`, `analysis=` the analysis that suggested it. Stores the decision by key (open removes it), so a later analysis that suggests the same key shows it again marked **Back after done**. Writes nothing else. Returns to the page it came from. |
| Begin a lock change | `POST /console/lock/{project}/begin` | Only under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/#lock-from-the-console-or-force-lock-in-the-file), and only from a signed-in browser. `action=lock` or `remove`. Refuses first a change that could not apply - a force-locked project, a lock already on, no console lock to remove, a project that is not confidential or sealed, no passkey enrolled - then returns a WebAuthn challenge naming this ceremony, the project and the direction. Writes nothing. A begin never waits for room: at most 4 ceremonies wait at once for one project and direction, and 32 in all, so a begin past 4 displaces the oldest of its project and direction, and one past 32 the oldest of the project and direction holding the most. A displaced ceremony's finish says it expired. |
| Lock a project, or remove its lock | `POST /console/lock/{project}/finish` | Verifies the passkey assertion for that ceremony, then stores the lock or removes it. Turning a lock on ends, in the same transaction, the project's agent leases, read grants and console unlocks, so every agent and browser asks again. It removes only a lock the console set: one `peer_auth.force_locked` holds stays. Seamless then restarts to apply the change. A finish for a ceremony that began and then failed records `access.console_lock_failed` under the ceremony's own project and direction, with why: the finish named another project or direction, the passkey's answer did not verify, the passkey is not enrolled, its counter did not increase, another use of it was recorded first, or the project changed since. A finish naming no waiting ceremony records nothing. |
| Begin a passkey unlock | `POST /console/unlock/{project}/begin` | Only for a project peer_auth locks, and only from the signed-in browser that proves its unlock key. Records a waiting [console unlock](https://thereisnospoon.org/docs/guides/peer-auth/#leases-and-the-process-tree) bound to this browser's cookie and key, sets the `seamless_unlock` cookie when the browser holds no live unlock yet, and returns the passkey challenge. Refused while no passkey is enrolled; the terminal path still works. Opens nothing yet. A begin never waits for room: at most 4 passkey unlocks wait at once for one project, and 32 in all, so a begin past 4 displaces the project's oldest, and one past 32 the oldest of the project holding the most. Terminal unlocks are counted apart. |
| Unlock a project in this browser | `POST /console/unlock/{project}/finish` | Verifies the passkey assertion for that waiting unlock, from the browser that began it, and makes it live: this browser reads the project for three hours, or less when `peer_auth.max_lease` is shorter. It is never a lease: no agent reads the project through it. |
| Begin a terminal unlock | `POST /console/unlock/{project}/terminal` | **Approve from a terminal**: the passkey begin's gates, without needing a passkey. Records a waiting unlock bound to this browser and returns a pairing code with the `seamlessd console-open --unlock` command that approves it, run as the daemon's account within ten minutes. The code only names that unlock, so it is not a secret. Opens nothing until the command runs. Capped as the passkey begin is, apart from it: at most 4 wait for one project, and 32 in all. |
| Ask for access | `POST /console/access/request` | The agent's ask, not your decision: `seam access request`, run from the agent's own shell, files an [access request](https://thereisnospoon.org/docs/guides/peer-auth/#requests) for a locked project or, with [access requests](https://thereisnospoon.org/docs/guides/peer-auth/#read-grants-and-the-advisory-tier) on, what the agent's conversation and a confidential or sealed project no lock covers call for: a grant, or a move into the project. With `write=true` it asks for a read-and-write grant or a move, a locked project's included, whose approval opens the lock too. It writes a waiting request, with the agent's reason of at most 200 characters, and opens nothing. An agent that already holds the access is answered with it. |
| Withdraw an access request | `POST /console/access/{id}/withdraw` | The agent's own, not your decision: `seam access withdraw`, run from the agent's own shell, takes back an [access request](https://thereisnospoon.org/docs/guides/peer-auth/#requests) that agent filed, by its id or short id, while it waits. The request leaves your queue and its count, recorded as withdrawn. Refused for one you decided, one that expired, and another agent's, which answers as an id that names no request. |
| Approve an access request | `POST /console/access/{id}/approve` | Your decision: writes the agent's lease on a locked project, or a grant, for `duration=` (until the session ends, 1 hour or 4 hours), and only while the request's facts still match `digest=`, the digest of the facts you were shown. A grant is read-only unless `access=read-write` on a request that offers the choice. A move request is approved for good: it ends the conversation's session and opens its continuation in the project, and `duration=` bounds only a locked project's lock. Under peer_auth it takes a proof: a passkey assertion from the request's page, or a Touch ID signature from Seamless Approve (`proof=touchid`), accepted on the peer_auth socket only and never for a move. In the advisory tier - access requests without peer_auth - a decision with no passkey is the bearer key's, which is what `seam approve` sends. A paired device's approval with no passkey or Touch ID proof is refused, peer_auth on or off: the bearer key's decision is never a device's. |
| Deny an access request | `POST /console/access/{id}/deny` | Closes a waiting request with no lease, grant or move; the project stays closed to that agent, and a move's agent stays where it works. Refused over the peer_auth socket and from a paired device, but for [your own hands through a relay](https://thereisnospoon.org/docs/guides/peer-auth/#your-own-decisions-through-a-relay): deny on the console, or with `seam approve` in your own terminal on the server. |
| Begin opening a board conversation | `POST /console/board/conversations/{id}/open/begin` | Under peer_auth with the message board on, from the browser you sign in with: starts a passkey ceremony over the hash of exactly the choices on a waiting [board conversation](https://thereisnospoon.org/docs/guides/message-board/#conversations-across-a-fence) request's page -- the session picked (`session=`), the duration (`for=`) and the release (`release=`) -- on the facts the page showed: it posts their digest (`digest=`), and a request whose facts changed since, such as a reason its agent filled in after the page rendered, is refused (409). Writes nothing yet. |
| Open a board conversation | `POST /console/board/conversations/{id}/open/finish` | Your decision: verifies the passkey's assertion over those choices and opens the conversation between the requesting session and the one you picked, recording `board.conversation_opened`. Refused when the facts' digest or anything the hash covers changed since the page showed it, and for a request already decided. |
| Deny a board conversation | `POST /console/board/conversations/{id}/deny` | Closes a waiting conversation request without opening it, recording `board.conversation_closed` (`denied`). Refused over the peer_auth socket from an agent and from a paired device. |
| Begin closing a board conversation | `POST /console/board/conversations/{id}/close/begin` | Starts a passkey ceremony over an open conversation's close hash, from the browser you sign in with. Writes nothing yet. |
| Close a board conversation | `POST /console/board/conversations/{id}/close/finish` | Your decision: verifies the passkey's assertion and ends the open conversation (`owner`), recording `board.conversation_closed`; a message still waiting in it is never shown. |
| Revoke an agent's lease | `POST /console/access/leases/{id}/revoke` | **Revoke** on a lease's row under Open right now on `/console/access`: ends that lease before its expiry and records an `access.revoked` event. Refused over the peer_auth socket and from a paired device, but for [your own hands through a relay](https://thereisnospoon.org/docs/guides/peer-auth/#your-own-decisions-through-a-relay). |
| Revoke a read grant | `POST /console/access/grants/{id}/revoke` | **Revoke** on a grant's row under Open right now on `/console/access`: ends a live grant, read-only or read and write, before its expiry. Its holder stays write-confined, since a revoke does not unread what it read. Refused over the peer_auth socket and from a paired device, but for [your own hands through a relay](https://thereisnospoon.org/docs/guides/peer-auth/#your-own-decisions-through-a-relay). |
| Lock a console unlock again | `POST /console/access/unlocks/{id}/end` | **Lock again** on an unlock's row under Open right now on `/console/access`, or **Lock it again now** on the unlock page: ends any browser's live console unlock, or a paired phone's, by id. Refused over the peer_auth socket and from a paired device, but for [your own hands through a relay](https://thereisnospoon.org/docs/guides/peer-auth/#your-own-decisions-through-a-relay). |
| Begin a passkey enrollment | `POST /console/approvers/passkey/begin` | Only under peer_auth: `name=` the passkey (1 to 64 characters on one line). Returns the WebAuthn creation options, excluding every passkey already [enrolled](https://thereisnospoon.org/docs/guides/peer-auth/#enroll-an-approver). Holds the enrollment in memory and stores nothing. Refused over the peer_auth socket and from a paired device, since a passkey is created in a browser. A begin never waits for room: at most 16 enrollments wait at once for their browser, and 16 more whose passkey exists and waits for its code, so a begin past 16 displaces the oldest still waiting for its browser, and never one waiting for its code. A displaced enrollment's next step says it expired. |
| Create the passkey | `POST /console/approvers/passkey/finish` | Verifies the browser's new passkey and returns its key's fingerprint with the `seamlessd approvers enroll-code` command that mints its code. Still stores nothing: the passkey waits for that code. Past 16 waiting for their code, it displaces the oldest of them. Refused from a paired device. |
| Enroll the passkey | `POST /console/approvers/passkey/confirm` | `code=` the one-time code that command minted for this key. Stores the passkey and uses up the code in one transaction. A code that is mistyped, expired, used or minted for another key leaves the passkey waiting, so it can be typed again. Refused from a paired device. |
| Enroll a Touch ID key | `POST /console/approvers/touchid/enroll` | Seamless Approve's call, from the app `seam touchid enroll` opens, accepted on the peer_auth socket only - never with the TCP key or the console cookie. Stores the Mac's new Touch ID key, proven by an enrollment code minted for that key and the key's signature over it. An earlier Touch ID key of the same Mac that signs its own retirement is retired in the same step. No console route removes any other credential: that is `seamlessd approvers remove`. |
| Choose warrants to sign together | `POST /console/warrants/batch` | [Warrants](#warrants): `id=` once for each warrant chosen on the queue. Makes a batch of them, to be signed with one signature over its hash, and returns its page. Refused (409), with nothing made, past `warrants.max_batch` (20 by default), for an action its catalog does not mark batchable, for a renewal, and for a warrant that no longer waits for a signature; a warrant this console does not show (a locked project's) is refused as not found. A batch signs nothing until it is signed. |
| Ask the executor to check again | `POST /console/warrants/{id}/recheck` | The page of a warrant that waits for your signature asks this when it opens, and **Check again** asks it again: its executor (each warrant's, on a batch's page) is asked for fresh precheck flags, as `recheck_asked_at` in its own `warrant_list`. Returns the ask's instant and how many warrants were asked about, which is none where the executor posts no prechecks before a signature; `GET` on the same path with that instant as `at=` says how many have not answered yet, and the flags. Kept in the daemon's memory for a minute (three times the length of a check listed in `warrants.slow_prechecks`), never in the record, and no signature is refused for want of an answer. |
| Begin signing with a passkey | `POST /console/warrants/{id}/passkey/begin` | Only from a signed-in browser, for a warrant or a batch that waits for a signature and accepts a passkey proof. Returns the WebAuthn request options whose challenge is the warrant's (or the batch's) hash, with user verification required, offering only the passkeys enrolled under this daemon's relying party: the ones an executor pins. Holds nothing: finish computes the hash again. |
| Sign with a passkey | `POST /console/warrants/{id}/passkey/finish` | Verifies the assertion over that hash against the passkeys enrolled under the relying party (signature, origin, relying party, user verification and counter), records the passkey's use, and keeps the assertion as the warrant's proof, which signs it (or every warrant of the batch, all or nothing) and tells its requester. The executor verifies that record offline against the keys it pinned. A warrant signed once is never signed again. |
| Attach an SSH signature | `POST /console/warrants/{id}/sshsig` | `signature=` the armored SSHSIG `ssh-keygen -Y sign -n seamless-warrant` wrote over the warrant's (or the batch's) canonical bytes, pasted or read from a file by the page; `seam warrant sign` sends the same. Checked before it is stored: it must parse, name the namespace, verify over those bytes, carry user verification from a security key, and, with `warrants.ssh_signers` set, come from a key that file allows. Then it signs what it covers, as a passkey proof does. |
| Decline a warrant | `POST /console/warrants/{id}/decline` | A warrant that waits for a signature is never signed: it is declined, and its requester is told. Needs no proof. Refused (409) for any other state. |
| Revoke a signed warrant | `POST /console/warrants/{id}/revoke` | A signed warrant no executor has claimed can no longer be claimed, and its requester is told. Needs no proof. Refused (409) once claimed, and for a warrant that is not signed. |
| Export the keys for executors | `POST /console/warrants/keys` | **Export for executors** on [Approvers](#approvers): downloads the pinned-keys document `seamlessd approvers export --warrants` prints (the passkeys enrolled under the relying party, with their fingerprints, and the origins), and records the export, so this page and doctor say when the passkeys change since. Public keys only; a POST because it records. |
| Begin a passkey sign-in | `POST /console/signin/begin` | Only with `console.sign_in: passkey`, and only from a browser that proves its key (the login page sets it up). Returns the WebAuthn challenge, bound to that key and to a ticket that works once. Writes nothing. A 404 while the key signs browsers in. |
| Sign in with a passkey | `POST /console/signin/finish` | Verifies the assertion for that challenge, from the browser that began it, records the passkey's use, and sets a fresh random sign-in cookie that counts only with this browser's key, for 7 days. A cookie the browser held before ends with it. |
| Begin adding a passkey | `POST /console/passkeys/add/begin` | Only with `console.sign_in: passkey`: the public Add a passkey page asks for the new passkey's `name=`. Returns the WebAuthn creation options. Writes nothing. |
| Add a passkey, waiting | `POST /console/passkeys/add/finish` | Verifies the device's new passkey and stores it as waiting, with a short code, for 10 minutes. It adds nothing: `seamlessd approvers approve --code`, on the server, adds exactly that passkey. It never waits for room: at most 4 wait at once from one address (an IPv6 address counts by its /64, and every loopback address is one), and 32 from every address but loopback, whose 4 are its own. One past its address's 4 displaces that address's oldest, and one past the 32 the oldest of the address holding the most; a displaced passkey's code names nothing, and its page says to add it again. So someone looping on the page from one computer crowds out only their own, and no number of other hosts reaches a passkey added on the server itself. Behind a proxy every request comes from the proxy's address. |
| Begin a terminal sign-in | `POST /console/signin/terminal/begin` | Only with `console.sign_in: passkey`, and only from a browser that proves its key: **Show a code for the server's terminal** on the login page. Sets a fresh random sign-in cookie bound to that key and stores it waiting, with a short code, for 10 minutes, with the address the request came from and its User-Agent (printable ASCII with each run of spaces as one, at most 256 characters), which the answer also carries for the page to show beside the code. It signs nothing in: `seamlessd console-open --sign-in --code`, on the server (as the daemon's account under peer_auth, at a terminal), shows those and when it began, asks, and on a yes signs in exactly the browser that showed that code, for 7 days. It never waits for room: at most 4 wait at once from one address (an IPv6 address counts by its /64, and every loopback address is one), and 32 from every address but loopback, whose 4 are its own. A begin past its address's 4 displaces that address's oldest code, and one past the 32 the oldest of the address holding the most; a displaced code approves nothing, and its page says to show a new one. So someone looping on **Show a code** from one computer crowds out only their own, and no number of other hosts reaches a code a browser on the server itself showed. Behind a proxy every request comes from the proxy's address. A 404 while the key signs browsers in. |
| Get a pairing code | `POST /console/devices/code` | Only on a server that serves other computers (TLS, a bind beyond loopback, or a `server_url` naming another host). Mints a one-time pairing code, valid for 10 minutes and for one computer, and shows it once, in this answer, with the client one-liners, which carry the server certificate's fingerprint when it serves TLS; only its hash is stored. Without peer_auth the code is the approval; under peer_auth the pairing it starts waits for a passkey. At most 16 codes wait at once. Refused (409, `pairing needs TLS here`) where the server's address is plain http to another host. Refused (409, `server_url names a user`) where it names a user. Refused from an agent's process on the peer_auth socket, and from a paired device, peer_auth on or off. |
| Begin a device approval | `POST /console/devices/{id}/approve/begin` | Only under peer_auth, from a signed-in browser, for a pairing that waits, or for a relay that waits for its approval in place: active, paired with its one-time code alone, and mapped in `peer_auth.relays`. Never for a phone: no passkey pairs one (409, and the answer names `seamlessd devices phone`). Returns the WebAuthn challenge, bound to that device's id, kind, name, fingerprint and key (and, in place, to its status and that purpose), and a ticket. Writes nothing. |
| Approve a device | `POST /console/devices/{id}/approve/finish` | Verifies the passkey assertion for that ticket over the device as it stands, records the passkey's use, and pairs the device: a relay's certificate is accepted from its next request, and a key device collects its own key, once, on its next status. A relay waiting in place is approved where it stands, the same device id and certificate, in one compare-and-set that refuses a relay revoked meanwhile; its requests are judged from the next one on, and an `access.device_paired` event marked `in_place` records it. |
| Revoke a device, or deny a pairing | `POST /console/devices/{id}/revoke` | Revokes a paired device: its credential is refused from its next request, and the requests it is making end. A pairing that waits is denied instead. A [phone](https://thereisnospoon.org/docs/guides/your-phone/#lost-phone) is revoked or denied by the same route: its sessions end, its approver key is removed, and the leases and read grants that key approved end with it. Each `with` in the form names a computer that phone had approved, by id, and is revoked in the same step, also when the phone has ended already; one it did not approve refuses the whole request. Refused from an agent's process on the peer_auth socket, and from a paired device, peer_auth on or off. |
| File a scope warrant's renewal | `POST /console/warrants/{id}/renew` | **File the renewal** on a scope warrant's [Renew form](#warrant-renewals): files, as the owner, a renewal of the chain's newest signed or expired warrant with the scope the form gives (anything wider than the warrant it renews is filed and flagged), an optional `attach=` note this console shows, bound by the SHA-256 of its body, and optional words. Writes no signature: it goes on to the renewal's page. Refused (409) while a renewal of the chain already waits, for a revoked chain, and for a note this console does not show; a warrant of a project it does not show is a 404. Refused from an agent's process on the peer_auth socket, and from a paired device. Records `warrant.requested`. |
| Ready a renewal for your signature | `POST /console/warrants/{id}/renewal/sign` | **Go to sign this renewal** on a [renewal's page](#warrant-renewals), carrying `note.<id>=` the SHA-256 of each digest note body the page showed. Writes no signature. A note whose body changed since the page was drawn sends you back to read it again (409 for a JSON caller). A renewal filed more than five minutes ago, or one whose note changed since it was filed, is made again - a new id, nonce and expiry running from now, binding the bodies you read - and supersedes the one you read (`warrant.superseded` with reason `renewal_refreshed`, then `warrant.requested`). Then on to the warrant's own page, whose ceremony signs it. Refused for a renewal no longer waiting, one with a note this console does not show, from an agent's process on the peer_auth socket, and from a paired device. |
| Save briefing settings | `POST /console/settings/briefing` | Writes the briefing knobs as a runtime **override row** in the DB. It never writes the config file. |
| Reset briefing settings | `POST /console/settings/briefing/reset` | Clears the override row, reverting to the file/env configuration. |
| Preview a briefing | `POST /console/settings/briefing/preview` | A read, not a write: it POSTs only to carry the Briefing form's unsaved values, which it checks with the save's own validation, and answers with the briefing a new session in the chosen project would start with. Writes no settings row and records no event. A locked project is not previewed. |
| Force a project's ranking by use | `POST /console/settings/utility` | Knowledge engine's **Auto / On / Off** on a project's row (or the global scope's, **Global context**), which saves at once with Undo: sets or clears the owner's per-project force. `on` and `off` win over the gardener's readiness latch, `auto` defers to it again. The answer returns to the row. |
| Switch embeddings off or back on | `POST /console/settings/embeddings/mode` | Stores or clears the embedder off switch. It is read at serve start, so the change applies from the next restart - the page says so. |
| Re-embed everything | `POST /console/settings/embeddings/reembed` | Starts a background pass that re-embeds every memory and note with the active model. It changes vectors, never content. |
| Choose the console level | `POST /console/settings/level` | Stores the [experience level](#choose-how-much-you-see) as a row that wins over file and env. Presentation only: nothing an agent receives changes. |
| Reset the console level | `POST /console/settings/level/reset` | Clears that row, back to the file/env level. |
| Hide the getting-started lines | `POST /console/settings/level/welcome` | **Hide**, and **Done** once every line is ticked: records that Home's [getting-started lines](#getting-started) are over, in every browser, without choosing a level. With an optional feature's box ticked, it also turns that feature on, as a level choice with the box ticked does. |
| Show or hide the sidebar byline | `POST /console/settings/byline` | Experience's **Sidebar byline** switch: `byline=on` shows the "by Arctop" line under the sidebar's Seamless name, `byline=off` hides it (`byline_set=1` alone, as the unchecked switch posts it, is off too). Hiding it stores a row, for every browser; showing it deletes the row. Presentation only. |
| Save optional features | `POST /console/settings/features` | Writes every feature switch as a stored **override row** in the DB; a switch posts the whole form as soon as it changes. It changes what is exposed - console screens and the matching agent tools - and deletes nothing. |
| Reset optional features | `POST /console/settings/features/reset` | Clears the override row, reverting to the file/env configuration - which, unless you set the keys there, means every optional feature is off again. Still deletes nothing. |
| Turn update checks on or off | `POST /console/settings/updates` | Stores the console's `update.check` override (`check=on` or `off`). It cannot turn checks on while the config file or environment says `update.check: false` - that is final, and the switch is locked. Off is your decision alone: refused (403) from an agent's process on the peer_auth socket and from a paired device, whatever checks are now; on is open to them. Installs nothing. |
| Reset update checks | `POST /console/settings/updates/reset` | Clears that override - both switches - handing them back to the config file (or, without one, the build's default). A build that is not a published release does not check by default, so there a reset that drops this console's `check=on` turns checks off, and automatic updates with them: it is refused like turning them off, unless the file or environment locks checks off already. It is refused even where the file's `update.check: true` would keep them on, since the console cannot see the file's update block under its own override. Every other reset, and every reset on a release build, is open to any caller. |
| Check for updates now | `POST /console/settings/updates/check` | Asks GitHub's release list once, right away - refused while checks are off or within a minute of the last check. Reads; installs nothing. |
| Turn automatic updates on or off | `POST /console/settings/updates/auto` | Stores the console's `update.auto` override (`auto=on` or `off`), keeping its `update.check`. It cannot turn automatic updates on while the config file or environment says `update.auto: false`, or locks `update.check: false` (nothing installs without checks). With checks merely off, the choice is kept and applies once they are back on. Off is your decision alone, refused as turning checks off is; on is open to any caller. Only an install that updates itself acts on it: the installer's, or a [peer_auth system daemon](https://thereisnospoon.org/docs/guides/peer-auth/#updates)'s. |
| Update now | `POST /console/settings/updates/apply` | Installs the newest release at once, after a confirm: it skips the soak, the wait for idle agents, skipped releases and the backoff, and lifts a hold, whether automatic updates are on, off or paused. Refused while checks are off, on an install that does not update itself, while an update is under way, within a minute of a failed release check, when nothing newer is known, or when the release carries no signed checksums bundle. The daemon restarts to finish. |
| Resume automatic updates | `POST /console/settings/updates/resume` | Lifts the pause automatic updates put on themselves after rollbacks, and the hold a deliberate downgrade set. Changes no setting; skipped releases stay skipped, and a running backoff runs out. |
| Save the gardener's switches | `POST /console/settings/gardener` | Stores the console's choice for **Agents may apply proposals** (`agents=on` or `off`, over `gardener.agents_may_apply`; the section's switch sends `agents_set=1`, with `agents=on` only while it is on, so its absence is off) or for **Apply by themselves** (`auto_set=1` and one `auto=<kind>` per kind switched on, over `gardener.auto_apply`); each control's form carries only its own fields, and each saves the moment a switch changes. It cannot turn agents' applying on while the config file or environment says `gardener.agents_may_apply: false` - that is final - and it refuses any kind but `memory_wanted`, `tool_error`, `abandon_plan` and `ship_plan`. Your decision alone in every direction: refused (403) from an agent's process on the peer_auth socket and from a paired device. Applies at once, with no restart; a proposal already waiting is not applied by it. Records a `gardener.action` event. |
| Reset the gardener's switches | `POST /console/settings/gardener/reset` | Clears that override - both switches - handing them back to the config file, and records a `gardener.action` event. Refused from an agent's process and from a paired device, as saving is. |
| Save the backup schedule and folder | `POST /console/settings/backups` | Stores the console's `backup:` override: only the values that differ from the settings in force. A new folder is created and tested with a write first. Applies from the next backup. |
| Reset the backup settings | `POST /console/settings/backups/reset` | Clears that override, handing the schedule and the folder back to the config file (or, without one, the build's default). |
| Back up now | `POST /console/settings/backups/now` | Writes a backup at once, marked **Made by you**: never skipped, never deleted automatically. With `run=retry` (the alert card's **Try again**) it runs the schedule's backup instead, which is skipped when nothing changed and prunes after itself. Refused while a backup runs or a restore is being prepared. |
| Delete a backup | `POST /console/settings/backups/delete` | `ref=` a backup from the list, never a path. Removes the file from its folder, after a confirm. |
| Begin a restore's passkey ceremony | `POST /console/settings/backups/restore/begin` | Only while [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/#restore) locks a project, and only from a signed-in browser. Returns a WebAuthn challenge bound to the backup file's SHA-256, which the server reads from the file itself, and to the mode. Writes nothing. A begin never waits for room: at most 4 ceremonies wait at once for one backup and mode, and 32 in all, so a begin past 4 displaces the oldest for its backup and mode, and one past 32 the oldest of the backup and mode holding the most. A displaced ceremony's finish says it expired. |
| Restore a backup | `POST /console/settings/backups/restore` | `ref=` and `mode=replace` or `merge`. Verifies the backup and prepares the restore while Seamless serves, then restarts to finish it. A replace saves today's data as a backup first. Refused while a backup, another restore or an update is under way. Under the passkey gate it also needs the ceremony's `id` and `response`, and the file's digest must still match. |
| Cancel a staged restore | `POST /console/settings/backups/restore/cancel` | Drops a restore that is waiting for its restart. Nothing changes. |
| Dismiss a restore's result | `POST /console/settings/backups/restore/dismiss` | Hides the last restore's result card. Changes no data. |
| Choose how long the text given to agents is kept | `POST /console/settings/injected-text` | `days=` 30 or more, or `0` for all of it. Stores the console's choice, which wins over `gardener.injected_text_days` in the config file. One that deletes more holds after 24 hours, and until then posting the age in use takes it back; the card asks first. The owner's own decision: an agent's process and a paired device are refused. |
| Reset how long that text is kept | `POST /console/settings/injected-text/reset` | Clears that choice, so the config file decides again (or, without one, nothing is deleted). When the config file deletes more, this too holds after 24 hours. |
| Save a project family | `POST /console/families/save` | Creates an open family or replaces one family's name and member set - the same `project_families` setting `seamlessd family` manages. Members come from a closed picker of registered projects, so a typo cannot create an inert member; a project a fenced family holds, or one that is itself confidential or sealed, is refused. With `level=confidential` or `level=sealed` (a new family, with [family fences](#family-fences) on) it saves nothing and answers with that fence's preview. Lands back on the Families screen, or on the family's page when the form was there (`return=`). |
| Delete a project family | `POST /console/families/delete` | Removes a whole open family, after a confirm. Its projects lose what the family shared; nothing else about them changes. A fenced family is dissolved by its **Unfence**, never here. |
| Change a fenced family | `POST /console/families/{name}/change` | Only with [family fences](#family-fences) on. The change the family page previewed - `kind=` `fence`, `attach`, `detach`, `role`, `level`, `flow_add`, `flow_end` or `unfence`, its fields, `hash=` the preview's hash and `confirm=1`, the in-page confirm - applied by `store.ApplyFamilyChange`, which reads the change again and refuses a hash that moved (409, or back to a fresh preview with a notice) and a change something blocks. A pure tightening takes the confirm, from you or from your agent's process. A release - anything that opens a fence or lets more through - takes, without peer_auth, the proof bringing a project's fence down takes - refused from an agent's process and from a paired device, then your confirm - and under peer_auth your passkey (the two routes below; this route refuses it). Records a `family.changed` event (item: the change; payload: its `kind`, `preview_hash`, `release`, `proof` and `by`, never the family or its members). |
| Begin a family release's passkey ceremony | `POST /console/families/{name}/change/begin` | Only under peer_auth, from a signed-in browser, with family fences on, for a change that is a release: the change's fields and `hash=`. Returns a WebAuthn challenge that is the change's canonical hash, bound to it for five minutes. A hash that moved is refused (409) with a fresh preview. Writes nothing. Refused from an agent's process and from a paired device. |
| Release a fenced family with your passkey | `POST /console/families/{name}/change/finish` | Verifies the assertion for that ceremony over the same change and hash, records the passkey's use, and applies the change as the confirm route does, with `proof: passkey` and the passkey's credential in the change record and the `family.changed` event. |
| Sign in / sign out | `POST /console/login`, `POST /console/logout` | Sets or clears the console cookie. Touches no data. |

**Your decisions come through a paired device only as your own hands.** On a
server that serves other computers, a request that comes with a paired device's
credential - a relay's certificate or a device key - is refused (403) on every
write that is yours to make: a pairing code and a device's revocation, Held's
release, discard, session marks, lockdown and corpus marks, the optional
features, turning update checks or automatic updates off (and a reset that would
turn checks off), every Backups route, bringing a project's fence down, a deny,
a revoke, Lock again, a passkey's enrollment, and an approval with no passkey or
Touch ID proof. That holds with peer_auth on or off, with one exception: under
peer_auth, a request through a relay you map whose process chain the server
judges your own hands there - every process named, none an agent, the chain
whole, and your uid there the one both the mapping and the relay's pairing name
([the rule](https://thereisnospoon.org/docs/guides/peer-auth/#your-own-decisions-through-a-relay)) - makes them,
and each one it makes records an `access.relay_decision` event (item: the relay's
device; payload: its name, your uid there, the route and the chain's programs by
name). A [paired phone](https://thereisnospoon.org/docs/guides/network-install/#pair-a-phone) makes your
decisions too, each signed on it, and never through the console: the decision
records its own event with proof `phone` and the phone's credential, and beside
it an `access.phone_decision` event (item: the phone; payload: its name and
credential, the decision, each item's id and hash, the SHA-256 of the signed
message and the signature). A refused one records `access.phone_refused` with a
fixed reason. Its approval with no passkey or Touch ID proof still goes to the approve
core, which refuses it: a chain is no proof. A key device, a relay to a server
without peer_auth, and any other chain carry their agents, never your hands, and
the refusal says why: make these decisions in the console of the server you sign
in to, in a terminal on the server itself, or in a terminal of your own behind a
relay you map. The reads stay open to a device, and so do the writes an agent
may make: `seam` on a client computer reads the console's JSON through its relay,
and the Touch ID helper there approves through it with its own signature.

Read the shape of that list. There is no "create memory", no "edit note", no
"delete memory", no "add task", no "start session". The direct writes to knowledge
state are **archive** and **restore a memory**, **delete a note**, **approve a
captured plan**, the **star**
flag, and - with write screening on - **releasing a held write**, which lands
exactly what an agent wrote, never text of the console's own; the rest either
manage gardener proposals - which are themselves
proposals, reviewed before they do anything - or move a task the way
`tasks_update` does (release its claim, mark it done, drop or reopen it, mark
its gate as handled or say what it waits on), or record a decision about the
work (a repo lock's declaration or hold, a project's isolation, the mishaps
marked reviewed), or set a configuration knob (briefing overrides, feature
switches, project families, the update switches, the gardener's switches, the
backup schedule and folder) that shapes future briefings, what is exposed, or
how the install runs, without touching any memory's content. **Back up now** and **Delete a backup** make and remove copies of the
data, never the data itself. The console level is presentation state of the same kind: it changes
what this console shows you and nothing else. The access, lock, unlock and
approver rows exist only with [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/) or access
requests on (both optional, and off by default; every one of those routes
answers 404 otherwise), and they are your decisions about who may reach a
project, not writes to knowledge: they record requests, leases, grants, moves
(a move ends the conversation's session and opens its continuation in the
project it moved into), console unlocks, locks and approver credentials, and
never a memory's or a note's content. The one an agent calls, **Ask for access**, only files a request for
you to decide. **Update now** and **Resume
automatic updates** act on the install rather than on knowledge: the first
starts the same backed-up update `seamlessd update` runs, the second lets
automatic updates run again. A **restore** is the one write that changes
knowledge wholesale, and it puts back what a backup of this install held,
never text of the console's own: the data from before is saved as a backup
first, so a restore is itself undone by restoring.

This is deliberate, and it is the same principle as
[the gardener's](https://thereisnospoon.org/docs/concepts/gardener/) propose-only default. The store is written
by agents doing work, with provenance attached. A console that could quietly edit
a memory would produce knowledge that came from nowhere, attributable to no
session, explaining nothing.

Every write action redirects back with a flash message (`?notice=` for success,
`?error=` for failure) rather than rendering a result page in place, so a reload
never repeats the action. With script, a success notice surfaces as a toast and
both parameters are stripped from the address bar, so a later live refresh never
replays a message about an action that already happened; an error also stays on
the page as a banner.

Decisions follow one contract. A decision that can be taken back asks nothing:
its notice names what was decided, and the toast offers **Undo** for eight
seconds (the answer names the undo, itself one of the write actions above, in
a response header only the console's own script reads; without script the
notice says where the undo is). A decision that cannot be taken back asks in
the page first: the button turns into a second one to press. After a decision
the keyboard focus moves with the work, to the row that took the decided
one's place, never to the top of the page. A decision key acts only on the
row that holds the focus.

## Signing in

There is one credential in the whole system: the static bearer key
(`mcp.api_key`). It guards `/api/mcp`, the hook endpoints, and the console alike.

Two ways to present it:

- **A browser** trades the key for a cookie at `/console/login`. The cookie value
  is a SHA-256 hash of the key, not the key - so the raw credential never sits in
  the browser's cookie jar. It is `HttpOnly`, `SameSite=Lax`, and scoped to
  `/console`. The login page is one card. Opened on the server itself
  (`127.0.0.1` or `localhost`) it leads with the command that opens the console
  signed in, `seamlessd console-open`, with a Copy button, and the key's field
  and **Sign in** follow; opened from another computer the field leads, since the
  command signs in on the server alone. **Where is my key?** is folded under
  both: the config file that holds the key, and `SEAMLESS_MCP_API_KEY`.
- **The `seam` CLI** sends the key as a bearer token on the `Authorization`
  header, and asks for JSON.

Unauthenticated browsers are redirected to the login page with a `?next=` that is
validated against an open-redirect (an off-site or absolute candidate becomes
`/console/`). Unauthenticated JSON callers get a 401.

Public routes are the login page, the static assets (`console.css`,
`interactions.js`, `search.js`, `favicon.svg` and the rest under
`/console/static/`) and the service worker at `/console/sw.js`. Everything else
requires the key.

Every answer, public or not, carries the same headers: `nosniff`, a refusal to
be framed, no referrer, and the console's
[Content-Security-Policy](https://thereisnospoon.org/docs/concepts/security/#outbound). No page holds a
script of its own: each links script files under `/console/static/`, and what
a script needs from its page it reads from the page's markup. The policy
names no host, so it is the same on `127.0.0.1`, behind a proxy and under a
tailnet name. It reports only for one release, in the browser's own console,
and is enforced from the next.

A browser sends its cookies to every port of the same host, so a program that
can open your browser on another local port receives the console cookie too.
Today that adds nothing to what reading the key gives such a program. A
[console unlock](https://thereisnospoon.org/docs/guides/peer-auth/) of a locked project is worth more, and so
is a passkey sign-in, so neither is just a cookie: each also needs a key the
browser keeps for the console's own address, and a service worker signs each
console request with that key. The service worker runs in a browser that has
started an unlock, and under passkey sign-in in every signed-in browser.
Before an unlock or a sign-in the page asks the daemon for the worker again,
and when an upgrade brought a new one, it waits while the new worker takes
over, so the old one never signs for the new daemon. The worker and its key script
(`/console/static/browserkey.js`) are served `no-cache`, so the browser checks
with the daemon each time it loads them. The other static files are linked by
version ([After an upgrade](#after-an-upgrade)).

### Sign in with a passkey {#sign-in-with-a-passkey}

Set `console.sign_in: passkey` in the daemon's config (off by default; file
only) and restart it, and a browser signs in with a passkey you added, in any
browser, the server's included. No browser needs the key: the login page no
longer takes it, and a cookie derived from it signs nothing in. The `seam` CLI
keeps sending the key.

The sign-in page keeps its sky, and its right column is one card: **Sign in
with a passkey**, how long a sign-in lasts (its hint says which passkeys work
here), then under "no passkey here?" the two other ways in, **Show a code for
the server's terminal** and **Add a passkey on this device**.

- **Signing in.** The login page sets up the browser's key and service worker,
  then asks for your passkey: this device's, one your password manager syncs
  here, or your phone's through the browser's QR prompt. The daemon answers with
  a random cookie and keeps only a hash of it and the browser's key together, so
  the cookie read on another port opens nothing. A sign-in lasts 7 days in that
  browser, or until you sign out from the sidebar (which also drops its console
  unlocks), or until the passkey that made it is removed. A restore signs every
  browser out.
- **A page drawn without the proof** (a hard reload skips the worker) lands on
  the login page, which sets the worker up and asks for the page again. A
  browser that cannot run a service worker (some private windows) cannot sign
  in.
- **Adding a passkey for a new device.** On the server, `seamlessd approvers
  add` prints the Add a passkey address (`/console/passkeys/add` on the passkey
  origin). It is not a secret: anyone who reaches the console can open it, and
  nothing is added until you approve. Open it on the device and create the
  passkey; the page shows a short code and the key's fingerprint. Run
  `seamlessd approvers approve --code 7KQ2-M9XD` on the server (as the daemon's
  account under peer_auth; the page shows the exact command). It shows the same
  name and key and asks before it adds, so it runs only at a terminal (over
  ssh, `ssh -t`), and no flag skips the question. Approve only a code your own
  device shows.
- **No passkey at hand.** **Show a code for the server's terminal**, under "no
  passkey here?", begins a terminal sign-in: the browser gets a cookie bound to
  its key and shows, as steps, the code, the command that approves it and what
  that command will show of this browser,
  `/usr/bin/sudo -k -u _seamless /usr/bin/env SEAMLESS_CONFIG=/opt/seamless/etc/seamless.yaml /opt/seamless/bin/seamlessd console-open --sign-in --code 7KQ2-M9XD`
  under peer_auth (`seamlessd console-open --sign-in --code 7KQ2-M9XD`
  without it). Approved, that browser is signed in for 7 days, as with a
  passkey, and the page goes on by itself. The command first shows the browser the code names (when it began, its address and User-Agent) and asks; say yes only to a code your own browser shows you now. The code signs in no other browser,
  so reading it off your screen gives nothing away. It is the way back in when
  every passkey is lost: add a new one from the Add a passkey page.
- **Synced passkeys.** A passkey synced through iCloud Keychain, Google Password
  Manager or another password manager is one passkey: add it once, and every
  device it syncs to signs in, with nothing more to add. A device without it can
  use your phone's passkey through the browser's QR prompt.
- **The server's name.** A passkey works only for the name it was made for. One
  made for another site, or for `localhost` on another install, does not work
  here. With `localhost` passkeys only a browser on the server itself can make or
  use one. Renaming the server, or turning TLS off, strands every passkey made
  for the old name (doctor names them).

### Approvers {#approvers}

Under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/), `/console/approvers` lists the passkeys
and Touch ID keys that approve: one card per key, with what it is (a passkey, a
synced passkey, or Touch ID in the agent's dialog), when it was last used and
the day it was added. A key's hint (its three dots) holds its id and the command
that removes it, run in your own terminal as the daemon's account. The page
never removes a key: the console's key is no proof of you.

**Add one** offers two tiles. **A passkey** takes three steps: name it and
create it in this browser, make its one-time code in your own terminal (the page
shows the command, with Copy; the code enrolls only the passkey you just
created), then enter the code. **Touch ID on a Mac** is `seam touchid enroll`,
with Copy. Under passkey sign-in a passkey is added from the device that will
hold it, so the passkey tile links the Add a passkey page and the command that
approves its code instead. With passkeys off, or on an address that is not the
passkey origin, the tile says so. The Add a passkey page walks the same way in
three steps: create it there, approve its code on the server, sign in with it.

With [warrants](#warrants) on, **Export for executors** lists the passkeys an
executor would pin, with their fingerprints, and downloads the pinned-keys
document (`seamless-warrant-keys.json`), the same `seamlessd approvers export
--warrants` prints. Only passkeys enrolled under this daemon's relying party are
listed: no other one can sign a warrant here. An executor never fetches keys, so
the section says when the passkeys changed since the last export, and
`seamlessd doctor` warns about it (`warrants.keys_export`): export again, and
re-pin every executor.

### `make console`

```bash
make console          # open in the default browser, already signed in
make console-chrome   # same, but force Google Chrome (your own account only)
```

This builds, then runs `seamlessd console-open`, which renders a one-shot
self-submitting login page to a `0600` temp file and opens it. The page POSTs the
key to `/console/login`, which sets the cookie and 303s into the console - so you
land on an authenticated page with nothing to paste. It refuses to run if
`mcp.api_key` is empty or the server is not answering `/healthz`. Under passkey
sign-in, console-open opens the sign-in page instead and writes no page and no
key.

`make console-chrome` is for your own account with Claude in Chrome: an agent there
drives your Chrome, so this hands the auth cookie to the browser it can see.
(`--browser` is macOS-only.) Never run it from an account that runs agents
unattended: once Chrome has run for a while it installs Google's updater, which
writes LaunchAgents into that account. On a Mac the target therefore refuses,
before it builds anything, unless it runs in the account's own desktop session. An
ssh login is refused too.

## Getting around

The sidebar is six **places**, one for each thing you open the console to do:
**Home** is where you decide, **Work** where you follow the plans and tasks,
the **Diary** where you look back, **Agents** where you watch them, the
**Library** where the knowledge is, and **System** where the console is run
from. The place you are in lists its screens under its name; the others are one
row each, and a place's row opens the first screen it lists for you. The Diary
is a place while that [optional feature](#optional-features) is on.

| Place | Screen | Key | From | When |
|---|---|---|---|---|
| **Home** | [Home](#home) | `g` `o` | Basic | |
| **Work** | [Projects](#projects) | `g` `w` | Basic | |
|  | [Plans](#plans) | `g` `p` | Basic | |
|  | [Tasks](#tasks) | `g` `t` | Basic | |
|  | [Repo locks](#locks) | `g` `b` | Standard | the feature is on |
| **Diary** | [Diary](#diary) | `g` `d` | Basic | the feature is on |
| **Agents** | [Now](#now) | `g` `n` | Standard | |
|  | [Sessions](#sessions) | `g` `s` | Basic | |
|  | [Board](#board) | `g` `j` | Basic | the message board is on |
|  | [Interactions](#interactions) | `g` `i` | Advanced | |
|  | [Mishaps](#mishaps) | `g` `f` | Basic | |
| **Library** | [Memories and notes](#memories-and-notes) | no key | Basic | `g` `m` opens it at the memories, `g` `e` at the notes |
|  | [Knowledge sky](#knowledge-sky) | `g` `q` | Basic | |
|  | [Review](#gardener) | `g` `g` | Basic | |
|  | [Held writes](#held) | `g` `h` | Basic | write screening is on, or restricted accounts are configured |
|  | [Labs](#labs) | `g` `l` | Standard | research is on |
|  | [Search](#search) | no key | no row | the search field above the places opens it |
| **System** | [Settings](#settings) | `g` `,` | Basic | |
|  | [Access requests](https://thereisnospoon.org/docs/guides/peer-auth/#requests) | `g` `a` | Basic | `peer_auth` locks a project, or read grants are on |
|  | [Warrants](#warrants) | `g` `u` | Basic | the feature is on, under `peer_auth` |

Five sections of [Settings](#settings) and the trials were screens once, and
their keys still open them: `g` `y` [System](#system), `g` `v`
[Privacy](#privacy), `g` `z` [Families](#family-fences), `g` `c`
[Devices](#devices), `g` `k` [Approvers](#approvers), and `g` `x` the trials in
[Labs](#labs).

**From** is the first [level](#choose-how-much-you-see) that lists the screen.
A level only removes rows: the order, the names, the addresses and the keys are
the same at each. A screen it leaves out still opens from a link, from the
palette and from [Home](#home), which lists what waits on you at every level
whatever screen it belongs to.

Above the places, a **Search or jump to** field opens the command palette;
a quiet row that counts what the levels above yours add (**10 more screens**)
and the account row (the server the console runs on, by its machine
name, the theme, [Help](#help), sign out) close the sidebar. With everything on
it fits a window 900px tall; in a shorter one only the places scroll, with a
fade at an edge that has more beyond it. The sidebar collapses to an icon rail
(the header button, or `\`) and remembers that per browser. In a window between
721 and 1100px wide it starts as the rail, so the page keeps its room, until you
expand it there. Under 720px it becomes a drawer behind the menu button, with
every row's label and badge: it lies over the page, which takes no focus
while it is open, and the open place's screens stand two in a line.

A number beside a row is one of three kinds:

| Kind | Row | Shows |
|---|---|---|
| **Need you** | Home | A pill while something waits on you, and nothing at zero: **Waiting on you** and **Loose ends** added up, the number in [Home](#home)'s head. It is the only counted badge in the sidebar, whichever screen the thing belongs to. |
| **To tend** | Mishaps (reports since you last marked them reviewed), Review (proposals waiting for a decision) | A plain number while there is something to tend, and nothing at zero: the size of a housekeeping queue that no agent waits on, on the screen's own row while its place is open. It is never part of Home's count. |
| **Live** | Agents | The agents live right now, dimmed at zero. |

The other rows carry no number: their totals are at the head of each
screen. On the collapsed rail Home carries a dot on its icon while something waits on you, and on a
phone the menu button carries one.
Housekeeping lights neither. The badges follow the live refresh like the rest
of the page.

Every screen title carries an (i) button that says, in a sentence or two, what
the screen is for. It ends with **Read more**, which opens this guide's section
on the screen beside the page.

### Help {#help}

`?`, or the **?** in the account row, opens Help over any screen, with three
tabs:

- **This screen** - what the screen is for, **Read more** to its section of
  this guide, and the glossary's words the screen uses, each with its line. On
  a Settings section it is that section's.
- **Words** - the [glossary](https://thereisnospoon.org/docs/reference/glossary/), every term of it, with a
  filter.
- **Keys** - the [keys](#keyboard): this page's first, then the rest.

The arrow keys move between the tabs. A second `?`, `Esc`, the close button or
a click beside it closes Help, and the focus goes back to where it was.

The guide is in the binary: this page, the glossary, the quickstart, the first
prompts, the concepts and the guides the console's screens lead to. They are
the text of the version that is running and need no network. `/console/help`
lists them, `/console/help/<page>` is one, and `?s=<anchor>` is one section of
it; a link from a screen opens in the [reading panel](#read-in-place). A page
as long as this one opens on its contents. A page that is not in the binary
opens on the documentation website, in a tab of its own, and its link says
**(website)**. The website has the latest text of every page.


### Read in place {#read-in-place}

A plain click on a link to a memory, a note, a task, a plan, a session, an
event or a trial, or to a section of [the guide](#help), opens it in a wide
panel over the page. The page stays as it
was behind it: never reloaded, its scroll and open folds kept, its live
updates going on. A click on a row of Sessions, Search, Mishaps, the Tasks
list or a project's tabs does the same. A project link still opens the project.

- The panel's header says where the item lives (its project, then Memories,
  Notes, Tasks and so on, or a task's `plan:<slug>`), with **k** and **j**
  for the previous and next item of the list it was opened from, **Open full
  page**, and **Esc Close**. On a phone it takes the whole screen.
- `Esc`, **Close**, a click beside the panel or the browser's Back closes it,
  and focus goes back to the link that opened it. A link inside the panel
  opens that item in it, a step that Back takes back.
- The address carries `#peek=` and the item, so a reload opens the panel
  again.
- An action inside it (**Mark done**, the star on a memory, a note or a
  task, **Archive** and the rest) applies there: its message shows, and the panel shows the item as it is
  now, or closes when the item is gone (a deleted note). The page behind
  catches up through its live refresh.
- A `Cmd`/`Ctrl`-click, a middle click, or a link from outside the console (an
  agent's message, a new tab) opens [the item's own page](#item-page). When
  you go there from a console page (**Open full page**), its way back reads
  **Back to** that page's title and returns there.
- The [Diary](#diary) and [Interactions](#interactions) keep the pane they
  open beside the day or the feed.

### What a color means {#colors}

A status color says the same thing on every page:

- **Amber** waits on you: a gate that names you, a plan or a proposal to
  approve, an update that is yours to decide.
- **Coral** counts what you have to act on, in the sidebar and beside **Needs
  you**.
- **Green** is done, healthy or live.
- **Red** is broken: failed, a lapsed claim, or a task in progress that nobody
  holds.
- **Gray** asks nothing of you: ready, blocked, waiting on somebody else,
  stalled, retired. **Indigo** is the same with an agent on it (in progress), and
  it marks what is selected, focused or clickable on every page.

The word is always there too, so no state is a color alone. A memory's kind is
no state: it is a small colored dot before the kind's word.

### Hints, switches that save at once, and time left {#shared-parts}

Settings and the lock screens share a few parts.

- **A hint** is a small (i) beside the thing it explains. It opens on hover,
  on keyboard focus, or with a tap, which pins it open on a phone. `Esc`, a
  tap outside it, or opening another hint closes it, so one is open at a time,
  and an `Esc` that closes a hint leaves open what lies under it. Its words
  are in the page: a screen reader reads them with the button.
- **A switch that saves at once** posts as soon as it changes, through the
  same in-place path as every other console write, and waits, disabled, for
  Seamless to answer. The toast then names the change ("Diary is off.")
  with **Undo**, which posts the values from before it. A save that fails puts
  the switch back and says why, with **Try again**. One that was saved while
  the page could not be refreshed says so, with **Reload**. Typing never saves: a form
  with a typed value (a number, a folder) keeps its **Save** bar. A toast with
  a button stays for eight seconds, and for as long as the pointer or focus is
  on it.
- **Time left** on a lease, a grant or an unlock reads "2 h 41 m left". It
  counts down every 30 seconds while the page is in sight, turns amber from 30
  minutes, when renewal warnings start, and stops at **ended**. Its tooltip is
  the end, in your own clock. A lease with no end of its own reads **until the
  session ends**.
- **Steps** list a ceremony with more than one step, each done (a check), the
  one under way, or still to come, numbered: a restore's progress in
  [Backups](#backups) is one.
- **The source chip** in a [Settings](#settings) section's head says where its
  values come from: **Config file**, **Set here** with **Reset**, or **Config
  file decides** with a lock when the config file makes a value final. Its
  hint says more.

### The command palette

`Cmd/Ctrl+K`, the sidebar's search field, or `/` on a screen with no filter of
its own opens the palette. With nothing typed it offers **Recent** (the
memories, notes, tasks, plans, sessions, projects, labs and trials you last
opened in this browser, by their titles; an event page is never kept), **Jump
to** (every screen the sidebar offers, a closed place's included, each with its
place and its shortcut, plus Search and each Settings section the level shows;
Home's row says how many need you), and **Actions** (switch
theme, collapse the sidebar, [Help](#help), its words, the keyboard shortcuts,
change the experience level, and lock a project: Privacy's Locked card).
Typing matches screens, places and actions instantly, and a screen also by a word of
the line that says what it is for: "version" finds Settings > Your setup. What
the sidebar leaves out is named under **Not in your sidebar**, with where it
lives: a screen or a Settings section above your
[level](#choose-how-much-you-see) ("Briefing: a Settings section at Standard"),
which opens under the level note, and an [optional feature](#optional-features)
that is off, which opens its switch. A word of the [glossary](https://thereisnospoon.org/docs/reference/glossary/)
answers with its line, and opens Help at it;
from two characters on it also searches memories, notes, tasks, plans, trials,
projects, and sessions through the same route as [Search](#search), showing the
groups the level offers. A result whose title or slug is what you typed,
begins with it, or holds every word of it, comes first under **Best match**,
three at most: an open task before a closed one, and after the screens when a
screen's name begins with the same words. `Cmd/Ctrl+C` copies the highlighted
task's id or plan's tag. Each group shows up to five, starred matches first and
marked starred, and of the tasks the open ones before the closed; a group with more shows its count as **5+** and ends with
**More in Search**, which opens Search narrowed to that kind. An exact name of
a superseded or archived memory finds it here too, with its status. The
palette reads the words the way Search does: the short ID a task row prints
finds its task, a kind or a project named alone filters (one line says so), a
session shows the line that matched, and a query that finds nothing offers the
nearest indexed words under **Did you mean**; choosing one searches again
without closing the palette.

### Keyboard

One key means one thing on every screen. Lists share their row keys: Home,
Now, Tasks, Plans, a project's Plans & tasks, the Diary, and the Library with
its lists of memories and notes.

| Keys | Does |
|---|---|
| `Cmd/Ctrl+K` | Search or jump to a section. The palette's **Actions** are the keys that would act now, by name: on the row in focus (**Mark done: ...**, **Copy the id ...**) and on the page |
| `/` | Focus this screen's filter; open the palette where there is none. `Esc` leaves the filter again, back to the row the focus came from |
| `g` then a key | Go to a section (pressing `g` shows every key it can take, until your next key, `Esc` or a click): `a` Access requests, `k` Approvers, `o` Home, `n` Now, `i` Interactions, `f` Mishaps, `d` Diary, `w` Projects, `p` Plans, `t` Tasks, `s` Sessions, `b` Locks, `j` Board, `m` Memories, `e` Notes, `q` Knowledge sky, `g` Review, `h` Held, `l` Labs, `x` Trials, `u` Warrants, `y` System, `v` Privacy, `z` Families, `c` Devices, `,` Settings. Where the screen you land on has a row that waits on you, the focus starts on it |
| `j` / `k` | The next / previous row of a list. From a row, `Down` / `Up` do the same; with no row in focus they scroll the page |
| `]` / `[` | The first row of the next / previous group (a lane, a fold, a section of the list) |
| `Home` / `End` | From a row: the first / last row |
| `Right` / `Left` | Into a row's own rows (a fold opens first) / back out to the row above. On a plan's card `Right` goes into the steps the card names, and from one of those it opens the card, on that step |
| `Enter`, `o` | Read the row in focus in place, in the [reading panel](#read-in-place). `Enter` on a button or a link inside the row presses that instead. A plan's card opens the plan's page, and a row of a project's **Waits on you** its item on Home |
| `Shift+Enter` | Open the row's own page |
| `c` | Copy the id of the row in focus (a task's whole id, a plan's `plan:` tag); with no row in focus, the task the reading panel shows, else the task whose own page is open. See [the id chip](#tasks) |
| `Esc` | In an answer you are writing on a row, in the reading panel or on a task's page: leave it, back to the row or the panel. What you typed stays |
| `C` | `Shift+C`: the same, with the task's title after the id, as one line to paste to an agent |
| `a` | The row's decision: **Send answer**, **Mark as handled**, **Mark done**, **Approve**. On a gate that asks a question the key first puts the caret in the answer, and Enter sends it. A gate with no question, and any other decision that cannot be taken back, asks in the page first; press `a` again, or Enter, to confirm |
| `x` | **Drop** the row's task. It asks first |
| `a`, `x`, `r` | In the [reading panel](#read-in-place) on a task, and on a task's own page: the same three for the task shown |
| `x`, `.` | In the [Library](#library-select): select the row in focus, or take it out again / go to the decisions over the selected rows. `Shift`-click selects from the last row you ticked to this one, and `Esc` clears the selection |
| `r` | **Release** the row's claim. It asks first |
| `s` | Star or unstar the row (a plan card) |
| `z` | Press the button of the notice while it shows: **Undo**, **Try again**, **Copy again**. After two decisions in a row the notice offers the one before too: `z`, then `z` again |
| `p` | Open the project switcher on a screen that has one |
| `t`, `Left` / `Right` | On the Diary: today, the day before / after |
| `a` / `x` | On [Review](#gardener): with a group in focus, the group's decision / dismiss the group, each of which asks in the page first when the group holds more than one (`a` or `x` again confirms); with a proposal's row or the reader in focus, apply / dismiss that proposal. `j` and `k` step the groups, `Right` goes into a group's proposals and `Left` back out. With the focus anywhere else the keys do nothing. An apply that cannot be undone asks in the page first; press `a` again to confirm. `z` presses the notice's **Undo**, which takes a whole group back |
| `a` / `x` | On [Home](#home): decide / refuse the open card, with the focus on it or nowhere; in [the queue](#the-queue), the item the pane shows, only while its row or the pane holds the focus. With the focus anywhere else the keys do nothing. On a gate with an empty answer `a` first puts the caret in the answer; a decision no route takes back asks in the page first, and `a` again confirms. A decision that takes your passkey or an approver's key opens its own page |
| `Enter` | On [Home](#home), on the open card or with nothing in focus: put the caret in the card's answer; `Enter` there sends it |
| `n`, `Esc` | On [Home](#home) and in its queue: put the caret in the answer of the gate shown / leave the answer, back to its card or row; what you typed stays. In the queue `Esc` from the row or the pane goes back to the briefing |
| `h` | On [Home](#home): copy the id of the first task under **Hand out next** you have not copied yet |
| `l` | On [Home](#home): not now. The open card goes to the back of the deck and the next one opens; nothing is decided, and the browser's Back brings the card back |
| `2`, `3`, `4`, `5` | On [Home](#home): open the card with that number, of the ones under the open card, as pressing it does |
| `j` / `k` | In a library rail (Home, Review, Labs, Trials): the next / previous item. On [an item's own page](#item-page): the next / previous item of the list it is in |
| `\` | Collapse or expand the sidebar |
| `?` | [Help](#help): what this screen is for, the words, and these keys, this page's first. `?` again closes it |
| `Esc` / `k` / `j` | In the [reading panel](#read-in-place): close it, back to the row / the previous / the next item of the list it was opened from |
| `Esc` | Close the top thing, one at a time: the palette, Help, a menu, a [hint](#shared-parts), an armed Confirm, the drawer, the reading panel |

A decision key acts only on the row that shows the focus ring, and only on a
button you can see: a plan step's actions are inside the step, so open it
first (`Space`). After a decision the ring moves to the row that took its
place, and a row keeps the ring through a live refresh. No key acts while you
type in a field, while a modifier is held (but for `Cmd/Ctrl+K` and
`Shift+Enter`), or while an input method is composing.

The `g` map is read from the sidebar itself, closed places included, and both
lists of it (the hint `g` opens and [Help](#help)'s Keys tab) go place by
place. A screen switched off in
Settings - or one the [level](#choose-how-much-you-see) leaves out of the
sidebar - takes its shortcut with it, and brings it back when it returns.

While Help or the phone drawer is open, Tab stays inside it and
the page behind takes no focus; `Esc` closes it and gives the focus back.

### Screen readers, touch and contrast {#screen-readers-touch-contrast}

- The sidebar says which page is shown, and a project's tabs say which one is
  selected. Home, the Knowledge sky, Plans, Tasks, a project's page and the Diary
  have one page title and a heading for every group and every card under it, with no
  level skipped.
- When the number of things waiting on you changes while a page is open, it is
  said once, quietly ("Needs you: 3."). Nothing else about a live refresh is
  read out.
- On a touch screen, buttons, fields, tabs and the sidebar's rows are at least
  44px tall, and a field's text is large enough that a phone does not zoom in
  when you tap it. The small marks inside a row (copy, star, a task's id) keep
  their size.
- Every page's title stands at the same left edge, and a page is at most 1680px
  wide; one that is read rather than scanned (a task, a memory, Help) stops at
  1280px, from that same edge.
- The daily screens fit a window from 320px wide with no sideways scrolling. A
  chart's **Show as table** scrolls inside its own box when the table is wider
  than the page, and on a phone a page's note (the info button beside its
  title) opens across the title bar.
- In a forced-colors mode (a Windows contrast theme) the element in focus
  carries an outline.

Moving between screens keeps the sidebar in place and settles the new content
in (cross-document view transitions, where the browser supports them), and
hovering a console link prefetches its page. Neither runs any code of the
destination page early; both degrade to a plain navigation. An item's own
page is not prefetched: a click on its link [reads it in place](#read-in-place),
so the page would be fetched for nothing. A prefetched page was drawn when you
hovered its link: if something it shows changed since, it refreshes once as it
opens.

### Ambient signals

The console shows activity without asking to be read. The line along the
sidebar's edge - the Seam - carries each event from the live stream as a spark
that travels to the row it belongs to (its place's, while that is closed) and
lights that row's icon:
cyan for context reaching an agent, green for knowledge written, red for
something wrong, indigo for everything else. It also rings the daemon's
dot in the sidebar and the page's live dots once. One spark a second at most:
a tool call or a prompt, which a busy fleet records without end, sends none
except on Now. The sky behind the pages
brightens with the recent event rate, tool calls included, and settles when the fleet is idle; the
dot dims while the live stream is down. An agent working right now says so on
its card on the Now screen, and a live session has a lit dot on its face.
On the first page a browser tab shows, the page settles into place and headline
numbers count up, all within a quarter of a second and with every word legible
from the first frame; later pages in that tab appear at once.

All of it is decoration over data the page already states: nothing here changes
a number, and `prefers-reduced-motion` stills every part of it (the Seam sends no
sparks, numbers render at their value). Nothing loops: between events every
screen holds still, so a console left open draws next to nothing while the
fleet is idle.

### After an upgrade {#after-an-upgrade}

Every page links its stylesheets and scripts by their version, a digest of the
file this build serves (`/console/static/console.css?v=...`). The browser
keeps each one until a build changes it, so the first page load after an
upgrade uses the new stylesheets and scripts, and loads after that fetch none
of them again. A page links the stylesheet every page shares and, where the
screen has rules of its own, that screen's
(`/console/static/screen-now.css`); a Settings section links one more, for the
list beside it. The icons are one file too
(`/console/static/icons.svg`), which a page names once per icon and the
browser fetches once. A static file asked for without its version, such as the
worker's import of `browserkey.js`, is checked with the daemon on each use.

For a day after an upgrade every page carries one line that says so, with a link
to the release notes; **Got it** sets it aside in this browser. On the upgrade
that brought the [places](#getting-around) the line also says where the
screens went.

A tab left open across an upgrade keeps the stylesheet and scripts it loaded
first while its views update in place. When the daemon now serves different
ones, the page says so once, in the corner: "Seamless was updated. Reload this
page to use the new version." The console never reloads the page itself;
Reload does, when you choose.

## Choose how much you see

The console has three **experience levels**. They change what the console shows
you and nothing else: your agents get the same briefing, the same MCP tools, the
same hooks, the same recall, and the same gardener at every level. The level is
presentation, stored for this installation's owner rather than per browser, so
your phone and your laptop agree.

**Basic** is the essentials, for someone who installed Seamless because they use
Claude Code or Codex and wants to know it works: the work the agents follow
(Projects, Plans, Tasks), what they did (Sessions) and what went wrong
(Mishaps), what they remember (Memories, Notes), cleanup suggestions to accept
or decline (Review), and what reached them (the Knowledge sky, with one line
for the last day) - plus the Experience, Features, Your setup, Updates,
Backups, Gardener and Locked projects settings. [Home](#home) is the same screen at every level:
what waits on you, and at its foot one line that says which agent clients are
working here, whether semantic recall is on, when the last briefing went out,
and the version (which says when a newer release is out).

**Standard** adds watching the agents live and looking after the server: Now
(and Locks, and Labs, when their features are on), the
Knowledge sky's window and vitals, the System, Privacy, Families, Briefing and
Workspaces settings, and the finer controls on the screens Basic already had.

**Advanced** is every screen and every knob: Interactions (the tool-call
transport), Retrieval's charts (a fold under Review's ledger), a project's
Context tab, the Knowledge engine settings, and raw event payloads.

A fresh installation starts at **Basic**, and Home's [getting-started
lines](#getting-started) end by offering all three. Beside the levels they list
every [optional feature](#optional-features), one line each, with an unchecked
box while it is off: a box rides with whichever button you press, and unticked it
changes nothing at any level. They are features, not part of a level, because
they change what your agents receive (see [Held writes](#held)), can do (the
[message board](#optional-features) carries messages between their sessions; a
[warrant](#warrants) asks for an action you sign) or can reach ([family
fences](#family-fences)); once the lines are gone, Settings > Features is the way
in.
**Settings > Experience** shows the level you are on, with the three levels side
by side, the list of what each one shows, and for a level above yours a line on
what each screen is for. The row at the foot of the sidebar (**10 more
screens**) and the palette's **Change experience level** action go there too.

**Hidden, not locked, and never a dead end.** A level removes screens from the
sidebar and the shortcut map; it never locks them. [The
palette](#the-command-palette) still names them, with where they live
("Now: a Standard screen"), and so does every link that leads to one. A link
to a screen above your level -
from these docs, an agent's finding, a briefing, a bookmark - still opens it,
under a note saying it is not in your sidebar, with a button to switch;
**Got it** sets the note aside for that screen in this browser. JSON
callers (`?format=json`, and so the `seam` CLI, `seam doctor` included) get the
same answer at every level.

**Upgrading keeps every screen.** An installation that already recorded sessions
before levels existed is set to Advanced by a one-time upgrade step, so nothing
you were using disappears; Settings > Experience says the level was set by the
upgrade, and one folded line on Home announces the choice once.

Levels and [optional features](#optional-features) compose: a screen shows when
its feature is on **and** the level includes it. Features change what exists -
for the console and for agents alike; the level only changes how much of it you
see. The level can also come from the config file or environment (`console.level`,
`SEAMLESS_CONSOLE_LEVEL`) - a choice made in the console wins until you reset it
there. See [Configuration](https://thereisnospoon.org/docs/reference/configuration/).

What each level shows, generated from the console's own registries:

### Screens

| | Basic | Standard | Advanced |
|---|---|---|---|
| **Home** | shown | shown | shown |
| **Projects** | shown | shown | shown |
| **Plans** | shown | shown | shown |
| **Tasks** | shown | shown | shown |
| **Repo locks** - while the repo_locks feature is on | - | shown | shown |
| **Diary** - while the diary feature is on | shown | shown | shown |
| **Now** | - | shown | shown |
| **Sessions** | shown | shown | shown |
| **Board** - while the message_board feature is on | shown | shown | shown |
| **Interactions** | - | - | shown |
| **Mishaps** | shown | shown | shown |
| **Memories and notes** | shown | shown | shown |
| **Knowledge sky** | shown | shown | shown |
| **Review** | shown | shown | shown |
| **Held writes** - while the screening feature is on | shown | shown | shown |
| **Labs** - while the research feature is on | - | shown | shown |
| **Search** - no sidebar entry: the palette and links reach it | shown | shown | shown |
| **Settings** | shown | shown | shown |

### Settings sections

| | Basic | Standard | Advanced |
|---|---|---|---|
| **Experience** - How much of the console you see, and how it looks | shown | shown | shown |
| **Features** - Optional features, for the console and agents alike | shown | shown | shown |
| **Your setup** - Version, files, and what is connected | shown | shown | shown |
| **Updates** - New releases, and whether this install checks for and installs them | shown | shown | shown |
| **Backups** - Automatic backups, the folder they go to, and restoring one | shown | shown | shown |
| **Gardener** - Who may apply what the gardener suggests, and what applies by itself | shown | shown | shown |
| **Locked projects** - Lock a project, so even its own agents ask you first | shown | shown | shown |
| **Devices** - The other computers that use this server, and how to pair one | shown | shown | shown |
| **Approvers** - The passkeys and Touch ID keys that prove it is you | shown | shown | shown |
| **System** - Every part of Seamless on this server, and whether it runs | - | shown | shown |
| **Privacy** - What your agents can reach, and where each project's knowledge may go | - | shown | shown |
| **Families** - Projects grouped because they work together, and the fences around them | - | shown | shown |
| **Briefing** - What every new agent session starts with | - | shown | shown |
| **Workspaces** - Projects, repo routes, and families | - | shown | shown |
| **Knowledge engine** - Semantic index, ranking, storage, and policy | - | - | shown |

### Within screens

| | Basic | Standard | Advanced |
|---|---|---|---|
| **Projects: reach, the Reach sort and the Reach window** | - | shown | shown |
| **Projects: the links to how knowledge crosses projects** | - | - | shown |
| **Sessions: the Kept filter** | - | shown | shown |
| **Sessions: the Sort menu** | - | shown | shown |
| **Sessions: a session's review signals** | - | shown | shown |
| **Memories and notes: the Reach and Asked for sorts** | - | shown | shown |
| **Memories and notes: the Never reached filter** | - | shown | shown |
| **Memories and notes: the asked-for score on a memory's page** | - | shown | shown |
| **Knowledge sky: the observation window** | - | shown | shown |
| **Knowledge sky: the vitals** | - | shown | shown |
| **Knowledge sky: the memories that reached agents most** | - | shown | shown |
| **Review: the Hidden forever list** | - | shown | shown |
| **Review: Retarget on a proposal** | - | shown | shown |
| **Review: Hide forever on a proposal** | - | shown | shown |
| **Review: Retrieval's charts, a fold under the ledger** | - | - | shown |
| **Search: the Updated window** | - | shown | shown |
| **Search: the Sort control** | - | shown | shown |
| **Settings › Features: the source chip** | - | shown | shown |
| **Settings › Features: the agent tool names** | - | shown | shown |
| **Settings › Workspaces: each repo route's host** | - | - | shown |
| **Settings › Workspaces: the repo routes with no project** | - | - | shown |
| **Event pages: the decoded payload fields** | - | - | shown |
| **Event pages: the raw payload** | - | - | shown |

## Three ways to render a page

Every route answers in the shape the caller asked for:

- **HTML** by default - the full page, layout and all.
- **JSON** when the caller sets `?format=json` or an `Accept` header that wants
  JSON and not HTML. This is how `seam` reads the console's data.
- **An HTML fragment** for entity details when the caller passes `?peek=1` - the
  [reading panel](#read-in-place) (or the Diary's or Interactions' pane) loads
  it without a page navigation - or `?reader=1`, the richer
  reader fragment the screens that keep a rail and a reader (Review, Labs,
  Trials) swap in place. A memory, a note, a task and a plan answer `?reader=1` too.

The event page composes its full page from the same `detail-body` block its
peek fragment renders, so the two cannot drift. Session and project
deliberately do not: their fragments are compact summaries of much richer
bespoke pages. Lab and trial detail URLs, and a gardener proposal's
(`/console/gardener/{id}`), render their screen with that entity open in the
reader; a memory, a note, a task and a plan open on
[their own page](#item-page).

Strictly-validated query params (`?sort`, `?scope`, `?tab`, `?w`) return a 400
naming the bad param and listing the valid values, rather than silently falling
back to a default - so an agent driving the console by URL sees the fix.

Every answer to a signed-in request carries a `Server-Timing` header,
`handler;dur=<milliseconds>`: how long its handler took before the first
byte, which for a page is the sign-in check, its queries and the template. A
browser's network panel shows it beside each request, and `curl -D -` prints
it. On `GET /console/events` it is the time to open the stream. An answer to
a request that is not signed in (the login page, a redirect to it, a refusal)
carries no such header, and neither do the static files.

`GET /console/events` is the SSE stream: every recorded event as one JSON `data:`
frame, with a ping every 25 seconds. A `retrieval.injected` frame also lists the
memories that reached the agent as `itemIds` (capped at 48), which is what lets a page point
at exactly what reached an agent. `?feed=interactions` opts into the richer
transport-level rows the Interactions screen consumes. A console tab holds its
stream only while you can see it: 10 seconds after it goes out of sight (a
background tab or a minimized window) it lets the stream go, because a browser
opens only a few connections to a console served over plain http (six in
Chrome) and each open stream keeps one. Shown again, it opens the stream again
and refreshes once to catch up (the Interactions feed fills in the rows it
missed), and a live refresh with no answer after 15 seconds gives up and leaves
the tap-to-refresh pill. An open page never redraws itself without end: it
waits for a burst of events to pass (4 seconds at most), rests 2 seconds
between two refreshes or eight times what the last one took, whichever is
longer, and holds off while you scroll, press or type. Under `peer_auth` the stream leaves out every event
about a locked project this browser has not unlocked, with one exception: an
agent's access request for one, and its withdrawal, arrive as their kind, id
and time alone, so the open page refreshes its Access requests count.

A page refreshes only for the events that change what it shows. Each screen
lists them: a starred memory refreshes Memories and not Mishaps or Locks, and
an agent's read, which only moves a reach number, refreshes Memories and
not Tasks or Plans. Home, Now and a few other screens
show every kind of event and refresh for all of them, and an event of a kind
no screen has sorted refreshes every page. A sorted event's frame names its
`group`, which is what a page goes by. The sidebar's counts do not wait for a
refresh: the stream carries them to a browser page as a named `counts` event,
when it opens, after events whenever they changed, and as a claim's lease runs
out, which no event says. It also opens with a named `recent` event, the time of each group's newest event, so a page drawn
before an event it shows (a prefetched page, or one whose stream opened a
moment late) refreshes once. A refresh leaves alone every part of the page
the server did not change, and a refresh that changed nothing writes nothing.

A live refresh changes the page without a word; only a refresh you ask for
with the pill says **Updated**. A reported mishap also raises a toast that
links to **Mishaps**, and so does anything new that waits on you, with the
screen that acts on it.

### What waits on you, beyond the page {#attention}

The number of things that need you - the number in [Home](#home)'s head and on
its row in the sidebar - is also in the browser tab: ahead
of the page's name ("(3) Home · Seamless"), and on the tab's icon, where a
number past 99 is a dot. At nothing, both are plain again. The number is only
in the tab: a page keeps its own name in the recent pages and everywhere else.

When one more of a kind waits than before, a toast says so in fixed words, with
a link to the screen that acts on it: a gate on you, an access request, a held
write, a lock declaration, a proposed task, a warrant to sign, a plan awaiting
your approval, a lapsed claim, a task in progress with no claim. It never
carries an agent's words or a name. It waits while another toast is up, so it
never takes an **Undo** away. What was waiting when the page loaded is
not said again, and a kind that falls and comes back within a minute is not
new.

A tab you cannot see holds no stream, so one of a browser's hidden console tabs
asks for the counts instead, once a minute, with `GET
/console/events?feed=counts`: the `counts` event's own data as one JSON
document, which ends. It hands the answer to the others, asks nothing while any
console tab is in sight, waits longer after each failure, and stops while the
browser is signed out. A browser slows the timers of a tab that has been hidden
for some minutes, so the number can be a couple of minutes behind there. The
request does not count as you being there: it moves no **Caught up** mark,
extends no sign-in or unlock, and does not hold back an automatic update.
Browsers allow this only over https or on the computer that runs Seamless; at a
plain http address from another computer the tab keeps the number it had when
you left it.

[Notifications](#experience) say the same things on your desktop, once you turn
them on. Your own agents hear the count too, as the
[`NEEDS YOU` line](https://thereisnospoon.org/docs/concepts/sessions/#an-actual-briefing-annotated) of their
briefings.

## Momentum {#momentum}

Momentum is gentle progress cues woven into the screens you already use --
plan finish lines, capture streaks, knowledge payoffs, and project growth --
answering "is this knowledge practice building on itself?" It has no screen
or tool of its own, and it is always on (it used to be an optional feature,
off by default):

- **Plan finish lines**: the agent briefing's plan line names the exact
  remaining steps of any plan at least 80% done, so agents are nudged to close
  it, and [Plans](#plans) draws each plan's exact done/total progress.
- **The capture calendar** on Sessions: a year of daily activity, cell
  intensity from sessions per day, a distinct dot on days that captured
  knowledge (a session left findings, a memory, a note, or a trial), and two
  quiet numbers -- the current capture streak and the longest ever. The streak
  counts covered days, so it rewards capture, not raw usage; a streak of seven
  covered days or more earns a small flame beside the number, and the number
  itself stays verbatim. The grid is an instrument, not wallpaper: hovering a
  cell reads out its day, clicking one focuses the session map on exactly that
  day (a clearable chip names the focus; picking a time window widens back
  out), and the grid is keyboard-walkable -- arrows move a day or a week,
  Enter focuses, all without a page reload.
- **Knowledge payoff moments**: the first time a memory is read by a session
  other than the one that wrote it, the moment lands in the activity ledger
  ("gotcha chroma-boot-race just paid off for the first time") -- once per
  memory, ever -- and the [Knowledge sky](#knowledge-sky) has a **Memory of the month**
  panel naming the last 30 days' top-utility memory with the counts behind the claim.
  The read history decides what counts as first: a memory another session had
  already read before the moment was recorded paid off then, so it is never
  announced now.
- **Maturity stages** on the project board and detail header: each project
  earns a latched stage -- seedling, sprouting, established, deep-rooted --
  from real thresholds over age, memories, event volume, and reach. Stages
  never regress, and the pill's tooltip states exactly what the next stage
  asks for. On the board the pill stands for the stages off the common one: an
  established project's row draws none (a screen reader still reads it). A project the latch sees for the first time is recorded at the
  stage it already holds, with no crossing in the ledger: only a step up the
  latch watched happen is one.
- **The plan-shipped settle** on Plans: the task transition that closes a
  plan's last step -- wherever it lands, an agent shipping over MCP included --
  mints a once-ever plan.shipped moment. The plan's row settles with a single
  wash when it happens while you are watching, the ledger renders it under its
  own flag icon, and the Plans header counts the local month: "Plans shipped
  this month: N".
- **Milestone moments** in the activity ledger: a short latched set of honest
  firsts and counts -- a project's 100th/500th/1000th memory, its 1000th
  answered recall, its first supersession, its first shipped plan, and its
  birthdays -- each minted once ever and rendered under an award glyph with
  the exact claim ("100 memories written in seamless"). A project whose count
  is first checked well past several thresholds gets one row, for the highest,
  with its real count. Milestones accumulate in the ledger only; there is no
  trophy screen.
- **Witnessed unlocks** on Settings: a ranking project's note in Knowledge
  engine reads the date it unlocked, so a latch that used to flip silently is
  witnessed.

Motion keeps one register: every animation plays once -- on a live arrival or
on first render -- and nothing loops. A moment
already on screen when the page loads renders plain; only a new arrival over
the live feed animates. `prefers-reduced-motion` stills all of it, and the
shipped-plan settle is the ceiling: no confetti and no toasts, which belong to
the [arcade](#now-arcade) on Now.

Momentum keeps the console's judged-numbers ethos: every number is real and
verifiable, empty states say so honestly, and there are no punishment mechanics
-- an inactive day is an empty cell, never a warning, and nothing nags or
expires.

## Home {#home}

`/console/`

The console's first screen, at every level: the one decision that matters
most right now, and beside it what your agents did. A decision made here comes
back here. Top to bottom:

- **A greeting and one sentence** computed from the record: how many agents
  are at work, how many of your decisions hold one up right now, and, once you
  have pressed **Caught up**, how many tasks closed since. Beside it a small
  meter has the tasks closed as done today against a usual day (the
  [Diary's](#diary-day)).
- **Getting started** - until an agent has worked here, the five lines that
  lead to it (below).
- **Your move** - what waits on you, one card at a time (below), with the
  count of everything that needs you and **See all**, which opens [the whole
  queue](#the-queue).
- **What moved**, **Hand out next** and **Running now**, beside the card
  (below).
- **For when there is time** - your upkeep, one quiet line each, never
  counted, never a card and never in a warning color: a backup that is
  missing or older than a week is said here.
- **The system** at the foot - which agent clients are working here,
  whether semantic recall is on, when the last briefing went out, any part
  that is in trouble in the words [System](#system) uses for it ("12 hook
  calls failed in the last 24 hours", backups that are failing or stopped),
  and the version. Each part leads to the screen that explains it. A thing is
  said once: backups in trouble are on this line and not among the upkeep, a
  backup that is only due is among the upkeep and not here.

With nothing waiting, the card's place says so (**Nothing waits on you**) and
the rest of the page takes the room.

What describes the system rather than asking you something is on a screen of
its own: what is in motion, who is live and what just happened on
[Now](#now), the projects on [Projects](#projects), and whether stored
knowledge reaches your agents on the [Knowledge sky](#knowledge-sky).

### Getting started {#getting-started}

On an installation no agent has reached, Home is these five lines, and the empty
queue is one quiet line under them. Each ticks by itself, while you watch, from
what Seamless recorded; the first one with no tick is open and says what to do,
and the others say what they wait for:

1. **Seamless is running.** Its version, and the folder your data stays in.
2. **Start an agent in a repository.** The commands for Claude Code and Codex,
   each with Copy. It ticks with the first session an agent client starts. A
   client on this computer whose Seamless hooks are missing or out of date is
   named here with the command that sets them up; the console runs nothing
   itself.
3. **See what it was given.** The last briefing, with its size, which opens. A
   first session in a repository Seamless knows nothing about is given nothing,
   and the line says so.
4. **Teach it one thing.** A sentence to say to your agent, with Copy. It ticks
   with the first memory an agent saves, which opens.
5. **Watch it come back.** It ticks when a memory first reaches a session other
   than the one that wrote it, and opens that delivery.

Then Home asks how much of the console you want: the three
[levels](#choose-how-much-you-see) and the [optional
features](#optional-features), which are folded under the lines until then.

They show until you press **Hide**, or **Done** once all five are ticked; either
way they are gone in every browser, and the five lines stay in Help, under
[Quickstart](https://thereisnospoon.org/docs/quickstart/). Picking a level ends them too once all five are
ticked, and not before. An hour after the fifth line ticked, and a week after the
first session whatever is ticked, they fold into one line that says which clients
are connected, how many memories there are and how many reached an agent in the
last 24 hours. So an installation you have worked with for longer than that only
ever shows the one line.

### Your move {#your-move}

One card is open: the first of everything that waits on you. It says where
the item is and who asks, then what is asked in large type (an agent's
question in the agent's words, what a gate needs to happen, what a held write
says), then why it is first, then what the decision rests on, and under that
the decision. Where the item asks nothing in words of its own (a lock
declaration, a plan to approve, a lapsed claim), the card says in one sentence
what the decision does. Under the ask it keeps to the first of what the
decision rests on (up to three facts, or the first list, or an agent's first
words), and whatever else there is opens in place under one fold, **More**. A
long question is set in smaller type and one past 360 characters ends at a
word; the item's own page has it whole. The card keeps a least height, so the
buttons stay close to where they were from one item to the next.

What an approval lets through is never behind that fold. Nothing is approved
from a card that cut it or folded it away: where the card cannot show the
whole of it, the button says **Read it whole** and leads to the item's page.

- **A held write** says what it acts on (**constraint memory**), and what
  releasing it does: that it adds a new item, replaces what one says now,
  deletes it, moves it, or retires another memory. Under that is the write
  itself: its description, its text to the end (a long one in a box that
  scrolls), and every line of its header the card does not say already, such
  as a [trigger](https://thereisnospoon.org/docs/concepts/memory/#triggers). An update shows its changes against
  the file as it stands. The button names the operation (**Release the
  write**, **Release the update**, **Release the delete**), and so does the
  question it asks. A held gardener apply is released from its own page, which
  leads to the proposal. The raw file and the fields of the call are under
  **The file, and how it was written**.
- **A lock declaration** and **a proposed task** show everything they hold.
- **A plan to approve** has its steps and its text open under **More**.

Who asks is the asking session by its handle (**asked by cc/4e28d0aa**),
which leads to the session; a session that has none is not named. How long is
said as a length (**waiting 3mo**).

The order is what the card is for:

1. What an agent waits on right now: a gate on a step an agent still holds, or
   anything asked by a session that is live.
2. What ends by itself (an access request that expires), the soonest first.
3. What was touched in the last three days, then in the last two weeks: the
   later of when it began to wait and when its plan last moved. Within each,
   what frees the most tasks first, counted through the whole chain behind it.
4. What nobody touched for two weeks, however much waits behind it.

The reasons are on the card as short labels (**An agent waits on this now**,
**Frees 13 tasks**, **Its plan moved 2h ago**, **Waiting 5d**), and the next
four cards show under it, numbered 2 to 5, with their titles and the first of
their reasons. Press one, or its number on the keyboard, to open it instead.
Under them one line counts the rest, and how many of those nobody touched for
two weeks; that part of it opens the one that waits longest.
**Frees 13 tasks** is said of a gate or a decision that holds them; a step
that asks you something is work itself, so what waits for it is **13 tasks
behind it**: your answer lets the step go ahead, and they follow once it is
done.

- **Deciding** posts to the item's own route. The next card takes its place
  at once, by its title, and the whole of it follows with the route's notice,
  which also says how many tasks waited behind what you decided.
- What you decide here is counted beside **Your move**, a mark for each: "2
  decided, 7 tasks moving again". It is this browser tab's own count, never
  sent and never stored on the server, and it starts again after half an
  hour in which nothing was decided.
- **Not now** (`l`) sends the open card to the back of the deck. Nothing is
  decided and nothing is stored on the server: the address carries what is set
  aside (`?later=`), this browser tab remembers it until it is closed, and
  **Bring them back** clears it. The count does not change. Because it is a
  change of address and nothing else, the browser's **Back** takes it back:
  the card you set aside is open again, and Forward sets it aside again. Back
  also returns from a card you opened by its number to the one that was open.
- `a` and `x` decide and refuse the open card, `2` to `5` open the card with
  that number, `j` and `k` move between the card and the ones under it, and
  `Enter` on one of those opens it. Each button shows its key.
- On a gate, `a` (or `n`, or `Enter`) puts the caret in the answer and `Enter`
  sends it;
  the field shows the key while it is empty. Once the caret is in the field
  every key is typed, a second `a` included. `Esc` leaves the field, back to
  the card, with what you typed kept.
- A question that gives its own answers offers them under the field: **Yes**
  and **No** for one that can be answered so, the two sides of a short "this
  or that". A press only fills the field, so you still send it, and can change
  it first. Any other question offers none.
- While the pointer or the focus is on the deck, or an answer has words in
  it, a live update does not change the cards. A line beside the count says
  **The first card changed** or **The next cards changed**, with **Show** to
  let them in. What you typed stays with the card you typed it on: a card that
  takes its place starts with an empty answer, here and in the queue, and the
  card you typed on has your words again when it comes back (after **Not
  now**, Back, or another card opened by its number). The draft is kept in the
  page's memory alone, for as long as Home (or the queue) is the page shown:
  it is never stored, never sent until you send the answer, and gone once you
  leave for another screen.

The number beside the card (**12 need you**) is the same number as on Home's
row in the sidebar and in the tab's title: **Waiting on you** and **Loose
ends** of the queue added up. Hover it for what it counted.

Home has no route that decides anything. Every button posts to the item's own
route in [the table above](#what-the-console-can-change), under the same
rules, and adds fields: `home_item` (the item), `home_hash` (the content hash
the card was drawn with), and from the card `home_deck` (what is set aside),
from the queue `home_next` (the row below). They mean something only on a
route that settles a decision of the item they name:

- The item is read again first. When its content hash is no longer the one the
  form carries, nothing is decided and you land on the item as it stands now:
  **Nothing was decided: this changed after the page showed it.** For a gate
  and a proposed task the route compares inside its own write as well (the
  gate's `mark`, the task's content hash); for the other kinds the compare
  runs before the write.
- After a decision the next item is open, with the route's own notice; after a
  refusal you stay on the item, with the route's own error.

A decision that takes a passkey or an approver's key (an access request, a
warrant, a device, a board conversation, a proposed task under peer_auth) is
a link to the item's own page, where the ceremony is.

None of these decisions can be taken back by a route, so the card says so
before you press a key, and each asks in the page first; a gate asks only
while its answer is empty. The line that asks is in a warning color only when
the decision destroys something (discarding a held write or a lock
declaration); releasing or approving asks in plain ink. A key pressed with the focus on another card, or
in the moment after a live update put a new card first, decides nothing.
While the pointer or the focus is on the deck a live update does not change
its cards, and an answer you are typing is never replaced.

### What moved, who runs, what can start {#the-day}

- **What moved** is the time since you pressed **Caught up**: the four plans
  that moved most, each with a bar that shows the part closed before and the
  part closed since, how many steps that added ("+8"), where it stands ("189
  of 224"), and one line of what happened. The rest are counted on one line that leads to Plans and Tasks,
  where what is new is marked. **Caught up** moves the
  [stamp](#since-you-caught-up) up to what the page showed, never past it.
  More than 14 days since you pressed it, the title says how long the time is
  instead (**The last 40 days**). Before the first press, and once the last
  one is more than 90 days old, it tells the last 24 hours and says so.
- **Hand out next** lists the first four tasks an agent could claim, in the
  order of Now's [Up next](#up-next), each with the reason it is there when
  there is one and its id to copy. `h`, from anywhere on the page, copies the
  id of the first one you have not copied yet, so pressing it again takes the
  next. Nothing starts from here: the id is what you give an agent.
- **Running now** lists the six agents heard from last: what each works on,
  where, and for how long, and leads to [Now](#now).

### The queue {#the-queue}

`/console/inbox`

Everything that waits on you, as a list you can work through in any order:
the items on the left, the one you read on the right, and its decision under
what you read. **See all** on Home opens it, and **Home** leads back.

It opens on a briefing, with no item selected. `j`, or a press on a row,
opens an item; `Esc` goes back to the briefing, and so do **Briefing** above
the list and the browser's Back. After a decision the next item opens, and
the last one leaves the briefing.

The briefing is about the time since you pressed **Caught up**, drawn rather
than written out:

- **Moved** - the five plans that moved most, as the rows Home's **What
  moved** has: the bar with the part closed before and the part closed since,
  how many steps that added, where the plan stands, and its latest step. The
  rest are counted on one line.
- **Waiting on you longest** - the three items that have waited longest, each
  with what it is, where, and for how long, and a link that opens it in the
  queue; the rest are counted ("and 9 more in the queue").
- **Stalled** - up to three plans that stopped moving in that time, as the
  same rows with how long nothing has moved.
- One line each, when there is something to say, for what closed outside
  plans and for how many agents work now.

Under them **Can start now** lists the first five tasks an agent could claim,
and while the Diary is on one line has yesterday's four figures. No model
writes any of it. The JSON answer keeps the briefing as sentences (`Says`, at
most six, and `More`).

The queue has four lanes:

- **Waiting on you** (counted): what an agent or a plan waits on you for,
  oldest first: access requests (while a project is locked or access requests
  are on), writes held for your review (with write screening on, or restricted
  accounts' proposals), lock declarations (with repo locks on), gates on you
  (a step an agent still holds while it waits for your answer included: it
  counts once, as the gate, whatever became of the claim), proposed tasks
  awaiting your approval (with family fences on), warrants waiting for your
  signature (under peer_auth with [warrants](#warrants) on), and captured plans
  presented and awaiting your approval, a requested [board
  conversation](#board) and a [device](#devices) waiting for your passkey.
- **Loose ends** (counted): a claim that lapsed, and a task in progress nobody
  claims.
- **Waiting on others** (not counted): the gates that wait on someone else,
  named, as one line. It leads to the gate, where you can still mark it as
  handled yourself, or to the Tasks list's **Waiting on others** when there
  are several.
- **Housekeeping** (not counted): your upkeep, one line each with its own
  size, trouble first, and each leading to the screen that tends it: mishaps
  to review, an update that failed, rolled back or paused itself, backups that
  are failing, stopped, missing, or older than a week, gardener proposals, what
  automatic apply applied, and memories going stale. A line is never opened
  for you. On Home these are the lines under **For when there is time**.

A lane of more than eight rows is grouped by project, the project with the
most rows first and the oldest row first inside it.

- **The mishap line** counts every report since you last marked them reviewed
  on the [Mishaps](#mishaps) screen (every report before your first review),
  names the latest report's type, age and project, and leads there.
  **Mark reviewed** clears it until a new report arrives.
- **The stale line** counts the active memories with no update, injection, or
  read in `gardener.staleness_days` (90 days by default, the gardener's own
  staleness horizon), states the horizon, and opens exactly those memories:
  the going-stale list in [Memories](#memories) (`?stale=1`), whether or not a
  proposal waits for any of them. When a gardener proposal already waits
  for some of those memories, the line says how many. Changing the setting
  moves the line, the list and their labels together. The line reads the reach
  numbers as they stand: the daemon's upkeep brings them up to date, and so does
  opening Retrieval's charts or the Knowledge sky.

A line for a screen your level does not show says the same thing without a
link, and one whose optional feature is off does not exist.

`j` and `k` move through the queue and the pane follows. Each item shows who
asks (the session's handle, as on the card), for how long it has waited, the
evidence the decision rests on, and an agent's words as the agent's. Its
buttons show their keys as the card's do. A gate is drawn as its question, with the tasks your answer
releases and the answer field; a held write is shown whole before **Release**
is offered. Decisions follow the rules of [Your move](#your-move); Back from a
ceremony's page returns to the queue, which says the item no longer waits and
offers the next one, or the briefing when nothing else waits. **Recently
decided**, under the lanes, lists the last ten decisions made in the console
or from a terminal, read from the event log, with who decided and when.

While the pointer or the focus is in the queue a live update does not move
its rows. What arrived meanwhile is said above the queue (**2 new items, 1
decided elsewhere**) with **Show** to let them in, and an item decided
elsewhere is struck through where it stands. An address whose item no longer
waits says so and opens nothing in its place, so a key pressed a moment later
decides nothing you did not read.

`/console/?format=json` and `/console/inbox?format=json` answer the queue at
every level: `Count`, the number beside the card; `Lanes`, each with its `Key`
(`waiting`, `loose`, `others`, `tend`), whether it is `Counted`, and its `Rows`
(an `ID`, a stable `Kind`, the title, since when, its address in the queue, and
`Blocking` when it is counted); `Selected`, the item the pane shows; and
`Recent`, the decisions made last. The items themselves, with their evidence
and their content hash, are at [`/console/needs`](#needs-items). One item keeps
an address of its own, `/console/inbox/{id}`.

### What else the first screen drew {#overview}

Until Home took its address, `/console/` was a status page that drew a little
of everything, and answered all of it as one JSON document. Each part is on
its own screen now, and its data with it:

| It was | It is |
| --- | --- |
| What needs you (`Attention`) | Home, and as JSON [`/console/needs`](#needs-items) or `/console/?format=json` |
| The work in motion, the live agents, the recent events (`Motion`, `Live`, `Recent`) | [Now](#now), `/console/now?format=json` |
| The projects by recent activity (`Projects`) | [Projects](#projects), `/console/projects?format=json` |
| The mishaps (`Mishaps`) | [Mishaps](#mishaps), `/console/mishaps?format=json` |
| The vitals and their window, the counts, the reach and coverage trends, what reached agents most, the memory of the month, the star chart | [Knowledge sky](#knowledge-sky), `/console/sky?format=json`, under the same names |

A bookmark with a window (`/console/?w=7d`) leads to the Knowledge sky at that
window.

### What waits on you, as items {#needs-items}

Home is drawn from one model of everything that waits on you, and the same
model answers as JSON on two reads of its own:

- `GET /console/needs` answers `count` (how many items block an agent or a
  plan: the number in Home's head and on its row in the sidebar) and
  `items`.
- `GET /console/needs/{id}` answers one item, the same as the list's and
  with the same `hash`, and its `detail`; or 404 when nothing waits under
  that id, or nothing you may read.

Both are read like every console page: signed in, and through your own view,
so a locked project's gates, claims, plans and held writes are absent from the
list, not blanked. They answer JSON to a caller that asks for it
(`?format=json`, or an `Accept` header that wants JSON); a browser that asks
for a page is sent to Home, or to the item's own screen.

An item has:

| Field | What it is |
| --- | --- |
| `id` | Stable: the kind, a colon, and the thing's own id (`gates:<task id>`). |
| `kind`, `thing`, `project` | The kind's key (`access`, `held`, `lock-declarations`, `gates`, `step-approval`, `warrant-signature`, `plan-approval`, `claims-lapsed`, `claims-unclaimed`, `board-conversation`, `device-pairing`, `mishaps`, `proposals`), the thing's id, and its project when it has one. |
| `blocks` | Whether an agent or a plan waits on you for it. The two reviews (`mishaps`, `proposals`) are items that are not counted. |
| `since` | When it began to wait. |
| `asker` | Who asks: `session`, its `name` when your view shows that session, the restricted `account`, and the `program` where the daemon read one. |
| `title`, `question` | The thing's name, and for a gate the question it asks. |
| `evidence` | What the decision is made on, as named lines: a `value`, a list of `values` or a time `at`. A line with `words: true` is the requester's own words (a reason, a body, a mission): plain text on one line, at most 600 characters, with `cut: true` when it was longer and `altered: true` when hidden characters were dropped from it. Show it as theirs. A line that shows anything but the stored value byte for byte carries `sum`, the digest of the stored value. A line named `sum` (or `content_hash`, `warrant_hash`) is the digest of the whole stored thing the decision acts on. |
| `detail` | On the one-item read only: lines read for that item alone (below). |
| `decisions` | What you can decide, each with the `proof` its route takes today: `none` (any holder of the key or the cookie), `hands` (refused from an agent's process and from a paired device), `passkey`, or `approver-key` (a passkey, or the approver app's key). `over` names what a proof binds, `also` another proof the route takes, `takes` what you choose or write with it. |
| `mark` | A gate's mark: post it as `mark=` with your answer, or with **Mark as handled**. |
| `hash` | `sha256:` and the hex SHA-256 of the item's canonical form (RFC 8785): everything above but `detail`, and nothing else. It moves when anything shown moves, and when what a decision acts on moves though the item shows less of it (the digests are in it); not as time passes. Nothing checks it yet. |
| `screen` | The console page that answers the item. |
| `posts` | For each decision one POST settles, its route. A passkey decision has none: it is a ceremony on the item's screen. |

Without peer_auth a proposed task's approval takes your hands and a confirm;
under it, your passkey. An access request that is no lock's takes no proof in
the advisory tier. A gardener proposal takes your hands only while agents are
barred from applying.

A decision covers the whole thing, so the hash does too. What it covers
beyond the lines shown, and what stays outside it:

| Kind | Covered through a digest | Outside the hash |
| --- | --- | --- |
| `access` | The stored request: what was asked and for whom, the process, session, directory and repository, its challenge, what it carries. | What the daemon reads when you decide: the project's isolation, the warnings, the choices offered. They are `detail`, read live. |
| `held` | Everything a release writes: the operation, the item, the base it was made on, the whole content (description and tags are in it), the path and what it supersedes. | The file as it stands now. |
| `lock-declarations` | The whole declaration, with every alias and every project that may hold the lock. | Nothing a declaration awaiting approval has. |
| `gates` | Who, what and the question in full (also the `mark`), and the name of every task the gate holds. | The task's body; the tasks further down the chain. |
| `step-approval` | The task's content hash. | Nothing an approval acts on. |
| `warrant-signature` | The warrant's canonical bytes. | The catalog those bytes name by its hash. |
| `plan-approval` | The note's file, header and body, by its stored content hash. | The plan's steps and its other notes. |
| `claims-lapsed`, `claims-unclaimed` | Nothing more: the one decision opens the task. | The task's body and the holder's session. |
| `board-conversation` | The request's own members, with its challenge and the requester's process. | What you choose while approving. |
| `device-pairing` | Nothing more: the key's fingerprint is shown. | The pairing code. |
| `mishaps`, `proposals` | Nothing more: a count. | The entries. |

A held write's content is shown as the held page shows it, with what looks
like a secret blanked; the digests are of what is stored.

`detail`, on the one-item read, is read for that item alone. Each line is
either bound, a function of something the hash covers through a digest, or
marked `live: true`: read now, shown, and bound by nothing. A whole text is
given as stored, lines kept, up to 16 KiB (`cut: true` past that).

| Kind | Bound | Live |
| --- | --- | --- |
| `access` | | The daemon's account of the request as the access page shows it: `digest`, `isolation`, `program`, `agent`, `pid`, `uid`, `session`, `cwd`, `from`, `access_choices`, `warnings` and what it carries. |
| `held` | `text`: the whole write, secrets blanked and hidden characters spelled out. | `diff`: the write against the file it would replace, a line each led by `+`, `-` or a space, unchanged runs folded (`@@ N unchanged`), at most 400 lines. |
| `lock-declarations` | `aliases`, `projects`: who may hold it. | |
| `gates` | `holds`: every task it holds directly. | `chain`: every unfinished task further down, each with its status. |
| `step-approval` | `text`: the whole body. | |
| `warrant-signature` | From the canonical bytes: `target`, `params`, `objects`, `preconditions`, `scope`, `chain`, `renews`, `attachments`, `issued`, `nonce`, `principal`, `justification`. | |
| `plan-approval` | `body`: the note's body, while the file is what the content hash names (else live). | `steps`: the plan's steps by status. |
| `claims-lapsed`, `claims-unclaimed` | | `lease_expires`, `holder_status`, `holder_seen` (the holder's session, last written), `holder_last_event`, `last_transition`. |

The other kinds have no detail. The list takes the same number of statements
whatever waits; one item takes the list's and at most three more, and for a
held write or a plan one file read.

A requested [board conversation](#board) and a [device](#devices) waiting for
your passkey are each one line under **To tend**. They are requests, not
messages: the Board keeps no badge.

### Since you caught up

What changed since you last looked is told on Home, under [What
moved](#the-day), and marked on the screens you work from.

"Last looked" is one stamp kept by the server, so every browser and device
that opens this console counts from the same moment. Only **Caught up** moves
it, and it never moves back; opening or leaving a page moves nothing. It marks
what the page showed you: a page holds its updates back while you type in it
("2 updates"), and what they would have brought stays new when you press it
there ("Caught up with what this page showed. What came after it is still
new.").
A stamp older than 90 days counts nothing: press the button, and it counts from
there again.

The same stamp marks what moved on the screens you work from, with the
[Diary](#diary) on or off, composed from task and plan events by code:

- on [Plans](#plans), a plan that moved carries **new** and one line under its
  card's head saying what it did: what closed and where the plan stands now,
  then what was dropped, reopened, claimed, gated, added or released, by the
  step's title when it was one step ("Benchmark the replay was claimed;
  nothing closed", "2 steps closed, 5 of 7 now; 1 step now waits on you",
  "Shipped: Write the runbook closed, 4 of 4 now"). The board says how many
  plans moved, with **Caught up** beside it; a plan's own page and its JSON
  (`since`) carry the line too;
- a [project's](#projects) Plans & tasks tab opens with the same lines for its
  plans, each a link to the plan's card, then what its tasks outside a plan
  did;
- on [Tasks](#tasks), a row that moved carries **new**, with what it did as
  the mark's title ("Claimed since you caught up");
- [Home](#home) shows the plans that moved most, and the briefing of [its
  queue](#the-queue) tells the same changes as sentences.

A task moved when it was created, when its status now is not its status at the
stamp, or when a gate was set on it or cleared: a claim that was only renewed,
a task claimed and released again, and an edit are not moves. What you did last
yourself from the console - an answer, a drop, a step marked done - is not news
to you: it carries no mark and brings no plan to these lists, though a step you
closed still counts in the line of a plan that others moved. The JSON has all of
it, with `byOwner` on those steps.

`GET /console/since` answers JSON only: `caughtUp` (the stamp), `since`, the
six counts, and `plans`, each moved plan with its `line`. `?t=<unix ms>` asks
for another span's start; a malformed, future, or older-than-90-days `t` is a
400 rather than a substituted window. With no `t` and no stamp to count from,
it answers the stamp alone, or nothing.

## Now

`/console/now`

The exploded live view: what every agent is doing right now, across every
project and plan at once. Where the project workspace is task-centric, Now is
agent-centric - the unit is the live agent, and everything it holds rides its
row. The number on the sidebar's Agents row is the live agent count, and the page refreshes
on **every** event kind (tool calls included - here they are the signal, not
noise), morphing in place like every other screen.

Top to bottom:

- **The titlebar** - live agent count and the fleet-wide pulse: an events-per-
  five-minutes sparkline over the last hour, all kinds, deliberately unfiltered
  by project.
- **A project strip** - **all**, then one chip per project with a live agent
  (`?scope=<slug>`; the global scope filters as `global`). Filtering narrows
  every zone except the pulse.
- **On duty** - the page's first zone: a card for each live agent, made of
  the facts every screen draws an agent by ([Sessions](#agent-row)). Its head
  counts the fleet by how each agent stands, what asks for you first: **waits
  on you** (a step it has claimed has a gate that names you, or its own status
  on the [message board](#board) asked for you and still waits), **blocked**
  (its last status there says blocked or failed), **working** (heard from in
  the last five minutes) or **quiet**. A card says, top to bottom:
  - the agent's [face](#agent-face), what it is doing, its name as a chip that
    copies, and its project;
  - how it stands, how long it has been running, what it spent and when it was
    last heard from; an agent holding nothing says so: "holds no claim";
  - what it last said on the message board, while that is on;
  - its claims with their leases counting down. When the agent set a gate on
    the step it holds, the claim shows who it waits on, what must happen and
    the question, and, while it waits on you, takes your answer (**Send
    answer**): the agent is waiting for it. A claim it let lapse reads here as
    it reads in Loose ends: "claim lapsed 12m ago" and the task's title;
  - its last four interactions, newest first, as the
    [Interactions](#interactions) feed lists them: the tool it called and what
    the call was about (a task by its title), the first line of a prompt with
    how many memories reached the agent beside it, a failure in red. The same
    call made again and again is one line with how many times ("×4"). Each
    line opens its event;
  - its hour: a bar for every five minutes of its events, every kind counted,
    the last five minutes in the accent color, drawn on one scale for every
    card so two agents compare, with the hour's count, the harness and model,
    and what it produced today.

  The cards keep their places while the page refreshes: by project, then in
  the order the sessions began, so an agent is where it was a moment ago.
- **Loose ends** - `in_progress` tasks no live agent is carrying: a lapsed
  lease, a claimless start (`tasks_update status=in_progress` without a
  claim), or a holder that went quiet mid-lease. Each row says its state once,
  in the words every task screen uses: "claim lapsed 12m ago", "unclaimed", or
  "in progress" with the quiet holder named and its lease counting down. A
  lapsed claim offers **release claim** with no confirmation - the lease is
  already dead, so there is no live holder to interrupt, only a stale claim to
  clear. A row whose task has an open gate shows and answers it as a claim
  does.
- **Plans moved in 24h** - a horizontally scrolling rail of every incomplete
  plan across every project, done/in-flight progress bars and ready counts,
  headed by how many moved in the last 24 hours, cards dimmed once a plan has
  rested for 24h. Each links to its plan's page, a plan with no narrative
  note included.
- **Up next** - what an agent could start now, plan steps included, in
  [an order of its own](#up-next), each row with why it is there and its id
  chip to copy. Its heading says whose it lists: any project, or the project
  the strip narrowed the page to.
- **The wire** - the freshest business events, filtered by the project strip.
  The same sentence from the same session is one line with how many times it
  was said ("×3"), so one busy agent does not fill it.

Everything links onward - sessions, tasks, plans, projects, events - and the
lease countdowns tick client-side between refreshes. A title wraps to two
lines rather than cutting at one, and one that two lines still cut keeps its
whole text on hover.

### Up next {#up-next}

Now's **Up next** and Home's **Hand out next** are one lane: every task
an agent could claim this instant, ordered by what the record says of it.

1. The last open step of a plan: closing it finishes the plan. The row reads
   "last step of plan:edge-cache", or "only step of" a plan that has no
   other, such as an approved plan whose steps are not filed yet.
2. A step of a [stalled plan](#plans), one with open steps, none in progress,
   where nothing moved for more than 7 days: "stalled 12d".
3. What unblocks the most unfinished tasks, counted through the whole chain:
   "unblocks 3". A task nothing waits on says "unblocks nothing".
4. The oldest.

Rows that tie on one rule are placed by the next. Tasks have no priority to
set, and this order adds none. It is the console's alone: agents claim in
their own order, oldest first, which is how `tasks_ready` lists the work to
them and how the [Tasks](#tasks) list, which holds the rows past the lane's
end, sorts by default. To have an agent take a row's task, give it the id. A
task that a locked project's work blocks is not in the lane, and work in a
locked project is not counted.

With `?format=json` each row of Now's `upNext` carries its `why` (`last-step`,
`stalled`, `unblocks`, with the words the row says), `lastStep`, `stalledDays`
and `unblocks`.

### The arcade {#now-arcade}

The arcade plays back "how hard is the fleet running right now?" on top of
the page, always on (it used to be the optional gamification feature):

- **The day tape**: today's judged output - tasks closed, memories and notes
  written, plans touched, sessions started - each cell against its trailing
  7-day daily average. An agent's row adds its own today line: the memories,
  notes and closed tasks its events show.
- **The personal-records rail**: latched bests (most tasks closed in a day,
  most memories written in a day, most agents live at once). Records only ever
  move forward, like maturity stages; an unset record reads "today could be
  the day". The rail begins from the history, not from nothing: the first
  time it is drawn, the day records start at the best day already recorded
  (the tasks table and the event log through yesterday, with that day's date),
  and the live-agent record at the agents live then, which reads "counted
  since" its day, because there is no history to judge it by. So a first look
  breaks no records; today is a record only if it beats what came before.
- **The hot-streak pulse**: the last ten minutes' event count beside the
  titlebar pulse, catching fire past a fixed floor. The count is shown
  verbatim either way, so the claim stays verifiable.
- **Celebration moments**: a record falling or a plan shipping its last step
  today renders a moment chip - and when one lands while you are watching, a
  toast and a brief confetti burst (skipped under reduced motion). A record
  crossing is minted into the event ledger at most once per record per day.

Every number is judged from recorded activity, never invented, and there are
no punishment mechanics - a quiet day is an empty tape, never a warning. If
the arcade's numbers cannot be read, it is left off the page rather than drawn
with wrong ones.

## Interactions

`/console/interactions`

The clean live feed of what agents are actually doing: MCP tool calls, hook
injections, recall-miss prompts, session lifecycle, and the plan-mode capture
stream. A fresh page opens with the five newest interactions, under a **Before
you arrived** divider, and listens from that moment forward.

Older history is explicit and additive. **Load earlier** is a menu of windows,
from the last minute to the last 24 hours; choosing one adds that window's
events under the ones shown, and the page then says what it loaded ("Loaded 40
events from the last hour"). Nothing on the page names a window before you
load one. Live rows stay in place, and **Load older events** paginates only
inside the window you loaded. Loaded history sits under a **Before you
arrived** divider, with what arrived live above it. The empty feed offers the
window you loaded last time in this browser as its first button, and the
other windows beside it; that choice is kept in this browser only and never
loads by itself. Filters operate over the rows already in memory: by event
type, in the head, and by session, the **Session** menu, which lists the
sessions the rows are from with how many rows each has. The same
sentence from the same session, over and over, is one row with how many times
it was said ("×3"), a button that shows each. Pausing buffers new arrivals rather than discarding
them.

Each compact row expands just enough to expose its request/result or injected
text. Selecting the inspector keeps that context beside the stream and links to
the full event page. A recall via the MCP tool records both a
`retrieval.injected` and a `tool.call`; the injected twin is dropped here because
the tool call carries the same content plus its arguments. Session lifecycle
twins are kept on purpose, as feed markers.

### Repeated calls

A waiting agent asks the same thing every few seconds and is told the same
thing: no message came, the task has not moved, the lock is still held. Those
repeats are counted, not logged. The first call is a row like any other, and so
is every answer that differs from the one before it; the calls in between are
one **Tool call, repeated** row (`tool.repeated`): the tool, its arguments, and
"asked 20 more times, same answer, over 10 minutes". It is written when the
answer changes, when the asking stops, and every 10 minutes while it goes on.

Only a call that changes nothing is ever counted this way: a read, a message
board read that hands out no new message, a lock's waiter whose place has not
moved, a holder's lease renewal. A refusal, an error and every write are logged
each time. A session's tool calls, and System's calls in 24 hours, count the
repeats too.

A field of a tool call keeps its first 20,000 characters
(`budgets.tool_event_max_chars`; `-1` keeps all of it): what a tool answers is a
copy of what Seamless keeps elsewhere, and listing a large plan answers
megabytes.

## Search

`/console/search`

One query across every entity the console can link to. Memories and notes come
through the same fused FTS + semantic retrieval that [recall](https://thereisnospoon.org/docs/concepts/recall/)
uses, with snippets; tasks, trials, and sessions match word by word, through
the same full-text index and over their own text; plans and projects match
word by word over their slug and title or name.

The search reads a query as its words, in any order: a hyphen, a slash and a
space split alike, so `pipeline deploy`, `deploy pipeline` and
`deploy-pipeline` answer the same. A task, session or trial is found when it
holds every word, in its title or its text, and a plan or a project when its
slug and title or name do; the rows whose title holds them all come first,
newest first. When no task, session or trial holds every word, the ones that
hold some are shown instead, those with more of the words first, so a query
one word too long is not a dead end. A word still being typed finds the title
that holds it. Memories and notes are ranked rather than filtered: every item
with any of the words, best first.

Counts are honest. Each kind shows up to 20 results and is fetched one
further, so a kind with more says so: its count reads **20+** and its **Show
more** opens up to 200 of that kind (`?more=tasks`, comma-separated for
several). Show more is part of the address, so it survives the live refresh
and the Type, Updated, Starred, Archived, and Sort controls; a new query
starts with it closed. A kind still cut at 200 says how many it shows and asks
for a narrower search. The header's total carries the same **+** when any kind
was cut. Memories and notes are counted apart, so many matching memories never
squeeze the notes out.

Under the box is one filter bar, in the shape every list has: the type, the
**Updated** window, **Starred only** and **Include archived**, and **Sort**,
a menu (relevance, newest or oldest first, project, confidence). The window
and the order are offered from Standard.

A result is one row read across: its kind, its title with the words that
matched under it, its project, and how long ago it changed; a row found by
its identifier, or by meaning, says so at its end. The words that matched
are marked in the brand's soft color.

Each kind wears one color wherever Search names it: its count over the results
("1 Session", "2 Sessions") is the legend for its rows, and the Type filter, the palette's group
heads and an empty page's type chip carry the same color as a dot. The type
that finds trials is named **Trials**, as its count is; [Labs](#labs) is
where they are kept. Archived
and superseded memories wear a quieter take of the memory color.

**Starred only** (`?fav=1`) runs inside each query, before the cut, so a starred
match ranked past the first 20 still appears. Without it, a kind's starred
matches take its first slots, then the best of the rest.

Superseded and archived memories, which every other search leaves out, have
their own lookup here. An exact memory name or ID always finds one, under
**Archived & superseded**, badged **superseded** (with a link to the memory
that replaced it) or **archived**. **Include archived** (`?archived=1`, offered
while memories are in scope) finds them by text as well. A locked project's
retired memories stay out, like the rest of its content.

A one-character query says to type at least two characters. A query that finds
nothing lists each restriction in force - the type, the Updated window,
Starred only - as a chip that removes it, with **Clear all filters** when there
are two or more; when archived or superseded memories match where nothing live
does, it says how many and offers **Include archived**. When a word of the
query is in no item you can read, it also asks **Did you mean** with the
nearest words that are: they come from the search index and an edit distance
(one changed, missing, added or swapped letter for a word of four or five
letters, two for a longer one), not from a model, and each is offered only
when searching it finds something.

Stable references get their own lookup lane. An exact memory name, note slug,
plan slug, project slug or session name ranks ahead of every other match and is
shown beside the result's display title. A full memory, note, task, session, or
trial ULID works case-insensitively; so do the first 8 or more characters of
one and the last 8 or more, which is the short ID a task row prints, without
letting a short piece such as `01` flood the page. These alone are labeled as
identifier matches (**Exact ID**, **Exact identifier**, **ID prefix**,
**Short ID**) and keep the canonical ID-based detail link. A memory name or
note slug that merely holds every word of the query is not a reference: it
counts as one more vote for the item inside the relevance order, beside its
text and its meaning, and wears no label.

A word that names a memory kind or a project, alone in the box, becomes a
filter, shown as a chip under the box: `gotcha` lists the memories of that kind
(every other type still searches the word), and a project's slug lists that
project. The chip's link searches the word as a word instead, which is what
quoting it does (`"gotcha"`). A filter that would leave nothing to show is not
applied. In a longer query a word stays a word, and the filter it could be -
a kind, a project, or a tag - is offered as a chip instead. `kind:<kind>`,
`project:<slug>` and `tag:<tag>` narrow on purpose: a kind narrows the
memories, a tag the memories and notes, a project everything.

A session result shows the line of its findings that holds the words, marked,
and its status beside its name.

While no embeddings provider is set up the page says so once, under the box:
**Keyword search only**. Its results then carry no match label of their own;
with embeddings on, a result the keyword leg alone found reads **Text match**
beside the ones that show a similarity.

The command palette (⌘K, available on every page) fetches this same route with
`?format=json&fast=1`, which drops the semantic leg - a query per keystroke must
never cost a remote embedding round-trip.

The semantic leg is nearest-neighbor: there is always a "nearest" memory,
however far, so a semantic-only hit must clear `search.semantic_floor` (cosine
similarity, default 0.3) to appear - without the floor any query, including
nonsense, would fill the page to its limit. A hit the keyword leg also matched
is exempt. Every hit the semantic leg found shows its similarity as a
percentage, so you can see where relevance falls off; keyword-only hits show a
highlighted snippet instead. Agent-facing recall applies no floor - an agent
can judge a weak hit for itself.

Coverage is deliberately partial in one place: events are excluded because the
telemetry stream has its own Interactions surface and would flood results.

## Diary {#diary}

`/console/diary`, `/console/diary?day=YYYY-MM-DD`

Only while the **Diary** [optional feature](#optional-features) is on. Then it
shows at every [level](#choose-how-much-you-see), as a place of its own in the
sidebar, and `g` then `d` opens it. It is a page for each day of
work: what was worked on, which agents did it, and what it took in
[busy time](#diary-run-time) and model tokens, with the meaningful work in the spotlight and short
question-and-answer sessions folded away. A day runs from midnight to midnight
in the daemon's time zone, so a daylight-saving day has 23 or 25 hours. The
page is composed from what Seamless already records (the
[usage ledger](https://thereisnospoon.org/docs/reference/storage/#what-lives-only-in-sqlite), the event log,
the sessions, tasks, memories, notes, trials and commit records), by stated
rules and no model.

`/console/diary` is today; `?day=` is another day, and `&m=YYYY-MM` shows
another month in the rail beside it. A `day` or `m` that does not parse is a
400 that names the format.

### What a day shows {#diary-day}

**The date block.** The weekday, the date, and the day's character as a stamp
whose tooltip states its rule. The character is the first of these the day
meets:

| Character | Rule |
|---|---|
| Quiet | No session, task or item recorded |
| Shipped | A plan shipped: its last open step closed as done |
| Closing day | 5 or more tasks closed as done |
| Planning day | A plan drafted (captured, presented or approved) or 6 or more tasks created, and fewer than 2 closed |
| Deep work | 2h or more of agent time, 60% or more of it in one project |
| Busy day | 3h or more of agent time, 12 or more sessions beyond the short ones, or work in 4 or more projects |
| Light day | Work recorded, under every threshold of a fuller day |

Under it, the headline: "Mostly *X*: ..." when one thing took at least half
the day's busy time (or was the only thing worked on), "Led by *X*: ..."
otherwise, saying what it did ("1 step closed and the plan shipped (5 of 5)").
Its second sentence counts the day's sessions, where they were, and how many
things they worked on. Then a link to the **sessions started this day**, and under
`peer_auth` a line naming the locked projects this browser has not unlocked,
whose work the page leaves out.

The page opens with the work: the threads follow the date block directly.
Between them is one line of **what the day took**: busy time, model tokens
(with "(*N* unreported)" while sessions have no token record), tasks closed
and kept. The line, **The day in numbers**, opens to the four tiles and the
day rhythm, and it stays as you left it while you walk the days.

**Four tiles.** Busy time, model tokens, tasks closed (closed as done and
still done at the day's end) and kept (the distinct memories, notes and trials
written, new or updated). Each states the usual day and draws a trend line over
the last active days, then this one; past days also carry the change against
the usual day, in percent and never judged good or bad. The usual day is the
median of the active days before this one (a day with a session, a task closed
or an item kept): up to the 14 most recent within 90 days, and no comparison
at all with fewer than 3. Today's tiles show no change, since part of a day
against a whole one would read as a fall every morning, and its busy time and
tokens say "so far". The busy time tile adds the day's
[agent time](#diary-usage) ("agent time *9h 12m*"), and its tooltip what each
counts, how long background commands ran on their own beside the busy time
(not counted), and how many sessions recorded no busy time; on a day none of
whose sessions did,
it says "agent time: no busy record" instead. Each tile jumps to the part of
the entry that lists what it counts.

**Day rhythm.** One column per hour, busy time stacked by agent, the busiest
hour's figure on its column. A column's full height stands for at least an
hour of busy time, so a light day looks light. A session's busy time is shared
among the models that worked in it, quarter-hour by quarter-hour: one that
hands its work to subagents on another model shows that model too. An agent of a
[restricted local account](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts)
wears the color of its client and model, striped, stacked over your agent on
the same ones.

**What was worked on.** The day is written in threads. A **plan** thread is
one plan in one project: the steps that moved that day and the sessions that
moved them or captured, presented or approved the plan. A **project** thread is
one project's tasks outside any plan that moved, and its sessions whose work
named no plan or task; sessions in no project make a thread named after their
working directory's last folder. The spotlight's threads are cards: the plan's
progress before and after the day ("12 → 14 of 14 steps closed"), each task
that moved with its status before and after, each session with its agent (and
"written by account *name*" for a restricted account's session, as on the
Sessions screen), what it was about, its [busy time](#diary-run-time)
("*13m* busy", its split in the tooltip), its agent time beside it, and its
tokens; a session that recorded no busy time shows its agent time as its busy
time, marked "by agent time". A card shows its three busiest sessions: a thread
with more than four keeps the others behind **Show all N sessions**, and a
flagged session always shows. Then the hours
it was worked in, the thread's figures, what its sessions kept and the commits
it recorded, and a **Why this is here** disclosure listing the facts that
scored. A plan's card ends with **Now:**, what the plan says of itself when you
read the page, not at that day's end ("1 step can start now. Your answer holds
2 steps."), in the words of its card on [Plans](#plans), as a link to the plan.
The other threads are one line each under **Also that day**, and the short
sessions one collapsed row, **N short sessions**.

What a session was about is the first of these that exists: the first line of
the findings its agent wrote, its first prompt of the day, the first line of
the findings the hooks harvested from its transcript, or "Session in
*project*". The sentence links to the session.

**The usage panel.** **Agents**: a ring of model tokens by agent (one client
and one model, named as its pill reads), the day's total in the center and a
legend row per agent with its share and figure; a day with one agent draws its
legend line and no ring. A restricted local account's agent is a segment of
its own, striped in the color of its client and model and after your agent on
the same ones, its name ending with the account
("cc · opus-5-5 · _example_agent"). Under the ring, the sessions with no token
record are a count ("*15* sessions have no token record yet") that opens to
their names, and a day that counts a total from before the usage ledger says
its token totals are approximate.
**Token mix**: output, fresh input, cache write and cache read, as one bar.
**Projects**: bars by busy time, or by model tokens on a day with none, for the
twelve busiest; a line under them says what the others came to ("60 more
projects, 50h 14m together"), and the table has every one. Then
**Tasks closed**, **Kept** (a superseded or archived memory is marked), and
**Moments**: plans shipped, commits recorded (with what recorded them), flags
set, and mishaps the agents reported, each with its type and the session that
reported it, and, for one it relayed for a subagent, who it was for ("reported
by cc/quiet-otter for agent x"; `attribution` in the JSON). **Show as table**
lists every figure the charts draw.

**Long lists show their first rows.** Tasks closed, Kept, Moments and Also
that day show eight rows of a list longer than ten, and **Show all N** opens
the rest under them; the line under Moments says what it holds ("*10* more: 10
mishaps"). Every count on the page is the whole day's, folded or not. The page
draws each of these closed. It carries the rest of a list up to 40 rows; a
longer rest is read when you open its fold (`?part=closed`, `kept`, `moments`,
`also` or `tables`, the day's page answered as that list alone), so a busy day
opens as fast as a quiet one. With scripts off, the fold holds a link to it.

**The rail.** The month as a heat grid shaded by busy time, then its days,
newest first: each with a bar of its busy time against the month's busiest
day and the figure, with its sessions, character and top projects in the
tooltip (which says so when the day's busy time is all agent time). A run of quiet days is one thin row, and a day from before the usage
ledger shows its busy time as "n/a", not 0m.

### The spotlight {#diary-spotlight}

A thread scores its outcomes and its effort, each fact capped so that no single
one carries a thread alone:

| Fact | Points | At most |
|---|---|---|
| The plan shipped: its last open step closed as done | 10 | 10 |
| Each task or step closed as done | 3 | 12 |
| Each task or step created or claimed | 1 | 3 |
| Each memory, note or trial its sessions wrote | 1 | 4 |
| Each commit its tasks or sessions recorded | 1 | 4 |
| Each session that ended with findings its agent wrote | 1 | 2 |
| Agent time | 1 for every 10 minutes | 12 |
| Output tokens | 1 for every 80,000 | 6 |

A thread needs 4 points to be a card, and at most six are, most points first.
A thread holding a [flagged session](https://thereisnospoon.org/docs/guides/data/#flagged-transcripts) is
always a card, whatever it scored, and counts toward the six. **Why this is here** lists each fact with the points it
scored.

A session's part of a day is **short** when it has no outcome, under 10
minutes of agent time, under 10 minutes of busy time and under 30,000 output
tokens, and is not flagged. An
outcome is something the record keeps: a task moved, a plan captured,
presented or approved, a memory, note or trial written, a mishap reported, a
commit recorded, or an end that day with findings its agent wrote (a summary
the hooks harvested does not count). A short session is never a card or part
of a thread: it is one line in the folded row, and the character's session and
project counts leave it out.

### Agent time and model tokens {#diary-usage}

**Agent time** is a count of minutes in which an agent sent at least one
model message, counted for each session, model and agent (the agent's own
turns, and each subagent it launched apart), and added up. Agents working in
parallel, a session beside its subagents, and subagents beside each other make
more agent time than the clock passed: three subagents at work in one minute
make three minutes. Usage recorded before subagents were counted apart counts
a session's subagents together, a minute once however many worked in it,
until its transcripts are read again: a session still running is read at its
end, and an ended one by `seam usage backfill` while its transcripts are
still on its computer.

**Model tokens** are the four kinds the token mix shows, added: output, fresh
input, cache writes and cache reads. They include cache reads, so they are not
a billing figure, and the Diary shows no cost.

A day's totals come from the usage ledger with each session counted once;
they are never the sum of the cards. Three words mark where a figure is less
than whole:

- **Unreported** - a session with no token record at all. It is named in a
  note under the tiles, counted as "(N unreported)" on the tokens tile and on
  its thread's card, and never counted as zero. A Claude Code session reports at its end,
  and while the Diary is on its prompts, its turns' ends, its subagents and its
  edits keep it current ([mid-session usage](https://thereisnospoon.org/docs/reference/hooks/#mid-session-usage)); one its client
  never ends reports after the agent's `session_end` or the idle reaper's
  expiry, when the daemon reads its transcript
  ([owed usage](https://thereisnospoon.org/docs/reference/hooks/#owed-usage)). A Codex session reports at
  each turn's `Stop`.
- **Approximate** - a session from before the usage ledger, which has token
  totals and no ledger rows. Its whole total counts on the day it ended and on
  no other ("counted on Nov 12"), with no hour, thread or agent time: the
  tokens tile says approximate, a note under the tiles says why, and agent
  time reads "not recorded before the usage ledger". `seam usage backfill`
  replaces it with real rows while the session's Claude Code transcript is
  still on its computer ([the command](https://thereisnospoon.org/docs/reference/cli-seam/#seam_usage_backfill)).
- **Shared** - a session that worked on more than one thing (two plans, or a
  plan and loose tasks) is in each thread, and counts in full in each: a
  card's figures say how many of its sessions are shared, and the cards never
  add up to the day.

### Busy time {#diary-run-time}

**Busy time** leads the Diary's time figures: the first tile, the day rhythm,
each session's line and each thread's, the projects, the headline and the
rail. It is the part of a session's run time spent in turns, or, for a
session that recorded no run time, its agent time, marked "by agent time"
wherever it shows.

**Run time** is how long a session was working, by the clock: the agent's
turns (its model and its tool calls) and its subagents, plus, kept apart, the
time its background commands ran on their own. It leaves out every wait: on you (a prompt, a
permission you decided, a question the agent asked you, a plan it showed you)
and on nothing at all (a session left open). A turn is read from the
transcript's own timestamps: the time between two lines counts when a turn is
open and the later line shows work went on until it (a model message, a
tool's result, a compaction), so a long tool run counts and idle never does.
A session's subagents add only the time they worked while the agent itself
did not. A background command is timed from its launch to the notice that it
completed or failed (one killed or stopped, such as a dev server left running,
has no end and is never timed), and the part of the run time when only
background commands were running is kept apart from the turns. **Busy time
leaves that part out.** A background command that ends on its own is as often
a wait as work: a loop polling for a deploy or a tag, `seam task wait` on
another agent's task, `gh pr checks --watch`. Left in, a few agents waiting
overnight would show as busy every hour of the night. A background build or
test still counts while a turn is open beside it. A session's line says
"*35m* busy", and its tooltip names what ran on its own beside it ("Busy 35m.
Background commands ran on their own for 2h 24m more: not counted."). Run time is
each session's own: two sessions at work at once make twice the clock, but a
session's subagents never do, which is where it differs from agent time. Only
a Claude Code transcript records it, read whenever its usage is; a Codex
session, and a Claude Code session harvested before run time was recorded,
have none, so their agent time stands in for their busy time. `seam usage backfill`
reads an ended session's transcripts again while they are still on its
computer.

### Links {#diary-links}

Every link is built from an id resolved, as the page renders, through what
this browser may read. An item that no longer exists is plain text titled "No
longer exists": the Diary never offers a link that answers 404. A link into
an optional feature exists only while that feature is on. A link to an entity
opens it beside the day as a peek; a modified click opens the full page.

| On the Diary | Opens |
|---|---|
| A day in the rail, a cell of the month grid, the previous or next day, Today | That day, in place. A day still to come is never a link; the month arrows keep the day and change the month the rail shows. |
| A task | The task's page. |
| A session's line, its flag badge | The session's page, where its flag and any kept transcript are. |
| A memory | The memory's page; a superseded or archived memory keeps its page, and the Kept list marks it. |
| A note | The note's page. |
| A trial | The trial's page, only while Research is on. With Research off, trials are not on the page at all. |
| A mishap | Its event's page. |
| A plan: a card's title, its closing **Now:** line, a shipped moment | The plan's page when it has one in that project; otherwise that project's Plans & tasks tab, as a page; a plan in the global scope with no page is text. |
| A project chip, a project bar | The project's page; the global scope and a working directory are text. |
| A commit | The page of the task or session that recorded it (a commit has no page of its own), with a button to copy its full id. |
| N sessions started this day | The Sessions screen's list for that day, which lists the sessions created on it: hence "started", and N is that list's count. The day's own session count, in the headline, also holds sessions started earlier that worked on it. |
| A tile | The part of this entry that lists what it counts. |

The agents legend, the rhythm's columns and the token mix are not links: no
page lists "this agent's sessions that day", so they answer on hover only. The
other way in is the [Sessions](#sessions) screen: a day view there carries
**Open in Diary** while the Diary is on.

### Moving around {#diary-keys}

| Keys | Does |
|---|---|
| `←` / `→` | The previous / next day (today has no next) |
| `t` | Today |
| Arrows, `Home`, `End`, `Esc` in a chart | Walk its marks, jump to the first or last, rest |
| Arrows, `Enter` in the month grid | Move a day or a week, open the day |

The day keys stand down while you type, while a dialog is open, inside a chart
or a peek, and after `g`, which belongs to the section shortcuts.

**How the charts answer.** Every mark answers on hover or a tap: a ring
segment, an hour of the day rhythm, a project bar, a part of the token mix, a
day of the month, a stretch of a card's presence strip. The readout gives its
figures and the rest of the chart goes quiet. From the keyboard each chart is
one tab stop. Days and project names are real links, so a modified click opens
a new tab and the grid works without scripts. Colors name agents only: an
agent keeps one color for the whole month, and agents past the month's five
busiest share a neutral Other, whose readout names them. A restricted local
account's agent wears its client and model's color, striped, and its time
counts toward that color's place among the five; its readouts, the tables and
the ring's description name the account. Other is never striped, and without
restricted accounts nothing is. A card's presence strip lights whole hours, so
its readout gives a stretch of hours, not agent minutes.

**Peeks.** A peek opens beside the day on a window 1380px wide or more, and
under it below that, and the item you clicked stays where it was. Back closes
it, and a `#peek=` link opens the day with it open. Changing the day happens in
place and keeps the browser's history.

**Today is live.** It refreshes in place from the console's live stream, at
most every 15 seconds, and an open peek and any list you opened stay open. A
past day does not refresh.

**On a phone** the entry comes first and the month after it, and the tiles go
two by two.

**With Research off**, trials appear nowhere: the day's kept counts, a
thread's kept list and its points, the headline and the character are
composed without them. The rail and the usual day still count trials among the
items kept (counts, never an item).

### Empty days {#diary-empty}

- **A quiet day**: "A quiet day.", with no tiles or charts: no session, task
  or item was recorded.
- **The first run**: a day with nothing recorded on it, in its month or in the
  90 days before it says "This is the Diary's first page." and draws no
  stamp.
- **A day still to come**: "This day has not begun." and "Still to come.",
  with **Back to today**.
- **A day of only short sessions**: "Only short sessions: they are folded
  below."
- **A day from before the usage ledger**: totals marked approximate, and agent
  time not recorded.

### The JSON answer {#diary-json}

`?format=json` answers with the day model, the same at every level: the day
and its bounds (`day`, `start`, `end`, `hours`, `today`), `headline`,
`character` (`word` and `rule`), `facts` (the tiles' and the character's
counts: `busy` and `busyFromAgent`, the busy time in seconds and the
session-days counted by their agent time, beside `minutes`, with `runSeconds`
and `runBackground` on a day with run time, the run time's background part
being the one busy time leaves out; a session-day carries its own as
`busy`, `busyFromAgent`, `busyHours` and `run`), `usage` (by agent, project and hour, with the token mix,
`unreported` and `approximate`), `spotlight` and `also` (the threads, each with
its `score` and `reasons`, and a plan's with `now`: its steps as they stand
when the answer is read, `closed` of `total`, `inProgress` and `open`), `short`, `kept`, `moments`, `sessionsStarted` and
`projects`; then `month` (the rail's month, its days and its agents) and
`usual` (the usual day). Every item the day names carries its `kind`, `id`,
`title`, `resolved` and `href`, the link the page shows, empty when the item no
longer resolves or its feature is off. A day still to come answers
`"future": true` with every list empty.

## Projects

`/console/projects`

The board is about work. One line of figures counts the agents at work, the
open tasks (in progress, ready, blocked, waiting on a gate, any lapsed or
unclaimed claims, and those in locked projects, so the parts add up to the
total) and the plans moving (a plan with a step still open that moved in the
last 7 days, out of every plan with a step open, the rest stalled).

Sorted by **Reach**, the board draws reach too: beside those figures,
on each band and on each row, over the **Reach window** the header then offers
(`?w=`). It says how many of the memories a session in the window could have
received reached an agent. A
session could have received its project's memories, the global ones, and those
its briefing inherits: its parent's, and its siblings' where sibling memories
are on. It has no
target; what can be decided about it is on [Review](#gardener)'s ledger. It
reads only what is outside locked projects. The Reach sort is offered from the
Standard level up; the sort and the window still
answer by URL below it, and the JSON is the same at every level and in every order. In the JSON the reach
the board draws is `Reachable`, `ReachableSurfaced` and `ReachOfReachable`;
`Active`, `Surfaced`, `HasReach` and `ReachRate` are over every active memory
shown, as before.

In the Activity view a project with something going on is a card: an agent is
at work in it, or it needs attention. It has two small pictures:
the sessions it started on each of the last 14 days, today's bar the brightest,
and its open tasks as one bar, in the order in progress, stuck (a claim that
lapsed, or none), ready, waiting on you, waiting on somebody else, blocked. The
words under the bar give the numbers. The view's other projects are one line
each: the name, its open work or, with none, its description, the same picture
of its sessions, and its last activity. In the other views a project is a
row. All say the same things: its name, with its star and badges
(isolation, a lock, live agents, and what needs attention), a work line in the
[task words](#tasks) - "2 plans moving · 1 plan stalled · 1 in progress · 3
ready · 1 blocked · 2 waiting on a gate" - or, beside a badge that says how
many gates wait on you, only the rest ("3 behind a gate") - then its open tasks, its last activity (the later of its
last session update and its last task change; hover it for the moment in your
own time) and its memory count, or its reach when the board is sorted by it.
The whole row opens the project.
Blocked and waiting on a gate count exactly what the Tasks page's JSON rails
and `counts` count with its plan steps shown (`?steps=1`): blocked waits on unfinished work
alone, and waiting on a gate is a gate or a step an open gate holds.

**Needs attention** means something waits on you or is stuck: a lapsed claim, a
task marked in progress that no claim holds, an open gate that waits on you, a
captured plan awaiting approval, or data under a slug the project registry does
not list. A project whose tasks only wait on other work, on somebody else or on
an event is not flagged, and neither is a retired one. The header's chip counts them, and choosing it narrows the board
to them (`?show=attention`; `all`, the default, shows every project); narrowed,
the chip's **Show all** clears it.

The board has three views (`?group=activity|family|flat`):

- **Activity**, the default: **Going on now** (an active project with an agent
  at work, or one that needs attention), then the other **Active** ones (a
  session or task touched in the last 30 days), then **Quiet**, then
  **Retired**. Quiet and Retired are folded. A filter (`?q=`) that matches a
  project inside one opens it, and Quiet stands open when no project is active.
- **Family**: each shared-briefing family, a parent with its children under
  it, then Standalone, then Retired by split, folded.
- **Flat**: every project in one list.

`?sort=recent|coverage|name|favorites` orders the rows inside each band. In
the Activity view, Recent puts projects that need attention first, then starred
ones, then those with a live agent, then the most recent.

The global (`""`) scope is not a project, so no view lists it. It is one line
under the projects, "Global scope: N memories, N notes", with its reach when
the board is sorted by it. At Advanced the line links to [what crosses
projects](#context) and the header has a **Context** button that goes there;
below Advanced the line is plain text and the button is not drawn.

Under `peer_auth`, a locked project this browser has not unlocked is a row in
the same bands, sorted with the others, with a lock badge: its name, its
counts, its last activity (the latest session start or end in it, never a
title) and **Unlock**, which opens `/console/unlock/<project>`. Nothing else
about it is read: it has no work line, and it is never judged to need
attention, so the attention view leaves it out. A task that waits on a locked
project's task counts as blocked, as it does on the Tasks page. The JSON model
also lists these tallies as `locked`.

The board remembers the view and sort you pick, in this browser only (its
local storage). A link that names neither, such as the sidebar's, shows the
remembered pair, drawn in place without a reload; a URL that names a view or
a sort wins. A fresh browser starts on Activity, sorted by Recent.

Selecting a project opens the **project workspace** - a seven-tab page over that
project alone. It opens on Plans & tasks (`?tab=tasks`), and a load reads and
renders only the tab it shows: the header and the tab counts come from the
project's board row. Under its name the header says, in one line, what the
project's row on Projects says: what needs you (a lapsed claim, a gate that
waits on you, a plan to approve), then its plans moving or stalled and its
tasks by their words. A tab is a `?tab=` link that loads in place, so switching
keeps the page, back and forward walk the tabs, and a live refresh redraws
only the tab on screen. The bar is a tablist: the Left and Right arrows (and
Home and End) move between its tabs, and Enter or Space opens the one in
focus. `?tab=` takes `tasks`, `overview`, `sessions`,
`memories`, `notes`, `interactions` and `context`; `?tab=plans` and the
Context tab's old name, `?tab=relations`, redirect to their tab.
`?from=<project>` with no tab opens Memories, and `?isolate=<state>` with no
tab opens Overview. The Interactions and Context tabs are those screens over
one project, so they follow their level: below Advanced they leave the tab
bar, and a `?tab=` link still opens them, under the level note.

| Tab | Shows |
|---|---|
| Plans & tasks | The project's plans and its tasks outside a plan, drawn as [Plans and Tasks](#work-board) draw them. First **Waits on you**: what waits on you in the project, the items [Home](#home) lists for it, the first three as rows and the rest behind one line ("33 more"); a row opens its item on Home, where it is answered. Then one [card](#plans) per plan, the card Plans draws: its title (the narrative note's, or its slug when it has none), what closed this week and "12 of 40", its **track** (a cell a step, colored by state; hover or the arrow keys read a step, a click opens it), `plan:<slug>` to copy, who works on what, the first steps that can start with their [id chips](#tasks) and what each unblocks, and one amber line for what waits on you. **stalled 10d** marks a plan with open steps, none in progress, that nothing moved for 7 days, and the card says why. A captured plan that is a draft or awaits approval, or is approved with no steps yet, is a card too, with no steps; **Approve**, on a capture that awaits it, lands back on its card. A card's foot, **N open steps**, opens it: the status in words, a **narrative** link to the note, and the plan's steps [in columns](#plans), **Now**, **Next**, **Then** and **Done** (a plan with more than eight open steps fetches them when it is opened): each step's word, claiming session, lease countdown, and blocking dependency. A step a gate holds is *waiting*: it says who must act and what must happen ("waits on owner: approve the window") and is never claimable, and a gate's row says what it holds ("holds 2 steps"). A row whose own gate is open shows the gate's question under it and, while the gate waits on you, **Answer**, which opens the field beside **Mark as handled**, as [a row of the Tasks list](#tasks) does; the page stays where you were reading. The completed plans fold below the cards; past the first 20, **N older** opens Plans for the project. Then **Off-plan tasks**: every task of the project outside a plan, once, grouped *In progress* (holder and lease), *Ready*, *Blocked* (the first blocker named and linked), *Waiting on people* (who must act, and what must happen), *Gates* (what each one holds: every unfinished task that waits for it, through the whole chain) and, folded, the ten most recently closed, whose **all closed** opens the Tasks screen on the project's closed tasks. Its line ("8 open: 5 in plans, 3 off-plan") counts what the tab lists, the number on the tab's pill. Every row, a step or an off-plan task, expands into the task's dossier in place and carries [the id chip](#tasks), which copies its task's whole id, and each plan's head copies `plan:<slug>`. A task in progress that no live claim holds carries a strip under its row: **claim lapsed** offers *release claim*, which lands back on the row, **unclaimed** (marked in progress with no claim at all) opens the task under its row. |
| Overview | The project's metrics, memory kinds, injection trend, its Isolation card, and its own recent events. |
| Sessions | The project's sessions counted by state (live, idle, completed, expired), the newest 60 of them, and a link to all of them on the Sessions screen. Each row is titled as the Sessions screen titles it (the task a live session holds, else its first prompt), with its name under it, and a live session names each task it holds by title, linked to the task. |
| Memories | The project's memories with a lineage cell - provenance session, or a supersession pointer - plus the memories it *inherits* from a parent that a strict per-slug count excludes. |
| Notes | The project's notes. |
| Interactions | The project-scoped slice of the feed. |
| Context | The effective SessionStart flow into and out of the project: global and parent memory pools, sibling-family channels, and split lineage. |

**Came from.** With [access requests](https://thereisnospoon.org/docs/concepts/project-isolation/#provenance-stamps)
on, an item written by an agent that held a confidential or sealed project's
content carries a provenance stamp ("may contain content from example-finance
(grant R-7F3K)"). On a project with such items, the Memories, Notes and Plans &
tasks tabs show the stamp on each row and a **Came from** bar: one chip per
project the stamps name, with how many items of that tab's kind name it.
Choosing one (`?from=<project>`) narrows the three tabs to those items, and
Plans & tasks then lists the tasks themselves, any status. A locked project
this browser has not unlocked is named only; the items listed are this
project's own. A project with no stamped item shows no bar.

**Locks.** Under [`peer_auth`](https://thereisnospoon.org/docs/guides/peer-auth/#two-settings-isolation-and-the-lock),
a confidential or sealed project's Isolation card offers **Lock this project**,
which opens `/console/lock/<project>`. Locking it, and removing a lock set here,
each need a passkey already enrolled on the Approvers page; without one the card
links there. Seamless restarts to apply the change. A project listed under
`peer_auth.force_locked` shows as **Force locked** and cannot be changed here. A
locked project's isolation cannot be set to `open`.

**The lock page**, `/console/lock/<project>`, is one card. Its title asks the
change it offers ("Lock example-conf?", or "Remove the lock on example-conf?"
for a lock set here), and a ladder of Open, the project's fence (Confidential,
or Sealed) and Locked marks where the project stands and where the change takes
it. Two rows say what the change does to the project's own agents and to this
console, then one passkey button (in the danger tone to remove a lock), with a
chip saying Seamless restarts to apply it. After the passkey the card shows the
change's steps, approved, restarting and done, and the page then refreshes in
place. An open project's card links to its Isolation card instead, and with no
passkey enrolled it links to the Approvers page. A force lock names
`peer_auth.force_locked`, with a copy button and a link to unlock the project
in this browser instead. A change saved but not applied yet says it takes effect
when Seamless next restarts. The JSON model adds `isolation`, `rung` (`open`,
`confidential`, `sealed` or `locked`) and `rung_to`.

**The unlock page**, `/console/unlock/<project>`, is the same card for a locked
project: a lock, the project's name, a **Locked** chip beside the lock's kind
(**config file**, **from the console** with a link to remove it, or **lock
removed** while a removed lock waits for the next restart), and its counts as
tiles. With a passkey enrolled, its one primary action is **Unlock for
3 hours** (the console's lease, shorter when `peer_auth.max_lease` is), and
**Approve from a terminal** waits under "no passkey here?". With no passkey
enrolled, passkeys off, or this browser on another address than the passkey's,
**Approve from a terminal** is the primary action, with a line saying why. It
turns the card into numbered steps: this browser's code, large, with its time
left, then the command with a copy button, and **Cancel**. Once the command
approves the code, the card turns unlocked in place, without a reload. Unlocked
here, the lock opens, the chip reads **Unlocked here**, the time left shows as a
bar and in words, and **Open** leads (the project, or the plan, session or
conversation a locked page sent you from), with **Lock it again now** under it.
A caller that is not a browser is told an unlock is per browser. The JSON model
adds `lock_kind`: `file`, `console`, or empty for a removed lock the next
restart applies.

A retired project still renders, with its banner - kept for provenance. Only an
unknown slug is a 404. An error page under `/console/projects/<slug>` (a
mistyped tab, say) offers **Back to <project>** when that project exists.

## Sessions

`/console/sessions`, `/console/sessions/{id}`, `/console/sessions/{id}/transcript`

Every session is in one of four states, and one rule decides which, for every
screen: **live** (heard from within the idle window, 45 minutes unless
[`gardener.session_idle_minutes`](https://thereisnospoon.org/docs/reference/configuration/) sets another, or
holding a claim whose lease still runs), **idle** (still open, but neither;
the gardener closes it as expired), **completed** and **expired**. So the
Agents number in the sidebar, Now, Projects, the Board and this list count the
same live agents, and an open session gone quiet is never counted as one. The
list draws one group a state, and each group's number counts every session the
filters keep, not only the rows listed.

The head is two lines: the title, how many sessions are recorded and the
search, then the filters and the order in one row. Under it, beside the
[capture calendar](#momentum), one block says what the view holds: how many
sessions (**226 sessions in the last 24h**, or "on" a day; **matching
sessions** once a filter or the search is on), and a bar of their states with
its legend (**9 live**, 198 completed, 19 expired). The
words **live** and **idle** carry their meaning a click away, and the page
says how many are live once. It is filterable by state
(`?status=live|idle|completed|expired`; `active` still answers, as live and
idle together), searchable, windowed, and
filterable by retention (`?retained=yes|no`): whether the session left a
durable artifact behind - non-empty findings, or a written memory, note, or
recorded trial, the same covered-ness test the coverage numbers apply. The
Knowledge sky's Knowledge kept vital links straight to `?retained=no`, so its click
answers "which sessions dropped knowledge".

### An agent's row {#agent-row}

An agent is one row, the same in this list and on a project's Sessions tab,
and [Now](#now) makes its card of the same facts: its
[face](#agent-face) with a dot for its state, its title over its second line,
its project, its name, its harness and model, how long it ran and when it was
last seen. Under them stand what it
last said on the message board (while that is on) and its claims, each with
the time left on its lease, its plan and [its id chip](#tasks). A click on the
row, or `Enter`, reads the session in place; `c` copies its name, `s` stars a
live one, and `Right` goes in to its claims.

A session is titled by what it did, never by its generated name while there is
anything better. The sources, in order:

1. the task it holds with a live claim, and how many more it holds;
2. its first prompt, chosen and shortened as the [Diary](#diary)'s about line is;
3. its agent's own finding (a summary Seamless harvested is not one);
4. the task it closed last, and how many more it closed;
5. its name.

The name (`cc/1a2b3c4d`) is a chip beside the title that copies the whole of
it, the form an agent takes. The same title heads the session's page, its
panel and the browser tab.

### An agent's face {#agent-face}

An agent has one avatar wherever the console draws it: its line on Home, its
card on Now, its row in this list, its page and its panel, the plan it works
in, the loose end it left, and its messages on the [Board](#board). The avatar
is a small pixel portrait, drawn in the manner of the townsfolk of a
sixteen-bit game (a head, hair or a hat, eyes, a mouth, a shirt; now and then
an elf, an orc, a robot or a ghost), on a tile of one of five colors.

The face also stands before the agent's name wherever a line names a session
without drawing its row: who holds a claim on [Plans](#plans) and
[Tasks](#tasks), who created a task and each line of its history, who asks on
Home's open card, who holds a [repo lock](#locks) and who waits for it,
the session a memory was written in and the sessions it reached, who wrote a
held write, who reported a mishap, who recorded a trial, who filed or decided
a proposal in Review, a session among Search's results, and each session of a
day in the Diary. A feed says whose event each line is with it: Now's wire, a
project's recent activity and Interactions, whose Session menu wears it too.
On the session's own page it is drawn at its largest. A session this console
does not show (one in a locked project) is named without a face, and what
waits on your approval names who asks in words alone: a request for access, a
warrant, a request to read a board conversation.

A session gets its face when it starts, and keeps it for good. The face is
chosen to look unlike the faces of the sessions open at that moment: it
stands on the tile color the fewest of them use, and differs from each of them
in what reads from across a screen, its hair and its colors. So the agents at
work together are told apart at a glance, and the agent you read as the
red-capped face on teal on the Board is that face on Now. A conversation that
moves to another project keeps its face there. A session from before faces
were stored wears the one its id picks, which is as stable but may look like
another's. The portrait says nothing about the agent: it is a random number,
drawn.

`?project=<slug>` lists one project's sessions (`global` lists the global
scope's), over all time unless a window is chosen, and every filter and sort
link keeps it. A value that names no project this console reads is refused
like any other bad value; a locked project's refusal says it is locked, and
its sessions stay out.

The list defaults to the last 24 hours (`?w=24h|7d|30d|all`; any other value is
refused). When that leaves most sessions out, the list ends by saying so ("3 of 212 sessions ran in the last 24h") and
offers the wider windows in place, so a quiet day never reads as an empty
system. The list shows the newest 200 sessions its filters keep, and past
that says so ("Newest 200 of 559"). The search and every filter apply before
that cap, so a session older than the newest 200 is still found; each word
searched for must appear in the session's name, project, findings or id.
A row names its host only when the session ran on a different machine
from the console's.

A day view (`?day=YYYY-MM-DD`, what a click on the
[capture calendar](#momentum) opens)
lists the sessions started on that day, whatever the window. While the
[Diary](#diary) is on, its heading carries **Open in Diary**, that day's page.

### A session's page {#session-page}

The head is the agent's row in large: the title, the state, the name chip, the
harness and model, the project, how long it ran, and one line that says how it
ended, or how it stands: "ended with findings · 1 mishap (shell-trap) · no
claim left behind". Then the page answers five questions, in this order:

1. **What it was asked**: its first prompt whole (its first 4,000 characters
   when it is longer), as text, with secrets redacted and hidden characters
   spelled out.
2. **What it did**: its findings (rendered), the tasks it holds with their
   leases, **Tasks moved** (each task it created, claimed, released, closed or
   reopened, with those moves in order), the notes and memories it wrote, and
   the trials it recorded. Only items this console still reads are listed,
   each linking to its page. With none, the section says what fits: a session
   at work has nothing durable yet, a finished one moved no task and wrote
   nothing.
3. **What it was given**: the memories and notes that reached it, the ones it
   opened first, with how many of them it opened and a link to the first
   event that carried them, its briefing as a rule. On a session longer than
   its timeline it reads the events the timeline holds, and says so.
4. **What it cost**: its model tokens and their four parts, its
   [time at work](#diary-run-time) and how much of that was background
   commands alone, its first to last sign, and its tool calls. The counts here
   and in the next answer are over every event of the session, also when the
   timeline holds a part of them.
5. **Whether it went wrong**: the mishaps it reported when it ended (each with
   its type and its text as [Mishaps](#mishaps) reads a report, opening its
   event), the calls that failed, and the claims it left behind. When nothing
   did, it says that.

[The conversation](#conversation) follows, then the **Activity timeline**,
folded: every call, what reached the agent, plans and errors as interaction
rows, newest first. It holds 500 events; a longer session's says "The first
500 of N events" and links to the latest 500 (`?timeline=latest`, which links
back and opens it; any other value is refused). The page's title, the browser
tab's, is the session's title and project. With `?format=json` the answers are
`title` (and `titleFrom`, its source), `state`, `asked`, `given`, `worked`,
`failedCalls`, `lapsedClaims`, `mishaps` and `end`, beside the events.

A [flagged session](https://thereisnospoon.org/docs/guides/data/#flagged-transcripts) carries a badge with its
verdict (good, bad or notable) and its reason on the list, the peek and its
page. Its page adds a card: when it was flagged, the transcript file the agent
client wrote, and what became of the copy, with **Download JSONL** while a copy
is kept (`/console/sessions/{id}/transcript`, the owner's alone: never a
restricted account, a relay's caller or a paired device). Once any session is
flagged, the list offers a **Flag** filter (`?verdict=flagged|good|bad|notable`).
With no window chosen it lists the flagged sessions of all time, as `seam
sessions --flagged` does: a flag changes no session's last update, so the
24-hour default would hide a session flagged after its day. A window chosen
under **Updated** applies to the filter as to every other, and stays chosen
while the other filters change; until then the page's links carry none.

### The conversation {#conversation}

With [access requests](https://thereisnospoon.org/docs/concepts/project-isolation/#asking-for-access) on, a
conversation can span sessions: a move into a fenced project continues it as a
child session there. Every session of a conversation that moved, asked for or
holds a grant, or wrote a stamped item shows one **Conversation** card (also in
the page's JSON as `conversation`):

- **Home chain**: the session it started in and each move's child, oldest
  first, with the move's request, who decided it and when.
- **Reach**: every project it reached - its homes, projects `session_start`
  bound it to, read-only and read-and-write grants, leases, and requests still
  waiting, denied, withdrawn or expired - each with its request (R-...) and who
  decided it: a passkey or Touch ID key by name, the terminal (`seamlessd approve`), the
  bearer key (`seam approve` or the console, advisory), the agent's approval
  dialog (advisory), or a Deny on this console.
- **Written**: what its sessions wrote, by project, each with its provenance
  stamp.

A locked project this browser has not unlocked shows its name, the request that
reached it and an **Unlock** link back to the page, and nothing from inside. A
conversation that never moved, asked for nothing and wrote nothing stamped shows
no card.

## Mishaps {#mishaps}

`/console/mishaps`

Every mishap agents reported at `session_end`, and what to do about them. Its
sidebar row is in Agents, at every level, with a count of the reports since
you last marked them reviewed (nothing at zero), and `g` then `f` opens it; [Home](#home)'s
mishap line and the check-in's mishap count open it too. The header
holds the count, the project in view and the window (24 hours, 7 days, 30 days
or all time); three tabs sit under it. The header is the one place the page
says how many were reported: the Reports tab carries no count of its own.

Two measures rate the reports, and both use the same four colors, blue for the
least to magenta for the most, chosen to stay apart for every kind of color
vision rather than to step through one hue; a label always goes with the color.

- **Hazard** is how much harm a kind of mishap can do, read from its type
  alone ([the types](https://thereisnospoon.org/docs/concepts/sessions/#mishaps)): **critical**
  (`live-state`), **high** (`wrong-target`, `ignored-warning`, `fabricated`),
  **moderate** (`stray-file`, `skipped-step`) and **low** (`shell-trap`,
  `guard-refusal`). `other` and untyped reports are unrated.
- **Impact** is what one report actually cost, as an agent rated it in an
  impact review (below): **near-miss** (caught before it changed anything),
  **minor** (it changed something the session undid; it cost time only),
  **major** (it reached shared state, another agent's work or your time) and
  **severe** (it harmed live state, your data or published output, or crossed
  a fence). A report no review rated is **not rated**.

**Your review**, above the tabs on Overview and Reports, counts the reports
that arrived since you last marked them reviewed, whatever the filters, with
**Mark reviewed**, and a **new** mark on each. Before the first mark, while
the page shows every one of them, it says so without repeating the header's
count. Marking them reviewed clears
Home's mishap line until another report arrives; it marks through the
newest report the page drew, so one that arrives while you read stays new.

### Overview {#mishaps-overview}

- **The latest analysis**, at the top: its headline and how many of its
  actions are open, opening Insights. Before the first analysis, the
  invitation to run one.
- **By impact** or **by hazard** - the switch picks the measure (impact once
  any report is rated, hazard before). A bar split by level over a tile per
  level, the most severe first: its count, its share, and, for a window other
  than all time, the change against the window of the same length before it
  (a rise is judged bad; there is no comparison while that window reaches
  back before the first report). A tile opens that level's reports. While
  reports are not rated, the measure's line says how many are rated so far,
  and a line under the tiles says how many are not and opens the impact
  review.
- **Over time** - the reports as columns stacked by the measure, the most
  severe at the base: an hour a column for the last 24 hours, a day for
  windows up to about three months, then a week, then a month. **Show as
  table** reads the same numbers.
- **By project** - a bar per project split by the measure, the busiest eight
  drawn and the rest counted under them; a bar opens that project's reports.
- **By type** - a bar per type in its hazard's color; a bar opens its reports.
- **Memories that did not prevent it** - every memory the reports named, how
  many reports named it, and how many times it reached agents in the
  window (all time from the retrieval statistics as of their last rebuild; a
  narrower window from the event log). A verdict reads the two together:
  **Seen, not heeded** when it reached agents five times or more per report naming
  it (a [tool-time trigger](https://thereisnospoon.org/docs/reference/hooks/#tool-time-rules) puts it in front
  of the agent at the command itself), **Not reaching agents** when it
  reached agents fewer times than the reports that named it. The eight most named
  show, the rest fold away, a line each (the name, the verdict, the two
  counts); each count opens the reports that named it.

### Reports

The reports, newest first, a page at a time (25, 50, 100 or 200), as a
compact list: each row its impact, its type with its hazard's swatch, its text
with the type prefix taken off, its project and its age. A report nobody
rated, or of no type, leaves that cell empty, so the rated and the typed stand
out (a screen reader still hears "not rated" and "untyped"). The list's
heading counts the reports only when a filter narrows them. A row opens in place
to the full text, the rating (its impact, why, cause, suggested type, and who
rated it and when), the session that reported it with its agent, the memories
it named, who it is for when it was relayed for a subagent
([attribution](https://thereisnospoon.org/docs/concepts/sessions/#mishaps)), and its event. The filter bar
searches the text and picks an impact, a hazard and a type, each with its
count; the filters combine, and each set one shows as a pill that clears it.

### Insights

What an impact review found: the newest analysis, or the one `?analysis=`
names.

- **The headline** and summary, in the agent's words, over the window's
  reports by impact, against the analysis before it, and how many reports
  arrived since its window ended.
- **Do these next** - the suggested actions, the costliest first: what to do
  and why, the reports behind it by impact, the causes it addresses, the
  memory it concerns and, for a trigger, the tool, pattern and message.
  **Copy for your agent** copies the action as an instruction your agent can
  follow; it ends by recording the action done. **Mark done** and
  **Dismiss** take it off the list. A done action shows its causes' reports
  since against the same span before. One an analysis suggests again after
  you marked it done says **Back after done**.
- **Recurring causes** - each cause the ratings name, the costliest first,
  its bar as long as its count and split by impact; it opens to the agent's
  explanation, what prevents it, the projects and memories it involves, three
  of its reports and a link to all of them.
- **Memories** - the analysis's verdict on each memory the mishaps concern:
  seen and not heeded, not reaching agents, unclear, or missing.
- **Handled** - the actions done or dismissed.
- **Run it** - the instruction that has your own agent run the impact review
  (the `seam-mishaps` skill, which Seamless installs beside its other
  skills): pick how far back to rate, with the count and a token estimate for
  each window, and copy it. **Keep it running** copies the instruction that
  has your agent schedule the review in its own harness on this computer,
  daily, weekly or monthly, each run rating what arrived since the last.
- **Every analysis** - the earlier analyses, each opening as this tab.

The impact review runs on your agent's model and tokens; Seamless calls no
model for it. The agent lists the reports with `seam mishaps pending`, sends
its ratings with `seam mishaps rate` and its analysis with `seam mishaps
analysis` ([the commands](https://thereisnospoon.org/docs/reference/cli-seam/)). A rating sits beside its
report and never changes it.

Filters: `?tab=overview|reports|insights` (a filter with no tab opens
Reports), `?measure=impact|hazard`, `?type=` (a type, or `untyped`),
`?hazard=` (`low`, `moderate`, `high`, `critical`, or `unrated`), `?impact=`
(`near-miss`, `minor`, `major`, `severe`, or `unrated`), `?cause=` (a cause
key), `?q=` (words in the text), `?project=` (a slug, or `global`), the window
`?w=24h|7d|30d|all` (all time by default) or `?days=N`, `?per=` and `?page=`,
and `?analysis=` (an analysis id). A value the page cannot read is a 400
naming what it takes. `?format=json` answers `total`, `compared` and
`priorTotal`, `hazards` and `impacts` (each level with its `count`, `meaning`
and `prior` while compared), `types` (each with its `count`, `meaning` and
`hazard`), `bucket` and `timeline`, `projects`, `shown` (the reports the
filters select), `page`, `per` and `pages`, `mishaps` (each with `type`,
`hazard`, `attribution` when it names one, `text`, the recorded
`description`, `project`, `sessionId`, `session`, `memories`, `new`, and
`rating` once rated), `memories` (each with its `count` and `surfaced`),
`review`, `latest` (the newest analysis's `id`, `at`, `headline`, `reports`
and `openActions`), and `locked` while peer_auth leaves locked projects out.
`/console/mishaps/pending` is the review's JSON: the window's reports not
rated yet, oldest first, with the counts, the token estimate, the cause keys
and actions earlier reviews used, and the scale.

## An item's own page {#item-page}

`/console/memories/{id}`, `/console/notes/{id}`, `/console/tasks/{id}`,
`/console/plans/{slug}?project=<slug>`

A link to one memory, note, task or plan opens that item on a page of its own:
the item and what is around it, never the list it lives in. The lists stay on
[Memories](#memories), [Notes](#notes), [Tasks](#tasks) and [Plans](#plans).
Every item reads the same way:

- **The way back**, an arrow top left: to the collection scoped to the item's
  project ("example-ops's memories", its tooltip says), or to the list the URL
  names. The browser's Back button works as always.
- **Its place**, top right: "3 of 12 gotchas in example-ops", with **previous**
  and **next** (`k` and `j`). When the URL carries a list's state (the
  parameters the list puts on its links: `?sort=`, `?kind=`, `?project=`,
  `?q=` and the rest), the place follows that list's order. Without one it is
  the memory's project and kind, newest first; the note's project, newest
  first (an agent's working copy among them with the working copies shown); a plan step's plan, its closed steps in the order they closed and
  then the rest as the plan card orders them; or an off-plan task's project,
  as the Tasks list orders it. A list that does not hold the item falls back
  to that. A row of the Memories or the Notes list always carries its list's
  state (`?sort=recent` on the default list), so a memory or a note opened
  from it is placed in that list.
- **Where it lives**, beside the arrow: project › Memories › kind, project ›
  Notes, project › Plans, or project › Tasks, each a link.
- **The title row**: a memory's name in mono, or a note's or a task's title,
  with copy and the star, and the actions at its end: **Edit in
  editor** and **Archive** for a memory, **Edit in editor** and **Delete**
  for a note, drawn quietly until you point at them, and for a task the
  actions its reader offers (**Mark done**,
  **Set a gate**, which opens its form, **Drop**,
  **Reopen**, **Release claim**). Every action
  returns to this page with the list's state kept. A deleted note has no page
  left, so Delete returns to the way back.
- **The lead and the facts**: the description, then one line of facts. A
  memory's line says its kind, that it is archived or superseded when it is,
  and when it last changed. A note's says the plans it belongs to with each
  plan's status, when it last changed, and its length and reading time. Either
  says so when a restricted local account wrote it. A
  task's line starts with its whole id and **Copy id**, the form you hand an
  agent.
- **The body** in one reading column, and **a context column** beside it,
  which moves under the body on a narrow screen:
  - a memory: **About** (when it was written, by which agent and model and in
    which session, its tags and its triggers), **Reached agents** (how often it reached an agent, how long ago, its asked-for
    score, the sessions it reached), what replaced it and what it
    replaces, up to five more of its kind in its project with a link to all,
    and its file path. Once a [mishap report](#mishaps) has named the
    memory, **Reached agents** opens with how many have ("named in 3 mishap
    reports", the Mishaps page's count for it), with no band and no change,
    and opens those reports;
  - a note: **About** (when it was written and by which model, its tags, with
    the ones software adds folded behind a **+N** chip, and its source URL),
    the plans it is **part of** with their progress, more notes in its
    project (its working copies left out, as on the list), and its file path;
  - a memory and a note alike: **On this page**, its h2 and h3 headings as
    links once there are three, which stays in view while a long text
    scrolls; and **Linked from**, up to eight active memories, notes and tasks
    whose text names this one: by its id, or for a memory as `[[its-name]]`;
  - a task: its plan as a small card with the steps around this one, this one
    marked, and how many stand before and after them, what it depends on and what it blocks. Its history and earlier versions
    follow the body;
  - a plan (`/console/plans/{slug}?project=<slug>`, drawn by
    [Plans](#plans)): its narrative note and the notes attached to it, and no
    column when it has neither. A plan has no place in a list, so its page has
    no previous or next.

While [tool-time rules](#optional-features) are on, a memory's **About** card also
shows its triggers (`Bash: make\s+install (refuse)`, or `trigger 2: skipped`
with the reason in its tooltip), and its **Reached agents** card says how many times
they matched ("matched 3 times"). With [write screening](#held) on too, an
active memory with a refuse trigger whose content you have not confirmed
offers **Confirm this content** beside **Edit in editor**, after an in-page
confirm: a refuse trigger stops a command only on content you confirmed, and
an agent's change to such a memory waits on [Held writes](#held), whose release
confirms it. This is for a memory with nothing held for it - one changed
before those changes were held. It confirms the memory as the page shows it,
and refuses if it changed since.

Beside each memory it replaces, **Compare** shows what changed in the text,
line by line, above the body (`?compare=<id>`). A suggestion the
background passes have waiting on a memory in [Review](#gardener) is on its page too, to decide
there.

The [reading panel](#read-in-place) draws a memory and a note with the same
template as this page, so neither says more than the other. What only the page
has is its place in the list, where it lives, the outline, and more of its
kind. In the panel what is around the item follows its text as plain sections
under a rule each, and the text keeps a reading width.

An archived or superseded memory keeps its banner and **Restore** at the top
of the page, and a note [Held writes](#held) keeps says so there. A locked project's
item answers as it always did, and its items are absent from every other
item's place. `?format=json` answers the item's record, and `?peek=1` the
panel's sheet.

## Memories and notes {#memories-and-notes}

`/console/library`, `/console/library?type=memories`, `/console/library?type=notes`

What your agents keep, in one list: memories, the short knowledge they carry
from one session to the next, and notes, the longer write-ups. The page has
three parts: a column on the left that narrows the list, the list, and, on a
wide screen, the item you opened, read beside the list. `g` `m` opens the
memories and
`g` `e` the notes, and so do their old addresses, `/console/memories` and
`/console/notes`: they lead here with every parameter kept. Their
`?format=json` answers stay at those addresses, as `seam` reads them.

The list holds the active memories and the notes together, newest first by day.
The text filter reads the words of
both in any order, each one as a part of a name, a description, a tag or the
project, or as a word of the text. It filters as you type: the list answers
each pause, and Back leaves the filter in one step. Without script, `Enter`
filters. A filter that only one type has (a kind, the
archived memories, the working copies) shows that type.

**The column on the left** lists every way to narrow the list, each with the
number of items choosing it would show, the other filters applied:

- **Everything**, **Memories** and **Notes**. Under Memories, each kind that
  holds a match, with its colored dot; a kind's tooltip is the one line that
  says what that kind holds. Under Notes, **Plan narratives** (the notes
  tagged `plan:<slug>`) and the line that counts the agents' working copies,
  folded away until you show them. Plan narratives keeps the tag you chose.
  The half the list is not showing is counted too, so the column reads the
  same whichever is open.
- **Starred**, **Never reached** (from the Standard level), **Going stale**
  while there is one, and **Archived and superseded**. The last three are
  about memories, and lead to them.
- **Projects**: the project switcher (`p` opens it), then the six projects that
  hold most. **N more** opens the switcher, which holds every project. The
  project you chose leads the six, and pressing it again gives every project
  back.
- **Tags**: the six tags most items in view carry. **N more** draws up to 60
  of them with a field that finds one by typing (`Enter` opens the first
  match, or filters the list by the text when no tag there holds it), and
  **Fewer** folds them again, as choosing anything does. The tags software
  adds are never listed.
  The tag you chose leads, and pressing it again gives every tag back.

On a window narrower than 1100 px the column folds away behind **Filters**.
The column stays when a type or a project holds nothing, so there is always a
way back; only a Library that holds nothing at all is drawn without it.

**Worth opening** stands over the list while nothing narrows it, in the default
order: four cards picked from what the list already read, each saying why it is
there. *Asked for lately* is a memory agents looked up most (from the Standard
level); *Quiet for 45 days*, one that is going stale, the longest quiet first;
*Starred*, a starred item, the latest change first. The reasons take turns, so
each with something to show has a card before any has two. The links beside the
heading lead to the whole list of each reason. What was written today is not a
reason: the list under the cards opens with it.

**Reading beside the list.** A row opens its item in the
[reading panel](#read-in-place). On this page, on a window 1360 px wide or
more, the panel stands beside the list instead of over it, with nothing
dimmed, and the row you are reading is marked; `j` and `k` walk the rows while
it is open, and `Esc` closes it. From 1800 px the column on the left stays in
view as well; between the two it steps aside while you read. On a narrower
window the panel lies over the page, as it does everywhere else.

A project's **Memories** and **Notes** tabs are the same list with the project
as its scope. The Memories tab ends with the first global memories, which that
project's agents get too, under **Inherited**.

### Select rows and decide them together {#library-select}

A row's box stands at its start, in the place of its mark: it shows when you
point at the row or it has the focus, and on every row once one is ticked. A
touch screen has **Select** over the list instead, which shows every box. Tick it, press `x` on the row in focus, or
`Shift`-click a second row to take every row between. While anything is
selected a bar at the foot of the list says how many and offers what can be
decided about all of them:

| Decision | Does |
|---|---|
| **Archive** | The memories leave briefings and recall. On the archived memories, **Restore** instead |
| **Star**, **Unstar** | Pins them into briefings and boosts recall, or stops |
| **Move** | To the project you choose, or to the global scope. Refused across an [isolation fence](https://thereisnospoon.org/docs/concepts/project-isolation/), with the reason, for a name already taken there, and for a note that is part of a plan |
| **Change kind** | The memories get the kind you choose |
| **Merge into it** | With two memories or more selected: the one you name (**Keep ...**) stays as it is and replaces the others |

A selection with a note in it offers what a note can take: the star and the
move. Each is one decision over the rows you saw. If one of them changed since
the list was drawn, nothing happens to any of them, and the message says which.
The notice carries one **Undo** that takes the whole decision back. A row an
agent changes while it is selected leaves the selection, and the console says
so.

Without script the boxes and the bar still work, except **Merge**, whose choice
the page's script fills.

### Memories {#memories}

`/console/library?type=memories`, `/console/memories/{id}`

A memory's row opens the memory beside the list, and its link is [its own page](#item-page). With **All projects** in scope the list is every match,
newest first, in local-day groups: **Today**, **Yesterday**, **Earlier this
week** (the seven days up to today), **Earlier this month** and **Older**,
each heading saying how many matches it holds. Days are counted in the
daemon's time zone, as the [Diary](#diary) counts them. The list draws 50 rows
at a time, and **Show 50 more** adds the next rows in place, without reloading
the page; the address keeps how many are shown (`?show=`). The other sorts,
**Name**, **Reach** (how often a memory reached an agent), **Asked for** and
**Starred**, draw the matches as one group in that order, 50 at a time. With a
project chosen in the switcher, the list is the whole project, grouped by kind
in the canonical order, each kind's heading with the one line that says what
that kind holds, and each kind in the sort's order.

A row is one link, read from the left: a dot in the kind's color, the
memory's description as the line you read, and under it the kind as a word
and the name in mono. A memory with no description is read by its name. Then
three quiet columns, each at the same place on every row: the project (on the
All projects list only), how often it reached an agent (a small eye and the
number, or "never"; the tooltip says it in words), and how long since it
changed. A star marks a starred memory, and a small mark before the project
says a restricted local account wrote it; its tooltip names the account. A
memory's tags are on the memory, not on its row.

The head of the page holds the text filter (`/` focuses it) and **Sort**; the
column on the left holds the rest: the kinds, **Starred**, **Never reached**
(memories that have never reached an agent's
context, from the Standard level), **Going stale** (memories with no update
and no read, that reached no agent, within the staleness horizon: the
[Knowledge sky](#knowledge-sky)'s going-stale count; drawn while there is one),
**Archived and superseded**, the projects and the tags. In a project's
Memories tab the same choices are chips and toggles over the list: **All
kinds**, then each kind with a match. The filters combine, and every row, chip, toggle and switcher
row counts what choosing it would show, the other filters applied. The text
box reads its words the way [Search](#search) does, in any order: a memory is
listed when it holds every word, each one as a part of its name, its
description, its kind, a tag, or its project's slug or name, or as a word of
its text, body included. While anything is filtered the header reads "3 of 128
active" beside a **Clear** link; when nothing matches, the list says so and
offers Clear and **Search everything** for the same text on [Search](#search).

**Archived and superseded**, with how many there are, switches the list to the memories that were
archived or replaced (`?status=inactive`), laid out the same way: each row
says which it is and, when superseded, names the memory that replaced it.
Every filter, the switcher and the sort keep it, and pressed again it brings
back the active memories. Its **Search everything** reaches the archived
memories too.

The project is chosen with the switcher, the **In All projects** button
(`p` opens it). It lists **All projects**; **Recent**, the projects this
browser last chose or visited (up to five, kept in this browser only);
**Starred** projects; then every project that holds a match, most active first
by its latest session or task, as on [Projects](#projects), and **Shared
globally** last. Each row counts what choosing it would show, the other
filters applied. Projects with no activity in 30 days fold into one line
that says how many there are, and typing finds them. Typing filters by slug
or display name in the page, with no request; the arrow keys move, `Enter`
chooses, `Esc` closes, and `Backspace` in an empty field goes back to All
projects. A locked project this browser has not unlocked is listed with a
lock and no count, and links to its unlock page. Without script the switcher
is a plain menu of the same links.

The whole state is in the URL: `?sort=`, `?kind=`, `?project=` (a slug, or
`global`), `?fav=1`, `?surfaced=never`, `?stale=1`, `?q=`, `?status=inactive`
and `?show=`. A value the screen cannot read is a 400 naming the values it takes.
`?group=project`, from the list before, is still read and kept on links, and
changes nothing: choosing a project replaces it. Each row's link carries the
list's state (`?sort=recent` on the default list), so the memory's page places
it in this list and its `k` / `j` walk it (a row of the going-stale list
carries none, and its memory's page places it in its project and kind); a new
filter, sort or project starts again at the first 50 rows. Starring, archiving and restoring on the
memory's page return to that page with the list's state kept. `?format=json`
answers every match, unpaged, in project and kind groups with the archived and
superseded ones beside them, whatever the page draws.

What reaches an agent's context has **reached** it here, the word the Knowledge
sky uses: a row's number is how many times it reached an agent, or "never", and
a memory's page says how long since it last reached an agent, or that it never
has. A kind's tooltip, on its row of the column on the left or on a chip, is
the same one-line meaning its group heading shows in a project's list.

A memory's [own page](#item-page) renders the body uncapped (through the
markdown layer, with raw HTML disabled and a sanitizer on the output), the
metadata (kind, project, tags, timestamps, the session that produced it), how
often it reached an agent and was read, the sessions it reached, its
[asked-for score](https://thereisnospoon.org/docs/concepts/recall/#the-utility-nudge) with the per-signal
demand breakdown behind it, the `vscode://` link straight to the file, and its
supersession neighbors in **both** directions: what replaced it, and what it
replaced. Its actions are the **star**, the flag that pins it into briefings
and boosts recall, and **archive**, which asks in the page first and says what
happens: the memory leaves briefings and recall, its history stays readable,
and it can be restored. An archived or superseded memory says so in a banner
at the top of the page, and the banner carries **Restore**, unless a memory
that replaced it is still active, which the banner links instead, or
[Held writes](#held) holds it, which the banner says.

`j` and `k` move a focus ring through the rows, `Enter` reads the focused
memory in place (`Shift+Enter` opens its page), `/` focuses the filter and `p` opens the switcher. A memory
written while the page is open joins its group as the page refreshes in place,
without a reload, and the row in focus keeps the ring.

### Notes {#notes}

`/console/library?type=notes`, `/console/notes/{id}`

The same list, in the [Memories](#memories) list's shape: a note's row opens the note beside the list, and its link is [its own page](#item-page). The list is
every match, newest first, in local-day groups (**Today**, **Yesterday**,
**Earlier this week**, **Earlier this month** and **Older**), each heading
saying how many matches it holds, across every project or, with a project
chosen in the switcher, in that one. It draws 50 rows at a time; **Show 50
more**, or **Show the other N** when fewer are left, adds the next rows in
place, and the address keeps how many are shown (`?show=`). **Name** (A to Z)
and **Starred** draw the matches as one group in that order.

A row is one link: a small page as its mark, the title, the description on
one line under it, and the same three quiet columns as a memory's row: the
project (on the All projects list only),
its length in words and how long since it changed. A small mark says a
restricted local account wrote it. The plans a note belongs to, with each
plan's status (a captured plan's own, otherwise in progress, ready or done
from its steps), and its tags are on the note, not on its row.

The text filter (`/` focuses it) reads its words as the Memories filter does:
every word, each one a part of
the title, the description, a tag, or the project's slug or name, or a word of
the note's text. The column on the left holds the rest: **Notes**, **Plan
narratives** (the notes tagged `plan:<slug>`), **Starred**, the projects (in
the switcher the global scope reads **Global inbox** on the notes), and the
tags written for people that most notes in view carry. The tags software
adds - `created-by:*`,
`plan-status:*`, `cc-plan` and `agent-cache` - are never listed. In a
project's Notes tab the same choices are chips over the list: **Everything**,
**plan narratives**, then up to twelve tags. Every
row, chip, toggle and switcher row counts what choosing it would show, the other
filters applied, and the "N of M" header, Clear and the Search fallback work
as on Memories.

Planning subagents' cached runs (the notes tagged `agent-cache`, agents'
working copies) are folded away by default: they are left out of the list
and its counts, and a line under Plan narratives says "N agent working copies
folded · show them". **show them** (`?caches=1`) lists them among the notes,
each marked as a working copy, and every chip, filter, sort and the switcher
keep that; **fold them** folds them again. A plan's page and its card on
[Plans](#plans) still list them under their plan.

The whole state is in the URL: `?sort=`, `?project=` (a slug, or `global`),
`?fav=1`, `?q=`, `?tag=`, `?plans=1`, `?caches=1` and `?show=`. A value the
screen cannot read is a 400 naming the values it takes. `?group=project`,
from an older list, is still read and kept on links, and changes nothing.
Each row's link carries the list's state (`?sort=recent` on the default
list), so the note's page places it in this list and its `k` / `j` walk it.
`?format=json` answers every match of the filters, unpaged, in project
groups (global first), the working copies included, whatever the page draws.

A note's [own page](#item-page) renders it as a document: its plans with
their status and its length and reading time under the title, and after the
text its tags (the ones software adds fold behind a **+N** chip),
its source URL, and the file path with an
editor link. Its actions are the **star** and **Delete**. Delete asks in the
page first and removes the note for good. A note that is a plan's narrative
says so, and also needs the box beside Delete ticked; while [Held writes](#held)
holds the note, the page says why instead.

`j` and `k` move a focus ring through the rows, `Enter` reads the focused
note in place (`Shift+Enter` opens its page), `/` focuses the filter and `p` opens the switcher.

## Tasks

`/console/tasks`, `/console/tasks/{id}`

One list, full width, read like a table, with no rail and no reader. Two
lenses stand in the bar: **Loose tasks**, every project's tasks outside a
plan, which is what `tasks_ready` means for an agent, and **With plan
steps**, which puts every plan's steps beside them (`?steps=1`, and the
header's count follows it). The filter box answers as you type, here and on
[Plans](#plans). A search finds plan steps too, and the switch says so by
standing at **With plan steps**; **Loose tasks** then keeps the search to the
others (`?steps=0`). The list draws its groups in this order, each heading saying
how many it holds, and the pills under the bar jump to them:

- **Needs you**: a gate waiting on you, a claim whose lease lapsed, and a
  task marked in progress that no claim holds, the tasks [Home](#home)
  lists and counts. A plan step that
  waits on you is here too.
- **Waiting for your approval**: the [proposed tasks](#family-fences), plan
  steps included. A proposed step already in
  progress (one whose content changed after its approval) stays with the
  steps in progress; its own page still shows it for approval.
- **In progress**: claimed by an agent.
- **Ready**: an agent can claim it now. The heading also says how many of
  them nobody has touched for a month or more.
- **Blocked**: waiting on unfinished work, a step that only your own gates
  hold among them.
- **Waiting on others**: the gates on anyone else, then the steps such a
  gate holds, or whose own gate waits on someone else.
- **Recently closed**: done and dropped in the last 7 days, newest first (the
  newest 3 of them), folded; **All N closed tasks** pages through every
  closed task.

Each open group draws its first 8 rows in the sort's order, then one line
that says how many more there are, with **show them**, which fetches the
rest of that group and no other (`?show=<group>`; **show the first ones
only** folds it back).

Every row has the same columns in the same places, named above the list:

- **Task**: its state as a small square, in the color its cell has on a
  plan's [track](#plans), and the title. On every screen a task's mark is a
  square and an agent's is round.
- **What holds it**: a live claim's holder and its lease, the first blocker,
  linked, and how many more, or who it waits on. A ready task and a closed
  one say nothing here.
- **Unblocks**: how many tasks closing this one lets go ahead, through the
  whole chain; hover for their titles.
- **Where**: the project, then the plan when the task is a step, as plain
  words ("example-ops / rollout"). Only the plan is cut when the column is
  narrow, and it opens the plan on Plans. A row of Needs you, which has two
  lines, says the plan under the project, whole. A task a
  [restricted account](../guides/peer-auth.md) wrote carries a small mark
  after the project that names the account.
- **In its state**: how long the task has been waiting, in progress, ready
  or blocked, **untouched** once nothing changed on it for 30 days, and when
  it closed.
- **Id**: the id chip (the last 8 characters of its id, which copy the whole
  id).
- The one action the row needs, always in the last column: **Release claim**
  on a lapsed claim (it asks in the page first, and takes only the claim the
  row showed: one an agent has taken again since stays with that agent),
  **Mark done** on a ready
  task or one in progress that no live claim holds, and **Mark as handled**
  or **Answer** on a gate that waits on you. A ready task also offers
  **Drop**, a small button beside Mark done that asks before it drops. A row
  a live claim holds offers none.

A row of Needs you has one shape, two lines: the title, and under it what it
waits for ("waits on you: choose the window"), with the question its agent
asks beside that, quoted in the agent's words, when the gate asks one. A
gate that asks nothing has **Mark as handled** in the action column. A gate
that asks a question has **Answer** there, which opens one field under the row
(it reads "Your answer: the agent reads it") with **Send answer** beside it;
no row shows a field you did not reach for. Your answer is stored as the
gate's note, which the waiting agent reads. It is offered, not required: an
empty field still clears the gate, as `tasks_update gate_clear` does. Mark as
handled, and Send answer with nothing typed, ask once in the page first, since
the agent gets no note and the console cannot take it back; with words in the
field nothing is asked, because the answer is what you meant to send. The
buttons carry the same two names on Home, on a plan's page and in the task's
own. A step a live claim holds takes your answer too: its gate waits on you,
not on its holder, and the claim stays. A gate on someone else shows
its question on a line under the row and takes no answer there.

Each action posts to the route the task's own page posts to, and lands back
on the list at the row, wherever its new group puts it, with the filters
kept and a line that says what it did. Mark done is taken back from that
line (**Undo**). An answered or handled gate returns you to the list with no
row to jump to:
the page stays where you were reading, the handled gate leaves Needs you,
and the next one moves into its place. The title, or a click on the row,
opens the task in the [reading panel](#read-in-place); `j` and `k` move a
focus ring through the titles, `Enter` reads the focused task in place
(`Shift+Enter` opens its own page), `a` presses the row's action (on a
question it opens Answer and puts the caret in the field), `x` drops a ready
task after asking, `c` copies its whole id, `/` focuses the filter and `p`
opens the switcher. To sweep stale work, sort oldest first and walk the
Ready group with `j`, `a` and `x`.

A plan step, Now and Home show a gate and take its answer too. What you
typed in an answer field stays there while the page updates, and when
another action lands on the same page.

The URL holds the filters, so a link keeps them: `?project=<slug>` (`global`
for the global scope; the project switcher, the same one as on
[Memories](#memories), lists the projects with open tasks and their counts:
each count is the head's **N open** its choice shows, so **All projects** is
the head's number),
`?plan=<slug>` (one plan's steps; `plan:<slug>` works too), `?q=<text>`
(the tasks whose title and body hold every word, in any order, as
[Search](#search) reads them; one word is matched as typed, and a pasted
short id finds its task), `?steps=1` (plan steps too), `?steps=0` (a search
without them), `?show=<group>` (every row of an open group: `needs`, `proposed`,
`inprogress`, `ready`, `blocked` or `waiting`, several with commas;
`?ready=all` still draws every ready task), `?closed=all` (every closed
task, 25 to a page, with `&page=N`) and `?sort=oldest|newest` (oldest first, the order
agents claim in, is the default). A value the page cannot read, or a project
or plan it holds no task of (a locked one's included), is a 400 that names
what it takes. The JSON model (`?format=json`) carries the rails as before
(`ready`, `inProgress`, `blocked`, `gates`, `gated`, `proposed` when one
waits, and `closed`, a page of the newest closed tasks) with `projects`, `filter` and `counts`, which count
as the [project board](#projects) does: in progress is a live claim's alone,
lapsed claims and unclaimed starts are counted apart, and waiting on people is
the gates and the steps they hold together. `counts.open`, the head's **N open**,
is every unfinished row the list draws, so it also counts the plan steps that
wait on you, which Needs you draws while plan steps are toggled off, and the
proposed tasks (`counts.proposed`); each entry of `projects` counts the same
rows for its project, so they add up to it. It adds the list's `needsYou`
(the Needs you group, in its order) and `closedRecent` (how many tasks closed
in the last 7 days).

A task's own page and the panel carry the task's body, claim and lease state,
both dependency directions, its **History**, and the owner's actions on the
task, the same as the peek (the step dossier on a project's Plans & tasks tab):
**Mark done** and **Drop** on an open or in-progress task (a gate whose gate is
still open closes by its own button instead of Mark done), **Reopen** on a
closed one, **Send answer** on an open gate that asks a question or **Mark as
handled**, with a note, on one that asks none, **Set a
gate** on an open or in-progress task whose own gate is not open (who must
act and what must happen, the decision and when it is ready optional: the
task leaves the ready queue for the people's until its gate is marked as
handled), and **Release claim** on a task in progress, whoever holds it or
none. Drop and Release claim ask in the page: the button turns into a second
one to press. While a live claim holds the task the page names its holder and
offers Release claim first: the console never closes a task over its holder's
head. Each action returns to the page it came from, its filters kept, with a
line that says what it did. A task's own URL opens [its own page](#item-page).

The history lists what happened to the task, oldest first, from its
`task.transition` events: created, claimed, released, reopened, done or
dropped, its gate set and cleared, each with the session that did it (linked
when the console can read it, **you** for an action from this console) and
when. A holder's renewed claim reads once, with how many times.

Every task and plan step says where it stands in the same words, on Tasks,
the project workspace and Plans:

| Word | Means |
|---|---|
| **ready** | Open, with nothing unfinished before it: an agent can claim it now. |
| **in progress** | Claimed by an agent session. |
| **blocked** | Open, waiting on unfinished work before it. |
| **waiting on** *who* | A gate, or a step an open gate holds - its own, or a gate it depends on - named by who must act (`waiting on you`, `waiting on hardware`). |
| **claim lapsed** | In progress, but its holder's lease ran out: any agent can claim it. |
| **unclaimed** | Marked in progress without a claim (`seam task start`, or `tasks_update status=in_progress`): any agent can claim it. |
| **done**, **dropped** | Closed. |

A task's holder and creator are named by their session and link to its page
when the console can read it. The lease reads `lease live, 12m left` while the
claim holds and `lapsed 3m ago` once it runs out.

A task's id is the same chip wherever a list shows the task: a row of the
Tasks list, a plan step and an off-plan row on a plan card and on a project's
Plans & tasks tab, a claim and a row on Now, and the task's peek. The chip shows the last 8 characters of the id,
is always visible, and copies the whole id, the form you hand an agent
(`run <id>`), on a click, or on `c` while its row holds the focus. A toast
names the task whose id was copied. The row then reads "copied 3m ago, not
claimed yet" until it shows a claim: a mark this browser keeps for a week at
most. Nothing is written to the server, so another browser does not show it.
Copying an id that still carries the mark shows the mark first and copies
nothing; press again within 8 seconds, or the toast's **Copy again**, to copy
it again. In a task's Depends on and Blocks lists, and in a plan's steps in
the reading panel, a copy button beside the short id stays quiet until you
hover or focus the row, and on a touch screen it is always there. A plan
copies as `plan:<slug>`.

Hover a relative time (`3d`) to see the moment it names, in your browser's own
time; without JavaScript the hover shows it in UTC.

Under a lock, a task blocked by a task in a locked project you
haven't unlocked sits in the blocked rail, its blocker named only by project
on a line of its own; the task's reader and peek list it under **Depends on**
the same way. The project workspace's Plans & tasks tab marks such steps
blocked, and lists such an off-plan task under Blocked, never as ready.
Opening a plan or a session
that lives in a locked project takes you to that project's unlock page, which
says the item is there and links back once you unlock it.

## Repo locks {#locks}

`/console/locks`, `/console/locks/{id}`

Only while the **Repo locks** [optional feature](#optional-features) is on; a
Standard screen. A declaration that waits for your approval is an item of
[Home](#home) at every level, which opens it here. The head counts what waits
on you first (**1 waits on you**, then how many are declared), and the locks
alone when nothing waits. Every [repo lock](https://thereisnospoon.org/docs/concepts/repo-locks/), shown with its
repository and its name (**LOCK seamless main**): the refs it guards, whether it
is free, held (in the accent tone) or lapsed (in the warning tone), the session
that holds it with since and until, or when it lapsed, each with its date (and
the restricted account that session belongs to, when it is one), the lock's
queue while sessions wait for it (how many, and the next one, with its account
when it is a restricted account's), the repository identities that resolve to
it, and the projects whose restricted accounts may hold it. A host lock
(**HOST example-host gate**) shows its machine, how many of its slots are held,
and each hold, live or lapsed, with its session, since and until. A repo lock
with changes in its [landing queue](https://thereisnospoon.org/docs/concepts/repo-locks/#the-landing-queue)
lists them: the batch, then the queued ones in order, each with its ref, its
tip, the session that submitted it and its task. A lock belongs
to no project, so the page lists every one; a holder or a next waiter in a
project this browser has not unlocked reads "a session this console does not
show", and such a listed project is left out.

- **Waits on you** - the declarations restricted accounts filed, first on
  the page, a decision row each: what the lock guards, when and by which
  session it was declared, and **Discard** then **Approve** at the row's end.
  Nobody can hold one until you approve it, and a discard leaves the
  repository free to be declared again. [Home](#home) lists and counts them.
- **Declared** - every lock, a row each with its state as a chip (held, lapsed
  or free).
- **Force release** - on a held or lapsed lock: ends the hold whoever holds it,
  and every hold of a host lock. The agent that held it hears of it only at its
  next Seamless call, and may be in the middle of its work, so release a lock
  only when its holder is gone or stuck. On a live hold it asks in the page
  first; a lapsed one is released at once.

`/console/locks/{id}` is the same page with that lock marked; with
`?format=json`, the lock alone.

## Board {#board}

`/console/board`

Only while the **Message board** [optional feature](#optional-features) is on;
a Basic screen, so an owner who turns the board on at any level can read it.
It is where you read the [message board](https://thereisnospoon.org/docs/reference/mcp/board/)
your agents write to, and it is read-only: in this version the board is for
agents, so nothing here posts a message, opens or closes a channel, or adds a
member. The one exception is a
[board conversation](https://thereisnospoon.org/docs/guides/message-board/#conversations-across-a-fence)
across a fence, which only you open or deny, and which you may close.

The board reads as conversations, top to bottom:

- **Conversations across a fence** - under peer_auth, while any exists: each
  conversation an agent asked for between its session and one in another
  project (newest first, at most 50), its short id, who asked, from which
  home, into which project, and its state: asked when, open until when, or
  how it ended, with its message count. Each links to its page,
  `/console/board/conversations/<id>`, the facts you decide on: the
  requester's session, account and home, its reason quoted as the agent's own
  words, the project's live sessions to pick from (the one the agent named is
  only a suggestion), the durations, and the release, unchecked. **Open with your
  passkey** signs exactly those choices; **Deny** needs no passkey; an open
  one shows **Close with your passkey**. With `?format=json`, the conversation and
  the page's facts. The list itself, as JSON, is
  `/console/board/conversations?format=json` (`state=` keeps one state as it
  reads now, `limit=` up to 500), what
  [`seam board conversations`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_board_conversations)
  prints and `seam approve --watch` polls.
- **What's going on** - one line in the head, beside the count of messages:
  how many messages in the last hour and across how many conversations, and
  how many live agents say they are working, waiting, or blocked or failed by
  their newest statuses. The first of those figures says of how many ("4 of 16
  live agents working"): the sidebar counts every live agent, and not each of
  them posts a status. Each figure is said once, there. Only live agents are
  counted: the last status of one that ended or went quiet is no work going
  on, and a status older than a day counts nowhere. Who is live and what each
  is doing is [Now](#now)'s to show, and **Live agents on Now** opens it; the
  Board draws no roster of its own (`?format=json` still names the agents and
  their newest statuses, under `glance`). The head also counts the messages
  **new since you last looked**, while there are any: this browser keeps the
  newest message it showed you, so nothing is written for it.
- **Conversations** - a rail of every channel (open or closed, the ones no
  one has posted in yet at the end) and every pair of sessions that wrote to
  each other directly, whichever way, newest first: its message count, the
  last thing said and by whom, the faces of who speaks there, a dot while it
  was active in the last hour. On a narrow window the rail scrolls sideways
  above the chat.
- **The chat** - **Every conversation** (every message as one stream, each
  tagged with where it went), or the one you pick (`?channel=<id>`, or
  `?dm=<id>.<id>` for a pair, in either order), oldest at the top with a
  divider where the day turns. A text message is a bubble in its sender's
  identity color: the tile its [face](#agent-face) stands on and its
  bubbles' edge, the same in every conversation and the rail. Five colors,
  kept clear of the console's link and state colors; the face itself, and the
  name beside it, tell two agents on one color apart. A run of one
  sender's messages carries the name once. A control or status message is an action in its own tone
  (who did what, to whom, about which task, and why), its fields one click
  away, behind the mark at the end of its line. A reply quotes what it answers, a message's refs are links to the
  tasks, notes, memories and messages they name, and a channel post a
  member's full queue skipped says how many members were not handed it. The
  chat opens at its newest message and stays there as messages arrive; when
  you have scrolled up to read, a **New messages** button counts what
  arrived and takes you down. **Earlier messages** pages back. Filter by type
  (**Everything**, **Words**, **Statuses**, **Controls**), and by sender
  session and account (a restricted account, or your own), each a menu that
  lists the choices with their message counts.

The board is the agents' channel, so the screen asks nothing of you: it has
no sidebar badge and no read mark, and [Home](#home) lists no message of it,
only a conversation between accounts that waits for your yes. What else
waits on you waits as a [gate](#tasks) on a task, which Home lists and
counts, and which you clear there or on the task's page; the agent tells you
in its own session too. A status an agent marked `needs_owner` is drawn where
it was posted, with a line under it that says what became of it and where you
act: **Needs you** and what its task's gate waits for, with **Answer on the
task**; answered, with the note you left; its task done or dropped; its agent
moved on to a newer status; or held by nothing, with a link to its session.

A message whose sender or recipient works in a project this browser has not
unlocked, and a channel homed in one, are absent from every list and count.
With `?format=json`, the filtered messages (newest first), the
channels, the conversations and the glance. `?channel=direct` still picks
every direct message.

## Plans

`/console/plans`, `/console/plans/{slug}?project=<slug>`

Every project's open plans, plans first: no form stands above them. What
waits on you is answered on [Home](#home); a plan says it in one line.

The page opens with where the open plans stand, all of them together: the
steps still to go as one large figure, one bar of every step by state with
its figures as the legend (done, dropped, in progress, no live claim,
waiting on you, ready, waiting on others, blocked), how many steps closed in
the last 7 days, and the plans that shipped lately, by name.

Under it the plans are grouped by the state each is in, what waits on you
first and then the most alive:

| Group | What puts a plan there |
| --- | --- |
| **Needs you** | A captured plan you can approve (a draft, or presented and awaiting approval), a gate that waits on you (a step's own, or one it depends on, in the plan or outside it), a step in progress that no live claim holds (a lapsed claim, or one started with none), or a [proposed step](#family-fences) waiting for your approval. It is what the plan's own page lists under **Waits on you**. |
| **In progress** | A live claim holds a step. |
| **Ready** | Everything else still open: open steps that moved in the last 7 days, those that wait on somebody else or an event included (the card says on whom), or a plan with no steps yet. |
| **Stalled** | Open steps, none in progress, and nothing moved for 7 days. |
| **Shipped** | Every step closed, done or dropped (a dropped step closes a plan as a done one does), or a captured plan the gardener settled. |

The pills over the groups count them, and each is a filter: a press narrows
the board to that state (`?state=needs_you`, `in_progress`, `ready` or
`stalled`), and a press on the pill that is on shows every state again. A
group draws its first six plans as cards, most recently moved first, and the
rest as an index of one line each (title, how many things wait on you, the
share closed, the project, when it last moved); **show them as cards**
narrows the board to that group and draws every one as a card.

A plan is one card:

- its title, linked to the plan's page, with its marks (awaiting approval,
  **stalled 9d**, **new** since you caught up, a waiting **suggestion** of
  the [Gardener's](#gardener)), what closed in the last 7 days ("+4 this
  week") and the honest figure, "12 of 40";
- its **track**: every step one cell, in the order the work runs, colored by
  state. Hover a cell, or focus the track and use the arrow keys, to read
  the step's title and state; a click, or `Enter`, opens that step in the
  [reading panel](#read-in-place);
- one quiet line: its project, `plan:<slug>` to copy (**copy tag** on a plan
  whose title is already its slug), when it last moved;
- what you can do with it now, without a click: who works on what (the
  session and its lease), a step in progress that nobody carries, and the
  first three steps that can start, those that unblock most first, each with
  its id chip to copy and how many steps it unblocks. When more can start
  the card says how many, and **Copy all N ids** copies the whole ids of
  every step that can start, a space between them, and nothing else. A step
  a [restricted account](../guides/peer-auth.md) wrote carries the small
  mark that names the account, as its row of the Tasks list does. With the
  card in focus `Right` goes into these steps: `c` copies the id of the one
  in focus, `Enter` reads it in the [reading panel](#read-in-place), and
  `Right` again opens the card on it;
- one amber line when something waits on you: how many things, and the first
  of them in its own words. It leads to that item on Home when one thing
  waits, and to the plan's page, at **Waits on you**, when several do. A
  captured plan you can approve has **Approve** on that line;
- a stalled plan's chip says for how long nothing moved ("stalled 9d"), and
  its last line why ("2 steps can start, and no agent has claimed one.");
- its foot: **N open steps**, which opens the card, and beside it only what
  the lines above have not said, in the words of what the plan answers:
  what waits on others or on work outside the plan, what follows, and the
  longest chain left ("2 more follow. Longest chain left: 2.").

What a plan answers is computed from its steps and their dependencies: "2
steps can start now. No dependency between them. 2 more follow. Longest
chain left: 2.", or "Nothing can start. Your answer holds 2 steps." It says
"no dependency", never "safe to run together": a task does not record the
files it touches. The plan's page, the reading panel and the JSON say the
whole text; a card with no line of its own to show says it whole too.

Opening a card (a click on its foot, or `Right` from a step the card names;
on a card that names none, `Right` on the card itself) fetches
the rest: `plan:<slug>`, the narrative, the star, the Gardener's suggestion
to decide, and its steps in columns: **Now** (in hand, ready to start, or
waiting on a person, with nothing unfinished before them; the steps in hand
first, then what waits on you, then what can start, as the track draws
them), **Next** (what waits only on Now, or on work outside the plan),
**Then** (what comes later) and **Done**. A column with no step is not
drawn, three or more closed steps fold and are fetched when their fold
opens, and a Next or a Then of more than eight shows its first six and folds
the rest, but never a step that waits for your answer. An opened card takes
the whole row, and the few steps it named while it was shut are then in its
columns alone. On a narrow screen the columns stack. A step names the
blockers it waits on directly, two of them and how many more; the columns
are the rest of the chain, and pointing at a step lights the steps it waits
on and the ones that wait on it. "unblocks 3" counts every unfinished task
that waits on the step, through the whole chain. "holds 2 steps here and 1
outside the plan" counts the same behind a gate as the plan's answer does:
the plan's steps and the tasks elsewhere apart, and no gate. A step whose
gate asks you a question shows the question, with **Answer**, which opens
the field; `a` on the step in focus does the same.

Every card is shut when the page loads, but for the plan the address names
(`#plan-<project>:<slug>`), which opens. A live refresh keeps a card as you
left it, open or shut. Only **Shipped** is windowed (24h, 7d,
30d, All time; 24h by default) and folded under the open plans, its first
six lines drawn, with how many shipped before the window and the wider
windows: an active plan is never hidden by a window. The **Shipped** lens
(`?lens=shipped`) draws the shipped plans alone, open, with the window's
choice in its bar. Every card names its
project, which opens that project's Plans & tasks tab at the plan, and
**Approve** on a plan returns to its card on the board, its filters kept.

### Plans, Tasks and a project's tab {#work-board}

Plans, Tasks and a project's Plans & tasks tab draw a plan and a task the
same way. Plans has two lenses, **Open** (`/console/plans`) and **Shipped**
(`/console/plans?lens=shipped`); Tasks has **Loose tasks**
(`/console/tasks`) and **With plan steps** (`/console/tasks?steps=1`). Each
address keeps every parameter it took before, and a lens link keeps the
project.

What waits on you is answered on Home, the one place with what each item
rests on. Plans says it on the plan's card, in one line. Tasks keeps it as
the list's own first groups, **Needs you** and **Waiting for your
approval**, each decided on its row. A project's Plans & tasks tab lists it
above the plans as **Waits on you**: the items Home lists for that project,
in Home's order and under Home's names, the first three as rows and the
rest behind one line ("33 more"). A row opens its item on Home, and
**Answer on Home** the first of them; the tab takes no answer there.

The project is chosen with the switcher [Memories](#memories) draws, the **In
All projects** button (`p` opens it): **All projects**, **Recent**,
**Starred**, then each project with a plan on the board, most active first,
and the global scope, **global**, last. Each row counts the plans choosing it
would show, and keeps the text filter and the window; projects with no
activity in 30 days fold away and typing finds them; a locked project this
browser has not unlocked is listed with a lock and no count, and links to its
unlock page. `?project=<slug>` narrows the board to one (`global` names the
global scope); a project that is not there, or that is locked and not
unlocked in this browser, is a 400. `?q=`
keeps the plans whose title or slug holds the text, in any case
(`plan:<slug>` works too). A title holding " -- " shows it as a colon, as
every title does (see the top of this page); the stored title is untouched.

A plan is keyed by its project and slug: the same slug in two projects is two
plans, with their own steps and notes. `/console/plans/{slug}?project=<slug>`
is one plan's [own page](#item-page), read as a memory, a note or a task is:
the way back to the project's plans, project › Plans, then the title row (the
narrative note's title with copy and the star; `plan:<slug>` to copy; the
status in words, a capture's own or else the group the board puts the plan
in, with "waiting" for a plan under Ready of which no step can start; the
stalled mark; and **Approve** while a capture awaits it, which returns
to the page), then one line of facts: where it came from, how many steps closed
and in how long ("3 steps closed in 9 days", from the first step to now: what
happened, never an estimate), its model tokens and when it was updated.

The body opens with where the plan stands: how many of its steps are
closed, as a large figure (a step that closes while the page is open lights
its cell and the figure moves), the plan's track at full size (a cell a step, as
on its card, read with the pointer or the arrow keys, and a click opens the
step), and its steps counted by state. While steps are left, panels follow,
each drawn only when it has something to say: **Next up** (what the
plan answers, and the ids to copy; beside Waits on you it leaves out what is
said there), **Waits on you** (everything the plan
waits on you for, each a link to where you act on it: the plan's approval, each
gate of yours by its question and what it holds, the steps proposed for your
approval, and each step in progress with no live claim; the first two stand
and the rest open under them), **In hand** (the steps with a live claim, and
who has them) and **Since you caught up** (what moved since you last pressed
[Caught up](#since-you-caught-up)).

Then its steps, in the card's columns: **Now** wide on the left, **Next** and
**Then** beside it, **Done** under them, folded. A step is one line: its state
as a mark, its title, how many it unblocks and its id to copy. Under the title,
only when something holds it, is what does: the blockers it waits on, or who it
waits on and for what. A step that asks you has **Answer** or **Mark as
handled** at the end of its line. Within a column the steps stand in dependency
order (a step below the steps it depends on, otherwise in the order they were
written). The narrative follows, and beside it the narrative note and the notes
attached to it (supporting notes and agent caches) when there are any. A plan whose steps exist with
no note tagged `plan:<slug>` in its project still opens: its page says it has
no narrative note yet, and has nothing to star. Every plan
link the console renders names its project (the board, the project tab, the
plan's page, Home, Now, the Diary, Search, a task's own page, notes and
Review); a slug that is a plan in more than one project, opened without `?project=`,
answers a chooser naming each project's plan (with `?format=json`, a 409 that
names them), never one page holding both. A plan's source reads "captured from
plan mode" (a Claude Code capture, with its plan file, iteration and agent
runs) or "from tasks" (a composed plan). **Approve** appears for captures
only.

With `?format=json` the board is `rows` (each plan the board lists, in its
order, with its `state` and `href`), the group counts (`needsYou`,
`inProgress`, `stalled`, `ready`, `done` for the shipped plans the window
lists, `shippedAll`), `total`, `projects` (the menu) and `filter`; a plan's
page is its row, body, attached notes, `answer` (what the plan says of
itself), `pace` ("3 steps closed in 9 days") and `tasks` (its steps in the
page's order, each with its word, holder and the gates it waits on).

A plan with a step also carries `graph`: its dependency edges, and what one
pass over them says, counted through the whole chain and not one edge at a
time. `edges` is every dependency (`task` waits on `dependsOn`), a finished
step's included. `layers` is the unfinished work in dependency order: the
first layer waits on nothing unfinished, each later one on the layer before
it. `start` is the steps an agent could claim now, and `noDependencyBetween`
the steps of `start` with no dependency path between any two of them
(`startPaths` names the pairs that do have one, through finished steps). That
is all it says: a task does not record the files it touches. `steps` gives
each unfinished task its `layer` (-1 for a task outside the plan that only
waits on it), its `column` (`now`, `next` or `then`), whether it is `ready`, how many tasks it `unblocks` through the
whole chain, and the gates it is `heldBy`. `gates` is
each open gate with everything it `holds`, nearest first; `own` marks a
step's own gate, which holds the step first. `longestChain` is the longest
run of unfinished tasks left, first to last. `outside` lists the tasks the
graph names that are no step of the plan (a blocker elsewhere, or a task
that waits on a step), each with its project, plan and word. A done and a
dropped step read alike: finished, in no layer and no count. A task in a
locked project this browser has not unlocked is absent from the graph, and
a step such a task blocks is not in `start`. `cycle` and `unknown` appear
only when the stored edges are damaged: the tasks on a dependency cycle or
behind one, and the edges that name a task the read did not return.

Each plan also carries a **model tokens** rollup - the cumulative transcript
tokens of every session attributed to the plan (any session that moved a step,
or captured the plan) - compact on its card (`~483k tok`) and qualified on its
page (`~483k model tokens · 3 sessions (1 unreported)`). Attribution is
whole-session on purpose: tokens are only ever known per session, so a
session's full burn counts toward each plan it touched, counted once however
many steps it moved. Claude Code reports tokens at session end (and, while the
[Diary](#diary) is on, as its prompts and turns keep its usage current), so a live
session stays *unreported* until then; a session that touched more than
one plan is disclosed as *shared* rather than split by guesswork - which is
also why plan totals must never be summed across plans.

## Labs

`/console/labs`, `/console/labs/{name}`, `/console/trials/{id}`

The research labs and every trial in them (the console twin of `lab_open`,
`trial_record` and `trial_query`): one [optional feature](#optional-features),
which ships off. While it is off the screen answers with a short "switched off"
page and is not in the nav.

A lab is not a stored entity - it is the label its trials carry, a stable name
for one line of investigation - so this screen is read from the trials alone
and there is nothing to write.

The rail lists the labs, most recently active first, each with its trial count
and its passes and fails, and its newest trials below it. Choosing a lab opens
it in the reader: its goal, when a trial carries the one
[`lab_open`](https://thereisnospoon.org/docs/reference/mcp/lab-gardener-usage/) was given, its outcomes (pass, fail, partial, inconclusive, and *other*
for free-form or empty outcomes), the projects and sessions its trials touched,
its first and last activity, and its trials, newest first. Past 100 it says so,
with a link to all of them.

### A trial {#trials}

Choosing a trial opens its whole record in the same reader: what changed,
**expected** and **actual** side by side (the actual pane tinted by outcome),
the structured metrics `trial_record` captured, and its lab, project and
recording session, each linked. Trials also surface in [search](#search), which
keeps their scope, and in the command palette, and a session's page lists the
trials it recorded.

`?outcome=` and `?lab=` narrow the rail to the trials that match. Choosing an
outcome opens the list anew, with its newest match in the reader, never beside
the trial that was open. Outcomes are free-form by design, so `?outcome=` is an
exact-match filter; the bar offers the conventional values (`pass`, `fail`,
`partial`, `inconclusive`). `/console/trials`, where the trials were a screen of
their own, opens Labs and keeps its filters; `?format=json` there answers the
trials alone, as it did.

## Context

How knowledge crosses between projects at SessionStart: global memory, one-way
parent memory, families (findings, and their memories where that is on), and
the memory a split left behind. It shows in two places, since one is a question
about a project and the other about all of them:

- **A project's Context tab** (Advanced; `?tab=context` on
  [its page](#projects)) draws every edge of that project, on or off.
- **[Privacy](#privacy)'s Crossings between projects** lists the exceptions
  only: every parent and family edge, every project that differs from the rule,
  and every warning, each linked to its project's Context tab.

`/console/context` opens Privacy's list, and
`/console/context?scope=project&project=<slug>` that project's tab.
`?format=json` there answers the whole topology, for all projects or for one,
as it did. The legacy `/console/relations` redirects to it with its query.

## Knowledge sky {#knowledge-sky}

`/console/sky`

Whether what your agents saved reaches them. `g` then `q` opens it, at every
level.

- **The vitals** (Standard and up) - memory reach, knowledge kept, times
  reached, sessions reached, over a window you choose (`?w=24h`, `7d`, `30d`
  or `all`). Memory reach is counted over the memories that could have reached
  an agent, those a session in the window could have received, and is judged
  against no target; the others are judged against a target or the window
  before.
- **Every memory** - the sky itself, below.
- **Reached agents most** and **Memory of the month** (Standard and up).

At Basic one plain line stands where the vitals would, for the last 24 hours:
"45 of 147 memories reached an agent in the last 24 hours. 51 of 58 sessions got
at least one." They are the numbers of Memory reach and Sessions reached.

Each vital is a link. Memory reach lands on [Review](#gardener)'s ledger, where
the memories that were passed over are the part of reach you can decide. Times
reached and sessions reached carry the window into
[Retrieval's charts](#retrieval), whose delivery funnel is the same numbers
over the same report, and knowledge kept lands on the Sessions list filtered
to `?retained=no` - the sessions that kept nothing. An empty-state card stays linked, because the
destination explains why there is nothing. Below Advanced, where the charts
are not offered, those two vitals are plain cards.

Three counts of sessions are on the page, each said once and with what it
counts. **Knowledge kept** counts the sessions that started in the window.
**Sessions reached** counts the sessions that got at least one memory in it,
whenever they started, as a part of the sessions with activity in the window:
every session updated in it, the ones the Sessions screen lists for that
window. When more sessions were reached than had activity recorded, the card
gives the count alone. The head says no count of its own, and none of these is
a live count: that is [Now](#now)'s.

### Every memory {#every-memory}

A star chart of every active memory, with no cap. Each project (and the global
scope) owns a wedge sized by its share of memories,
largest first. Distance from the center is when the memory last reached an
agent: the core holds the last 24 hours, rings mark 7 days and the staleness
horizon, `gardener.staleness_days` (90 days by default; the same fresh and
stale lines the memory reader's "since reached" chip uses), and
the rim belt holds memories that have never reached an agent. Color is kind; size is
how much agents ask for it (the query-gated utility score, so a big star is one agents ask for, not
one the briefing merely shows). Hollow stars have never reached an agent, a ring marks
a starred memory, spikes mark one written today, and a halo marks the few
agents ask for most: at most 48 of them, so that it points at them on a busy
sky too. Nothing in the chart moves at rest: the stars appear within a quarter
of a second and then stand still until something happens to one.

Beside the chart, a readout states the same picture as text: each ring's
count, the going-stale count (memories with no update, injection, or read
within the staleness horizon: always [Home](#home)'s stale line and the rows
Retrieval's quiet-knowledge list shows), and, under **Projects**, every
project with its count. Point at a star for its name and description
(the pointer snaps to the nearest star); click it for a card with its facts and
a link to open it; double-click to open it directly. Type in **Find a memory**
to light only the matches (name, description, tag, project, or kind) and list
them, with the arrow keys and Enter to step through; click a ring, the going-
stale line, a project, or a kind chip to filter the same way, and point at one
to preview it. The list shows the first 80 matches; with the going-stale
line chosen it links to the same memories in [Memories](#memories)
(`?stale=1`, with the project and the one kind chosen beside it), where
every one is listed.

When an injection or a read lands on the live stream, each
memory it names sends a beam into the core, and the refresh that follows
glides the star to its new ring; a newly written memory appears with a flare.
A star keeps its place while its project and ring are unchanged, and the rings
and wedges resize in steps rather than with every memory, so a refresh moves
only what changed, and search, filters, and the selection survive it. The
refresh downloads only what changed, too: the stars that changed, arrived, or
left since the chart the page holds, and nothing of the sky when nothing in
it did. The JSON answer carries no sky.

The chart is most of the page, so it is not in the page's first answer: it is
drawn once the page has appeared and the panel comes near the part of the page
you see, or at once when you search or choose a filter, which work from the
start and apply when the stars arrive. **Fold** puts it away; this browser
remembers, a folded sky stays folded on every visit, and its chart is not
fetched until you show it. `/console/sky?chart=1` is the page with its chart in
the first answer, for a browser that runs no script.

`?format=json` answers the page's numbers at every level: `Vitals`, `Window`,
the counts, reach and coverage with their trends, `TopInjected`, `spotlight`,
`StaleDays` and `StaleUnseen`.

## Retrieval

`/console/gardener?charts=1` (and `/console/retrieval`, which opens it)

Retrieval is no longer a screen of its own, and `g` `r` is no longer a key.
What it answered, whether stored knowledge reaches agents and what to do when
it does not, is now [Review](#gardener)'s ledger: causes, each with a count
and a decision. Its charts are a fold under the ledger, offered at Advanced
(**Retrieval charts**, at the ledger's foot) and read only when you open it.
`/console/retrieval` still answers: a browser lands on Review with the fold
open on the same window (`?w=`).

The fold's hero pairs the **reach ring** with what the window cost,
**estimated tokens that reached agents**. Reach is the distinct memories that
reached an agent over the memories that could have: those a session in the
window could have received, which are its own project's, the global ones (a
sealed project's sessions get none) and the ones its briefing inherits. A window
nobody worked in has no reach, so each window, and "All time", differ for a
reason. Reach is judged against no target: what you can do about a low one is
the ledger's **passed over** row. Everything follows the selectable
observation window except where a panel says otherwise.

Five zones below it:

1. **How context moved** - the funnel as a flow: times reached → distinct
   memories → sessions reached, the first and the last with their change
   against the prior window.
2. **Circulation pattern** - the injection trend chart and the traffic-by-kind
   mix.
3. **Where knowledge reached** - reach per project (the global scope first), each row with
   its own reach rate and injection count.
4. **What is hot, and what is quiet** - the most-injected memories against **quiet
   knowledge**: active memories not updated, injected, or read within
   `gardener.staleness_days` (90 days by default), the horizon the gardener's
   staleness pass proposes archives by, and the label says the configured
   value. Unlike everything else in the fold, the stale list is all-time, not
   windowed. Each row links to its memory and, when the gardener already holds
   a pending proposal for it (an archive, a merge, a move, a reclassification),
   to that proposal: **proposal waiting**. The staleness pass never proposes
   archiving a constraint, a stage, or a memory another memory links to, so
   such a row can stand without one.
5. **Handed versus asked for** - is what briefings hand over also what agents
   ask for? **Asked-for rate** is the share of briefed memories that an agent also asked for
   (a recall hit, a prompt match or a read); **waste share** is the share of the tokens handed to agents that went to memories
   no agent asked for, judged against a fixed trailing 30 days whatever
   the window. Two miss stats sit side by side and measure different paths:
   the **recall-miss rate** is ambient - prompts that matched no memory on the
   [`<seam-recall>` path](https://thereisnospoon.org/docs/concepts/recall/#the-recall-triad) - while **agent
   search misses** are deliberate `recall` calls that found nothing; the ledger
   lists them under **asked for and missing**, and recurring
   ones feed the gardener's
   [memory-wanted pass](https://thereisnospoon.org/docs/concepts/gardener/#what-it-looks-for). **Funnel by
   surface** splits the funnel of what was read after it reached the agent by surface -
   session-start briefings versus subagent-start child injections - each with
   its times reached, distinct memories, and the share read by a query-gated
   read within the following 24 hours. The zone closes
   with the **dead weight** panel: memories briefings kept injecting without a
   single recall hit, prompt match, or read in 30 days (constraints and stages
   exempt as pinned-by-design) - the evidence behind the gardener's dead-weight
   archive proposals. Its rows link to a waiting proposal the same way.

`/console/retrieval?format=json` answers the same numbers as before, for one
more release: every field keeps its name and its meaning (`reachRate` and
`activeMemories` are still over every active memory). Three fields are new:
`reachable`, `reachableSurfaced` and `reachOfReachable`, the reach the fold
shows. A script that reads this address should move to them; the address goes
in the release after next.

Reachable from Review's ledger and from the [Knowledge sky](#knowledge-sky)'s
times-reached and sessions-reached vitals, at Advanced.

## Review {#gardener}

`/console/gardener`

The gardener's queue, in the Library: every proposal that waits for a decision,
grouped by why it was raised and, inside a group, by project. A group's head
counts its proposals in the reason's own words - **30 finished stages**, **103
quiet for 90 days**, **1 duplicate**, **3 stalled plans**, **5 stale tasks** -
and carries the decision for all of them: **Archive all 30**, **Drop all 5**,
**Merge**. Plans come first, then tasks, then errors and gaps, then memory
cleanup; a split plan's batch, the proposals agents filed with
`gardener_propose` (**N filed by agents**) and what waits from an older release
(**From before**) come last. A row's first line is its subject - the memory,
the task, the plan - and the verb is its group's. A group of more than five
keeps its rows folded under **Each of the N, by project** until you open it or
read one of them.

**The ledger** is the head of the screen: what is wrong with the stored
knowledge, as causes. Its first line says it in words: how many memories there
are and how many can go. How many have reached an agent is said once, by the
**Reach** figure beside it (below); only when no session started inside the
horizon, so that there is no such figure, does the first line say how many
ever did. Beside it each cause
is a count, what it counts, and one link that opens the rows it counts. The
ledger decides nothing itself and has no button:

| Cause | What it counts | Where it is |
|---|---|---|
| **Finished** | stages the gardener suggests archiving: done, or with no status | its group in the queue, whose head counts them and carries **Archive all N** |
| **Quiet** | memories the gardener suggests archiving: not updated, not read, and they reached no agent. Every one going stale, suggested or not, is [Home](#home)'s stale line | its group in the queue |
| **Duplicates** | pairs the gardener suggests merging | its group in the queue, with **Merge** |
| **Passed over** | memories that never reached an agent, though a session that could have received them started since they were written, within `gardener.staleness_days`: one in their project, in one that inherits its memories, or in any but a sealed project for a global memory | on the ledger: **See why** lists them |
| **Asked for and missing** | what agents searched for and did not find in the last 14 days, by project, with how often; and how many prompts matched no memory, a number alone: [Interactions](#interactions) shows each one | on the ledger: **List them** |
| **Named in mishaps** | memories a mishap report named in the last 30 days | on the ledger: **Review** lists them |
| **Waiting** | the rest of what never reached an agent: no session that could have received it has started since it was written | on the ledger: nothing to do |

Finished, quiet and duplicates are the gardener's own proposals, so each is
said once, as its group in the queue: the group's head is the count and the
decision, in the group's own form, with the same question first and the same
one Undo. The ledger draws one of them only while a link has narrowed the rail
so that its group is not on the page, and then as a link to that group
(**Review**, **Compare**), never as a second button. The other causes are
computed, never proposed: they are not in the queue and not in Home's count.
A constraint or a stage passed over comes first, because a briefing promises
those. A cause at zero is not drawn. A cause nothing looks for is never shown
as zero: the line under the lead says **Not checked** and why (duplicates
without embeddings; finished, quiet and duplicates while suggestions are off).

**Asked for and missing** is a list you can act on. Each row is a search, in
the words the agent used (cut at 160 characters, with anything that looks like
a secret blanked), its project, how often and by how many sessions it was
asked, and when last. **Copy for your agent** copies a prompt that asks an
agent to find out what was needed and write the memory.

The ledger's one small figure is **Reach**, a rate and then the sentence
behind it ("Reach 33%: 1 of the 3 memories a session in the last 90 days could
have received has reached an agent"): of the memories a session inside the
staleness horizon could have received, how many have ever reached an agent. It
is judged against no target. A cause nothing computes is named after it as
**Not checked**, never as zero. At Advanced, **Retrieval
charts** opens [the fold](#retrieval) beside it.

**Deciding a group.** The group's button names the proposals the group shows,
so one raised after the page rendered is never decided unseen. The server
decides those and no others, skips one decided meanwhile and says how many,
and the notice's **Undo** takes the whole group back (`z` presses it). A group
of more than one asks in the page first. The decision is offered only where
every proposal in the group can be undone and none asks to be read first (it
touches a project fenced since it was raised, or moves a stamped memory into a
less fenced project); otherwise the head reads **row by row**, says why, and
each is decided in the reader. Every group can be dismissed whole, with the same
one Undo: the **x** at the end of its head, which shows when the pointer or the
keyboard is on the group (always on a touch screen) and is named **Dismiss all
N** for a screen reader. The one filled button on the page is the reader's
**Apply change**; a group's decision is outlined. Each proposal still lands in
the decision history with its own Undo.
The two groups whose rows are of several kinds, filed by agents and From
before, are dismissed as a group and applied row by row, each row saying its
own verb; a consolidation or a split never applies in a group. A split plan's
batch is reviewed together, setup card first, with **Apply whole plan** and
**Dismiss all N**.

**From before.** A **digest**, with the note it would write, and a proposal you
asked for in words come only from an older release, for nothing raises them any
more; so does a consolidation, a re-kind, a move to another project or a split
that no agent filed. Whatever of these still waits stays appliable under **From
before**, with the confirm its kind always had. A **tool-time rule** (under
recurring errors and gaps) is of an older release too, with the memory, the
trigger it would add and the reports behind it. Applying a rule needs
[tool-time rules](https://thereisnospoon.org/docs/reference/hooks/#tool-time-rules) on and adds the trigger
with mode `warn`; Undo removes it.

**Held writes come first.** While the [Held writes](#held) screen is offered
and a write waits for you, the page opens with them, in amber, above the
ledger: **N held writes wait on you**, then each as the card that screen
draws, smaller: what the write says, why it was held, the raw file, folded,
and **Discard** and **Release** in the card's foot, with their confirms.
Hidden characters and anything shaped like a secret are shown in what the
write says exactly as in the raw file. A decision made here comes back here.

**Lockdown is a line of its own**, apart from any write's decision, while
write screening is on. While lockdown is off the line is at the foot of the
page: **Lockdown is off**, what it is for, and **Turn lockdown on**. While it
is on the line is amber and leads the page, with **Turn lockdown off**. With
nothing held the line also says **Nothing is held** and links to Held writes.
The corpus review, drift and the session marks stay on Held writes.

The head is one line: how many wait on you, and the status line (below). After a
decision the count moves once, so the queue is seen to get shorter. Beside it a
chip says who may apply a proposal (**Agents may apply** or **Only you apply**,
the Settings switch's own words, or **Some apply automatically**); its hint
says which kinds apply automatically, and **Settings › Gardener** is where both
are chosen. The count is the whole queue, whatever a link narrowed the rail to:
`?group=` (a section's key) and `?src=` (`you`, `auto`) still narrow it, and
the page draws no controls for them.

Choosing a row reads it beside the rail: the title is its subject, and the
reader says why the proposal was raised in a plain sentence and shows exactly
what it would do - the memory to archive, the pair to merge with their
similarity score, the consolidated memory with its body rendered, the
reproject's source and destination, the rekind's from and to kinds, the split's
children and shared parent, and the **knowledge gap** with the queries agents
kept searching for in vain (applying that one opens a task; nothing is written
until someone writes the memory). A merge shows both memories side by side -
each body, when it last changed, when it was last delivered and how often - and
**Swap** keeps the other one instead; an archive shows the memory's body, who
wrote it, when it last changed and when it was last delivered. A memory the
request may not read is not shown. The reader's decision bar (Dismiss, Hide
forever, Apply) stays at the foot of the window while the evidence scrolls.
With a proposal's row or the reader in focus `a` applies it and `x` dismisses
it; the toast names what was decided and offers **Undo** for eight seconds, and
the focus moves to the next proposal.

The decision history opens with **Applied automatically**: every proposal
automatic apply applied that is still applied, uncapped, each with its Undo
(`/console/gardener/decisions#gardener-auto`). Every other decision is paged
below it, so each appears once.

The status line in the head says what the background passes are doing: when
the last pass ran and when the next one is due, each check a pass skips and why
(a pass the config turns off), and any check that failed. That duplicates are
not looked for without embeddings is said once, by the ledger's **Not
checked** line; `?format=json` still lists it in the status line. While tool-time rules are on, a line below it names the memories that
mishap reports keep naming and that have no rule. An empty queue reads "Nothing
to review: the garden is tidy" only after a pass that ran every check; otherwise it says what did not run. **Run a
pass now** starts the passes without waiting for the next one; it is refused
while a pass runs. With `gardener.enabled: false` the line reads "Suggestions
are off", no pass is offered, and the upkeep the same schedule carries (idle
sessions reaped, old tool events pruned, retrieval stats refreshed) still runs.
The line carries no counts: a pass spans every project, a locked one included.

The reader's actions are **Apply change** (which asks in the page first when it
cannot be undone), **Dismiss suggestion**, **Hide forever** (from the Standard
level), **Retarget** (reproject cards only, from the Standard level) and
**Swap** (merge cards only); a
split plan's are **Apply whole plan** and **Dismiss all N**. Dismissing answers the evidence in
front of you - the pattern comes back if it recurs; hiding answers the pattern
itself. A proposal changes nothing until it is applied - by you here, by an
agent with `gardener_apply` while agents may apply proposals, or, for a kind
you turned on under **Apply by themselves**, by automatic apply - and every
decision records who made it. The newest ten land in **Recently decided** with
an Undo; the **decision history** (`/console/gardener/decisions`) pages
through all of them, newest first, with the outcome, who decided (you; an
agent, by its session's name when a session made the call; automatic apply;
the gardener settling a proposal whose memory had gone inactive or whose task
or plan had moved on; or unknown
for a decision made before this was recorded), the note or task an apply
produced, and Undo wherever it can be taken back. A hide is additionally listed under **Hidden forever**, where
**Unhide** lifts the block without returning the proposal to the queue. A
proposal an agent filed with `gardener_propose` says "filed by" and links the
agent's session.

**Who may decide.** Two switches on [Settings, **Gardener**](#settings-gardener)
govern this queue. **Agents may apply proposals** is on by default
(`gardener.agents_may_apply`). Turned off, `gardener_apply` refuses an agent's
apply, dismiss and hide, `gardener_proposals` says the switch is off, and the
decisions on this screen refuse an agent's process on the peer_auth socket and a
paired device; your browser, your own terminal and the bearer key keep working.
It stops an agent's ordinary calls and is not a wall: whoever holds the bearer
key passes. **Apply by themselves** is off by default (`gardener.auto_apply`).
It names the kinds - from `memory_wanted`, `tool_error`, `abandon_plan` and
`ship_plan`, each reversible and only opening a task or retagging a plan note -
that a pass applies by itself the moment it raises one. Such a decision is
recorded as automatic apply, listed in the decision history with Undo, and
counted on [Home](#home) (**N proposals applied automatically**, since your last
decision here). It waits for you instead while write screening's lockdown is
on, when screening would hold the task text it lands, and for a proposal about a
locked or fenced project. Only a pass's new proposals are applied by
themselves: one already waiting, or one you undid, stays for you.

See [The gardener](https://thereisnospoon.org/docs/concepts/gardener/) for what each proposal type means.

## Held writes {#held}

`/console/held` - while [write screening](https://thereisnospoon.org/docs/guides/write-screening/) is on, at
every level (whoever turns it on must reach what it holds).

The owner's queue of agent writes kept out of the corpus. The writes that
wait come first, one card each, and the head counts them (**N wait on you**).
A card is read top to bottom as one decision:

- its first line says what the write would do (a constraint memory, a note, a
  delete, a gardener apply) and its name, and at the end, quietly, the project,
  the session (as `cc/4e28d0aa`, its full name in the tooltip) and its age;
  the project and the session link to their pages, and the age's tooltip
  names the tool;
- **The write says**: its description, large, then its body as text;
- **Held because**: each reason in plain words, the most serious first, each
  in its kind's color (a secret red, an injection marker orange, hidden text
  violet, hidden characters pink, an unlisted link indigo, an encoded blob
  teal, a binding-rule policy olive - a refuse trigger's hold,
  `trigger.refuse`, among them - a restricted account's proposal blue). A
  reason's code (`session.tainted`) is its tooltip, and the card's edge takes
  its most serious reason's color;
- **The raw file, as an agent would read it**, folded, frontmatter included;
- the foot, where every decision is: one line saying that nothing reaches an
  agent until you release it, then **Discard** and **Release**.

What the write says and the raw file are one treated text: every hidden
character spelled out as `[U+XXXX]`, and secrets redacted, so the page can be reviewed and captured without the
credential it holds. What each reason matched is marked in the text in that
reason's color (hover a mark for its reason), and where matches overlap - an
override phrase inside a hidden comment - the marks nest, so none hides
another. The Review and Changed outside Seamless cards mark their findings
the same way.

A held update of an existing memory or note then shows **What releasing
changes**, open: a line diff of the write against the file as it stands
now, each removed line marked `-` and each added line `+`, unchanged lines
beyond three either side of a change folded into a count, with the same
treatment and marks. The diff covers the whole file, frontmatter included, so
a held change of a memory's [triggers](https://thereisnospoon.org/docs/concepts/memory/#triggers) shows the
trigger lines it removes and adds. A write that matches the current file line
for line says so.

- **Release** lands it through the files layer as the agent wrote it, and the
  memory reads `[owner-confirmed]` in briefings from then on; a refuse trigger
  it carries stops the commands it matches. A held supersede
  releases both halves together; a held delete removes the memory; a held
  gardener apply applies the proposal, and one held for `trigger.refuse`
  confirms the memory it rewrites, unless the memory changed after the hold.
  When the target changed after the write was held, only **Discard** is
  offered: a release would silently undo that later change.
- **Discard** lands nothing and erases the held text.

The same cards lead the [Review](#gardener) screen, where a write can be released or
discarded without leaving the queue; the lockdown switch has a line of its own
there.

Beside the queue (under it on a narrow window, or when one of the watches
below has something to show) are the quiet parts. **Lockdown is on** or
**off** is one line with its switch and a hint that says what lockdown does; a
lockdown the configured lockdown file holds says so, and only that file going
lifts it. Then three watches, each a heading, a hint and one line of state:

- **Changed outside Seamless** lists the memory and note files the drift
  watch quarantined - changed or planted on disk by something other than
  Seamless - with their reasons, the sessions they were injected into before,
  and their text with the same treatment as a held write. **Accept** records
  one as it stands and lets agents receive it again.
- **Review of what was already here** counts the review's verdicts (safe,
  flagged, not reviewed), lists each flagged item the same way with **Mark
  safe**, and offers **Re-run review**.
- **Sessions that read outside text** lists every session an agent guard
  marked, with its reason and a **Clear mark** button - the only way a mark
  comes off. **Recently decided** keeps the last twenty releases and discards,
without their text. [Home](#home) lists and counts what is waiting.

**Proposals from restricted accounts.** Under `peer_auth`, a [restricted local
account](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts)'s change to a
constraint, convention, protocol or stage waits here too, as a proposal: its
card says "Proposed by account <name>", and its button reads **Promote**
instead of Release. Promoting lands it exactly as written, still labeled with
the account; `seam promote` does the same from your terminal. While write
screening is off, a daemon that lists restricted accounts still serves this
screen, showing the proposals only - no lockdown, review or session marks -
and [Home](#home) counts the proposals.

Elsewhere on the console, a memory, note, task, session or trial that a
restricted account wrote carries a small "written by account <name>" chip (a
task whose title or body the account rewrote, "updated by account <name>",
until you have rewritten all of its text; a status change or a claim moves
neither chip), including search
results, a lab's trial list and the project workspace's tabs; events and a
session's activity timeline carry none. Your own items show none. A task a
warrant executor filed for a requester also shows "filed via <label> for
<session id>" on its page and in its panel: the label your `file_tasks` block
gives the channel, and the requesting session's id. Once its title or body
changed after the filing it shows "filed via <label>, edited since filing"
instead ([Filing tasks for a requester](https://thereisnospoon.org/docs/guides/warrants/#filing-tasks)).

## Warrants {#warrants}

`/console/warrants`

Only under peer_auth, with the [warrants feature](#optional-features) on;
elsewhere the screen and its routes do not exist (with the feature off they
answer the switched-off page). A warrant asks to run one action of an executor's
catalog: a program outside Seamless that verifies your signature offline, claims
the warrant once, acts and sends a receipt. Seamless records warrants and never
runs an action. The warrants waiting for your signature are items of
[Home](#home) (`warrant-signature`), counted there, and the
`WARRANTS:` line of your own agents' briefings.
[Approve actions with warrants](https://thereisnospoon.org/docs/guides/warrants/) is the guide: the config,
the automatic tier, signing, renewal and what Seamless cannot promise.

- **Waiting for your signature** - each warrant with its action, its target
  (what tells two requests for one action apart), executor, requester, time
  left, the start of its hash and the executor's precheck flags, and
  **Review**, which opens its page.
  A warrant whose action its catalog marks batchable has a box: choose up to
  `warrants.max_batch` and **Sign the chosen together** opens a batch page.
- **Automatic, waiting for the executor**, **Signed, not yet claimed** and
  **Claimed, waiting for a receipt**, then the **History** of settled warrants,
  50 at a time.

A warrant's page (`/console/warrants/<id>`) is drawn from the canonical bytes
you sign, field by field, never from text an executor or a requester laid out:
the catalog's title and description of the action, the parameters and the
target, each object's hash with its algorithm, the preconditions with the
catalog's description of each, the expiry (time left and the date), the
requester as Seamless identified it with its self-reported mission, the
justification as a quote headed "The requester's words", the executor's
precheck flags, and the hash in groups of eight. Strings are shown with their
invisible and reordering characters as marked escapes. The bytes themselves are
under **The bytes you sign**, with a download. A scope warrant's page also shows
its [renewal chain](#warrant-renewals) and the way to renew it.

The executor's flags are as old as its last look, so a page you can sign on
asks it to look again as it opens, where the executor posts prechecks at all.
**Sign with a passkey** and **Attach the signature** wait until it answers, for
20 seconds at most, and the page then says what came of it: the flags are the
same, they changed (with what they are now), or the executor did not answer and
they may be out of date. An action listed in
[`warrants.slow_prechecks`](https://thereisnospoon.org/docs/reference/configuration/#warrants) takes longer than
that as a rule, so its page says how long, shows the flags so far with their
age, and updates when the answer comes. The page keeps saying how long ago the
check was, and **Check again** asks once more. A batch's page asks about every warrant in it.
Flags posted again unchanged stay one line, with the time of the newest look.

**Sign** offers what the warrant's catalog and your tier accept. Where a
passkey can sign in this browser it comes first, and the SSH way is folded
under it:

- **With a passkey** - in the signed-in browser on the passkey origin, once a
  passkey is enrolled under this daemon's relying party
  ([Approvers](#approvers)). The passkey signs the warrant's hash and asks for
  your PIN, fingerprint or face.
- **With an SSH key** - `seam warrant sign <id> --key <file>` in your own
  terminal, which prints every field again from the very bytes it signs, or
  `ssh-keygen -Y sign -n seamless-warrant -f <file>` over the downloaded bytes,
  pasting the `.sig` here. A security key must have been made with `ssh-keygen
  -O verify-required`.

**Decline** a warrant that waits, or **Revoke** a signed one no executor has
claimed: neither needs a proof. A batch's page lists every warrant it holds,
each with its hash and flags, and one signature over the batch's hash signs
exactly those. Neither the Touch ID dialog nor `seam approve` signs a warrant:
they prove you to Seamless and leave nothing an executor can check. Every
Warrants route refuses a process an agent started, and a warrant filed from a
locked project is absent until you unlock it in this browser.

## Warrant renewals {#warrant-renewals}

A scope warrant lets accounts start sessions within its scope until its expiry;
renewing it is how you keep it in force. A renewal is a new scope warrant of the
same chain, with the same catalog, action and executor, a fresh nonce, and an
expiry of its renewal period plus the catalog's grace, counted from when you go
to sign it. Signing it supersedes the warrant it renews, which an executor still
verifies offline until its own expiry. Only the
[warrants](#optional-features) feature, under peer_auth, shows these pages.

- **The renewal page**, `/console/warrants/{id}/renewal`, is what you read
  before signing a renewal an agent filed (`warrant_request renews=<id>`) or one
  you filed here. It shows the scope it renews beside the renewal's, what
  changed, with anything wider flagged, the requester's words, and each digest
  note the renewal binds, rendered as any note is and labeled with who attached
  it: you, or the requester that filed it, whose text it is. A note changed
  since it was attached is marked, and a note in a project this console does not
  show (a locked one) cannot be read here, so neither can the renewal be signed.
  **Go to sign this renewal** takes you to the warrant's own page and its
  passkey or SSH signature.
- **The Renew form**, `/console/warrants/{id}/renew`, files your own renewal,
  prefilled with the warrant's scope. A renewal already waiting is where it goes
  instead, and a chain whose newest signed warrant you revoked says it cannot be
  renewed: a revoked chain stays revoked.
- **The renewal chain** beside a scope warrant lists its warrants newest first,
  what the validity read (`warrant_list chain=<id>`) answers an executor now -
  `valid` until a time, `expired`, `revoked` or `none` - and the way to renew.

Each page answers JSON with `?format=json`.

## Settings

`/console/settings?s=<section>`

Settings is one section at a time, each shaped by what you came to do rather
than by subsystem. A sub-nav on the left (a row of chips on a phone) switches
sections in place, without reloading the page. Each row names its section and
its state in a word or two, so you can tell from any section whether backups
run or an update waits: the level (Experience), how many features are on, the
version (Your setup, amber while semantic recall's settings have a mistake),
**Up to date**, **v0.7.3 ready**, **Checks off**, **Paused** or **Failed**
(Updates), when the last backup ran, **Off**, **None yet** or **Failing**
(Backups), what the gardener may change without you (Gardener), the briefing
preset or **Custom**, how many projects (Workspaces), whether a part of the
server needs you (System), how many projects are fenced (Privacy) or
locked (Locked projects),
and **Semantic** or **Keywords only** (Knowledge engine). Green is fine, amber
is worth a look, red needs you. A row's tooltip is what the section is for.
`/console/settings` alone opens
**Experience**; an unknown `?s=` is a 400 that names the valid sections. Which
sections a level offers is in the [matrix above](#choose-how-much-you-see); a
section above your level still opens from a link, under the same note a hidden
screen gets. Old `/console/settings#...` bookmarks land on the matching section.

**System**, **Privacy**, **Families**, **Devices** and **Approvers** were
screens of their own. Each keeps its page, its actions and its level, beside the
same list: `/console/system` opens `/console/settings?s=system` and keeps the
query, and so do the other four; `?format=json` at the old address answers as
it did. Devices and Approvers are listed only where the server has them.
Families is listed at every level while family fences are on or a family is
fenced. Below the sections the list ends with the pages that hold a queue and
not a setting ([Access requests](https://thereisnospoon.org/docs/guides/peer-auth/#requests),
[Warrants](#warrants)), and with what the levels above yours add, by name.

Each section opens with one line: its title, a [hint](#shared-parts) with the
longer why, one sentence, and - where its values can be set here - the source
chip, which says where they come from: **Config file** (the config file and its
environment variables, or the build's default), or **Set here** with **Reset**,
which hands them back to the config file. The chip's hint says more. A value
the config file makes final reads **Config file decides**, said once in its
section, and the control it governs is disabled. Switches save at once, with
**Undo** in the toast ([the shared part](#shared-parts)): Features, Updates,
Gardener and Knowledge engine's ranking rows. A form with a typed value
(Briefing, and the Backups schedule and folder) keeps a save bar that appears
at the bottom once it has unsaved changes, with **Save** and **Discard**
(which puts the form back exactly as the page loaded it); without JavaScript
the bar is simply always there. `GET
/console/settings?format=json` returns the whole payload whatever `?s=` says,
plus `consoleLevel`, `consoleLevelOverridden`, `consoleLevelSource`, and
`sectionStatus`: each section's state as `{"word", "tone"}` by section id
(`ok`, `accent`, `quiet`, `warn` or `danger`), every section at every level.

### Experience

`/console/settings?s=experience`

The three [levels](#choose-how-much-you-see) side by side - Basic, Standard,
Advanced - as cards of one height, the one in force marked **In use**. Each has
a one-line pitch and what it shows (Basic) or adds (the others): its
screens, then its Settings sections. Up to the level in force they are chips; a
level above it gives each name a line on what it is for. The finer controls a
level adds inside pages fold into a **+N details** chip, whose
[hint](#shared-parts) lists them. All of it is generated from the same
registries the sidebar and the page gates read, so a card cannot promise
something the level does not do. Choosing one is the card's **Use** button
(**Use Standard**, say), and it applies at once: the sidebar and the page update in place, and if the new level
hides the screen you were on you land on Home with a note. The source chip
says **Config file**, or **Set here** once a level is stored, whether you chose it
in this console or the upgrade set it (its hint says which); **Reset** hands the
choice back to `console.level`. Below the cards, one card holds four rows:
**Theme**, **Keyboard** (`?` for every shortcut, `⌘K` to search or jump,
and **Show shortcuts**, which opens [Help](#help) at its keys), **Notifications**, and
**Sidebar byline**.
The theme is
**System**, **Light**, or **Dark**, kept per browser. System is what a browser
starts on: it follows your computer's light or dark appearance, and follows it
live when it changes. Light and Dark pin one theme. The sidebar's sun and moon
switch the same setting: under System they pin the theme opposite the one on
screen, and picking System here goes back to following the computer.
**Notifications** are off until you press **Turn on**, which is the only time
the console asks your browser's permission, and are kept per browser. On, the
browser tells you when something new [waits on you](#attention) while no
console tab is in sight: the toast's fixed words, one notification a kind until
you look, and never a name, a project or an agent's words. Click one to go to
the tab, on the screen that acts on it. At least one console tab must stay open.
If the row says **Blocked**, the browser was told not to show notifications
from this address, and only you can undo that: open the site settings from the
icon beside the address, set Notifications to Allow, and reload the page. At a
plain http address from another computer a browser offers none, and the row says
so.
**Sidebar byline** is one switch, **Show "by Arctop" under the Seamless name**,
on by default. Turned off, the small "by Arctop" line under the Seamless name
at the top of the sidebar goes, and so does "by Arctop" in the name's tooltip.
Unlike the theme it is stored for this installation, so every browser that
opens the console follows it. It saves at once with Undo, and changes nothing
else: no other part of the console, and nothing an agent receives.

### Features {#optional-features}

`/console/settings?s=features`

Optional features are the parts of Seamless you can switch on and off, and they
ship **off**: a fresh install exposes none of them until you turn one on. The
section is one row per feature: its icon, its name, a one-line description, a
chip for the data it keeps when it holds any ("8 trials kept", "1 write held"),
a link to each screen the feature owns that your sidebar shows (**Open
Board**, **Open Families**), and its switch. The name's [hint](#shared-parts) holds the rest: what the
feature is, a generated sentence naming exactly what turning it off takes away
("Turning this off hides the Labs screen, ..."), and, while it holds
data, what is kept ("Data kept: 12 trials across 3 labs"). A switch saves as
soon as you flip it, with no Save button: the toast names the change
("Diary is off. Agents see it from their next session.") and offers
**Undo**. Without JavaScript the section keeps a **Save features** button.

There are eight today. [Momentum](#momentum) and the Now screen's
[arcade](#now-arcade) used to be optional features; they are always on now,
with no switch here. A config file that still names `features.momentum`
or `features.gamification` loads, the key switches nothing, and
`seamlessd doctor` names it so you can remove it (and the `features:` heading
with it when nothing else is under it).

**Research labs & trials** owns the [Labs](#labs) and [Trials](#trials)
screens, the trials search scope, and the `lab_open`, `trial_record`, and
`trial_query` MCP tools. Screens and tools move together on purpose, so an
agent never sees a tool for a screen you switched off.

**Write screening** changes what agents receive rather than what the console
shows. On, every agent write to a memory or note
is screened, the suspicious ones - and any change to a binding rule by a
session that read outside text, and any supersede or delete of a constraint -
wait on the [Held writes](#held) screen instead of landing, and briefing and recall
lines carry owner-confirmed or agent-written marks. Its row's chip counts
the writes waiting; turning it off stops screening new writes and releases
none of them. With restricted local accounts configured, the row's hint says the
Held writes screen stays for their proposals and only its screening parts go. The
[write screening guide](https://thereisnospoon.org/docs/guides/write-screening/) has the screens, the reasons
and the events.

**Repo locks** owns the [Repo locks](#locks) screen, the `locks_list`,
`locks_declare`, `locks_acquire` and `locks_release` MCP tools, and `seam
lock`: [locks on a repository's refs](https://thereisnospoon.org/docs/concepts/repo-locks/) that agents
declare once and hold while they land changes. Turning it off deletes no lock
and no declaration.

**Diary** owns the [Diary](#diary) screen - a page for each day of work, at
every level, a place of its own in the sidebar - and one in-page surface, the
**Open in Diary** link on a [Sessions](#sessions) day view. Turn it on here,
or with `features.diary: true` in the config file or
`SEAMLESS_FEATURES_DIARY=true`. Off (the default), there is no sidebar row,
palette entry, shortcut, link or script, and `/console/diary` answers with the
switched-off page. It owns no MCP tools. The token record underneath is kept
either way: the [usage ledger](https://thereisnospoon.org/docs/reference/storage/#what-lives-only-in-sqlite)
and the event log the Diary reads are written whether it is on or off, so the
history is there the moment you turn it on. Turning it on adds one cost that
is not presentation: while it is on, a Claude Code prompt, subagent or edit
keeps its session's usage ledger and run time current, read after the hook is
answered, at most once every three minutes a conversation
([mid-session usage](https://thereisnospoon.org/docs/reference/hooks/#mid-session-usage)). With it off, every
hook answers and writes as before, except that a session's ordinary edits send
one [usage nudge](https://thereisnospoon.org/docs/reference/hooks/#usage-nudges) an hour, which the daemon
answers and does nothing with.

**Tool-time rules** let a memory carry [triggers](https://thereisnospoon.org/docs/concepts/memory/#triggers):
patterns over the Bash commands agents run. While it is on, Claude Code's
`PreToolUse` [hook](https://thereisnospoon.org/docs/reference/hooks/#tool-time-rules) matches each Bash and
Monitor command against them and shows the agent the memory a command matched
(warn), or refuses the command when the memory's trigger says refuse and the
owner confirmed the memory, which takes write screening on too (an agent's
write that leaves a refuse trigger waits on [Held writes](#held), and a memory's page
offers **Confirm this content**). It owns the `triggers` argument of `memory_write`
and `memory_edit`, a memory's triggers on its [own page](#item-page), and the
hook itself, which `seamlessd install-hooks` writes only while the feature is
on: turning it on takes effect once the next install (or update) adds the
hook, and `seamlessd doctor` warns while the two disagree. Switching it here
lands on its row with a prompt for an agent and a Copy button, to paste into
an agent on each computer whose Claude Code uses Seamless: the one that adds
the hook when it is on, the one that removes it when it is off ([the
hook](https://thereisnospoon.org/docs/reference/hooks/#tool-time-rules) says what it asks). While the
feature is on, the prompt stays folded under the row. Its row's chip
counts the triggers kept. Turning it off deletes no trigger: they stay in
the memories' files.

**Message board** owns the `board_post`, `board_read` and `board_channel` MCP
tools and `seam board`: agents' sessions send each other short messages, to one
live session or to a channel they joined, and read what waits for them
([the tools](https://thereisnospoon.org/docs/reference/mcp/board/)). A message names the session that sent it
as Seamless established it, never as the call says, and is never edited. Turn
it on here, with `features.message_board: true` in the config file, or with `SEAMLESS_FEATURES_MESSAGE_BOARD=true`. It
owns the [Board](#board) screen, where you read every message and the statuses
that ask for you. Turning it off hides the tools and the screen; no message,
channel or read position is deleted. [Let agents in other accounts
talk](https://thereisnospoon.org/docs/guides/message-board/) walks through it. It replaced **tells**
(`session_tell` and `seam tell`), which are gone: a config that still sets
`features.tell` loads, the key switches nothing, and `seamlessd doctor` warns
and points here.

**Family fences** lets a family of projects be isolated as one unit, with
compartments inside it that keep their own fence, and lets restricted local
accounts reach a fenced family: a family-shaped `peer_auth.restricted` entry
(`family`, `compartments`, `control`, `open`, `tighten`) reaches the family's
plain members, the compartments it lists, and the task metadata of the
projects it controls. An account whose entry sets `tighten` gets the
`family_change` MCP tool, with which it confirms its family's pure
tightenings, never a release. Turn it on here, with
`features.family_fences: true` in the config file, or with
`SEAMLESS_FEATURES_FAMILY_FENCES=true`. It
owns the changes in [Settings > Families](#family-fences) and the approval of proposed tasks, and
while it is on, access requests are on too, whatever `isolation.requests` says
([Asking for access](https://thereisnospoon.org/docs/concepts/project-isolation/#asking-for-access)). Off,
a family-shaped entry reaches nothing, `family_change` is not offered, and
nothing in Settings > Families or a proposals panel can be pressed; a fence that
exists keeps holding and still shows there, read-only, and nothing is deleted.
[Fence a family of projects](https://thereisnospoon.org/docs/guides/family-fences/) walks through it.

**Warrants** let an agent request an action an executor outside Seamless
carries out once you approve it: the `warrant_request`, `warrant_withdraw`,
`warrant_list`, `warrant_claim`, `warrant_receipt` and `warrant_catalog` MCP
tools and the [`seam warrant`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_warrant_request)
commands. It needs peer_auth: every requester and executor is an OS account the
socket names, so with peer_auth off nothing registers and its row says so, in
the [Privacy](#privacy) screen's words for peer_auth, **Needs Seamless in its
own account**, with a link to [the guide](https://thereisnospoon.org/docs/guides/peer-auth/). With
peer_auth on, the tools are registered and answer only while it is on; an
executor's connection is offered those tools and no other. You sign, decline and
revoke warrants on the [Warrants](#warrants) screen, and Approvers offers
**Export for executors**. Seamless records each warrant, its proof and its
receipt, append-only, and never executes an action. Turning it off hides the
tools and the screen and deletes no warrant. The guide is
[Approve actions with warrants](https://thereisnospoon.org/docs/guides/warrants/).

**Nothing is ever deleted.** Switching a feature off gates exposure and nothing
else: the trials stay in the database, its screens answer with a short "switched
off" page that links back here (a JSON caller gets a 403), and switching it back
on restores every surface exactly as it was. That is what the data-kept chip on
each row is for - it reports the feature's own rows whether it is on or off.

**When the change lands** depends on the surface:

| Surface | When |
|---|---|
| The console | Immediately - nav entries, screens, the search scope, and what a page shows of the feature appear or disappear on the next render. |
| A tool call | Immediately - a disabled feature's tool is refused as an unknown tool, whatever list the caller is holding. |
| A hook | Immediately - the Diary's mid-session usage read follows the switch from the next Claude Code prompt, turn's end or subagent, with no restart; a session's edits follow it within an hour. |
| The agent briefing | The next session start - repo locks' LOCK lines and write screening's marks read the same stored override the console gates on. |
| A client's tool list | The next time it lists tools, in practice its next session. Seamless declares `listChanged: false` and sends no tool-list notification, so a connected client keeps the list it already has. |
| The client-side skill | The next `seamlessd install-hooks` run. The daemon does not reach into `~/.claude/skills` on a toggle, so `seamlessd doctor` raises an **info** line while a skill for a disabled feature is still sitting in a client's skill home. |
| The tool-time rules hook | Its answers follow the switch at once (off, the plain ack); the hook itself is added or removed by the next `seamlessd install-hooks` run, and `seamlessd doctor` warns until then. |

Each save writes a **stored override** row in the database - the same layer the
briefing form uses. It wins over file and env, never touches your config file,
and holds until **Reset** on the source chip clears it; reset means back to
the file/env configuration, which unless you set `features:` there is off.

Every surface reads that row live, at each request, briefing or gardener pass.
When one read of it fails - a hook that ran out of time behind a long statement, a
row that does not decode - that surface keeps the state it last read or saved
rather than falling back to the file/env configuration, so a feature you
turned on here is never off for that request alone. A save or a reset still
reaches the agents' surfaces at once. One read fails closed instead: under
peer_auth, a family-shaped restricted account reaches nothing while the family
fences switch cannot be read, whatever it last read.

One override can be in force without you having set it. Upgrading an
installation that already holds trial data seeds the override with research on,
so a feature that now ships off does not disappear from under data you were
already using. That is why the chip's hint says the choice is stored here, by a
save or by that upgrade, rather than crediting you with it - and reset clears it
like any other. At Basic the section keeps the rows, what each hides, and the
data-kept chip, and leaves out the agent tool names and the source chip.

### Your setup

`/console/settings?s=setup`

What runs where, as one card of rows. Each value is a chip or a short path, the
detail is one hover away in a hint, and each row whose value can change links
to the section that changes it:

- **Version**, with the Updates section's state chip (**Up to date**, **v0.7.3
  ready**, **Checks off** and so on) and a link to [Updates](#updates);
- **Running on**: the machine, and under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/) the
  account the daemon runs as;
- **Config file**, with a copy button and **Open in editor** - or **None**,
  when the daemon runs on its defaults and environment variables;
- **Data folder**, with a copy button, and the database's size (its path in
  the hover);
- **Agents connected**: one chip per agent client that has recorded sessions,
  with when it was last active;
- **Semantic recall**: **semantic** and the model, or **keywords only**, with
  what to do about it in a hint and a link to the troubleshooting guide; the
  row links to [Knowledge engine](#knowledge-engine), naming its level while
  yours does not show it;
- **Backups**, where a backup service runs: the Backups section's state chip,
  how often they run and how many are kept, and a link to [Backups](#backups);
- **Gardener**: **agents may apply** or **only you apply**, how many kinds apply by
  themselves, and **suggestions off** while its passes are off - its cadence in
  a hint - with a link to the Gardener section.

A path under your home folder reads `~`, and a long one is shortened in the
middle; its hover and its copy button hold the whole path. Links to these docs
close the section. No budgets or policy numbers: those live in Knowledge engine.

### Updates

`/console/settings?s=updates`

The [automatic update check](https://thereisnospoon.org/docs/updating/#automatic-update-checks) and
[automatic updates](https://thereisnospoon.org/docs/updating/#automatic-updates), what is true first.

While something needs you, one alert card opens the section, worst first, each
item with its action and its details in a hint: the update checker **stopped**
after an internal error (restart the daemon); and on an install that updates
itself, automatic updates **paused themselves** and releases **held back** after
you went back to an older one (one **Resume** lifts both), releases automatic
updates **skip**, and the **backoff** after a failed attempt, with when they try
again. Last comes the **last attempt**, while it
failed, rolled back or was interrupted below the release it tried, could not be
rolled back cleanly, or applied with warnings (with `seamlessd install-hooks`,
which re-wires your agents, and a copy button). Its line says what it meant -
and, when the updater refused to start, the fix - and a skip or a backoff for
the same release joins that line. Its log path has a copy button, and its hint
holds the updater's own error: the one place in the console either appears.

The first card shows the installed version, the kind of build and who installed
it; the newest release, with its date and release notes, or **Up to date**; and
an attempt that needs nothing from you, in one quiet line. On an install that
updates itself, **Update to v0.7.3 now** installs the newest release at once
after a confirm - skipping the soak, the idle wait, skipped releases and the
backoff - and the daemon restarts to finish. While an update runs, the card
says **Updating to v0.7.3** and its stage, and **Confirming v0.7.3** once the
new version serves. On an install that does not update itself, the card ends
with **To update**: the command that does, with a copy button, and why this
install is only told in a hint.

Then the switches, which save as you flip them, with **Undo** in the toast:

- **Check for new releases**. Its hint says what a check sends: one anonymous
  request to `api.github.com` every few hours, and nothing at all while it is
  off. Its line says when the daemon last checked and checks next, or a streak
  of failed checks and why, the error in a hint. **Check now** asks GitHub
  once, right away (not more than once a minute).
- **Install updates by themselves**, on an install that updates itself: the
  installer's, or a peer_auth system daemon in the guide's layout. Its line
  names the next update and what it waits for - the soak, live agent sessions,
  or a lull after its deadline - and its hint says how an update installs and
  the command that updates by hand.
- **Owner-signed releases**, with
  [`update.release_signers`](https://thereisnospoon.org/docs/updating/#owner-signed-releases) set in the
  config file or environment: a **required** chip, the file in its hint, and
  the last release it refused and why: it carried no owner's signature, was
  signed by a key the file does not list, or its signature did not verify.
  Without the key the row is not there. The console can neither set nor clear
  it.

The source chip says who decided the switches: **Config file** (the config
file, or the build's default), or **Set here** with **Reset** when this console
set either switch; its hint says which. Turning a switch off from here always
works for you; an agent's process on the peer_auth socket, and a paired device
but for your own hands through a relay, may turn checks and automatic updates
on, never off. `update.check: false` in the config file or
`SEAMLESS_UPDATE_CHECK` is final and decides the whole section: the head's chip
reads **Config file decides**, the switches are locked, and saving checks on is
refused - `false` promises no update traffic at all. `update.auto: false` is
final for its own switch, so its **Config file decides** chip sits beside it.

When a newer release is out, the version fact of Home's health line turns into
`v0.7.2 -- v0.7.3 available` and links here - its hover says whether it installs
by itself, and when - and a toast announces it if the console is open when the
daemon finds it. While an update runs, the fact reads `v0.7.2 -- updating to
v0.7.3`, and once v0.7.3 is serving and the updater is only confirming it,
`v0.7.3 -- confirming the update` (the first card says **Confirming v0.7.3**
too). The daemon re-reads the updater's record every few seconds while an
update runs, so both clear soon after it is confirmed. For a day after the
daemon starts on a new version, every page carries
a banner - "Seamless updated to v0.7.3 (from v0.7.2)" - with the release notes
and **Got it**, which hides it in this browser. It also says when Codex's hooks
changed with the update (re-approve them in Codex's `/hooks`) or the installer
reported warnings (run `seamlessd install-hooks`). For a week after automatic
updates pause themselves, or after an update the daemon started does not apply,
every page also carries a warning banner pointing here. While automatic backups
are in trouble too, the two warnings share one row with one **Got it**.

### Backups

`/console/settings?s=backups`

Scheduled backups of the whole instance into one folder you choose, the
backups found there, and restore. [Backups in the console](https://thereisnospoon.org/docs/guides/data/#backups-in-the-console)
walks through it; this is what each card holds, what is true first.

While something needs you, one alert card opens the section, worst first: the
backup service **stopped** after an internal error; **Automatic backups are
failing** - how many automatic runs failed in a row and since when, the last
one's error, and its reason in a hint - with **Try again**, which runs the
schedule's backup now; and **Your backup did not finish**, with its error.

The first card says when the last backup ran - **Backed up 2h ago**, with its
size and what it holds in a hint - or **No backup yet**, or the backup under
way. Its line says when the next one runs (or **Nothing changed since**, with
when it checks next) or that automatic backups are off, how many are kept, and
the newest backup's size. The folder is a short chip with a copy button, the
whole path in its hover, and **Back up now** makes a backup marked **Made by
you** whatever the schedule says. Its mark is green while backups run on time,
amber while automatic backups have made none yet, are overdue or are failing,
red when the service stopped, and gray while they are off.

The schedule, a form with a Save bar, since it holds typed values:

- **Back up automatically**, a switch. A run is skipped when nothing has
  changed since the last backup, or when the disk is short of room.
- **How often**: Hourly, 6 hours, Daily or Weekly. An interval set in the
  config file (anything from `1h` to `720h`) shows among them as itself.
- **Keep**, 1 to 100 automatic backups. Its hint says older automatic backups
  are deleted after the next one, and backups you make yourself and safety
  backups never are.
- **Folder**, with a live check as you type (it only looks, never writes) and
  chips for the places on this machine this account can write to: iCloud
  Drive, cloud folders and external disks on macOS, Dropbox and external disks
  on Linux, OneDrive and other drives on Windows, and Seamless's data folder.

**Save** stores only what differs from the settings in force; a new folder is
created and tested with a write first. The source chip in the section's head
says where the values come from: **Config file** (the config file, or the
build's default), or **Set here**, whose hint names the fields you set and whose
**Reset** makes the settings follow the config file again.

**Available backups**, the list, newest first: the backups in the chosen folder
and in Seamless's data folder (`~/.seamless/backups`, where the safety and
pre-update backups stay). Each row has:

- when, the kind in words - **Automatic**, **Made by you**, **Before restore**,
  **Before updating from v0.8.1** or **Exported** - the size, and the machine
  it came from when another Seamless made it;
- **What it holds**: the file's path, and per project the memories, notes,
  tasks and sessions, beside **vs now**, how many more or fewer memories and
  notes the project holds now. A locked project shows its name and the backup's
  counts, never what it holds now. A project that is no longer here says so,
  and one that is only here now shows dashes;
- **Restore…** and **Delete**, which asks in place first. An iCloud
  placeholder (download it in Finder first) and a backup a newer Seamless made
  (update to restore it) cannot be restored and say why.

The list's title carries a hint: where these backups come from, and that a
locked project shows what the backup holds of it, never what it holds now.

**Restore…** opens a confirm card in the backup's row, with a link that works
without script:

- it compares the backup with now (how many more or fewer memories, notes and
  sessions this install holds);
- two choices: **Replace all data with this backup** (your current data is
  saved as a backup first, so you can undo it) or **Only bring back what's
  missing** (nothing you have now changes). A knowledge-only backup offers only
  the merge;
- what a restore leaves alone: locks, passkeys, repo routes and console
  settings stay as they are now, and no project's privacy is loosened;
- **Restore**, or **Restore with passkey** under the
  [peer_auth gate](https://thereisnospoon.org/docs/guides/peer-auth/#restore). Without a usable passkey, the
  card names why and shows the terminal command instead, with a copy button.

Then a progress card lists the [steps](#shared-parts), numbered, each done,
under way or still to come: **Checking the backup**, **Preparing the restored
data** (replace) or **Saving your current data** (merge), **Restarting
Seamless**, **Done**, and for a replace, **Saving your previous data as a
backup**. The page waits through the restart and draws the section again in
place. **Cancel restore** is offered while a restore is staged. On Windows, the
card names `seamlessd restart`, to run within an hour, after which a staged
restore is dropped.

After the restart, the result card says what was restored, where the previous
data was saved, and anything the restore kept of today (a stricter privacy
setting, locked projects the backup did not have), with **Undo this restore** -
the confirm card for the safety backup - and **Dismiss**. A restore that did
not finish, expired or stopped partway says so there instead.

#### Text given to agents

The last card is about what makes the database, and so every backup, grow: the
event log keeps the exact wording of every briefing, and of the memories a
prompt brought up, as the agent got it. The card says how much of that text
there is, how much comes in a day, and what it would come to in a year. Then
one row a choice: **30 days**, **90 days**, **6 months**, **1 year** or
**everything**, each with what it deletes and what it saves in a year.
The numbers are your own: Seamless counts the text by day, and a day's worth
is the average of your last 30 days. With less than a week to go by it
estimates nothing.

Nothing is deleted until you choose. **Choose** says how much goes and asks
first, since deleted text comes back only from a backup. A choice that deletes
more than the one before it then waits 24 hours: its row says from when it
holds, the age in use goes on meanwhile, and **Take it back** undoes it with one
click. After that the upkeep deletes the older text, and whatever grows older
later. Keeping text longer holds at once. Which memories reached
which session, and when, always stays on record, and so do your prompts. Text
that was cut short to fit, or that lists no memories, stays too, and is not
counted here.

The source chip says who decided: **Config file**
(`gardener.injected_text_days`, or no one yet) or **Set here**, whose **Reset**
hands the choice back to the config file, and waits a day too when that deletes
more. An age set in the config file holds from the start, without a wait, and
shows among the five when it is not one of them.

A restore keeps today's choice, and an archive never brings one. After a restore
that replaces your data the 24 hours start again, for an age in the config file
too, so text that came back is there for a day at least. Choose **everything** to keep
it longer.

Each choice is a `settings.injected_text_changed` event with the ages before and
after it and from when it holds, and so is an age in the config file that deletes
more than the one before, before anything goes by it. A
[security monitor](https://thereisnospoon.org/docs/guides/security-monitor/) gets them too.

Elsewhere:

- **Settings > Your setup** has a **Backups** row: the Backups section's state
  chip, how often they run, and how many are kept.
- Every page carries an alert while automatic backups are in trouble, linking
  here. **Automatic backups are failing.** appears when two automatic runs in a
  row did not finish, with the first failure's time and the reason.
  **Automatic backups are overdue.** appears when none has finished for three
  intervals. **Got it** hides it in this browser until a new episode begins.
- [System](#system) draws backups as a core part, on, off, failing or
  overdue.

### Gardener {#settings-gardener}

`/console/settings?s=gardener`

Who may act on the gardener's proposals, and which apply by themselves: a
Basic section, beside the [Review](#gardener) screen, whose head links here. Its source chip says **Config file** (the file, the
environment, or the default) or **Set here**, whose **Reset** hands both
switches back to the config file; the chip's hint says where each one comes
from. Both switches save the moment you flip them, with **Undo** in the toast
(without JavaScript, each card keeps a **Save** button), and apply at once,
with no restart.

- **Agents may apply proposals**, on by default (`gardener.agents_may_apply`).
  Off, only you decide: `gardener_apply` refuses an agent's apply, dismiss and
  hide, and so do the Review screen's decisions from an agent's process or a
  paired device. `agents_may_apply: false` in the config file or environment
  is final: the switch is disabled, with a **Config file decides** chip beside
  it.
- **Apply by themselves**: one switch per kind a pass may apply the moment it
  raises one - a task for a knowledge gap or for a recurring error, a finished
  plan marked shipped, a stale captured plan abandoned - each with how Undo
  takes it back, and a count of how many are on. Every other kind always waits
  for you. The group's hint says when a kind you turned on waits for you
  anyway: while lockdown is on, when write screening would hold it, and for a
  locked or fenced project.
- **Runs every N min**: the gardener's cadence, with **suggestions on** or
  **suggestions off** (`gardener.enabled`) and **upkeep always**: idle sessions
  are reaped, old tool events pruned and retrieval stats refreshed on the same
  clock either way. **Tuning, from the config file** folds the six values the
  passes use: the dedup threshold, when a memory and when a captured plan
  count as stale, the digest window, how long tool events are kept, and when
  a session counts as idle. They change in the config file or environment,
  then a restart.

The section's sub-nav state says what the gardener may change without you:
**Agents may apply**, **Only you apply** (agents may not), **2 of 4
automatic**, **Suggestions off**, or **Unreadable** (amber) while the stored
switches cannot be read. Who may apply has one name wherever a chip says it:
here, in the [Review](#gardener) screen's head, and on **Your setup**.
An old link to the switches' place in Knowledge
engine (`?s=engine#settings-gardener`) opens this section. **Your setup**
shows both as chips, with a link to this section.

### Locked projects {#locked-projects}

`/console/settings?s=locked`

Locking a project, at every level. The section says first what a lock needs
here, each with whether it is done: Seamless in an account of its own
([peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/)), a passkey to unlock with
([Approvers](#approvers)), and a project that is confidential or sealed. Then
the projects ready for a lock, each with **Lock**, which opens its lock page
(`/console/lock/<project>`: what changes, and the confirmation); and the ones
that are locked, each with **Unlock**. Nothing here locks or unlocks by
itself: the lock page and its passkey decide, as they do from a project.

### Devices {#devices}

`/console/settings?s=devices`

Only on a server that serves other computers (TLS, a bind beyond loopback, or a
`server_url` naming another host); elsewhere the page and its routes do not
exist. The computers paired with this server, and how to pair another
([the guide](https://thereisnospoon.org/docs/guides/network-install/#devices)):

- **Pair a computer** - this server's address and its certificate's
  fingerprint, and **Get a pairing code**: a code shown once, valid for 10
  minutes and for one computer, with the client one-liners, which carry the
  fingerprint for setup on the other computer to compare. The code works once,
  so the line left in that computer's shell history is dead after use. Without
  peer_auth the page says the code is the approval. Where this server's address
  is plain http to another host the page says pairing needs TLS, and offers no
  code. Where it names a user the page shows it without the user, says to
  take it out of `server_url`, and offers no code. Where it is this computer's loopback (no `server_url` on a wildcard
  bind) the page says the one-liners carry it, so another computer cannot use
  them, and that `server_url` is the fix; it still offers a code, for a client
  on this computer.
- **Waiting for your approval** - under peer_auth only: each computer that used
  a code, its fingerprint and until when it waits, with **Approve with a
  passkey** and **Deny**. Approving needs a signed-in browser on the
  [passkey origin](https://thereisnospoon.org/docs/guides/peer-auth/#the-passkey-origin) and an enrolled
  passkey; the page says which is missing. A relay paired with its one-time
  code alone, while peer_auth was off, waits here too once `peer_auth.relays`
  maps it: it is refused until **Approve with a passkey** approves it in place,
  the same device and certificate, so it need not pair again, and **Revoke**
  ends it. The JSON lists it under `in_place`, not `paired`. A revoked or
  expired relay is not offered.
- **Paired** - each relay and key device: its key's fingerprint or the start
  of its key, when it paired, whether your passkey or its one-time code
  approved it, when it was last seen, and **Revoke**. A relay shows the uid its
  pairing recorded as yours on its computer; without peer_auth one that
  recorded none (paired before, or by a relay of an earlier release) is warned
  about: re-pair it to bind the owner's uid. From 14 days before this server's
  certificate expires, and past it, the section names every relay paired here:
  a renewal means re-pairing each relay. Each device also shows the builds it
  last reported ([build headers](https://thereisnospoon.org/docs/reference/hooks/#build-headers)), as release
  versions: a relay's `seamlessd` and the `seam` its hooks run (a key device's
  `seam` alone). A build that names no release reads **a source build**; a
  relay of a release from before relays named their build reads **of an
  earlier release, which names no build**. A build behind this server's release
  is marked **behind**, and so is such an earlier relay, with a line naming the
  release to update that computer to. Nothing is compared while this server
  runs a build that names no release. Each build is recorded at most once a
  minute per device, so a new one shows from that computer's first request
  (its next hook, for `seam`) a minute or more after the last record. The JSON
  carries them in each device's `builds` (`relay`, `seam`: `version`, `source`,
  `none`, `behind`, `seen_at`), and this server's release as `server_build`.
- **Phones** - only while the server has the
  [phones feature](https://thereisnospoon.org/docs/guides/your-phone/) on, or still holds a phone: the pairing
  text the app takes to find this server (its https address and its
  certificate's fingerprint, no secret), as text and as a QR code to scan, and
  the terminal command that pairs a phone, with copy buttons. **Waiting for the
  terminal** lists each phone that asked: its name, both key fingerprints,
  the address it asked from, until when it waits and what the app says of
  itself (its own report, which nothing checks), with **Deny**. **Paired
  phones** lists each with **Revoke**, and the revoked, denied and expired
  ones follow. Nothing on the page pairs a phone: no button and no passkey
  does, only `seamlessd devices phone` in the server's terminal. Where no
  phone can find the server (its address is not https, names a user, or is
  this computer's loopback) the section says why. With the feature off it
  says so and lists the phones the server still holds, so they can be
  revoked. The JSON carries the section as `phones` (`on`, `facts`,
  `command`, `waiting`, `paired`, `ended`), absent on a server with the
  feature off and no phone.
- **Revoked and expired** - what ended, when, and from where.

It shows at every [level](#choose-how-much-you-see), in the sidebar's System
place; `g` then `c` opens it.

### System {#system}

`/console/settings?s=system`

The page is titled **System**, as its entry in Settings' list is, with "a
section of Settings" beside the title; the other sections keep Settings' own
title.

Every part of Seamless on this server, as a list: the **doors**
where agents and you come in (MCP, hooks, the peer_auth socket, the listener,
the console, A2A), the **work** the daemon does (retrieval, tasks and plans,
sessions, labs, approvals, write screening, updates, commit records, the
metadata feed, URL capture, the gardener, lifecycle), the **core** that keeps
knowledge on disk (the database, the file watcher, memory and note files,
embeddings, the search index, backups, the event log), and
the **outside** services it calls (the embeddings provider, and
GitHub releases).

- **What needs you comes first.** A part that needs you is listed above
  everything else, in amber, with the reason in a sentence and the link that
  mends or explains it: **Hooks**, how many hook calls failed in the last 24
  hours, when the latest did, what they may have cost the agents (a briefing, a
  prompt's memories, a command's rules check, or only record-keeping), and
  **Read the latest**; **Write screening**, how many writes are
  held, and **Open Held writes**; an update that waits, a failed update check,
  failing or overdue backups, embeddings that are misconfigured or hold
  vectors from an older model, agents waiting for your approval, MCP with no
  bearer key. A part is never marked without its reason. With nothing to
  attend to the band is not drawn.
- **State is the server's.** Each part is **Running** (something came
  through it in the last 15 minutes), **Idle** (on, with nothing in the event
  log for that long), **Needs you**, or **Off**. An idle part says for how
  long, as far as the last 30 minutes tell: **Idle 12 min**, or **Idle 30+
  min**. Its figure counts the whole day, so a part with 43,000 calls in 24
  hours can read idle for the last few minutes; the word's tooltip says so.
  The header counts each state, what needs you first; click a count to show
  only those parts, and again to show them all.
- **The list is by ring**, each with how many of its parts are on. A part is
  one line: its state, its name, its main figure, which wraps onto a second
  line on a narrow window and is never cut. The parts that are off fold
  under the ring's running ones on one line that names them (**3 off: Updates,
  Commit records, and Metadata feed**); open it, or choose the **off** count,
  to see them.
- **Open a part** for what it does, its numbers, its settings, what turning it
  on takes when it is off, the parts it works with, and the screen that holds
  more. `#<part>` on the URL opens one directly, out of its fold when it is
  off. The list works without scripts, and follows the live stream like any
  screen.
- **3D view** in the header draws the same parts as structures on one base,
  above the list. It is off until you turn it on, this browser remembers your
  choice, and nothing of the view is loaded before that. Pick a part on the
  deck or in the list for its readout, which adds its events per minute for
  the last 30 minutes.
- **Motion in the 3D view is evidence.** A part moves only while it works, and
  light runs along a trace only along the path a recorded event's data took: a
  memory write runs from MCP through the memory files, the watcher and the
  database to the search index, and on to embeddings and the provider. With
  nothing recorded the view is still and draws no frames, and it draws none
  while the tab is hidden or the view is scrolled away. It keeps to a pixel
  budget on very large displays and asks for the low-power GPU. **Still** (and
  the system's reduced-motion setting) keeps everything in place.
- **Without WebGL** the 3D view cannot be drawn: turned on, it says so in one
  line, and the list stays as it is.

It is a Standard section: at Basic, [Home](#home)'s health line names a part
that needs you and links here.

### Privacy {#privacy}

`/console/settings?s=privacy`

What your agents can reach on this server, what one could do if it were
compromised, and where each project's knowledge may go.

- **Your setup** - whether Seamless runs as your own account or as its own
  ([peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/)), and five protection layers: project
  fences, write screening, Seamless in its own account, locked projects, and a
  restricted agent account, each on, off, or waiting on an earlier one.
- **Who can reach what** - the machine drawn as a plan: rooms are OS accounts,
  walls are what the operating system enforces, doors are how Seamless is
  reached. Switch between your account, a dedicated account and a dedicated
  account with restricted agents, and turn on **Compromised agent** to see how
  far one gets in each: in your own account it reads every project's files
  directly, sealed ones too, and takes the bearer key; in a dedicated account
  the data folder is out of its reach and a locked project waits for your
  approval.
- **Where knowledge is allowed to go** - your projects around the global
  scope, with the flows each fence allows.
- **The four fences** - open, confidential, sealed and locked, always all
  four, empty or not: what each promises, what kind of project belongs there,
  the projects in it, and how to put a project there. A locked project shows
  by name and counts only. Under peer_auth the Locked card also lists every
  confidential or sealed project not locked yet, each linked to its lock page
  (`/console/lock/<project>`); without it the card says what locking needs.
- **Crossings between projects** - only what differs from the rule that every
  session gets its own project's knowledge and the global one (a sealed
  project's gets its own alone, and the list says how many those are): parents,
  families, projects a session named but nobody registered, and projects whose
  memory a split moved. Each row opens its project's [Context](#context) tab.
- **Find the fence for a project** - three yes-or-no questions that end in a
  recommendation and its command.
- **What to do next** - the steps that would tighten this server, in order.

It reads; it changes nothing. It is a Standard section; to lock a project,
[Locked projects](#locked-projects) is there at every level.

### Families {#family-fences}

`/console/settings?s=families` is the Families section (`/console/families`
opens it): every family, open and fenced, on
one page. An open family's projects see each other's recent findings in their
briefings, and their memories too when [Settings >
Briefing](#briefing) includes sibling memories. With [family
fences](#optional-features) on, a family can also be fenced: isolated as one
unit, at confidential or sealed. [Fence a family of
projects](https://thereisnospoon.org/docs/guides/family-fences/) is the guide to fences: the layout, releases
and tightenings, standing flows, restricted accounts and the clearance rule.

The screen is in the sidebar's System place from
[Standard](#choose-how-much-you-see) up, and at every level while family
fences are on or a fenced family exists; `g` then `z` opens it. [Settings >
Workspaces](#workspaces) links it from its head, from its count of families
and from each family its Family column names; the Family fences row of
[Settings > Features](#optional-features) opens it too, and the Context
view's family cards link their family.

**Each family is drawn as its fence.** A card's border is the family's level,
in the colors the isolation pill gives a level everywhere: open is a dashed
neutral line (no fence), confidential a solid line in the brand color, sealed
a doubled line in violet. A fenced family's card lists its plain
members, each compartment boxed in its own level's line, and underneath, each
standing flow (an arrow into the project it reaches, and what it carries) or
**nothing leaves**; **Manage** opens its page. An open family's card lists its
projects and what they share, as the briefing settings in force have it
(findings, memories, both, or nothing while both are off), with **Edit** and,
while family fences are on, a **Fence** menu that opens the preview of fencing
it at confidential or sealed. While fences show, a key above the cards gives
each level its line and three marks - whether it reads in, whether it writes
in, and how anything leaves (freely, or only through a standing flow) - and
the compartment's box.

**New family** opens a dialog: a name, the projects to pick (with a filter)
and, while family fences are on, the level as three tiles that carry those
marks. An open family is saved at once, to the same `project_families`
setting [`seamlessd family`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_family)
manages, so a change on either surface shows up on the other. Members come
from a closed picker of registered projects; the CLI is the route for
pre-registering a slug that does not exist yet. A confidential or sealed
family is not saved there: the dialog's button reads **Preview the fence**,
and the answer is that fence's preview, which fences nothing until you confirm
it. A project that is itself confidential or sealed is offered only at those
levels, where it joins as a compartment at its own level, and a project a
fenced family holds is offered to no other family. An open family's **Edit**
dialog renames it or changes its projects (its members listed first) and holds
**Delete family**, which asks first and leaves the projects and their
knowledge as they are.

`/console/families/{name}` is one family's page. A fenced family's page draws
its fence as a map: the plain members inside it, each compartment boxed below
them, the level's marks at its foot, and on the right its standing flows, each
a wire leaving the fence into its project with the kinds it carries, since
when, and an **x** that ends it. Each member's chip is a menu: open the
project, make it a plain member or a confidential or sealed compartment, or
detach it. **Attach** sits with the members (by default at the project's own
level: an open project as a plain member, a confidential or sealed one as a
compartment at that level; joining at a looser level is chosen by name and is
a release), and **Open a flow** under the flows (into a project outside the
family, for tasks, notes, board messages or warrants). Below the map are the
level as tiles (the one in force marked **Now**, the other a **Preview** of
the change), **Unfence**, and the family's **History**: each change, whether
it was a tightening or a release, who confirmed it and its hash. An open
family's page draws the same map with a dashed line, its projects and **Add or
remove** (its Edit dialog), and, while family fences are on, **Fence it**: the
three levels as tiles, open marked **Now**.

**Every change shows its preview first.** Each of those opens
`/console/families/{name}/change` (a change that fences a new family,
`/console/families?kind=fence`): the fences that move, what changes, in the
danger tone when it is a release, and, as things stand now, the live grants it
ends, the live conversations the new fences judge at their next request, and
the items a detach releases with its project. What it
touches in a locked project this browser has not unlocked stays out, and the
preview says so in one line; the hash is still over everything. The
preview's hash is what you approve: applying sends it back, and a change that
moved since - another change landed, a member's isolation changed - is refused
with a fresh preview. A pure tightening takes a confirm. A release takes your
passkey under peer_auth, over the change's canonical hash, from the browser you
sign in to the console with; without peer_auth it is refused from an agent's
process and from a paired device, then takes your confirm. Each applied change
records a `family.changed` event with ids and hashes only.

With the switch off, a fence that exists keeps holding, and the screen still
shows it, read-only, under a notice: its card opens with **View**, and nothing
on its page can be pressed until the switch is on again. The open families
stay editable either way.

**Proposed tasks.** A task a restricted account files through a control view
is proposed: not ready and not claimable until you approve it. Its plan's page
lists the plan's proposed steps under **Waiting for your approval**, and a
proposed task's own page shows it the same way: its project, title, whole
body, dependencies and content hash, with **Approve**, and **Approve selected**
for the checked ones at once. Under peer_auth approving takes one passkey over
the batch's hash; without it, a confirm. Approving records each task's hash,
so a later change to its title, body or dependencies brings it back here. The
Tasks list holds them in their own group, **Waiting for your approval**, right
after Needs you, plan steps included, and a plan's counts say how many are
proposed. While family fences are on, Home (`step-approval`) and the Tasks
badge count them; switched off, they still show, marked proposed,
with nothing to press.

### Briefing

`/console/settings?s=briefing`

What every new agent session starts with. Where the section is wide enough
(a desktop window), the form is on the left and the preview beside it, in view
while you scroll the knobs; narrower, the preview follows the form.

Three **presets** lead the form under **Start from** - **Lean** (the binding
rules and the freshest memories), **Balanced** (exactly the defaults), and
**Rich** (more rules in full, more recent work, and the family) - each card
showing the numbers that set it apart until the preview prices it for its
project ("~780 tokens"). **in use** marks the preset your saved values equal.
Picking one fills the form; nothing is saved until you save. Below them,
**Fine-tune** holds every knob in compact groups - Memories, Recent work, Plans
and stages, Project family, Ranking, and Ceiling. Each knob is a label, an (i)
hint that says what it does, and its value with its unit; at 0 the unit says
what 0 means instead ("any age", "off", "budget", "always", "all in full"), and
follows as you type. The form marks the preset its values equal, or **Custom**
when they match none, and re-marks it as you edit.

Saving writes a runtime override row in the DB. It layers over the file/env
values and wins until reset, and it applies from the next session start - no
daemon restart. It never touches your config file, so `seamless.yaml` stays the
thing you wrote. The token budget (`budgets.max_briefing_tokens`) is not a
briefing knob and no preset moves it. The form validates: a non-numeric knob or a
value that fails `Briefing.Validate()` comes back as an error flash, not a
silently-dropped save.

The **preview** shows the `<seam-briefing>` a new session in one project would
start with, under the values the form holds right now, saved or not (**unsaved
values** says when they differ from what is saved). Pick a preset or change a
knob and it follows within a moment. It
also shows the token estimate against `budgets.max_briefing_tokens` and the hard
cap, and flags a briefing that runs over the budget (only constraints, pinned
stages, and starred rows can put it there) or would be cut at the cap. The project picker
lists the registered projects and opens on the one your agents worked in last.
When the page opens and when you pick another project, the preview also prices
each preset for that project: `presets=1` on the request adds one assembly per
preset and a `presets` list (`key`, `tokens`) to the JSON answer.
A preview is a read: it saves nothing, records no event, and no agent receives
it, so it never counts toward retrieval stats or utility. Values the save would
refuse, it refuses with the same message. For scripts,
`GET /console/settings/briefing/preview?project=<slug>&format=json` previews the
saved values. `POST` to the same path, with the form's fields plus `project`,
previews unsaved ones. It is the one POST in the console that writes nothing,
which is why it is not in the table of write routes above.

The **Ranking** group holds **Use weight** (`utility_weight`: utility's share
of the briefing sort key; 0 restores pure recency) and **Turns on**
(`utility_mode`: **Per project** arms each project as its demand history
matures, **Everywhere** is every project now, **Never** is none). Where each
project stands against the readiness gates is in Knowledge engine. See
[Sessions & briefings](https://thereisnospoon.org/docs/concepts/sessions/#the-budget-and-what-survives-it) for
how the blended order behaves once active.

### Workspaces

`/console/settings?s=workspaces`

Which project each repository resolves to. Families are made and changed on
the [Families](#family-fences) section, which this one's head opens
(**Families**), as do its count of families and each family the directory
names. One bounded directory lists every project with its repo
routes, plus a Family column when any project has a family or a parent: its
open families, its fenced family in its level's color (a compartment in its
own), and its parent, each a link to where it is managed. A repo route ties a repository folder to a project: an agent that starts in that folder,
or anywhere under it, works in that project. **Find a project** narrows the rows
as you type, matching a slug, a name, or a route's path, and **With repo routes**
keeps only the projects that have one. The switch is offered when some projects
have a route and some do not, and starts on when more than 12 have none. Both
narrow the rows in the page, with no reload; without JavaScript every row shows.
At Advanced each route also names the machine it lives on, and repo paths that
resolve to no project are listed under **Repo routes with no project**.

### Knowledge engine

`/console/settings?s=engine`

How recall finds knowledge and how briefings rank it, in three cards. The
gardener's switches and cadence have a section of their own,
[Gardener](#settings-gardener).

**Recall** - two rows. **Semantic recall** carries a state chip (**semantic**,
**keywords only**, or **misconfigured**), the reason in its sub line, and the
fix in its hint: switched off from this console; no embedding provider set up
(the hint is Your setup's sentence: add a key, then restart; the daemon's own
error stays in its log); or a config mistake, with the provider's error. The
off/auto switch is a settings row read once at serve start, so the row flags a
pending restart whenever the stored switch disagrees with the running process,
and **Switch off** is offered only while there is something to switch off:
embeddings running, or a cleared switch still waiting for that restart. The
second row is the stored vectors, named by the model: their counts in one line
(vectors, items not yet embedded, vectors on an old model), and **By model**,
folded, while there is more than one model or a stale one. **Re-embed all**
rewrites the corpus with the active model in the background, after a confirm
in the page, and the row follows the pass in place while the page is open.

**Ranking by use** - chips count the projects that rank by use now, any that
rank from the gardener's next pass, the forced ones, and the ones still
building. Only the projects that rank, are ready to, or are forced get a row:
its uses, memories used and days of history, a small meter of those three
gates against their thresholds (green once met), and **Auto / On / Off**, which
saves at once, with Undo, and returns to the row. A forced project stays listed
until it is set back to Auto. The rest fold under one row ("42 projects still
building their history"), each with what it still needs ("needs 7 more events,
3d more history") and the same segment. The hint gives the thresholds. When
**Turns on** in Briefing is Everywhere or Never, the card says it decides for
every project, and these choices wait until it is back to Per project.

**Storage** - read-only, with a lock by its name: chips for the data folder
(with Copy), the database (size on disk including the WAL, and schema
version), and the briefing and recall budgets. Its hint says they are set in
the config file or environment and read at start, and gives the database's
path and the tool-event cap.

See [Configuration](https://thereisnospoon.org/docs/reference/configuration/) for what each knob does, and
[Sessions & briefings](https://thereisnospoon.org/docs/concepts/sessions/) for what they tune.

## Event detail

`/console/events/{id}`

What a Recent-activity or timeline row links to: a compact event review workspace
with the event's agent/session attribution, verbatim injected or transport
content, the memories that reached the agent resolved to their live index entries (or flagged
missing), remaining payload fields, and raw JSON (the last two at the Advanced
level; `?format=json` always carries them). The Interactions inspector
uses the same content model in a side pane; opening the full page adds context
without changing the underlying event.

**What it is about.** The item an event names is resolved by the event's kind
and linked: the memory it wrote or read, the note, the task (with its state),
the trial, the session, the plan, or the gardener proposal. A gardener event
also names what its proposal is about - the memory it would archive, the two
it would merge, the plan it would settle - and its title says so: "proposed
archiving a memory:" and the memory's name. A pending proposal links to it on
the Review screen, a decided one to the decision history. Everything
resolves through what this console reads: an item it cannot read - deleted, or
in a locked project - is shown by its kind and id alone, never named. Times
read in this browser's own clock, and the page's title is the event's
headline.

## Errors

A bad or stale URL renders a styled, layout-wrapped error page with a way back,
rather than dropping you on a bare `404 page not found` -- including any
`/console/` path no route claims, which gets a search box and links to the
common destinations. A 404 names the missing
entity and a 400 names the bad parameter and its valid values. A 500 stays
generic in the browser - the detail is in the log, not the response. Fragment
fetches (`?peek=1`) get a fragment-shaped error, since a full page injected into
the reading panel would nest the whole console inside itself.
