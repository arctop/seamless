package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/agentguide"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/lifecycle"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

const maxDescriptionRunes = 150

// memoryWriteContentFields is what memory_write withholds from a caller that may
// write the target project but not read it: the dedup hint, which is a DIFFERENT
// memory's name and description. `updated` deliberately stays -- it reports what
// the caller's own write did (create vs. replace in place), and an agent that
// cannot tell it just overwrote existing knowledge is worse off than the name
// existence it reveals.
var memoryWriteContentFields = []string{"similar"}

func memoryWriteTool() mcp.Tool {
	return mcp.NewTool("memory_write", hintOverwrite(),
		mcp.WithDescription("Create or update a durable memory -- the compact knowledge a future session must not miss (a constraint, gotcha, decision, runbook). Long-form write-ups belong in notes_create; put the one-line lesson here. Writing an existing name updates it in place (its id is stable). On a new name, a semantically similar existing memory is reported as an advisory hint; the write still proceeds. The hint is withheld when the target project's content is fenced from you (see the withheld marker on the response) -- the write lands either way. Pass supersedes to replace a DIFFERENT, now-outdated memory: it is marked invalid and leaves every index (briefing, recall) but stays readable with a pointer here. If superseding fails, the new memory is still written and kept; the error says how to retry."),
		mcp.WithString("name", mcp.Required(), mcp.Description("kebab-case identifier, unique within the project")),
		mcp.WithString("kind", mcp.Required(), enumOf(core.MemoryKinds), mcp.Description("memory kind; "+agentguide.KindDiscriminator+"; "+agentguide.StageContract)),
		mcp.WithString("description", mcp.Required(), mcp.Description("one line, <=150 chars -- the only text shown in indexes")),
		mcp.WithString("body", mcp.Required(), mcp.Description("markdown body (aliases: content, text)")),
		mcp.WithString("project", mcp.Description(writeProjectArgDesc)),
		mcp.WithArray("tags", mcp.WithStringItems(), mcp.Description("tags, replacing all (a comma-separated string is also accepted); omit to leave an existing memory's tags untouched, and note an empty list reads as absent, not as a clear")),
		mcp.WithString("supersedes", mcp.Description("name of an existing memory this one replaces; that memory is marked superseded (invalid) and pointed here")),
		withTriggersParam(),
	)
}

func (s *Server) handleMemoryWrite(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name, err := memoryName(argString(req, "name"))
	if err != nil {
		return errResult("memory_write", err)
	}
	kindStr := argString(req, "kind")
	desc := argString(req, "description")
	body := argRaw(req, "body")

	if name == "" || kindStr == "" || desc == "" || strings.TrimSpace(body) == "" {
		return errResult("memory_write", errors.New("name, kind, description, and body are required"))
	}
	kind := core.MemoryKind(kindStr)
	if !kind.Valid() {
		return errResult("memory_write", fmt.Errorf("invalid kind %q", kindStr))
	}
	project, err := s.resolveWriteScope(ctx, argString(req, "project"), core.ItemKindMemory)
	if err != nil {
		return errResult("memory_write", err)
	}
	// Tool-time rules (triggers.go): checked whole before anything lands.
	triggers, setTriggers, err := s.triggersArg(ctx, req)
	if err != nil {
		return errResult("memory_write", err)
	}
	// Cap on a word boundary with a trailing ellipsis so the stored description
	// -- the only text shown in every index and briefing -- never ends mid-word.
	desc = core.TruncateWords(desc, maxDescriptionRunes)

	// A supersedes target is a by-name write too, and it is refused here, before
	// anything lands, when its name is a restricted account's project memory
	// shadowing a global rule and the call named no project (refuseShadowedWrite).
	// supersedeMemory judges it again after the write, for a rule written in
	// between. A malformed name is left to the paths below, which report it.
	explicitScope := argString(req, "project") != ""
	if target, terr := memoryName(argString(req, "supersedes")); terr == nil && target != "" && !explicitScope {
		old, ok, rerr := s.resolveMemory(ctx, project, target, true)
		if rerr != nil {
			return errResult("memory_write", rerr)
		}
		if ok {
			if serr := s.refuseShadowedWrite(ctx, old, false); serr != nil {
				return errResult("memory_write", fmt.Errorf("supersedes: %w", serr))
			}
		}
	}

	// The dedup hint stays OUTSIDE the mutation below, in both directions. It
	// costs an embedding round trip to a provider, so running it under the file's
	// lock would park every other writer of this memory behind a network call for
	// an advisory nicety; and it must describe the corpus as it stood BEFORE this
	// write, because files.WriteMemory embeds synchronously -- asked afterwards it
	// would happily offer the memory we just wrote as its own duplicate. That
	// leaves a lock-free probe as the only way to decide whether to spend it. The
	// probe may disagree with what the lock finds a moment later (a concurrent
	// create), which is why the hint is only reported when the authoritative
	// answer from inside the lock agrees the name was new.
	//
	// It sends the text out, so it comes after the screens, not before them: a
	// write whose text they would hold (a secret in its description) asks for no
	// hint, and what the screens found never reaches the provider.
	judge := s.newMemoryJudge(ctx, "memory_write")
	var similar *map[string]any
	if _, probed, perr := s.resolveMemory(ctx, project, name, false); perr != nil {
		return errResult("memory_write", perr)
	} else if !probed && !s.screensHold(judge, desc, body, argStrings(req, "tags")) {
		if hint, herr := s.cfg.Retrieve.DedupHint(ctx, project, name, desc); herr == nil && hint != nil {
			similar = &map[string]any{"name": hint.Name, "description": hint.Description, "score": hint.Score}
		}
	}

	now := time.Now().UTC()
	// Write screening, when on, judges the call before anything lands: a
	// supersede of a constraint (or, from a session marked as having read
	// outside text, of any briefing-injected kind) holds the WHOLE call, so the
	// old memory stays valid and in every briefing until the owner releases
	// both halves together. A restricted account's supersede of any
	// briefing-injected kind is held the same way, as its proposal. The target
	// is resolved here, ahead of the lock, only to judge; the supersede itself
	// still runs after the write as always.
	account := access.AccountOf(ctx)
	var supersedeTarget core.Memory
	if judge.active() {
		target, terr := memoryName(argString(req, "supersedes"))
		if terr != nil {
			return errResult("memory_write", terr)
		}
		if target != "" {
			if old, ok, rerr := s.resolveMemory(ctx, project, target, true); rerr != nil {
				return errResult("memory_write", rerr)
			} else if ok {
				// The fence the supersede would meet after the write is met here,
				// first: a hold must never turn a refused cross-scope supersede
				// into one the owner releases without seeing the refusal.
				if ferr := s.fenceWrite(ctx, old.Project); ferr != nil {
					return errResult("memory_write", ferr)
				}
				supersedeTarget = old
			}
		}
	}
	var written core.Memory
	var found bool
	// Resolve, read, build and write as one serialized step. Split apart, two
	// concurrent writers of the same name both saw the same starting file and the
	// second rename won: the first write's body, tags and star were gone with no
	// error anywhere, because the index upsert is keyed by id and the file is
	// replaced wholesale rather than merged. Mutate is not reentrant, but
	// WriteMemory takes no lock of its own, so calling it here is the intended
	// shape rather than a deadlock.
	err = s.cfg.Files.Mutate(ctx, files.MemoryRelPath(project, name), func(ctx context.Context) error {
		existing, ok, err := s.resolveMemory(ctx, project, name, false)
		if err != nil {
			return err
		}
		found = ok
		// Ahead of the judge, so a binding kind is refused here too rather than
		// filed as a proposal that would shadow on its promotion. found is the
		// answer under the lock: over a project memory already of this name, the
		// shadow is not new.
		if !found && account != "" {
			if serr := s.refuseGlobalShadow(ctx, project, name); serr != nil {
				return serr
			}
		}
		var replaced core.Memory // the file this write replaces, read under the lock (screening's base)

		// Account follows the content like Model, but with no "unknown" value to
		// fall back from: a new memory carries the writer's label. Over an existing
		// one, accountAfter decides below.
		mem := core.Memory{
			Kind: kind, Name: name, Description: desc, Project: project, Body: body,
			Updated: now, ValidFrom: now, SourceSession: s.boundSession(ctx),
			Model: s.boundSessionModel(ctx), Account: account,
		}
		if found {
			// Update in place: the ULID and creation provenance are identity and
			// must not change just because the content did.
			mem.ID = existing.ID
			mem.Created = existing.Created
			if !existing.ValidFrom.IsZero() {
				mem.ValidFrom = existing.ValidFrom
			}
			if existing.SourceSession != "" {
				mem.SourceSession = existing.SourceSession
			}
			// Model attribution follows the CONTENT, not creation: a rewrite is new
			// knowledge produced by the current model. Only an unknown current model
			// keeps the prior attribution -- never erase a known producer with "".
			if mem.Model == "" {
				mem.Model = existing.Model
			}
			// Curation the caller did not necessarily send. files.WriteMemory renders
			// the struct as-is and never merges with the file on disk, so every field
			// not carried forward here is erased from the frontmatter: a correction to
			// the body would silently untag a memory, unstar it out of its briefing
			// pin, and drop the unknown keys Extra exists to round-trip. Favorite and
			// Extra have no argument at all; tags carried forward here are what an
			// explicit tags argument overrides further down.
			mem.Tags = existing.Tags
			mem.Favorite = existing.Favorite
			// The index row carries tags and favorite but NOT Extra (core.Memory.Extra
			// is deliberately unmirrored), and frontmatter is the authority for stars
			// anyway, so the file is the real source for all three. This read is inside
			// the lock, which is what makes it the content the write is about to
			// replace rather than a snapshot something else has since moved on from.
			if existing.FilePath != "" {
				onDisk, rerr := s.cfg.Files.Store().ReadMemory(existing.FilePath)
				if rerr != nil {
					// A failed re-read REFUSES the write; it used to degrade to the index
					// values and carry on. Extra is the one field with no second copy
					// anywhere, so degrading rendered the file without the owner's unknown
					// frontmatter keys and destroyed them for good -- while reporting
					// success, which is the shape meta-rule 3 forbids. Serialized, this is
					// no longer a lost race but a real filesystem fault (the file moved,
					// vanished, or became unreadable out of band), so retrying once it
					// clears is the honest instruction. The warn is not a duplicate of the
					// returned error: the error reaches only the calling agent, and a
					// corpus file the daemon cannot read is the owner's to see.
					s.logger.Warn("mcp: memory_write frontmatter preservation",
						"name", name, "project", project, "error", rerr)
					return fmt.Errorf(
						"re-reading %s to preserve its frontmatter failed: %w -- refusing the write rather than dropping the unknown frontmatter keys only the file carries; retry once the file is readable",
						existing.FilePath, rerr)
				}
				mem.Tags, mem.Favorite, mem.Extra = onDisk.Tags, onDisk.Favorite, onDisk.Extra
				// Provenance stamps have no argument either, and no write removes one.
				mem.MayContain = onDisk.MayContain
				// A memory's triggers live in its file whether tool-time rules are
				// on or off: a rewrite keeps them unless a triggers argument
				// replaces them below.
				mem.Triggers = onDisk.Triggers
				replaced = onDisk
			}
			// This write replaces the body and the description, so a restricted
			// account's stamps its label. The owner's clears one only when both are
			// new text: a description resent as it was is still the account's line
			// on every index (accountAfter, textOwned).
			prior := existing
			if replaced.ID != "" {
				prior = replaced
			}
			mem.Account = accountAfter(prior.Account, account, true,
				textOwned(prior.Body, body, true) && textOwned(prior.Description, desc, true))
			mem.Favorite = starAfter(mem.Favorite, account, true)
		} else {
			id, err := core.NewID()
			if err != nil {
				return err
			}
			mem.ID = id
			mem.Created = now
		}
		// Deliberate re-tagging, replacing the whole set. The argPresent guard is the
		// entire contract: a bare `mem.Tags = argStrings(...)` would clear the tags of
		// every caller that omits the argument, which is precisely the silent erasure
		// the preservation above exists to prevent. validateMiddleware drops an empty
		// array as "absent", so clearing tags is deliberately not expressible here --
		// same as notes_update, and the parameter description says so.
		if argPresent(req, "tags") {
			mem.Tags = argStrings(req, "tags")
		}
		if setTriggers {
			mem.Triggers = triggers
		}
		// Before the judge, so a held write holds its stamps too.
		stampMemory(ctx, &mem)

		if judge.active() {
			if herr := s.judgeMemoryWrite(ctx, judge, mem, replaced, supersedeTarget); herr != nil {
				return herr
			}
		}
		w, werr := s.cfg.Files.WriteMemory(ctx, mem)
		if werr != nil {
			return werr
		}
		written = w
		return nil
	})
	if held, ok := asHeld(err); ok {
		if judge.screen {
			s.recordScreened(ctx, "memory_write", core.ItemKindMemory, held.hold.ItemID, project, judge.session, kind, judge.jd)
		}
		return heldAnswer(held.hold, map[string]any{"id": held.hold.ItemID, "name": name, "project": project, "updated": found})
	}
	if err != nil {
		if errors.Is(err, files.ErrPathOccupied) {
			return errResult("memory_write", fmt.Errorf(
				"name %q is still held by a superseded or archived memory (%w) -- free it with memory_delete or pick a different name", name, err))
		}
		return errResult("memory_write", err)
	}
	if judge.screen {
		s.recordScreened(ctx, "memory_write", core.ItemKindMemory, written.ID, project, judge.session, kind, judge.jd)
	}
	s.record(ctx, core.EventMemoryWritten, s.boundSession(ctx), project, written.ID,
		map[string]any{"name": name, "kind": kindStr, "updated": found})

	resp := map[string]any{"id": written.ID, "name": name, "project": project, "updated": found}
	// The probe that earned the hint ran before the lock; report it only if the
	// serialized answer still says this was a create, so a write that raced a
	// concurrent create of the same name does not present a stale "similar".
	if similar != nil && !found {
		resp["similar"] = *similar
	}
	if hint := stageHeaderHint(kind, body); hint != "" {
		resp["stage_hint"] = hint
	}
	if note := s.triggersNote(ctx, written); note != "" {
		resp["triggers_note"] = note
	}
	// Canonicalized like every other name, so `supersedes: "My Old Note"`
	// resolves to the same memory `memory_write name: "my-old-note"` created.
	supersedes, serr := memoryName(argString(req, "supersedes"))
	if serr != nil {
		return errResult("memory_write", serr)
	}
	if supersedes != "" {
		superseded, oldStamps, serr := s.supersedeMemoryStamps(ctx, project, supersedes, written, explicitScope, now)
		if serr != nil {
			// Partial failure: the new memory is kept -- its content is valid
			// knowledge, an update-in-place has no previous body to restore, and
			// re-writing the same name is a lossless in-place update, so fixing
			// the target and retrying is safe. But the supersession did NOT
			// happen, so this must be an explicit tool error: an error field
			// embedded in a success payload reads as success, and the agent
			// would leave the old memory live alongside its replacement.
			return errResult("memory_write", fmt.Errorf(
				"memory %q written and kept (id %s), but superseding %q failed: %w -- %q is STILL ACTIVE; fix the supersedes target and retry (re-writing %q updates it in place)",
				name, written.ID, supersedes, serr, supersedes, name))
		}
		if superseded != "" {
			resp["superseded"] = superseded
		}
		// The replacement carries the union of both memories' stamps: what the
		// old memory may have held from a fenced project may be in what
		// replaced it.
		if _, uerr := lifecycle.UnionStamps(ctx, s.cfg.Files, written, oldStamps); uerr != nil {
			return errResult("memory_write", stampFailed(fmt.Sprintf("memory %q written (id %s) and %q superseded", name, written.ID, supersedes), uerr))
		}
	}
	// The dedup hint is another project's memory: its name, its description --
	// the one line every index shows -- and how close the two are. A confidential
	// project takes writes from outside, so without this an outsider could write
	// throwaway memories into it and harvest the descriptions of what is already
	// there, one probe per write. The rest of the payload is the caller's own
	// input plus the id it just minted, so only the hint is withheld.
	return jsonResult(s.withholdContent(ctx, project, resp, memoryWriteContentFields))
}

// supersedeMemory marks the memory named target (in project, falling back to
// global) as superseded by replacement. It returns the superseded memory's name
// (project-qualified) on success, "" when the target IS the replacement (an
// in-place update, nothing to supersede), or an error the caller surfaces as a
// tool error (the write itself is kept). A target already superseded by this
// same replacement reports success, so retrying a memory_write whose supersede
// already landed stays idempotent. explicit is whether the call passed
// project=: without it, a target whose name a restricted account's project
// memory shares with a global rule is refused (refuseShadowedWrite).
func (s *Server) supersedeMemory(ctx context.Context, project, target string, replacement core.Memory, explicit bool, now time.Time) (string, error) {
	ref, _, err := s.supersedeMemoryStamps(ctx, project, target, replacement, explicit, now)
	return ref, err
}

// supersedeMemoryStamps is supersedeMemory, also returning the superseded
// memory's provenance stamps, which the replacement unions into its own
// (lifecycle.UnionStamps) -- for a retried call too, whose earlier union may
// not have landed.
func (s *Server) supersedeMemoryStamps(ctx context.Context, project, target string, replacement core.Memory, explicit bool, now time.Time) (string, []core.Stamp, error) {
	old, found, err := s.resolveMemory(ctx, project, target, true)
	if err != nil {
		return "", nil, err
	}
	if found {
		if err := s.refuseShadowedWrite(ctx, old, explicit); err != nil {
			return "", nil, err
		}
	}
	if !found {
		// The active index missed: either the name is wrong, or the target is
		// already invalid. Already superseded by this exact replacement is the
		// goal state (a retried call), not a failure.
		prev, ok, perr := s.resolveSupersededMemory(ctx, project, target)
		if perr != nil {
			return "", nil, perr
		}
		if ok && prev.SupersededBy == replacement.ID {
			// Its stamps are the file's (an index row carries none), for a
			// retry whose earlier union did not land.
			full, rerr := s.cfg.Files.Store().ReadMemory(prev.FilePath)
			if rerr != nil {
				return "", nil, rerr
			}
			return lifecycle.MemoryRef(prev.Project, prev.Name), full.MayContain, nil
		}
		if ok {
			return "", nil, fmt.Errorf("memory %q is already superseded or archived", target)
		}
		return "", nil, fmt.Errorf("no memory named %q to supersede", target)
	}
	if old.ID == replacement.ID {
		return "", nil, nil // same memory: an in-place update, not a supersession
	}
	// resolveMemory falls back to global, so the target can sit outside the
	// caller's project -- and superseding it is a write there: Supersede rewrites
	// the old file with a tombstone naming the replacement's project and memory,
	// which is a fenced project's vocabulary landing in a scope every project
	// reads.
	if err := s.fenceWrite(ctx, old.Project); err != nil {
		return "", nil, err
	}
	// A restricted account's supersede of a briefing-injected kind is filed as a
	// proposal before the write (memory_write judges the target it resolves
	// ahead of the lock). Meeting one here means the target changed kind, or
	// appeared, after that judgment: refuse rather than retire it unheld.
	if access.AccountOf(ctx) != "" && screening.IsBriefingKind(old.Kind) {
		return "", nil, errSupersedeIsProposal(target, old.Kind)
	}
	// Index rows carry no body; read the file so the tombstone appends to the
	// real content rather than truncating it. Read and rewrite are one serialized
	// step because Supersede renders the WHOLE file from what this read returned:
	// a memory_append landing between the two would be silently undone by the
	// tombstone write, and losing content while marking a memory invalid is
	// exactly the case where the record must stay complete. Mutate is generic
	// rather than MutateMemory because Supersede owns the write itself.
	var updated core.Memory
	if err := s.cfg.Files.Mutate(ctx, old.FilePath, func(ctx context.Context) error {
		full, rerr := s.cfg.Files.Store().ReadMemory(old.FilePath)
		if rerr != nil {
			return rerr
		}
		u, serr := lifecycle.Supersede(ctx, s.cfg.Files, full, replacement, now)
		if serr != nil {
			return serr
		}
		updated = u
		return nil
	}); err != nil {
		return "", nil, err
	}
	s.record(ctx, core.EventMemorySuperseded, s.boundSession(ctx), updated.Project, updated.ID,
		map[string]any{"name": updated.Name, "superseded_by": replacement.ID})
	return lifecycle.MemoryRef(updated.Project, updated.Name), updated.MayContain, nil
}

func memoryAppendTool() mcp.Tool {
	return mcp.NewTool("memory_append", hintAdd(),
		mcp.WithDescription("Append markdown to an existing memory's body. The memory keeps its id. To create a new memory, use memory_write."),
		mcp.WithString("name", mcp.Required(), mcp.Description("memory name")),
		mcp.WithString("body", mcp.Required(), mcp.Description("markdown to append (aliases: content, text)")),
		mcp.WithString("project", mcp.Description("project slug; defaults to the bound/ambient session's project, then global. Pass project=global to target a global memory.")),
	)
}

func (s *Server) handleMemoryAppend(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name, err := memoryName(argString(req, "name"))
	if err != nil {
		return errResult("memory_append", err)
	}
	content := argRaw(req, "body")
	if name == "" || strings.TrimSpace(content) == "" {
		return errResult("memory_append", errors.New("name and a non-empty body are required (body aliases: content, text)"))
	}
	project, err := s.resolveReadScope(ctx, argString(req, "project"))
	if err != nil {
		return errResult("memory_append", err)
	}
	// Look up in the project scope, falling back to global (as memory_read does)
	// so an append does not miss a global memory the session is scoped to.
	idx, found, err := s.resolveMemory(ctx, project, name, true)
	if err != nil {
		return errResult("memory_append", err)
	}
	if !found {
		return errResult("memory_append", s.scopedNotFound(ctx, "memory", project, name,
			memoryAppendMissHelp, memoryAppendMissHelpSealed))
	}
	if err := s.refuseShadowedWrite(ctx, idx, argString(req, "project") != ""); err != nil {
		return errResult("memory_append", err)
	}
	// The lookup falls back to the global scope, so the memory this append is
	// about to rewrite may sit outside the caller's project -- and an append is a
	// durable write, so it is judged as one against the scope it actually landed
	// in, not the scope that was searched.
	if err := s.fenceWrite(ctx, idx.Project); err != nil {
		return errResult("memory_append", err)
	}
	// Read the full memory (index rows have no body) and append, both under the
	// file's lock. An append is the read-modify-write most likely to be raced --
	// two agents adding findings to the same memory is the normal case, not the
	// pathological one -- and unserialized both read the same starting body and
	// the second rename kept only its own addition.
	judge := s.newMemoryJudge(ctx, "memory_append")
	mem, err := s.cfg.Files.MutateMemory(ctx, idx.FilePath, func(ctx context.Context, cur core.Memory) (core.Memory, error) {
		before := cur
		cur.Body = strings.TrimRight(cur.Body, "\n") + "\n" + content + "\n"
		cur.Updated = time.Now().UTC()
		// Any body change re-stamps the model, the same rule memory_write follows on
		// a rewrite: the appended prose was produced by the model appending it, and
		// leaving the old value credits a model that never wrote those lines. An
		// unknown current model keeps the prior attribution -- never erase a known
		// producer with "". SourceSession is deliberately untouched: it records who
		// created the memory, and a create happens once.
		if model := s.boundSessionModel(ctx); model != "" {
			cur.Model = model
		}
		// The account label follows the body too, except that an append keeps
		// every word already there: a restricted account's append stamps its
		// label, and the owner's never clears one (accountAfter).
		cur.Account = accountAfter(cur.Account, judge.account, true, false)
		cur.Favorite = starAfter(cur.Favorite, judge.account, true)
		stampMemory(ctx, &cur)
		// A restricted account's append to a briefing-injected kind -- its own
		// promoted constraint included -- changes binding text: a proposal.
		if judge.active() {
			if herr := s.judgeMemoryWrite(ctx, judge, cur, before, core.Memory{}); herr != nil {
				return core.Memory{}, herr
			}
		}
		return cur, nil
	})
	if held, ok := asHeld(err); ok {
		if judge.screen {
			s.recordScreened(ctx, "memory_append", core.ItemKindMemory, held.hold.ItemID, held.hold.Project, judge.session,
				held.hold.MemoryKind, judge.jd)
		}
		return heldAnswer(held.hold, map[string]any{"id": held.hold.ItemID, "name": name})
	}
	if err != nil {
		return errResult("memory_append", err)
	}
	if judge.screen {
		s.recordScreened(ctx, "memory_append", core.ItemKindMemory, mem.ID, mem.Project, judge.session, mem.Kind, judge.jd)
	}
	s.record(ctx, core.EventMemoryWritten, s.boundSession(ctx), mem.Project, mem.ID,
		map[string]any{"name": name, "appended": true})
	resp := map[string]any{"id": mem.ID, "name": name, "status": "appended"}
	// Parsed AFTER the append: if the added lines landed a valid header inside
	// the parse window the stage is fixed and no hint fires; if the stage is
	// still headerless, appending was the wrong tool for a status change.
	if hint := stageHeaderHint(mem.Kind, mem.Body); hint != "" {
		resp["stage_hint"] = hint
	}
	return jsonResult(resp)
}

// stageHeaderHint returns the non-blocking advisory for a stage body whose
// Status header is missing or unrecognized. The write always proceeds -- the
// stage just renders as status unknown and ages out of the briefing instead of
// pinning -- and the hint teaches the header contract while the writing agent
// still has the context to fix the body in-session.
func stageHeaderHint(kind core.MemoryKind, body string) string {
	if kind != core.KindStage {
		return ""
	}
	status, _ := core.ParseStageHeader(body)
	if core.StageStatusLive(status) || status == core.StageStatusDone {
		return ""
	}
	problem := "stage body has no parseable Status header, so the briefing shows it as status unknown and ages it out"
	if status != "" {
		problem = fmt.Sprintf("stage body has unrecognized Status value %q, so the briefing shows it as status unknown and ages it out", status)
	}
	return problem + "; " + agentguide.StageContract
}

func memoryReadTool() mcp.Tool {
	return mcp.NewTool("memory_read", hintRead(),
		mcp.WithDescription("Read a memory by name within the current project (falling back to a global memory of the same name), or directly by id. It reads Seamless memories only -- "+clientMemoryNote+"."),
		mcp.WithString("name", mcp.Description("memory name; pass exactly one of name or id")),
		mcp.WithString("project", mcp.Description("project slug; defaults to the bound session's project")),
		mcp.WithString("id", mcp.Description("memory id (ULID), as carried by events, recall results, and gardener proposals; bypasses name/project resolution")),
	)
}

func (s *Server) handleMemoryRead(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id := argString(req, "id")
	rawName := argString(req, "name")
	if id != "" && rawName != "" {
		return errResult("memory_read", errors.New("pass exactly one of name or id"))
	}
	var idx core.Memory
	// The other memory of the read's name, when a restricted account's project
	// memory and a global rule share it (resolveReadShadow): the one passed
	// over, or the rule an explicit project read answered beside.
	var shadow readShadow
	if id != "" {
		m, found, err := store.MemoryByID(ctx, s.cfg.DB, id)
		if err != nil {
			return errResult("memory_read", err)
		}
		if !found || hiddenByID(ctx, m.Project) {
			return errResult("memory_read", fmt.Errorf("no memory with id %q; use recall to search by text, or memory_read name=<name>", id))
		}
		// A ULID is globally unique, so this lookup resolves no scope and would
		// otherwise hand any caller any project's memory. The check is post-load
		// because the row is what names the project to judge -- nothing of it
		// reaches the caller before the fence answers.
		if err := s.fenceRead(ctx, m.Project); err != nil {
			return errResult("memory_read", err)
		}
		idx = m
	} else {
		name, err := memoryName(rawName)
		if err != nil {
			return errResult("memory_read", err)
		}
		if name == "" {
			return errResult("memory_read", errors.New("name or id is required (memory_read reads one memory by exact name or ULID; to search text use recall)"))
		}
		project, err := s.resolveReadScope(ctx, argString(req, "project"))
		if err != nil {
			return errResult("memory_read", err)
		}
		var found bool
		idx, found, err = s.resolveMemory(ctx, project, name, true)
		if err != nil {
			return errResult("memory_read", err)
		}
		if found {
			idx, shadow, err = s.resolveReadShadow(ctx, idx, argString(req, "project") != "")
			if err != nil {
				return errResult("memory_read", err)
			}
		}
		if !found {
			// The active lookup missed; a superseded memory (excluded from the
			// active index) is still readable, returned with a warning pointing at
			// its replacement so the agent reads the current knowledge instead.
			idx, found, err = s.resolveSupersededMemory(ctx, project, name)
			if err != nil {
				return errResult("memory_read", err)
			}
			if !found {
				return errResult("memory_read", s.memoryReadMiss(ctx, project, name))
			}
		}
	}
	mem, err := s.cfg.Files.Store().ReadMemory(idx.FilePath)
	if err != nil {
		return errResult("memory_read", err)
	}
	// Carry index-only lifecycle fields onto the file-parsed memory for the response.
	mem.InvalidAt, mem.SupersededBy = idx.InvalidAt, idx.SupersededBy
	// First reuse reads the history this read is about to join, so it runs
	// before the read is recorded (markFirstReuse).
	s.markFirstReuse(ctx, mem)
	s.record(ctx, core.EventMemoryRead, s.boundSession(ctx), mem.Project, mem.ID, map[string]any{"name": mem.Name})

	// content_hash is the ETag half of the expect_hash precondition: without it
	// there is no way for an agent to say "write only if nothing moved since I
	// read this", so the precondition is inert. It is the caller's own handle on
	// the item it just read -- a digest of bytes it already holds -- not authored
	// content, so it is never a candidate for withholding.
	out := map[string]any{
		"id": mem.ID, "kind": string(mem.Kind), "name": mem.Name,
		"description": mem.Description, "project": mem.Project, "body": mem.Body,
		"tags": mem.Tags, "source_session": mem.SourceSession,
		"content_hash": mem.ContentHash,
	}
	if mem.Model != "" {
		out["model"] = mem.Model
	}
	// The restricted account that wrote the current content; the owner's own
	// memories carry none, so their output is what it always was.
	if mem.Account != "" {
		out["account"] = mem.Account
	}
	if mem.Favorite {
		out["favorite"] = true
	}
	// The file's stamps: which fenced projects' content this memory may hold.
	putStamps(ctx, out, mem.MayContain, mem.Project)
	// Its triggers, while tool-time rules are on (triggers.go).
	s.putTriggers(ctx, out, mem)
	shadow.render(out)
	if !mem.Active() {
		warning, fenced := s.supersededWarning(ctx, mem)
		out["warning"] = warning
		// The body's tombstone line names the replacement as well; the file keeps it.
		if fenced {
			out["body"] = lifecycle.WithoutTombstone(mem.Body, mem.SupersededBy)
		}
	}
	// Write screening, when on: who stands behind this content -- the owner,
	// or an agent and which session -- read the same way the briefing marks it.
	if s.screeningOn(ctx) && s.cfg.Retrieve != nil {
		p := s.cfg.Retrieve.MemoryProvenance(ctx, []core.Memory{mem})[mem.ID]
		out["provenance"] = p.Label()
		if p.Session != "" {
			out["written_by_session"] = p.Session
		}
	}
	return jsonResult(out)
}

// readShadow is the pair a by-name memory_read found sharing one name: a
// restricted account's project memory and the live global rule of a
// briefing-injected kind it would shadow (retrieve.ShadowedRule). explicit
// says which one the read answered with. The zero value is a read that found
// no such pair, and renders nothing.
type readShadow struct {
	passed   core.Memory // the restricted account's project memory
	rule     core.Memory // the global rule of the same name
	explicit bool        // the read named the project: it answered with passed
}

// resolveReadShadow applies the shadow rule to memory_read's by-name answer
// idx, once resolveMemory found it. A restricted account's project memory
// whose name is a live global rule of a briefing-injected kind does not answer
// in the rule's place: the read answers with the rule, and the response points
// at the project memory by id (readShadow.render).
//
// explicit is whether the call passed project=. A read that names the project
// asked for that scope's memory, so it keeps answering with it, labeled with
// its account as always, and is pointed at the rule instead. That is the least
// surprising split: the agents a briefing sends to read a rule pass a bare
// name (the briefing's "memory_read name=<name>"), and a scope the caller
// named is the one every by-name tool answers from (the miss help offers
// project=<slug> and project=global as the way to choose). project=global
// answers with the global memory before this is reached, and a read by id
// resolves no name. A caller that may not read the global scope (a sealed
// session) keeps the project memory with no pointer: the rule is not its to
// read.
//
// The check costs nothing for the owner's memories and on an install without
// restricted accounts: it starts only for a project memory that carries an
// account.
func (s *Server) resolveReadShadow(ctx context.Context, idx core.Memory, explicit bool) (core.Memory, readShadow, error) {
	if idx.Project == "" || idx.Account == "" {
		return idx, readShadow{}, nil
	}
	global, err := s.canReadGlobal(ctx)
	if err != nil || !global {
		return idx, readShadow{}, err
	}
	rule, ok, err := retrieve.ShadowedRule(ctx, s.cfg.DB, idx)
	if err != nil || !ok {
		return idx, readShadow{}, err
	}
	sh := readShadow{passed: idx, rule: rule, explicit: explicit}
	if explicit {
		return idx, sh, nil
	}
	return rule, sh, nil
}

// refuseShadowedWrite refuses a by-name write whose call named no scope when
// the name it resolved, idx, is a restricted account's project memory that a
// live global rule of a briefing-injected kind shares (resolveReadShadow).
// Reads answer such a name with the rule, while the write's lookup finds the
// project memory first, so an agent the briefing sent to the rule would
// append to, edit, star, delete or supersede the account's memory in its
// place. Neither target is safe to guess, so nothing is written and the error
// names both and asks for the scope. A call that passed project= chose its
// scope and proceeds as before, and so does a caller that may not read the
// global scope (the rule is not its to name). explicit is whether the call
// passed project=.
func (s *Server) refuseShadowedWrite(ctx context.Context, idx core.Memory, explicit bool) error {
	if explicit {
		return nil
	}
	_, sh, err := s.resolveReadShadow(ctx, idx, false)
	if err != nil || sh.passed.ID == "" {
		return err
	}
	return fmt.Errorf("the name %s is two memories: project %s's (id %s, %s) and a global %s (id %s); a restricted "+
		"account's project memory does not stand in for a global rule, so a write by that name must say which it "+
		"means -- nothing was written; pass project=%s for the project memory, or project=global for the global %s",
		sh.passed.Name, sh.passed.Project, sh.passed.ID, retrieve.AccountLabel(sh.passed.Account),
		sh.rule.Kind, sh.rule.ID, sh.passed.Project, sh.rule.Kind)
}

// render adds the pointer at the memory the read did not answer with:
// project_memory when the rule answered, global_memory when an explicit
// project read answered with the account's memory. Each carries the other
// memory's id and a sentence saying how to read it.
func (r readShadow) render(out map[string]any) {
	if r.passed.ID == "" {
		return
	}
	if r.explicit {
		out["global_memory"] = map[string]any{
			"id": r.rule.ID, "kind": string(r.rule.Kind),
			"note": fmt.Sprintf("a global %s named %s also exists, and a by-name read that names no project answers "+
				"with it rather than with this project memory (%s); read it with memory_read name=%s project=global",
				r.rule.Kind, r.rule.Name, retrieve.AccountLabel(r.passed.Account), r.rule.Name),
		}
		return
	}
	out["project_memory"] = map[string]any{
		"id": r.passed.ID, "project": r.passed.Project, "account": r.passed.Account,
		"note": fmt.Sprintf("project %s also has a memory named %s (%s); a restricted account's project memory does "+
			"not answer by-name reads in place of a global %s, so this answer is the global one -- read the project "+
			"memory with memory_read id=%s", r.passed.Project, r.passed.Name, retrieve.AccountLabel(r.passed.Account),
			r.rule.Kind, r.passed.ID),
	}
}

// resolveSupersededMemory finds a superseded (invalid) memory by (project, name),
// falling back to the global scope, for memory_read's warning path. The fallback
// is fenced exactly like the active one: an invalid memory is still the global
// scope's content, so a sealed session must not reach it here either.
func (s *Server) resolveSupersededMemory(ctx context.Context, project, name string) (core.Memory, bool, error) {
	m, ok, err := store.MemoryByNameIncludingInvalid(ctx, s.cfg.DB, project, name)
	if err != nil || ok {
		return m, ok, err
	}
	if project != "" {
		global, gerr := s.canReadGlobal(ctx)
		if gerr != nil {
			return core.Memory{}, false, gerr
		}
		if global {
			return store.MemoryByNameIncludingInvalid(ctx, s.cfg.DB, "", name)
		}
	}
	return core.Memory{}, false, nil
}

// supersededWarning renders the read warning for an invalid memory, naming the
// replacement when superseded_by resolves to a known memory the caller may read.
// fenced reports that it may not: a superseded memory stays readable where its
// replacement may not be, so the answer then carries none of the replacement's
// project, name or id, and the caller drops the body's tombstone line too. A
// replacement that cannot be looked up, or that was since deleted (no row is
// left to name its project), counts as fenced, since nothing can say it is not.
// The fence is a filter here, so it files no request and records no refusal.
func (s *Server) supersededWarning(ctx context.Context, mem core.Memory) (warning string, fenced bool) {
	when := ""
	if mem.InvalidAt != nil {
		when = " on " + mem.InvalidAt.Format("2006-01-02")
	}
	if mem.SupersededBy == "" {
		return fmt.Sprintf("archived%s; this memory is no longer active", when), false
	}
	unreachable := fmt.Sprintf("superseded%s; the replacement is not reachable from here", when)
	repl, ok, err := store.MemoryByID(ctx, s.cfg.DB, mem.SupersededBy)
	if err != nil {
		s.logger.Warn("mcp: superseded memory's replacement", "id", mem.ID, "error", err)
		return unreachable, true
	}
	if !ok || s.fenceReadQuiet(access.WithLockRequester(ctx, nil), repl.Project) != nil {
		return unreachable, true
	}
	return fmt.Sprintf("superseded by %s%s; read that instead",
		lifecycle.MemoryRef(repl.Project, repl.Name), when), false
}

func memoryDeleteTool() mcp.Tool {
	return mcp.NewTool("memory_delete", hintOverwrite(),
		mcp.WithDescription("Delete a memory by name: the markdown file leaves the disk and its index row goes with it, with no provenance and no pointer left behind. Prefer nearly anything else. To replace knowledge that turned out to be wrong, use memory_write with supersedes -- the old memory drops out of every index (briefings, recall) but stays readable, pointing at what replaced it, which is how a later reader learns the thing was reconsidered rather than that it was never believed. To retire something merely stale, leave it for the gardener's archive proposal. Reserve deletion for memories written by mistake: a duplicate, a test, a write into the wrong project."),
		mcp.WithString("name", mcp.Required(), mcp.Description("memory name")),
		mcp.WithString("project", mcp.Description("project slug; defaults to the bound session's project")),
	)
}

func (s *Server) handleMemoryDelete(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name, err := memoryName(argString(req, "name"))
	if err != nil {
		return errResult("memory_delete", err)
	}
	if name == "" {
		return errResult("memory_delete", errors.New("name is required"))
	}
	project, err := s.resolveReadScope(ctx, argString(req, "project"))
	if err != nil {
		return errResult("memory_delete", err)
	}
	idx, found, err := s.resolveMemory(ctx, project, name, true)
	if err != nil {
		return errResult("memory_delete", err)
	}
	if !found {
		return errResult("memory_delete", s.scopedNotFound(ctx, "memory", project, name, "", ""))
	}
	if err := s.refuseShadowedWrite(ctx, idx, argString(req, "project") != ""); err != nil {
		return errResult("memory_delete", err)
	}
	// Same reason as memory_append: the global fallback can land this delete on a
	// memory outside the caller's project, and a delete is the least recoverable
	// write there is.
	if err := s.fenceWrite(ctx, idx.Project); err != nil {
		return errResult("memory_delete", err)
	}
	// Write screening, when on: deleting a constraint -- or, from a session
	// marked as having read outside text, any briefing-injected kind -- is held,
	// and the memory stays exactly where it is until the owner releases it. A
	// restricted account's delete of any briefing-injected kind is held the same
	// way, screening on or off, as its proposal; both fold into one hold.
	screen := s.screeningOn(ctx)
	account := access.AccountOf(ctx)
	propose := account != "" && screening.IsBriefingKind(idx.Kind)
	if propose && s.cfg.Screening == nil {
		return errResult("memory_delete", errNoProposalQueue)
	}
	if screen || propose {
		session := s.boundSession(ctx)
		var reasons []screening.Code
		if screen {
			if idx.Kind == core.KindConstraint {
				reasons = append(reasons, screening.ReasonConstraintDelete)
			}
			if screening.IsBriefingKind(idx.Kind) && s.sessionTainted(ctx, session) {
				reasons = append(reasons, screening.ReasonTaintedSession)
			}
			if screening.IsBriefingKind(idx.Kind) && s.cfg.Screening.LockdownOn(ctx) {
				reasons = append(reasons, screening.ReasonLockdown)
			}
		}
		detail := map[string]string{"path": idx.FilePath}
		if propose {
			reasons = proposalReasons(reasons)
			detail[screening.DetailAccount] = account
		}
		if len(reasons) > 0 {
			h, herr := s.cfg.Screening.Hold(ctx, store.HeldWrite{
				Op: store.HeldOpDelete, Tool: "memory_delete", ItemKind: core.ItemKindMemory, ItemID: idx.ID,
				Project: idx.Project, Name: idx.Name, MemoryKind: idx.Kind, SessionID: session,
				Reasons: screening.Strings(reasons), BaseHash: idx.ContentHash,
				Detail: detail,
			})
			if herr != nil {
				return errResult("memory_delete", herr)
			}
			return heldAnswer(h, map[string]any{"id": idx.ID, "name": name, "project": idx.Project})
		}
	}
	if err := s.cfg.Files.Remove(ctx, idx.FilePath); err != nil {
		return errResult("memory_delete", err)
	}
	s.record(ctx, core.EventMemoryArchived, s.boundSession(ctx), idx.Project, idx.ID, map[string]any{"name": name})
	// project names the scope actually deleted from: the lookup falls back to the
	// global scope, so a delete aimed at a project can land on a global memory --
	// the response must say so rather than implying the project-scoped one.
	return jsonResult(map[string]any{"status": "deleted", "id": idx.ID, "name": name, "project": idx.Project})
}

// clientMemoryNote is the boundary between Seamless memories and the agent
// client's own file-based memory. Claude Code injects its MEMORY.md index of
// local memory files at session start, and agents read a name out of that index
// and asked memory_read for it -- four of the five misses behind a gardener
// recurring-error task (2026-10). The tool description and the miss tail render
// the same string so the two cannot drift.
const clientMemoryNote = "a name listed in your client's own MEMORY.md (Claude Code's file-based auto-memory) is a local file, not a Seamless memory: open it with your file tools"

// The by-name miss tails, paired: the plain form, and the same advice with the
// global scope struck out for a session that cannot reach it.
const (
	memoryReadMissHelp       = "; check the name, pass project=<slug> or project=global, read by id=<ULID>, or use recall to search by text; " + clientMemoryNote
	memoryReadMissHelpSealed = "; check the name, read by id=<ULID>, or use recall to search by text; " + clientMemoryNote

	memoryAppendMissHelp       = "; create it first with memory_write, or pass project=<slug> / project=global"
	memoryAppendMissHelpSealed = "; create it first with memory_write"
)

// scopedNotFound builds a "no such item" error that names the scope actually
// searched and the remedies that exist for THIS caller, so the agent can tell a
// wrong-project mistake from a wrong-name one.
//
// help is the tool's usual tail; sealedHelp is the same advice minus the global
// scope. Both halves are conditional because a sealed session's by-name lookup
// never reaches global and its project=global is refused outright: "(also
// searched global)" would be untrue, and "pass project=global" would name an
// escape hatch the same fence closes. Guidance and behavior land together
// (write-scope-registers-the-project-it-names), here on the read side.
func (s *Server) scopedNotFound(ctx context.Context, kind, project, name, help, sealedHelp string) error {
	if project == "" {
		return fmt.Errorf("no %s named %q in the global scope%s", kind, name, help)
	}
	global, err := s.canReadGlobal(ctx)
	if err != nil {
		// The miss is already decided, and a wrong claim about what was searched
		// would be a fake result, so the message says less rather than something
		// untrue (the ambientFenceErr degradation, applied here).
		s.logger.Warn("mcp: by-name miss fence state", "project", project, "error", err)
		return fmt.Errorf("no %s named %q in project %q%s", kind, name, project, help)
	}
	if !global {
		return fmt.Errorf("no %s named %q in project %q; this session is %s, so the global scope is not searched%s",
			kind, name, project, core.IsolationSealed, sealedHelp)
	}
	return fmt.Errorf("no %s named %q in project %q (also searched global)%s", kind, name, project, help)
}

// memoryReadMiss explains a by-name memory_read miss. When the name is an active
// memory in other projects this caller may read, the agent knew the memory but
// not its scope, so the tail names those projects instead of the generic advice.
// Failing that, a name close to one the caller may read is offered
// (nearestMemoryHint) ahead of the generic advice.
func (s *Server) memoryReadMiss(ctx context.Context, project, name string) error {
	scopes, err := store.ProjectsWithMemoryNamed(ctx, s.cfg.DB, name)
	var elsewhere []string
	if err == nil {
		elsewhere, err = s.readableElsewhere(ctx, project, scopes)
	}
	if err != nil {
		// The miss is already decided; a failed hint lookup must not turn it into
		// a different error, so the tail falls back to the generic advice.
		s.logger.Warn("mcp: memory_read miss hint", "name", name, "error", err)
	}
	if len(elsewhere) == 0 {
		near, err := s.nearestMemoryHint(ctx, project, name)
		if err != nil {
			// The same degradation: the generic advice alone, never another error.
			s.logger.Warn("mcp: memory_read nearest-name hint", "name", name, "error", err)
			near = ""
		}
		return s.scopedNotFound(ctx, "memory", project, name, near+memoryReadMissHelp, near+memoryReadMissHelpSealed)
	}
	help := elsewhereHelp(elsewhere)
	return s.scopedNotFound(ctx, "memory", project, name, help, help)
}

// nearestMemoryHint is the miss tail offering the active memory whose name is
// closest to a missed one, among the scopes this caller may read, or "" when
// none is close enough. Agents carry memory names in prose no tool checks: a
// global runbook's bracketed [headless-chrome-wakes-owner-googleupdater], for
// arctop-ops's headless-chrome-wakes-google-updater, missed in four sessions
// (the gardener's recurring memory_read error 01M8M99KDJ1PAW2BX39636AGMN). A
// name a word or a hyphen off is the common miss, and "check the name" alone
// leaves the agent nothing to check it against.
//
// Names are compared with their hyphens taken out, so "googleupdater" and
// "google-updater" are one word, by edit distance within nearNameLimit. The
// nearest wins; ties go to the scope searched, then the global scope, then the
// other projects by slug, then the name. Each candidate's scope is judged as
// readableElsewhere judges one -- the global scope by canReadGlobal, a project
// by store.CanRead -- before it is named, so a fenced project's names never
// surface. Only the miss path pays for the scan.
func (s *Server) nearestMemoryHint(ctx context.Context, project, name string) (string, error) {
	want := strings.ReplaceAll(name, "-", "")
	limit := nearNameLimit(want)
	addrs, err := store.ActiveMemoryAddresses(ctx, s.cfg.DB)
	if err != nil {
		return "", err
	}
	type candidate struct {
		store.MemoryAddress
		dist, rank int
	}
	var near []candidate
	for _, a := range addrs {
		if a.Name == name {
			// An exact name is readableElsewhere's to name, and it named none.
			continue
		}
		d := levenshtein(want, strings.ReplaceAll(a.Name, "-", ""), limit)
		if d > limit {
			continue
		}
		rank := 2
		switch a.Project {
		case project:
			rank = 0
		case "":
			rank = 1
		}
		near = append(near, candidate{MemoryAddress: a, dist: d, rank: rank})
	}
	slices.SortFunc(near, func(a, b candidate) int {
		if a.dist != b.dist {
			return a.dist - b.dist
		}
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		if c := strings.Compare(a.Project, b.Project); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	caller := s.callerScope(ctx)
	readable := map[string]bool{}
	for _, c := range near {
		ok, judged := readable[c.Project]
		if !judged {
			if c.Project == "" {
				ok, err = s.canReadGlobal(ctx)
			} else {
				ok, err = store.CanRead(ctx, s.cfg.DB, caller, c.Project)
			}
			if err != nil {
				return "", err
			}
			readable[c.Project] = ok
		}
		if ok {
			return fmt.Sprintf("; did you mean %s? read it with %s", c.Name, memoryReadCall(c.Name, c.Project, caller)), nil
		}
	}
	return "", nil
}

// nearNameLimit is the edit distance within which another name is near a
// missed one, both with their hyphens out: a fifth of its length and at least
// one, so a long name may gain or lose a word ("owner") where a short one may
// differ by a letter.
func nearNameLimit(name string) int {
	return max(1, len([]rune(name))/5)
}

// memoryReadCall renders the memory_read call that reads the memory of that
// name in scope, for a caller whose reads default to caller. A read naming no
// project searches the caller's scope and then the global scope, so project=
// is named only for a memory in another project.
func memoryReadCall(name, scope, caller string) string {
	arg := "memory_read name=" + name
	if scope != "" && scope != caller {
		arg += " project=" + scope
	}
	return arg
}

// readableElsewhere narrows the scopes a name lives in to the projects other
// than searched that the caller may read: the ones a by-name miss can point
// at. Each is judged by store.CanRead, so a fenced project's names never
// surface; the global scope is never named, because it was either searched
// already or is closed to this caller.
func (s *Server) readableElsewhere(ctx context.Context, searched string, scopes []string) ([]string, error) {
	caller := s.callerScope(ctx)
	var out []string
	for _, p := range scopes {
		if p == "" || p == searched {
			continue
		}
		ok, err := store.CanRead(ctx, s.cfg.DB, caller, p)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, p)
		}
	}
	return out, nil
}

// elsewhereHelp is the miss tail naming the projects that hold the name.
func elsewhereHelp(elsewhere []string) string {
	if len(elsewhere) == 1 {
		return fmt.Sprintf("; it is in project %s: pass project=%s", elsewhere[0], elsewhere[0])
	}
	return fmt.Sprintf("; that name is in projects %s: pass project=<slug> for the one you mean",
		strings.Join(elsewhere, ", "))
}

// memoryName canonicalizes a caller-supplied memory name to the kebab-case form
// the corpus stores, and rejects what cannot be a filename.
//
// Two problems, one place. First, consistency: notes_create runs its title
// through core.Slugify, but memory_write took `name` verbatim -- so an agent
// writing "My Gotcha" got a memory it could never read back with the name it
// had just used, and a corpus that disagreed with itself about capitalization.
// Every memory tool routes through here, so write and lookup canonicalize
// identically and the two forms are the same memory. Second, errors: the
// filesystem layer already refuses unsafe names before anything reaches disk
// (so this is hygiene, not a hole), but it refuses them deep in a write path,
// which surfaces to the agent as a confusing failure rather than "that name is
// not allowed". Validating at the tool boundary says so plainly. (Audit I12.)
//
// Slugify handles most of it; the validate.Name pass catches what slugging
// cannot fix -- notably a Windows reserved device name like "con", which is
// already lowercase and dash-free and so survives slugging untouched.
func memoryName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	name := core.Slugify(trimmed)
	if err := validate.Name(name); err != nil {
		return "", fmt.Errorf("invalid memory name %q: %w", raw, err)
	}
	return name, nil
}

// resolveMemory finds an active memory by (project, name); when globalFallback
// is set and none is found in the project scope, it retries the global scope --
// unless the caller's own fence has removed that scope (canReadGlobal).
func (s *Server) resolveMemory(ctx context.Context, project, name string, globalFallback bool) (core.Memory, bool, error) {
	m, ok, err := store.MemoryByName(ctx, s.cfg.DB, project, name)
	if err != nil || ok {
		return m, ok, err
	}
	if globalFallback && project != "" {
		global, gerr := s.canReadGlobal(ctx)
		if gerr != nil {
			return core.Memory{}, false, gerr
		}
		if global {
			return store.MemoryByName(ctx, s.cfg.DB, "", name)
		}
	}
	return core.Memory{}, false, nil
}
