package archive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
)

// mergeTables is the order the row pass copies tables in, and the whole
// contract for which tables a merge touches at all.
//
// It is foreign-key safe front to back. task_deps and task_body_revisions
// carry the only real foreign keys in the schema (all into tasks), and INSERT
// OR IGNORE does NOT swallow a foreign key violation the way it swallows a
// uniqueness one -- a dep inserted ahead of its task is an error that aborts
// the transaction, not a skip.
//
// What is deliberately absent, and why each one stays absent:
//
//   - settings: repo-to-project mappings, project families, briefing overrides
//     and the embedder choice. Every one of them describes THIS machine, and
//     importing another machine's would repoint projects at paths that do not
//     exist here.
//   - embeddings: a vector is only comparable with vectors from the same model.
//     Imported corpus files are embedded on write by whatever embedder this
//     instance has; without one the report says so rather than importing
//     numbers that cannot be compared.
//   - memories_index, notes_index, fts: rebuildable mirrors of the files, which
//     the files pass has already refreshed through the files layer.
//   - memory_triggers: the mirror of each memory's triggers (migration 062),
//     refreshed by the same files pass with the memory it belongs to.
//   - retrieval_stats: recomputed from the merged event log by
//     store.RebuildRetrievalStats.
//   - jobs: a work queue, not a record of anything.
//   - access_approvals, access_leases: unlocks of locked projects,
//     bound to processes of the exporting machine's boot, or of a relay it
//     paired (relay_id, migration 043). Merging one would be an unlock nobody
//     approved here.
//   - approver_credentials, approver_enroll_codes: who may approve those
//     unlocks. A credential enrolled on another machine was never shown to
//     this one's owner.
//   - console_unlocks: one browser's console unlocks, behind a cookie only
//     that machine's browser holds.
//   - console_locks: copied as rows it would lose the exporting config's force
//     locks and skip the fence a lock needs here. applyArchiveLocks puts every
//     archive lock on the destination's own project instead.
//   - access_grants: read grants of confidential projects, bound to this
//     machine's sessions and processes and its relays' processes; merging one
//     would be a grant nobody approved here.
//   - access_moves, access_flows: a conversation's moves into fenced projects
//     and the flows its approvals cleared, bound to this machine's
//     conversations, processes and approvals (none of which a merge carries);
//     merging one would be a clearance nobody approved here.
//   - console_signins, passkey_enrollments: the browsers signed in to the
//     exporting machine's console, behind cookies and keys only those browsers
//     hold, and the passkeys waiting for its owner's approval. Merging a
//     sign-in would sign in a browser nobody signed in here, and a waiting
//     passkey would be one this owner never saw created.
//   - mcp_sessions: what this machine's own connections declared, keyed by
//     connection ids that mean nothing anywhere else.
//   - devices, device_pairing_codes: the computers paired with the exporting
//     server and the codes that pair them. A relay pinned that server's
//     certificate, and a key device's key was issued by it; merging either
//     would admit a computer nobody paired here, and a code would pair one.
//   - phone_push: where the exporting server's phones are woken (migration
//     083). The phones themselves stay behind with devices, so an address
//     would name a phone nobody paired here, and each was made for that
//     server's own push key, which no archive holds.
//   - claim_notices: one-time notices to this machine's sessions -- of the
//     claims they lost here, of a gate cleared on a step they held, and of a
//     tell another session sent them -- each read once by its session's next
//     hook or tool result. Merged, a notice would tell a session of a claim,
//     a gate or a message it never had on the destination.
//   - repo_locks, repo_lock_aliases, repo_lock_projects: the repo locks declared on the
//     exporting server. A declaration is that server's owner's decision
//     (declared once per repository, from its own machines), a path alias
//     names one of its machines' checkouts, and a holder is one of its
//     sessions, which a merge does not carry. Merging one would be a lock
//     nobody declared here, and a waiting declaration one this owner never
//     saw filed; the owner declares again here, with seam lock declare.
//   - repo_lock_waiters: the sessions queued for those locks, each a place
//     that lapses within minutes unless its session keeps asking. A merge
//     carries neither the locks nor the sessions, so a place would be a
//     wait for a lock that is not here.
//   - repo_lock_holds: a host lock's holds (migration 070), each one of the
//     exporting server's sessions holding one of its locks: neither comes
//     with a merge.
//   - repo_lock_entries: the landing queues of those locks (migration 071),
//     each entry submitted by and taken by the exporting server's sessions:
//     neither the locks nor the sessions come with a merge.
//   - fenced_families, fenced_family_members, family_flows, family_changes:
//     the exporting machine's family fences, the standing flows out of them
//     and the record of who approved each change (migration 064). A merged
//     fence or flow would be a decision nobody made here, and a merged member
//     row could put a project in two fenced families. The owner fences again
//     here, on the family page.
//   - board_channels, board_members, board_messages, board_cursors: the
//     message board (migration 065), coordination among the exporting
//     machine's live sessions. Its read cursors count in that machine's
//     message numbering (seq), so a merged message would land out of order in
//     a channel here and a cursor would point into another machine's
//     numbering; and a channel or membership would hand a session a channel
//     nobody here opened or joined. A backup's restore carries them with the
//     database.
//   - warrant_catalogs, warrants, warrant_batches, warrant_proofs,
//     warrant_transitions, warrant_receipts, warrant_prechecks: the warrants
//     filed, signed and carried out on the exporting server (migration 066).
//     A proof is that server's owner's signature, a claim its executor's, and
//     a catalog its executor's declaration; merged, a warrant would read as
//     signed or claimed here by no one who did either here. They go into
//     backups, and a restore of one brings them back.
//   - schema_migrations: the destination's own migration history.
//
// A host-local table (one keyed by which machine a row came from) does not
// belong here either: its rows describe the exporting machine's filesystem, and
// merging them would hand this instance paths it cannot stat.
//
// mishap_ratings, mishap_analyses and mishap_actions (migration 072) are the
// owner's record of what the agents' reported mishaps cost and what was done
// about them: a rating is keyed by the id of the agent.mishap event it rates,
// which the events pass carries with the same id, an analysis by its own id,
// and a decision by its action's key. First writer wins, as for every row.
//
// commit_records rides with the sessions and tasks it hangs off, as task_deps
// does: it holds commit ids, no path, and a merged session or task without its
// recorded commits would read as work that recorded none.
//
// item_provenance rides the same way. A provenance stamp ("may contain content
// from <project>") is a warning, never a permission: nothing judges a
// conversation's reach or clearance from it. Tasks and session findings carry
// their stamp only in this table, so a merge without it would hand over
// confidential work that reads as unstamped; memories and notes carry theirs
// in frontmatter too, and the table's key (item_kind, item_id, source_project)
// makes the row pass and the files pass agree. Two leftovers are expected and
// harmless: a stamp for an item the merge skipped is an orphan nothing joins,
// and a stamp's approval_id names an approval the merge does not carry. The
// table stays empty until the stamps are written (plan fenced-sessions, step
// P6, behind isolation.requests).
//
// sessions carries parent_session_id (a move's child names the session it
// continued) as written. A child whose parent the merge skipped keeps a
// pointer to a session that is not here: nothing follows it to decide
// anything, and a reader treats it as "parent not here".
//
// sessions also carries the session flag and its copy record (migration 051),
// and the transcript copies themselves follow the rows: a copy is written
// only for a session whose row here, after the row pass, holds the archive's
// own copy record (mergeTranscripts). A session this instance already had
// keeps its own flag, its own copy or none; the merge never replaces or
// removes a copy file.
//
// session_usage, the usage ledger (migration 053), rides with the sessions it
// counts, and only with the ones the row pass inserts itself (a rider,
// riderInsertSelect): ids, model ids, counts and times, no path. A session's
// token totals are the sum of its ledger rows, so a session this instance
// already had keeps its own rows and totals, and an archive's rows for it are
// left out: added beside them they would no longer sum to its totals. A
// session the pass skips (its name taken here) takes none either.
//
// session_run, a session's run time (migration 060), rides with the sessions
// the row pass inserts itself, as the ledger does and for the same reason: a
// session this instance already had keeps its own.
//
// tasks carry their approval (migration 067) as written, except that a merged
// approval is reset: an approved task the pass inserts arrives proposed, with
// no record of who approved it where (resetMergedApprovals).
//
// task_body_revisions, a task's earlier bodies (migration 054), rides the same
// way with the tasks the row pass inserts itself: the bodies, ids, times and a
// session id. A task this instance already had keeps its own body (first
// writer wins) and its own history; the archive's revisions of it describe a
// body the row kept here never had, and numbered beside its own they would
// interleave two histories.
var mergeTables = []string{
	"projects", "sessions", ledgerTable, runTable, "tasks", "task_deps", revisionsTable, "trials", "events",
	"gardener_proposals", "commit_records", "item_provenance",
	"mishap_ratings", "mishap_analyses", "mishap_actions",
}

// leftBehind is, for a table the row pass copies, which of the archive's rows
// stay behind, as a condition on the row's own columns. need.began and
// need.ended (internal/notify) are what began and stopped waiting on the
// exporting machine's owner: a consumer here would be told of items that are
// not here, one wait of an item both machines have could count twice, and a
// phone's cursor points into one machine's log alone.
var leftBehind = map[string]string{
	"events": fmt.Sprintf(`kind IN ('%s', '%s')`, core.EventNeedBegan, core.EventNeedEnded),
}

// ledgerTable is the usage ledger, runTable the sessions' run time, and
// revisionsTable the tasks' earlier bodies: the tables the row pass copies only
// with the parent rows it inserts itself (riders).
const (
	ledgerTable    = "session_usage"
	runTable       = "session_run"
	revisionsTable = "task_body_revisions"
)

// rider is a table whose rows ride only with the parent rows the row pass
// inserts itself: column names the parent's id, and newIDs is the temporary
// table the real pass fills, just before it copies the parent, with the
// archive's parent ids this instance does not have. It lives on the pass's
// pinned connection and is dropped when the pass ends.
type rider struct {
	parent, column, newIDs string
}

// riders are the tables mergeTables copies with a condition of their own
// (riderInsertSelect, predictRiderInserts), each listed after its parent.
var riders = map[string]rider{
	ledgerTable:    {parent: "sessions", column: "session_id", newIDs: "archive_merge_new_sessions"},
	runTable:       {parent: "sessions", column: "session_id", newIDs: "archive_merge_new_run_sessions"},
	revisionsTable: {parent: "tasks", column: "task_id", newIDs: "archive_merge_new_tasks"},
}

// uniqueNameColumns are the UNIQUE columns whose collisions are worth naming in
// the report. INSERT OR IGNORE skips such a row silently, and "one fewer
// session than the archive had" is not something an owner can act on without
// being told which name was already taken.
var uniqueNameColumns = []struct{ table, column string }{
	{"projects", "slug"},
	{"sessions", "name"},
}

// rowPass is what the row pass learned, for the steps that run after it.
type rowPass struct {
	taskIDs    []string
	trialIDs   []string
	sessionIDs []string

	// projectSlugs are the slugs present in the archive's projects table, which
	// the row pass either inserted or found already taken. The project backfill
	// consults it so a dry run predicts the same number of registrations the
	// real run performs.
	projectSlugs []string

	// copies are the sessions whose transcript copy the merge may bring
	// (mergeableCopies), sorted.
	copies []string
}

// importMerge folds the archive into an instance that already has data.
//
// Unlike a fresh restore, nothing here is byte-exact: every memory and note is
// re-rendered through the files layer so it is indexed, embedded, and subject
// to the same path-occupancy rules as any other write. That is the cost of
// merging, and it is why fresh-vs-merge is decided by the destination rather
// than offered as a flag.
func importMerge(ctx context.Context, a *archiveReader, opts ImportOptions, choice LockChoice, logger *slog.Logger, rep *ImportReport) error {
	stage, err := os.MkdirTemp(opts.TmpDir, "seamless-import-")
	if err != nil {
		return fmt.Errorf("archive.Import: staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }()

	ex, err := a.extractTo(ctx, stage, DBName)
	if err != nil {
		return err
	}

	locks := manifestLocks(a.manifest)
	if ex.dbPath != "" {
		// store.Open migrates the staged snapshot forward to this build's
		// schema. It is the whole reason the snapshot is staged rather than
		// read in place: after this the two databases have identical columns,
		// so the row pass can copy column-for-column without a translation
		// table per historical schema version.
		staged, err := store.Open(ex.dbPath)
		if err != nil {
			return fmt.Errorf("archive.Import: migrate staged snapshot: %w", err)
		}
		locks, err = withSnapshotLocks(ctx, staged, locks)
		if err != nil {
			_ = staged.Close()
			return err
		}
		if err := staged.Close(); err != nil {
			return fmt.Errorf("archive.Import: close staged snapshot: %w", err)
		}
	}

	db, err := store.Open(filepath.Join(opts.DataDir, DBName))
	if err != nil {
		return fmt.Errorf("archive.Import: open destination database: %w", err)
	}
	defer func() { _ = db.Close() }()

	mgr, err := files.NewManager(opts.DataDir, db, logger)
	if err != nil {
		return fmt.Errorf("archive.Import: %w", err)
	}
	defer func() { _ = mgr.Close() }()
	if opts.Embedder != nil {
		mgr.SetEmbedder(opts.Embedder)
	}

	if choice == LocksKeep {
		if err := checkLocksFit(ctx, db, locks); err != nil {
			return err
		}
	}

	var pass rowPass
	if ex.dbPath != "" {
		pass, err = mergeRows(ctx, db, ex.dbPath, opts.DryRun, rep)
		if err != nil {
			return err
		}
	}

	// The locks go on before a locked project's files arrive. The corpus pass
	// embeds as it writes and can run for minutes, and a merge stopped partway
	// must not leave that content in a project with no lock.
	if err := applyArchiveLocks(ctx, db, opts, ModeMerge, locks, choice, rep); err != nil {
		return err
	}

	slugs, err := mergeCorpus(ctx, mgr, db, stage, opts.DryRun, rep)
	if err != nil {
		return err
	}

	// After the rows committed: a copy names a session row, never the other
	// way round, so a merge stopped before this leaves rows whose copy record
	// names a file not here (which every reader judges by the file), and a
	// merge run again brings the copies then.
	if err := mergeTranscripts(ctx, stage, opts.DataDir, pass.copies, opts.DryRun, rep); err != nil {
		return err
	}

	if err := ensureImportedProjects(ctx, db, slugs, pass.projectSlugs, opts.DryRun, rep); err != nil {
		return err
	}

	if !opts.DryRun {
		// The row pass INSERTs straight into the work-record tables, so nothing
		// on that path went through IndexTaskFTS and friends; without this the
		// imported work record is present and unsearchable.
		if err := store.ReindexWorkFTS(ctx, db, pass.taskIDs, pass.trialIDs, pass.sessionIDs); err != nil {
			return fmt.Errorf("archive.Import: %w", err)
		}
		// The imported events carry retrieval signal from the other instance,
		// and retrieval_stats is derived state, so it is recomputed rather than
		// merged.
		if err := store.RebuildRetrievalStats(ctx, db); err != nil {
			return fmt.Errorf("archive.Import: %w", err)
		}
		// Injections older than the ones here may have come in with their text:
		// the next upkeep looks for them, and counts the text, from the log's
		// start.
		for _, key := range []string{store.SettingInjectedTextTrimmed, store.SettingInjectedTextSizes} {
			if err := store.DeleteSetting(ctx, db, key); err != nil {
				return fmt.Errorf("archive.Import: %w", err)
			}
		}
	}

	rep.Warnings = append(rep.Warnings, embeddingWarnings(a.manifest, opts.Embedder, ModeMerge)...)
	return nil
}

// ---------------------------------------------------------------------------
// files pass
// ---------------------------------------------------------------------------

// mergeCorpus writes the staged markdown through the files layer and returns
// the distinct project slugs the written items referenced.
//
// Every item is first-writer-wins by ULID: an id already in the index is
// skipped outright, which is what makes re-running the same archive insert
// nothing. Frontmatter rides through the core.Memory/core.Note structs, so
// invalid_at, superseded_by, favorite and unknown keys survive the round trip
// without this package understanding any of them -- and in particular
// supersession is NOT replayed through internal/lifecycle, which would append a
// second tombstone to a body that already has one.
func mergeCorpus(ctx context.Context, mgr *files.Manager, db *sql.DB, stage string, dry bool, rep *ImportReport) ([]string, error) {
	slugs := map[string]bool{}
	// pending is the path -> id map of writes a DRY run has already promised.
	// Without it, two archive items wanting the same path would both be counted
	// as writable, and the dry run would predict one more write than the real
	// run performs.
	pending := map[string]string{}

	for _, tree := range []string{MemoryTree, NotesTree} {
		root := filepath.Join(stage, tree)
		if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("archive.Import: staged %s: %w", tree, err)
		}

		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || filepath.Ext(p) != ".md" {
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			rel, err := filepath.Rel(stage, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			content, err := os.ReadFile(p) //nolint:gosec // p comes from walking our own staging dir.
			if err != nil {
				return fmt.Errorf("archive.Import: read %s: %w", rel, err)
			}
			if tree == MemoryTree {
				return mergeMemory(ctx, mgr, db, string(content), rel, dry, slugs, pending, rep)
			}
			return mergeNote(ctx, mgr, db, string(content), rel, dry, slugs, pending, rep)
		})
		if err != nil {
			return nil, fmt.Errorf("archive.Import: walk staged %s: %w", tree, err)
		}
	}
	return slices.Sorted(maps.Keys(slugs)), nil
}

func mergeMemory(ctx context.Context, mgr *files.Manager, db *sql.DB, content, rel string,
	dry bool, slugs map[string]bool, pending map[string]string, rep *ImportReport) error {
	mem, err := files.ParseMemory(content, rel)
	if err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: parse: %v", rel, err))
		return nil
	}
	if mem.ID == "" {
		rep.Warnings = append(rep.Warnings, rel+": no id, skipped")
		return nil
	}
	exists, err := idExists(ctx, db, "memories_index", mem.ID)
	if err != nil {
		return err
	}
	if exists {
		rep.Skipped++
		return nil
	}

	target := files.MemoryRelPath(mem.Project, mem.Name)
	if dry {
		owner, occupied, err := plannedPathOwner(ctx, mgr, target, pending)
		if err != nil {
			return err
		}
		if occupied && owner != mem.ID {
			rep.PathCollisions = append(rep.PathCollisions,
				PathCollision{Path: target, IncomingID: mem.ID, ExistingID: owner})
			return nil
		}
		pending[target] = mem.ID
		rep.Memories++
		addSlug(slugs, mem.Project)
		return nil
	}

	if _, err := mgr.WriteMemory(ctx, mem); err != nil {
		if errors.Is(err, files.ErrPathOccupied) {
			owner, _, oerr := pathOwner(ctx, mgr, target)
			if oerr != nil {
				return oerr
			}
			rep.PathCollisions = append(rep.PathCollisions,
				PathCollision{Path: target, IncomingID: mem.ID, ExistingID: owner})
			return nil
		}
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: write memory %s: %v", rel, mem.ID, err))
		return nil
	}
	rep.Memories++
	addSlug(slugs, mem.Project)
	return nil
}

func mergeNote(ctx context.Context, mgr *files.Manager, db *sql.DB, content, rel string,
	dry bool, slugs map[string]bool, pending map[string]string, rep *ImportReport) error {
	note, err := files.ParseNote(content, rel)
	if err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: parse: %v", rel, err))
		return nil
	}
	if note.ID == "" {
		rep.Warnings = append(rep.Warnings, rel+": no id, skipped")
		return nil
	}
	exists, err := idExists(ctx, db, "notes_index", note.ID)
	if err != nil {
		return err
	}
	if exists {
		rep.Skipped++
		return nil
	}

	target := files.NoteRelPath(note.Project, note.Slug)
	if dry {
		owner, occupied, err := plannedPathOwner(ctx, mgr, target, pending)
		if err != nil {
			return err
		}
		if occupied && owner != note.ID {
			rep.PathCollisions = append(rep.PathCollisions,
				PathCollision{Path: target, IncomingID: note.ID, ExistingID: owner})
			return nil
		}
		pending[target] = note.ID
		rep.Notes++
		addSlug(slugs, note.Project)
		return nil
	}

	if _, err := mgr.WriteNote(ctx, note); err != nil {
		if errors.Is(err, files.ErrPathOccupied) {
			owner, _, oerr := pathOwner(ctx, mgr, target)
			if oerr != nil {
				return oerr
			}
			rep.PathCollisions = append(rep.PathCollisions,
				PathCollision{Path: target, IncomingID: note.ID, ExistingID: owner})
			return nil
		}
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: write note %s: %v", rel, note.ID, err))
		return nil
	}
	rep.Notes++
	addSlug(slugs, note.Project)
	return nil
}

// addSlug records a project slug. The empty slug is the global scope and is
// never a project row.
func addSlug(slugs map[string]bool, slug string) {
	if slug != "" {
		slugs[slug] = true
	}
}

// idExists reports whether an id is already present in a corpus index table.
// First-writer-wins is by ULID: an item whose id is already here came from the
// same lineage as the archive's copy, so it is left exactly as it is.
func idExists(ctx context.Context, db *sql.DB, table, id string) (bool, error) {
	// table is one of this file's own constants, never caller input.
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM `+table+` WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("archive.Import: lookup %s %s: %w", table, id, err)
	}
	return true, nil
}

// plannedPathOwner is pathOwner plus the writes a dry run has already promised.
func plannedPathOwner(ctx context.Context, mgr *files.Manager, relPath string, pending map[string]string) (string, bool, error) {
	if id, ok := pending[relPath]; ok {
		return id, true, nil
	}
	return pathOwner(ctx, mgr, relPath)
}

// pathOwner reports which item owns a corpus path today, mirroring the check
// files.Manager.WriteMemory makes: the index row first (file_path is UNIQUE, so
// the index is what a write actually collides with), then the file on disk,
// which can exist unindexed after an out-of-band edit. An occupied path whose
// owner cannot be established reports an empty id rather than guessing.
func pathOwner(ctx context.Context, mgr *files.Manager, relPath string) (string, bool, error) {
	id, found, err := mgr.Indexer().IDByFilePath(ctx, relPath)
	if err != nil {
		return "", false, fmt.Errorf("archive.Import: path owner %s: %w", relPath, err)
	}
	if found {
		return id, true, nil
	}

	abs := filepath.Join(mgr.Store().DataDir(), filepath.FromSlash(relPath))
	info, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("archive.Import: path owner %s: %w", relPath, err)
	}
	if !info.Mode().IsRegular() {
		return "", true, nil
	}
	content, err := os.ReadFile(abs) //nolint:gosec // relPath is a validated corpus path under the data dir.
	if err != nil {
		return "", true, nil
	}
	switch {
	case strings.HasPrefix(relPath, MemoryTree+"/"):
		mem, err := files.ParseMemory(string(content), relPath)
		if err != nil {
			return "", true, nil
		}
		return mem.ID, true, nil
	case strings.HasPrefix(relPath, NotesTree+"/"):
		note, err := files.ParseNote(string(content), relPath)
		if err != nil {
			return "", true, nil
		}
		return note.ID, true, nil
	}
	return "", true, nil
}

// ensureImportedProjects registers a projects-table row for every slug the
// imported corpus references that still has none, so project_list reflects what
// just arrived.
//
// It runs AFTER the row pass on purpose. The archive's own projects table is
// the authoritative source for a project's name, description, topology and
// isolation; registering the slug first would mint a local row with a fresh
// ULID, the archive's row would then lose its UNIQUE slug to it, and the import
// would report a collision with a project it had itself just invented.
//
// srcSlugs is the set of slugs the archive's projects table carries. In a dry
// run those rows have not been inserted, so they are treated as present anyway
// -- otherwise the dry run would predict registrations the real run never makes.
//
// Only canonical slugs are registered, mirroring importer.backfillProjects: a
// value that does not survive core.Slugify never became a project directory
// legitimately, and registering it would put the malformation in project_list.
func ensureImportedProjects(ctx context.Context, db *sql.DB, slugs, srcSlugs []string, dry bool, rep *ImportReport) error {
	fromArchive := make(map[string]bool, len(srcSlugs))
	for _, s := range srcSlugs {
		fromArchive[s] = true
	}

	for _, slug := range slugs {
		if core.Slugify(slug) != slug {
			rep.Warnings = append(rep.Warnings,
				fmt.Sprintf("skipped non-slug project %q (not registered)", slug))
			continue
		}
		if dry && fromArchive[slug] {
			continue
		}
		_, ok, err := store.ProjectBySlug(ctx, db, slug)
		if err != nil {
			return fmt.Errorf("archive.Import: lookup project %q: %w", slug, err)
		}
		if ok {
			continue
		}
		if !dry {
			if _, err := store.EnsureProject(ctx, db, slug, slug); err != nil {
				return fmt.Errorf("archive.Import: register project %q: %w", slug, err)
			}
		}
		rep.Projects++
	}
	return nil
}

// ---------------------------------------------------------------------------
// row pass
// ---------------------------------------------------------------------------

// mergeRows copies the work record from the staged snapshot into the
// destination, or (dry) counts what it would copy.
//
// The whole pass runs on ONE pinned connection. ATTACH is connection-scoped, so
// `src` is only visible to statements issued on the connection that attached
// it; the pool is capped at one connection anyway, which is also why nothing
// here may touch db directly while the connection is held.
func mergeRows(ctx context.Context, db *sql.DB, srcPath string, dry bool, rep *ImportReport) (_ rowPass, retErr error) {
	var pass rowPass

	conn, err := db.Conn(ctx)
	if err != nil {
		return pass, fmt.Errorf("archive.Import: pin connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	// ATTACH cannot run inside a transaction, hence before BeginTx.
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS src`, srcPath); err != nil {
		return pass, fmt.Errorf("archive.Import: attach staged snapshot: %w", err)
	}
	defer func() {
		if _, err := conn.ExecContext(ctx, `DETACH DATABASE src`); err != nil && retErr == nil {
			retErr = fmt.Errorf("archive.Import: detach staged snapshot: %w", err)
		}
	}()

	if err := collectNameCollisions(ctx, conn, rep); err != nil {
		return pass, err
	}
	if pass.projectSlugs, err = srcColumnValues(ctx, conn, "projects", "slug"); err != nil {
		return pass, err
	}
	if rep.Rows == nil {
		rep.Rows = make(map[string]int, len(mergeTables))
	}

	if dry {
		// Each table's key sets, kept for the riders listed after it.
		tableKeys := make(map[string][][]string, len(mergeTables))
		for _, table := range mergeTables {
			keys, err := uniqueKeySets(ctx, conn, table)
			if err != nil {
				return pass, err
			}
			var n int
			if r, ok := riders[table]; ok {
				n, err = predictRiderInserts(ctx, conn, table, r, tableKeys[r.parent], keys)
			} else {
				n, err = predictInserts(ctx, conn, table, keys)
			}
			if err != nil {
				return pass, err
			}
			rep.Rows[table] = n
			tableKeys[table] = keys
			if table == "sessions" {
				if pass.copies, err = mergeableCopies(ctx, conn, keys); err != nil {
					return pass, err
				}
			}
		}
		return pass, nil
	}

	// Columns are resolved before the transaction opens: PRAGMA introspection
	// inside the same transaction that is writing the tables is a needlessly
	// interesting thing to do, and the column list cannot change under us.
	cols := make(map[string][]string, len(mergeTables))
	for _, table := range mergeTables {
		c, err := mergeColumns(ctx, conn, table)
		if err != nil {
			return pass, err
		}
		cols[table] = c
	}

	// The parent rows the pass inserts (riders) are known only by comparing the
	// two sides before the parent's copy, so each comparison is kept in a table
	// on this connection, which goes back to the pool afterwards: dropped first,
	// in case an earlier pass left one, and again when this one ends.
	dropNew := func() error {
		for _, table := range mergeTables {
			if r, ok := riders[table]; ok {
				if _, err := conn.ExecContext(ctx, `DROP TABLE IF EXISTS temp.`+r.newIDs); err != nil {
					return fmt.Errorf("%s: %w", r.newIDs, err)
				}
			}
		}
		return nil
	}
	if err := dropNew(); err != nil {
		return pass, fmt.Errorf("archive.Import: clear %w", err)
	}
	defer func() {
		if err := dropNew(); err != nil && retErr == nil {
			retErr = fmt.Errorf("archive.Import: drop %w", err)
		}
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return pass, fmt.Errorf("archive.Import: begin merge: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, table := range mergeTables {
		stmt := insertSelect(table, cols[table])
		for _, rt := range mergeTables {
			if r, ok := riders[rt]; ok && r.parent == table {
				if _, err := tx.ExecContext(ctx, fmt.Sprintf(`CREATE TEMP TABLE %[1]s AS
					SELECT id FROM src.%[2]s WHERE id NOT IN (SELECT id FROM main.%[2]s)`,
					r.newIDs, quoteIdent(r.parent))); err != nil {
					return pass, fmt.Errorf("archive.Import: the archive's new %s: %w", r.parent, err)
				}
			}
		}
		if r, ok := riders[table]; ok {
			stmt = riderInsertSelect(table, r, cols[table])
		}
		res, err := tx.ExecContext(ctx, stmt)
		if err != nil {
			return pass, fmt.Errorf("archive.Import: merge %s: %w", table, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return pass, fmt.Errorf("archive.Import: merge %s: rows affected: %w", table, err)
		}
		rep.Rows[table] = int(n)
		if table == "tasks" {
			if err := resetMergedApprovals(ctx, tx); err != nil {
				return pass, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return pass, fmt.Errorf("archive.Import: commit merge: %w", err)
	}
	if pass.copies, err = mergeableCopies(ctx, conn, nil); err != nil {
		return pass, err
	}

	// Every id the pass tried to insert, not only the ones it did: an id that
	// was already present is reindexed harmlessly (the fts row is a rebuildable
	// mirror), and telling the two apart would cost a second pass for nothing.
	for _, spec := range []struct {
		table string
		dst   *[]string
	}{
		{"tasks", &pass.taskIDs},
		{"trials", &pass.trialIDs},
		{"sessions", &pass.sessionIDs},
	} {
		ids, err := srcColumnValues(ctx, conn, spec.table, "id")
		if err != nil {
			return pass, err
		}
		*spec.dst = ids
	}
	return pass, nil
}

// resetMergedApprovals returns every task the pass inserted that the owner of
// the exporting machine approved to proposed, and drops the record of any
// approval a merged task carries (migration 067, FF5): an approval is the
// owner's decision about content, and a merged one would be a decision nobody
// made here. The owner approves it again on this machine. It reads the rider
// table of the tasks the pass inserts (riders), filled just before the tasks'
// copy, so a task this instance already had keeps its own approval.
func resetMergedApprovals(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `UPDATE main.tasks
		   SET approval_state = CASE WHEN approval_state = 'approved' THEN 'proposed' ELSE approval_state END,
		       approved_hash = '', approved_at = NULL, approved_by = ''
		 WHERE (approval_state <> '' OR approved_hash <> '' OR approved_at IS NOT NULL)
		   AND id IN (SELECT id FROM temp.`+riders[revisionsTable].newIDs+`)`); err != nil {
		return fmt.Errorf("archive.Import: reset merged approvals: %w", err)
	}
	return nil
}

// collectNameCollisions reports src rows whose UNIQUE name is already held by a
// DIFFERENT row in the destination. These are exactly the rows INSERT OR IGNORE
// will drop, and the only ones it drops for a reason other than "the same id is
// already here".
func collectNameCollisions(ctx context.Context, conn *sql.Conn, rep *ImportReport) error {
	for _, spec := range uniqueNameColumns {
		found, err := nameCollisions(ctx, conn, spec.table, spec.column)
		if err != nil {
			return err
		}
		rep.NameCollisions = append(rep.NameCollisions, found...)
	}
	return nil
}

func nameCollisions(ctx context.Context, conn *sql.Conn, table, column string) ([]NameCollision, error) {
	q := fmt.Sprintf(
		`SELECT s.id, m.id, s.%[1]s FROM src.%[2]s s JOIN main.%[2]s m ON m.%[1]s = s.%[1]s
		  WHERE m.id <> s.id ORDER BY s.%[1]s`, quoteIdent(column), quoteIdent(table))
	rows, err := conn.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("archive.Import: %s.%s collisions: %w", table, column, err)
	}
	defer func() { _ = rows.Close() }()

	var out []NameCollision
	for rows.Next() {
		c := NameCollision{Table: table, Column: column}
		if err := rows.Scan(&c.IncomingID, &c.ExistingID, &c.Value); err != nil {
			return nil, fmt.Errorf("archive.Import: %s.%s collisions: %w", table, column, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archive.Import: %s.%s collisions: %w", table, column, err)
	}
	return out, nil
}

// insertSelect builds the copy statement for one table. The column list is
// written out on both sides rather than using `SELECT *`, so the copy is by
// NAME: a column that a migration appended in a different position still lands
// in the right place. Rows the merge leaves behind (leftBehind) are not
// selected.
func insertSelect(table string, cols []string) string {
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = quoteIdent(c)
	}
	list := strings.Join(quoted, ", ")
	q := fmt.Sprintf(`INSERT OR IGNORE INTO main.%[1]s (%[2]s) SELECT %[2]s FROM src.%[1]s`,
		quoteIdent(table), list)
	if left := leftBehind[table]; left != "" {
		q += ` WHERE NOT (` + left + `)`
	}
	return q
}

// riderInsertSelect is a rider's copy statement: insertSelect's, kept to the
// archive's parent rows this instance did not have before the parent's copy
// (r.newIDs) and has now, so only a parent the pass inserted itself takes its
// rows (see mergeTables).
func riderInsertSelect(table string, r rider, cols []string) string {
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = quoteIdent(c)
	}
	list := strings.Join(quoted, ", ")
	return fmt.Sprintf(`INSERT OR IGNORE INTO main.%[1]s (%[2]s) SELECT %[2]s FROM src.%[1]s
		 WHERE %[3]s IN (SELECT id FROM temp.%[4]s) AND %[3]s IN (SELECT id FROM main.%[5]s)`,
		quoteIdent(table), list, quoteIdent(r.column), r.newIDs, quoteIdent(r.parent))
}

// predictRiderInserts is predictInserts for a rider: the archive's rows of the
// parent rows INSERT OR IGNORE would keep (parentKeys), that collide with no
// destination row (keys).
func predictRiderInserts(ctx context.Context, conn *sql.Conn, table string, r rider, parentKeys, keys [][]string) (int, error) {
	q := fmt.Sprintf(`SELECT COUNT(*) FROM src.%s s WHERE s.%s IN (SELECT s.id FROM src.%s s`,
		quoteIdent(table), quoteIdent(r.column), quoteIdent(r.parent))
	if cond := insertableCond(r.parent, parentKeys); cond != "" {
		q += " WHERE " + cond
	}
	q += ")"
	if cond := insertableCond(table, keys); cond != "" {
		q += " AND " + cond
	}
	var n int
	if err := conn.QueryRowContext(ctx, q).Scan(&n); err != nil {
		return 0, fmt.Errorf("archive.Import: predict %s: %w", table, err)
	}
	return n, nil
}

// mergeColumns returns the destination's columns for a table, having checked
// the staged snapshot has every one of them. The two schemas are supposed to be
// identical by now (the snapshot was migrated forward on open), so a missing
// column is a broken assumption rather than a case to work around: copying the
// subset that happens to line up would import rows silently missing a field.
func mergeColumns(ctx context.Context, conn *sql.Conn, table string) ([]string, error) {
	dst, err := tableColumns(ctx, conn, "main", table)
	if err != nil {
		return nil, err
	}
	if len(dst) == 0 {
		return nil, fmt.Errorf("archive.Import: destination has no table %s", table)
	}
	src, err := tableColumns(ctx, conn, "src", table)
	if err != nil {
		return nil, err
	}
	have := make(map[string]bool, len(src))
	for _, c := range src {
		have[c] = true
	}
	for _, c := range dst {
		if !have[c] {
			return nil, fmt.Errorf(
				"archive.Import: staged snapshot is missing %s.%s after migrating to schema v%d",
				table, c, store.LatestSchemaVersion())
		}
	}
	return dst, nil
}

// tableColumns lists a table's columns in declaration order. The pragma
// table-valued function is used rather than a bare PRAGMA so the table and
// schema are bound parameters and the result is an ordinary result set.
func tableColumns(ctx context.Context, conn *sql.Conn, schema, table string) ([]string, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT name FROM pragma_table_info(?, ?) ORDER BY cid`, table, schema)
	if err != nil {
		return nil, fmt.Errorf("archive.Import: columns of %s.%s: %w", schema, table, err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("archive.Import: columns of %s.%s: %w", schema, table, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archive.Import: columns of %s.%s: %w", schema, table, err)
	}
	return out, nil
}

// uniqueKeySets returns every column set a row must not duplicate: each UNIQUE
// index (which includes the implicit index behind a PRIMARY KEY) plus, for
// completeness, the declared primary key, which has no index of its own when it
// is a rowid alias.
//
// The sets are derived from the destination schema rather than transcribed,
// because they exist to make the dry run's prediction equal INSERT OR IGNORE's
// behaviour -- and a UNIQUE constraint added by a later migration would
// otherwise silently split the two apart.
func uniqueKeySets(ctx context.Context, conn *sql.Conn, table string) ([][]string, error) {
	names, err := uniqueIndexNames(ctx, conn, table)
	if err != nil {
		return nil, err
	}

	var sets [][]string
	seen := map[string]bool{}
	add := func(cols []string) {
		if len(cols) == 0 {
			return
		}
		key := strings.Join(cols, "\x00")
		if seen[key] {
			return
		}
		seen[key] = true
		sets = append(sets, cols)
	}

	for _, name := range names {
		cols, ok, err := indexColumns(ctx, conn, name)
		if err != nil {
			return nil, err
		}
		if !ok {
			// An expression index has no column name to compare on; skipping it
			// can only make the prediction conservative (it never claims a row
			// will insert when it will not).
			continue
		}
		add(cols)
	}

	pk, err := primaryKeyColumns(ctx, conn, table)
	if err != nil {
		return nil, err
	}
	add(pk)
	return sets, nil
}

func uniqueIndexNames(ctx context.Context, conn *sql.Conn, table string) ([]string, error) {
	// "unique" is a keyword, hence the quoting; partial indexes are excluded
	// because a row can duplicate their columns without conflicting.
	rows, err := conn.QueryContext(ctx,
		`SELECT name FROM pragma_index_list(?, 'main') WHERE "unique" = 1 AND partial = 0`, table)
	if err != nil {
		return nil, fmt.Errorf("archive.Import: unique indexes of %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("archive.Import: unique indexes of %s: %w", table, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archive.Import: unique indexes of %s: %w", table, err)
	}
	return out, nil
}

// indexColumns returns an index's columns, reporting false when any of them is
// an expression rather than a plain column.
func indexColumns(ctx context.Context, conn *sql.Conn, index string) ([]string, bool, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT name FROM pragma_index_info(?, 'main') ORDER BY seqno`, index)
	if err != nil {
		return nil, false, fmt.Errorf("archive.Import: columns of index %s: %w", index, err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	plain := true
	for rows.Next() {
		var name sql.NullString
		if err := rows.Scan(&name); err != nil {
			return nil, false, fmt.Errorf("archive.Import: columns of index %s: %w", index, err)
		}
		if !name.Valid {
			plain = false
			continue
		}
		out = append(out, name.String)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("archive.Import: columns of index %s: %w", index, err)
	}
	return out, plain, nil
}

func primaryKeyColumns(ctx context.Context, conn *sql.Conn, table string) ([]string, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT name FROM pragma_table_info(?, 'main') WHERE pk > 0 ORDER BY pk`, table)
	if err != nil {
		return nil, fmt.Errorf("archive.Import: primary key of %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("archive.Import: primary key of %s: %w", table, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archive.Import: primary key of %s: %w", table, err)
	}
	return out, nil
}

// predictInserts counts the src rows that would survive INSERT OR IGNORE: the
// ones colliding with no uniqueness constraint in the destination, without the
// ones left behind (leftBehind). It is the
// dry run's whole answer for a table, and it is written as NOT EXISTS per key
// set rather than as a count of ids so that a row dropped for a duplicate
// session name is predicted as dropped, exactly as the real pass would.
func predictInserts(ctx context.Context, conn *sql.Conn, table string, keys [][]string) (int, error) {
	q := fmt.Sprintf(`SELECT COUNT(*) FROM src.%s s`, quoteIdent(table))
	var conds []string
	if left := leftBehind[table]; left != "" {
		conds = append(conds, "NOT ("+left+")")
	}
	if cond := insertableCond(table, keys); cond != "" {
		conds = append(conds, cond)
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	var n int
	if err := conn.QueryRowContext(ctx, q).Scan(&n); err != nil {
		return 0, fmt.Errorf("archive.Import: predict %s: %w", table, err)
	}
	return n, nil
}

// insertableCond is the condition on src row s that INSERT OR IGNORE keeps it:
// NOT EXISTS a destination row sharing any of keys. Empty for no keys.
func insertableCond(table string, keys [][]string) string {
	conds := make([]string, 0, len(keys))
	for _, key := range keys {
		on := make([]string, 0, len(key))
		for _, c := range key {
			on = append(on, fmt.Sprintf("m.%[1]s = s.%[1]s", quoteIdent(c)))
		}
		conds = append(conds, fmt.Sprintf(`NOT EXISTS (SELECT 1 FROM main.%s m WHERE %s)`,
			quoteIdent(table), strings.Join(on, " AND ")))
	}
	return strings.Join(conds, " AND ")
}

// mergeableCopies lists the sessions whose transcript copy a merge may bring:
// those whose row here holds the archive's own copy record -- flagged, copy
// copied, the same size and copy time -- which is every flagged session with a
// copy the row pass inserted, and one already here whose record matches (the
// same copy, missing from this disk, or a merge run again). After the commit
// it asks the destination; a dry run (keys set, nothing inserted) adds the src
// rows INSERT OR IGNORE would keep. Both schemas are this build's by now (the
// staged snapshot was migrated forward on open), so the columns are there.
func mergeableCopies(ctx context.Context, conn *sql.Conn, keys [][]string) ([]string, error) {
	q := `SELECT m.id FROM main.sessions m JOIN src.sessions s ON s.id = m.id
		 WHERE m.verdict IS NOT NULL AND m.transcript_copy = ?1
		   AND s.verdict IS NOT NULL AND s.transcript_copy = ?1
		   AND m.transcript_bytes IS s.transcript_bytes
		   AND m.transcript_copied_at IS s.transcript_copied_at`
	if keys != nil {
		q += ` UNION SELECT s.id FROM src.sessions s
		 WHERE s.verdict IS NOT NULL AND s.transcript_copy = ?1`
		if cond := insertableCond("sessions", keys); cond != "" {
			q += " AND " + cond
		}
	}
	q += ` ORDER BY 1`
	rows, err := conn.QueryContext(ctx, q, string(core.TranscriptCopied))
	if err != nil {
		return nil, fmt.Errorf("archive.Import: transcript copies to merge: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("archive.Import: transcript copies to merge: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archive.Import: transcript copies to merge: %w", err)
	}
	return out, nil
}

// mergeTranscripts writes the staged transcript copies of the sessions in ids
// into dataDir's transcripts/, or (dry) counts them. A copy the archive does
// not hold is skipped, and so is one this disk already holds: the merge adds
// what is missing and never replaces a file. Each is streamed to a temporary
// name in the copies' directory (0700, made when absent) and renamed into
// place, 0600.
func mergeTranscripts(ctx context.Context, stage, dataDir string, ids []string, dry bool, rep *ImportReport) error {
	var root *os.Root
	defer func() {
		if root != nil {
			_ = root.Close()
		}
	}()
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := id + TranscriptSuffix
		if !validTranscriptName(name) {
			continue
		}
		staged := filepath.Join(stage, TranscriptsTree, name)
		if fi, err := os.Lstat(staged); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return fmt.Errorf("archive.Import: staged %s: %w", name, err)
		} else if !fi.Mode().IsRegular() {
			continue
		}
		dir := filepath.Join(dataDir, TranscriptsTree)
		switch _, err := os.Lstat(filepath.Join(dir, name)); {
		case err == nil:
			continue // this disk holds a copy already: it stands
		case !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("archive.Import: %s/%s: %w", TranscriptsTree, name, err)
		}
		if dry {
			rep.Transcripts++
			continue
		}
		if root == nil {
			var err error
			if root, err = openCopiesDir(dir); err != nil {
				return err
			}
		}
		if err := installCopy(root, dir, staged, name); err != nil {
			return err
		}
		rep.Transcripts++
	}
	return nil
}

// openCopiesDir opens dataDir's transcripts/ as a root, making it (0700) when
// it is absent. A link or a file in its place is refused, as an extraction
// refuses one.
func openCopiesDir(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.Mkdir(dir, 0o700); err != nil {
			return nil, fmt.Errorf("archive.Import: create %s: %w", dir, err)
		}
	case err != nil:
		return nil, fmt.Errorf("archive.Import: %s: %w", dir, err)
	case info.Mode()&os.ModeSymlink != 0:
		return nil, fmt.Errorf("archive.Import: %w: %s is a symlink", ErrUnsafeEntry, dir)
	case !info.IsDir():
		return nil, fmt.Errorf("archive.Import: %w: %s is not a directory", ErrUnsafeEntry, dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("archive.Import: open %s: %w", dir, err)
	}
	return root, nil
}

// installCopy streams the staged copy into root under name.
func installCopy(root *os.Root, dir, staged, name string) error {
	in, err := os.Open(staged) //nolint:gosec // a copy this import staged in its own temp dir
	if err != nil {
		return fmt.Errorf("archive.Import: open staged %s: %w", name, err)
	}
	defer func() { _ = in.Close() }()
	ex := &extraction{dest: dir}
	if err := ex.writeCopy(root, name, in); err != nil {
		return fmt.Errorf("archive.Import: %w", err)
	}
	return nil
}

// srcColumnValues reads one column out of the staged snapshot.
func srcColumnValues(ctx context.Context, conn *sql.Conn, table, column string) ([]string, error) {
	rows, err := conn.QueryContext(ctx,
		fmt.Sprintf(`SELECT %s FROM src.%s`, quoteIdent(column), quoteIdent(table)))
	if err != nil {
		return nil, fmt.Errorf("archive.Import: read src.%s.%s: %w", table, column, err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("archive.Import: read src.%s.%s: %w", table, column, err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archive.Import: read src.%s.%s: %w", table, column, err)
	}
	return out, nil
}

// quoteIdent quotes a SQL identifier. Every identifier this package interpolates
// comes from its own constants or from sqlite_master, never from a caller, but
// interpolation without quoting is the habit that stops being safe the first
// time that changes.
func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
