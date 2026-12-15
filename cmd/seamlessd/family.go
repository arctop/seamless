package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// runFamily manages the project_families setting: named groupings whose members
// surface each other's recent findings in briefings (store.SiblingProjects).
// Members are project slugs, not repo paths -- resolve a repo to its slug with
// the repo_project_map (seamlessd map-repo) first.
//
// A fenced family (store.FencedFamilies) is listed beside the open ones, and
// its membership changes only as a previewed family change the owner approves
// (store.ApplyFamilyChange): add and remove refuse it, and preview prints what
// a change would do, changing nothing.
//
//	seamlessd family list [--json]
//	seamlessd family add <name> <slug> [<slug>...]
//	seamlessd family remove <name> [<slug>...]
//	seamlessd family preview [--json] <change> <name> [args]
func runFamily(args []string) error {
	if len(args) == 0 {
		return errors.New("seamlessd.family: usage: family <list|add|remove|preview> [args]")
	}
	sub, rest := args[0], args[1:]

	// Settled before anything is opened: a typo or --help must not touch the
	// database, or fail for the lack of one.
	var run func(context.Context, *sql.DB, []string) error
	switch sub {
	case "list":
		asJSON, err := parseFamilyListArgs(rest)
		if err != nil {
			return err
		}
		run = func(ctx context.Context, db *sql.DB, _ []string) error {
			if asJSON {
				return familyListJSON(ctx, db, os.Stdout)
			}
			return familyList(ctx, db)
		}
	case "add":
		run = familyAdd
	case "remove", "rm":
		run = familyRemove
	case "preview":
		change, asJSON, err := parseFamilyChange(rest)
		if err != nil {
			return err
		}
		run = func(ctx context.Context, db *sql.DB, _ []string) error {
			return familyPreview(ctx, db, os.Stdout, change, asJSON, time.Now().UTC())
		}
	default:
		return fmt.Errorf("seamlessd.family: unknown subcommand %q (want list|add|remove|preview)", sub)
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	// openServedDB, not store.Open: this runs by hand, often from a newer build
	// than the running daemon's, whose schema it must not move.
	db, err := openServedDB(cfg, os.Stderr)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	defer func() { _ = db.Close() }()
	return run(context.Background(), db, rest)
}

func familyList(ctx context.Context, db *sql.DB) error {
	families, err := store.ProjectFamilies(ctx, db)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	fenced, err := store.FencedFamilies(ctx, db)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	if len(families) == 0 && len(fenced) == 0 {
		fmt.Println("no project families configured")
		return nil
	}
	names := make([]string, 0, len(families))
	for name := range families {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		members := append([]string(nil), families[name]...)
		sort.Strings(members)
		fmt.Printf("%s: %s\n", name, strings.Join(members, ", "))
	}
	for _, f := range fenced {
		members := make([]string, len(f.Members))
		for i, m := range f.Members {
			members[i] = m.Project + " (" + familyRoleWords(m) + ")"
		}
		fmt.Printf("%s [fenced, %s]: %s\n", f.Name, f.Isolation, strings.Join(members, ", "))
		for _, fl := range f.Flows {
			fmt.Printf("  standing flow %s -> %s: %s\n", fl.ID, fl.To, strings.Join(fl.Kinds, ", "))
		}
	}
	return nil
}

// parseFamilyListArgs reads list's one flag, --json, before anything is opened.
func parseFamilyListArgs(args []string) (bool, error) {
	switch {
	case len(args) == 0:
		return false, nil
	case len(args) == 1 && args[0] == "--json":
		return true, nil
	default:
		return false, fmt.Errorf("seamlessd.family: usage: family list [--json]")
	}
}

// familyListMember is one fenced family member in list --json: its slug, its
// project's id, and its role. Compartment is false for a plain member; a
// compartment also names its own level.
type familyListMember struct {
	Slug        string         `json:"slug"`
	ID          string         `json:"id"`
	Compartment bool           `json:"compartment"`
	Level       core.Isolation `json:"level,omitempty"`
}

// familyListFlow is one open standing flow in list --json.
type familyListFlow struct {
	ID    string   `json:"id"`
	To    string   `json:"to"`
	Kinds []string `json:"kinds"`
}

// familyListFamily is one fenced family in list --json.
type familyListFamily struct {
	Name      string             `json:"name"`
	Isolation core.Isolation     `json:"isolation"`
	Members   []familyListMember `json:"members"`
	Flows     []familyListFlow   `json:"flows,omitempty"`
}

// familyListJSON prints every fenced family as one JSON array, by name, each
// member with its project's id: what a script that reads families by id needs,
// which the text form does not carry. Open families are a briefing setting
// with no fence, and only the text form lists them. A member whose project row
// is gone has an empty id rather than failing the list.
func familyListJSON(ctx context.Context, db *sql.DB, w io.Writer) error {
	fenced, err := store.FencedFamilies(ctx, db)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	projects, err := store.ListProjects(ctx, db)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	ids := make(map[string]string, len(projects))
	for _, p := range projects {
		ids[p.Slug] = p.ID
	}
	out := make([]familyListFamily, 0, len(fenced))
	for _, f := range fenced {
		fam := familyListFamily{Name: f.Name, Isolation: f.Isolation, Members: make([]familyListMember, 0, len(f.Members))}
		for _, m := range f.Members {
			member := familyListMember{Slug: m.Project, ID: ids[m.Project], Compartment: m.Compartment}
			if m.Compartment {
				member.Level = m.Inner
			}
			fam.Members = append(fam.Members, member)
		}
		for _, fl := range f.Flows {
			fam.Flows = append(fam.Flows, familyListFlow{ID: fl.ID, To: fl.To, Kinds: fl.Kinds})
		}
		out = append(out, fam)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	return nil
}

// familyRoleWords names a fenced family member's role: plain, or a
// compartment at its own level.
func familyRoleWords(f store.Fence) string {
	if f.Compartment {
		return string(f.Inner) + " compartment"
	}
	return "plain"
}

func familyAdd(ctx context.Context, db *sql.DB, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("seamlessd.family: usage: family add <name> <slug> [<slug>...]")
	}
	name, slugs := args[0], args[1:]
	if err := validate.Name(name); err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	if err := rejectFencedFamily(ctx, db, name); err != nil {
		return err
	}
	if err := rejectIsolatedSlugs(ctx, db, slugs); err != nil {
		return err
	}
	if err := warnUnknownSlugs(ctx, db, slugs); err != nil {
		return err
	}
	members, err := store.AddFamilyMembers(ctx, db, name, slugs)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	fmt.Printf("family %q -> %s\n", name, strings.Join(members, ", "))
	return nil
}

func familyRemove(ctx context.Context, db *sql.DB, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("seamlessd.family: usage: family remove <name> [<slug>...]")
	}
	name, slugs := args[0], args[1:]
	if err := rejectFencedFamily(ctx, db, name); err != nil {
		return err
	}
	members, err := store.RemoveFamilyMembers(ctx, db, name, slugs)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	if len(members) == 0 {
		fmt.Printf("removed family %q\n", name)
		return nil
	}
	fmt.Printf("family %q -> %s\n", name, strings.Join(members, ", "))
	return nil
}

// rejectFencedFamily refuses add and remove on a fenced family: its membership
// is a fence decision, a previewed family change the owner approves on the
// console's family page, never a setting this command edits.
func rejectFencedFamily(ctx context.Context, db *sql.DB, name string) error {
	_, fenced, err := store.FencedFamilyByName(ctx, db, strings.TrimSpace(name))
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	if fenced {
		return fmt.Errorf("seamlessd.family: %q is a fenced family: its membership changes only as a family change "+
			"the owner approves on the console's family page (seamlessd family preview shows what one does)", name)
	}
	return nil
}

// rejectIsolatedSlugs refuses the whole command when any slug names an isolated
// project. Isolation requires a standalone project -- no family, no parent, no
// children -- and a family is a briefing cross-over surface, so admitting a
// fenced project would be the leak the fence exists to stop. This fails rather
// than warns (unlike an unregistered slug, which may register later): the state
// is already known and will not resolve itself.
func rejectIsolatedSlugs(ctx context.Context, db *sql.DB, slugs []string) error {
	blocked, err := store.IsolatedSlugs(ctx, db, slugs)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	if len(blocked) == 0 {
		return nil
	}
	parts := make([]string, len(blocked))
	for i, b := range blocked {
		parts[i] = fmt.Sprintf("%s is %s", b.Slug, b.State)
	}
	return fmt.Errorf("seamlessd.family: %s: an isolated project must stand alone; set its isolation back to open before adding it to a family",
		strings.Join(parts, ", "))
}

// warnUnknownSlugs prints a stderr warning for each slug that is not yet a
// registered project. It never fails the command: a project may register later
// (an agent opening that repo via session_start), at which point the family
// membership starts taking effect.
func warnUnknownSlugs(ctx context.Context, db *sql.DB, slugs []string) error {
	projects, err := store.ListProjects(ctx, db)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	known := make(map[string]bool, len(projects))
	for _, p := range projects {
		known[p.Slug] = true
	}
	for _, s := range slugs {
		s = strings.TrimSpace(s)
		if s != "" && !known[s] {
			fmt.Fprintf(os.Stderr,
				"warning: %q is not a registered project yet; it takes effect once that repo is opened\n", s)
		}
	}
	return nil
}
