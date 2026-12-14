package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// fileTasksBase is wcBase with a guard executor of its own (plan
// dispatcher-hub, S2): catalog outward, cleared for the family, filing into
// two open projects, one of them proposed, under the code host's scope
// action.
func fileTasksBase() Config {
	c := wcBase()
	c.Warrants.Requesters[0].Catalogs = append(c.Warrants.Requesters[0].Catalogs, "outward")
	c.Warrants.Executors = append(c.Warrants.Executors, WarrantExecutor{Account: "_example_guard", Name: "guard",
		Catalogs: []string{"outward"}, ClearedFor: []string{"family:example-co"},
		FileTasks: &WarrantFileTasks{Actions: []string{"outward/file_task"}, Into: []string{"example-tracker", "example-review"},
			Proposed: []string{"example-review"}, Under: "example-code-host/work_scope", Label: "Example guard (outward)",
			MaxBodyBytes: 4096}})
	return c
}

func TestWarrants_FileTasksLoads(t *testing.T) {
	c := fileTasksBase()
	require.NoError(t, c.validateWarrants())
	require.True(t, c.Warrants.FilesTasks())
	require.False(t, wcBase().Warrants.FilesTasks(), "no file_tasks block, nothing files")
	ft := c.Warrants.Executors[1].FileTasks
	require.True(t, ft.Files("outward", "file_task"))
	require.False(t, ft.Files("outward", "other"))
	require.True(t, ft.Lands("example-tracker"))
	require.False(t, ft.Lands("example-elsewhere"))
	require.False(t, ft.Lands(""))
	require.True(t, ft.Proposes("example-review"))
	require.False(t, ft.Proposes("example-tracker"))
	require.Equal(t, 4096, ft.BodyLimit())
	ft.MaxBodyBytes = 0
	require.Equal(t, DefaultFileTasksBody, ft.BodyLimit(), "0 or absent is the default")
	require.NoError(t, c.validateWarrants())
}

// Every file_tasks rule, each refused in its own words.
func TestWarrants_FileTasksRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*WarrantFileTasks)
		want   string
	}{
		{"no actions", func(f *WarrantFileTasks) { f.Actions = nil }, "lists no actions"},
		{"action not catalog/action", func(f *WarrantFileTasks) { f.Actions = []string{"file_task"} }, "want catalog/action"},
		{"another executor's action", func(f *WarrantFileTasks) { f.Actions = []string{"example-code-host/create_change"} },
			"which this executor does not list"},
		{"action twice", func(f *WarrantFileTasks) { f.Actions = []string{"outward/file_task", "outward/file_task"} }, "twice"},
		{"no destinations", func(f *WarrantFileTasks) { f.Into, f.Proposed = nil, nil }, "lists no destinations"},
		{"global", func(f *WarrantFileTasks) { f.Into = []string{"global"}; f.Proposed = nil }, "names the global scope"},
		{"family label", func(f *WarrantFileTasks) { f.Into = []string{"family:example-co"}; f.Proposed = nil },
			"is not a project slug"},
		{"spaced slug", func(f *WarrantFileTasks) { f.Into = []string{" example-tracker"}; f.Proposed = nil },
			"without surrounding space"},
		{"destination twice", func(f *WarrantFileTasks) {
			f.Into = []string{"example-tracker", "example-tracker"}
			f.Proposed = nil
		}, "twice"},
		{"proposed outside into", func(f *WarrantFileTasks) { f.Proposed = []string{"example-elsewhere"} },
			"a proposed destination is one of into's"},
		{"proposed twice", func(f *WarrantFileTasks) { f.Proposed = []string{"example-review", "example-review"} }, "twice"},
		{"under not catalog/action", func(f *WarrantFileTasks) { f.Under = "work_scope" }, "want catalog/action"},
		{"under of no executor's catalog", func(f *WarrantFileTasks) { f.Under = "example-nowhere/standing" },
			"is no executor's"},
		{"no label", func(f *WarrantFileTasks) { f.Label = "" }, "has no label"},
		{"label too long", func(f *WarrantFileTasks) { f.Label = "An example label that runs over forty chars" },
			"at most 40 characters"},
		{"label on two lines", func(f *WarrantFileTasks) { f.Label = "Example\nguard" }, "one line"},
		{"label punctuation", func(f *WarrantFileTasks) { f.Label = "Example guard!" }, "one line"},
		{"label padded", func(f *WarrantFileTasks) { f.Label = "Example guard " }, "one line"},
		{"body cap negative", func(f *WarrantFileTasks) { f.MaxBodyBytes = -1 }, "max_body_bytes -1"},
		{"body cap too big", func(f *WarrantFileTasks) { f.MaxBodyBytes = MaxFileTasksBody + 1 }, "max_body_bytes 65537"},
	} {
		c := fileTasksBase()
		tc.mutate(c.Warrants.Executors[1].FileTasks)
		err := c.validateWarrants()
		require.Error(t, err, tc.name)
		require.Contains(t, err.Error(), `warrants.executors "guard" file_tasks`, tc.name)
		require.Contains(t, err.Error(), tc.want, tc.name)
	}
}

// file_tasks loads under an executor entry, from the file, and only there:
// a requester entry has no such key.
func TestWarrants_FileTasksIsAnExecutorKeyOnly(t *testing.T) {
	head := `
peer_auth:
  enabled: true
  owner: _example_owner
  socket:
    path: /tmp/example.sock
  restricted: [_example_dispatch]
warrants:
  requesters:
    - account: _example_dispatch
      catalogs: [outward]
`
	cfg, err := loadYAML(t, head+`  executors:
    - account: _example_guard
      name: guard
      catalogs: [outward]
      cleared_for: ["family:example-co"]
      file_tasks:
        actions: [outward/file_task]
        into: [example-tracker, example-review]
        proposed: [example-review]
        label: Example guard
        max_body_bytes: 16384
  tiers:
    outward/file_task: automatic
`)
	require.NoError(t, err)
	e, ok := cfg.Warrants.ExecutorNamed("guard")
	require.True(t, ok)
	require.Equal(t, &WarrantFileTasks{Actions: []string{"outward/file_task"}, Into: []string{"example-tracker", "example-review"},
		Proposed: []string{"example-review"}, Label: "Example guard", MaxBodyBytes: 16384}, e.FileTasks)

	_, err = loadYAML(t, `
peer_auth:
  enabled: true
  owner: _example_owner
  socket:
    path: /tmp/example.sock
  restricted: [_example_dispatch]
warrants:
  requesters:
    - account: _example_dispatch
      catalogs: [outward]
      file_tasks:
        actions: [outward/file_task]
  executors:
    - account: _example_guard
      name: guard
      catalogs: [outward]
`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "file_tasks")
}

func TestValidFileTasksLabel(t *testing.T) {
	for _, ok := range []string{"Filing guard", "Example guard (outward)", "guard-1.2/a_b", "X"} {
		require.True(t, ValidFileTasksLabel(ok), ok)
	}
	for _, bad := range []string{"", " guard", "guard ", "guard\t", "-guard", "guard!", "guárd", "a\nb",
		"0123456789012345678901234567890123456789x"} {
		require.False(t, ValidFileTasksLabel(bad), bad)
	}
}
