package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

func TestSettingsGetSet(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	_, found, err := GetSetting(ctx, db, "missing")
	require.NoError(t, err)
	require.False(t, found)

	require.NoError(t, SetSetting(ctx, db, "k", "v1"))
	require.NoError(t, SetSetting(ctx, db, "k", "v2")) // upsert
	v, found, err := GetSetting(ctx, db, "k")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "v2", v)
}

func TestBriefingConfigOverride(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := config.Defaults().Briefing

	// No override row: the base config passes through untouched.
	got, overridden, err := BriefingConfig(ctx, db, base)
	require.NoError(t, err)
	require.False(t, overridden)
	require.Equal(t, base, got)

	// A saved override layers over the base and round-trips every field.
	saved := base
	saved.FindingsCount = 5
	saved.MemoryMaxAgeDays = 30
	saved.ConstraintMaxFull = 4
	saved.IncludeSiblingMemories = true
	require.NoError(t, SetBriefingConfig(ctx, db, saved))
	got, overridden, err = BriefingConfig(ctx, db, base)
	require.NoError(t, err)
	require.True(t, overridden)
	require.Equal(t, saved, got)

	// A partial row (an older console version) keeps base values for absent
	// fields instead of zeroing them.
	require.NoError(t, SetSetting(ctx, db, SettingBriefingConfig, `{"findingsCount":1}`))
	got, overridden, err = BriefingConfig(ctx, db, base)
	require.NoError(t, err)
	require.True(t, overridden)
	require.Equal(t, 1, got.FindingsCount)
	require.Equal(t, base.ReadyTasksShown, got.ReadyTasksShown)
	require.Equal(t, base.IncludeParentMemories, got.IncludeParentMemories)

	// A corrupt row errors (and reports the base) rather than silently zeroing.
	require.NoError(t, SetSetting(ctx, db, SettingBriefingConfig, `{not json`))
	_, _, err = BriefingConfig(ctx, db, base)
	require.Error(t, err)

	// Clearing reverts to the base; clearing twice is a no-op.
	require.NoError(t, ClearBriefingConfig(ctx, db))
	require.NoError(t, ClearBriefingConfig(ctx, db))
	got, overridden, err = BriefingConfig(ctx, db, base)
	require.NoError(t, err)
	require.False(t, overridden)
	require.Equal(t, base, got)
}

// TestBriefingConfigLegacyRowConstraintMaxFull proves a stored override row
// written before the constraint_max_full knob existed stays decodable, and
// that the absent field follows the standard layering rule: it keeps the base
// value. With a pre-knob base that is 0 -- the legacy all-full constraint
// rendering.
func TestBriefingConfigLegacyRowConstraintMaxFull(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	// A row saved by an older console: every field of its era, no
	// constraintMaxFull key.
	legacy := `{"memoryMaxAgeDays":30,"memoryMaxItems":0,"findingsCount":5,` +
		`"findingsMaxAgeDays":0,"readyTasksShown":1,"pendingPlanMaxDays":7,` +
		`"stageUnknownMaxAgeDays":7,"hardCapMultiplier":2,` +
		`"includeParentMemories":true,"siblingFindingsCount":2,` +
		`"includeSiblingMemories":false,"utilityWeight":0.4,"utilityMode":"auto"}`
	require.NoError(t, SetSetting(ctx, db, SettingBriefingConfig, legacy))

	base := config.Defaults().Briefing
	base.ConstraintMaxFull = 0 // a base from before the knob existed
	got, overridden, err := BriefingConfig(ctx, db, base)
	require.NoError(t, err)
	require.True(t, overridden)
	require.Equal(t, 0, got.ConstraintMaxFull, "legacy row keeps the all-full rendering")
	require.Equal(t, 5, got.FindingsCount)

	// Under the shipped default base the same row inherits the default (10),
	// like any other field absent from a stored override.
	got, _, err = BriefingConfig(ctx, db, config.Defaults().Briefing)
	require.NoError(t, err)
	require.Equal(t, config.Defaults().Briefing.ConstraintMaxFull, got.ConstraintMaxFull)
}

func TestSiblingProjects(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	// No family configured -> no siblings.
	sibs, err := SiblingProjects(ctx, db, "app")
	require.NoError(t, err)
	require.Empty(t, sibs)

	require.NoError(t, SetSetting(ctx, db, SettingProjectFamilies,
		`{"product":["app","backend","agent"],"infra":["app","ops"]}`))

	// app appears in two families; siblings are the union, app excluded, deduped.
	sibs, err = SiblingProjects(ctx, db, "app")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"backend", "agent", "ops"}, sibs)

	// A project with no family membership has no siblings.
	sibs, err = SiblingProjects(ctx, db, "lonely")
	require.NoError(t, err)
	require.Empty(t, sibs)

	// The global scope never has siblings.
	sibs, err = SiblingProjects(ctx, db, "")
	require.NoError(t, err)
	require.Empty(t, sibs)
}

func TestProjectFamilyMutators(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	// Add to a brand-new family.
	members, err := AddFamilyMembers(ctx, db, "acme", []string{"app", "backend"})
	require.NoError(t, err)
	require.Equal(t, []string{"app", "backend"}, members)

	// Adding again unions and dedupes, preserving first-seen order; whitespace is
	// trimmed and blanks dropped.
	members, err = AddFamilyMembers(ctx, db, "acme", []string{" backend ", "agent", "app", ""})
	require.NoError(t, err)
	require.Equal(t, []string{"app", "backend", "agent"}, members)

	// It round-trips through the read path used by briefings.
	fams, err := ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"acme": {"app", "backend", "agent"}}, fams)

	// Removing a subset keeps the rest, in order.
	members, err = RemoveFamilyMembers(ctx, db, "acme", []string{"agent"})
	require.NoError(t, err)
	require.Equal(t, []string{"app", "backend"}, members)

	// Removing an unknown family errors with the sentinel.
	_, err = RemoveFamilyMembers(ctx, db, "nope", nil)
	require.ErrorIs(t, err, ErrFamilyNotFound)

	// Removing the remaining members empties and drops the family.
	members, err = RemoveFamilyMembers(ctx, db, "acme", []string{"app", "backend"})
	require.NoError(t, err)
	require.Empty(t, members)
	fams, err = ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, fams)

	// Removing a whole family by name (no slugs) also drops it.
	_, err = AddFamilyMembers(ctx, db, "x", []string{"a"})
	require.NoError(t, err)
	_, err = RemoveFamilyMembers(ctx, db, "x", nil)
	require.NoError(t, err)
	fams, err = ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, fams)
}

func TestSaveProjectFamily(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	members, err := SaveProjectFamily(ctx, db, "", "product", []string{"app", "backend", "app"})
	require.NoError(t, err)
	require.Equal(t, []string{"app", "backend"}, members)

	// Create never overwrites an existing family.
	_, err = SaveProjectFamily(ctx, db, "", "product", []string{"ops"})
	require.ErrorIs(t, err, ErrFamilyExists)
	families, err := ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, []string{"app", "backend"}, families["product"])

	// An update replaces membership, and a rename moves the same family.
	members, err = SaveProjectFamily(ctx, db, "product", "platform", []string{"backend", "ops"})
	require.NoError(t, err)
	require.Equal(t, []string{"backend", "ops"}, members)
	families, err = ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"platform": {"backend", "ops"}}, families)

	_, err = SaveProjectFamily(ctx, db, "missing", "new-name", []string{"app"})
	require.ErrorIs(t, err, ErrFamilyNotFound)
	_, err = SaveProjectFamily(ctx, db, "platform", "platform", nil)
	require.ErrorIs(t, err, ErrFamilyNoMembers)

	_, err = SaveProjectFamily(ctx, db, "", "infra", []string{"ops"})
	require.NoError(t, err)
	_, err = SaveProjectFamily(ctx, db, "platform", "infra", []string{"backend"})
	require.ErrorIs(t, err, ErrFamilyExists)
	families, err = ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{
		"infra":    {"ops"},
		"platform": {"backend", "ops"},
	}, families)
}

func TestResolveProjectForCWD(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	// Unconfigured map resolves everything to the global scope.
	slug, err := ResolveProjectForCWD(ctx, db, "", "/Users/x/repos/seamless")
	require.NoError(t, err)
	require.Equal(t, "", slug)

	require.NoError(t, SetSetting(ctx, db, SettingRepoProjectMap,
		`{"/Users/x/repos/seamless":"seamless","/Users/x/repos/seam":"seam"}`))

	slug, err = ResolveProjectForCWD(ctx, db, "", "/Users/x/repos/seamless/internal/mcp")
	require.NoError(t, err)
	require.Equal(t, "seamless", slug)

	// A sibling that shares a string prefix but not a path boundary must not match.
	slug, err = ResolveProjectForCWD(ctx, db, "", "/Users/x/repos/seamless-old")
	require.NoError(t, err)
	require.Equal(t, "", slug)

	// Exact directory resolves.
	slug, err = ResolveProjectForCWD(ctx, db, "", "/Users/x/repos/seam")
	require.NoError(t, err)
	require.Equal(t, "seam", slug)
}

func TestMatchProjectPathLongestPrefix(t *testing.T) {
	m := map[string]string{
		"/a":         "outer",
		"/a/b/inner": "inner",
	}
	require.Equal(t, "inner", matchProjectPath("/a/b/inner/x", m))
	require.Equal(t, "outer", matchProjectPath("/a/b/other", m))
	require.Equal(t, "", matchProjectPath("/z", m))
}

// The sidebar byline reads as shown when unset, unknown, or cleared; only
// "hidden" is ever stored, and showing it again deletes the row.
func TestConsoleBylineHidden(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	hidden, err := ConsoleBylineHidden(ctx, db)
	require.NoError(t, err)
	require.False(t, hidden, "unset shows the line")

	require.NoError(t, SetConsoleBylineHidden(ctx, db, true))
	hidden, err = ConsoleBylineHidden(ctx, db)
	require.NoError(t, err)
	require.True(t, hidden)
	raw, found, err := GetSetting(ctx, db, SettingConsoleByline)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, ConsoleBylineHiddenValue, raw)

	require.NoError(t, SetConsoleBylineHidden(ctx, db, false))
	hidden, err = ConsoleBylineHidden(ctx, db)
	require.NoError(t, err)
	require.False(t, hidden)
	_, found, err = GetSetting(ctx, db, SettingConsoleByline)
	require.NoError(t, err)
	require.False(t, found, "showing the line clears the row rather than storing it")
	require.NoError(t, SetConsoleBylineHidden(ctx, db, false), "showing it twice is a no-op")

	// A garbage stored value narrows to shown instead of inventing a state.
	require.NoError(t, SetSetting(ctx, db, SettingConsoleByline, "sideways"))
	hidden, err = ConsoleBylineHidden(ctx, db)
	require.NoError(t, err)
	require.False(t, hidden)
}

// The embedder override reads as auto when unset, unknown, or cleared; only
// "off" round-trips, and invalid modes are rejected on write.
func TestEmbedderMode(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	mode, err := EmbedderMode(ctx, db)
	require.NoError(t, err)
	require.Equal(t, EmbedderModeAuto, mode) // unset

	require.NoError(t, SetEmbedderMode(ctx, db, EmbedderModeOff))
	mode, err = EmbedderMode(ctx, db)
	require.NoError(t, err)
	require.Equal(t, EmbedderModeOff, mode)

	require.NoError(t, SetEmbedderMode(ctx, db, EmbedderModeAuto))
	mode, err = EmbedderMode(ctx, db)
	require.NoError(t, err)
	require.Equal(t, EmbedderModeAuto, mode)
	_, found, err := GetSetting(ctx, db, SettingEmbedderMode)
	require.NoError(t, err)
	require.False(t, found) // auto clears the row rather than storing it

	require.Error(t, SetEmbedderMode(ctx, db, "banana"))

	// A garbage stored value narrows to auto instead of inventing a state.
	require.NoError(t, SetSetting(ctx, db, SettingEmbedderMode, "sideways"))
	mode, err = EmbedderMode(ctx, db)
	require.NoError(t, err)
	require.Equal(t, EmbedderModeAuto, mode)
}
