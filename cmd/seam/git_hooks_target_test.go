//go:build !windows

package main

// `make install-git-hooks` and `make uninstall-git-hooks`, run for real from
// this tree's Makefile in throwaway clones with a linked worktree. The setting
// is shared by every worktree, so what matters is whose hooks each one runs.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/gitread"
)

// ghRepo is a main checkout and one linked worktree, each with hooks that say
// which copy ran.
type ghRepo struct {
	main, linked string
	env          []string
	makeBin      string
}

func ghNewRepo(t *testing.T) *ghRepo {
	t.Helper()
	makeBin, err := exec.LookPath("make")
	if err != nil {
		t.Skip("no make executable")
	}
	gitDir := filepath.Dir(lcGitAtLeast228(t))
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	r := &ghRepo{
		// A space: the path is quoted all the way to git's config.
		main:    filepath.Join(base, "main checkout"),
		linked:  filepath.Join(base, "linked worktree"),
		makeBin: makeBin,
	}
	r.env = append(lcCleanEnv(os.Environ()), "HOME="+base, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=example", "GIT_AUTHOR_EMAIL=agent@example.com",
		"GIT_COMMITTER_NAME=example", "GIT_COMMITTER_EMAIL=agent@example.com",
		"PATH="+strings.Join([]string{gitDir, "/usr/bin", "/bin"}, string(os.PathListSeparator)))

	makefile, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(r.main, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(r.main, "Makefile"), makefile, 0o600))
	r.git(t, r.main, "init", "-q", "-b", "main")
	ghHooks(t, r.main, "main")
	r.git(t, r.main, "add", "-A")
	r.git(t, r.main, "commit", "-q", "-m", "seed")
	r.git(t, r.main, "worktree", "add", "-q", "--detach", r.linked)
	ghHooks(t, r.linked, "linked")
	return r
}

// ghHooks writes dir's .githooks: a commit-msg that names whose copy it is, and
// a reference-transaction that only looks like the lock check.
func ghHooks(t *testing.T, dir, whose string) {
	t.Helper()
	hooks := filepath.Join(dir, ".githooks")
	require.NoError(t, os.MkdirAll(hooks, 0o755))
	for name, body := range map[string]string{
		"pre-commit":            "exit 0\n",
		"commit-msg":            "echo \"hooks of: " + whose + "\" >&2\n",
		"pre-push":              "exit 0\n",
		"reference-transaction": "exit 0\nseam lock check\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\n"+body), 0o755))
	}
}

func (r *ghRepo) run(t *testing.T, dir, bin string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = dir, r.env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (r *ghRepo) git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := r.run(t, dir, "git", args...)
	require.NoError(t, err, "git %v: %s", args, out)
	return out
}

func (r *ghRepo) target(t *testing.T, dir, name string) (string, error) {
	t.Helper()
	return r.run(t, dir, r.makeBin, "--no-print-directory", name)
}

// setting is every value the clone's shared config holds.
func (r *ghRepo) setting(t *testing.T) string {
	t.Helper()
	out, _ := r.run(t, r.main, "git", "config", "--local", "--get-all", "core.hooksPath")
	return out
}

// ran commits in dir and returns whose hooks said so.
func (r *ghRepo) ran(t *testing.T, dir string) string {
	t.Helper()
	return r.git(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
}

func TestInstallGitHooks_EveryWorktreeRunsTheMainCheckouts(t *testing.T) {
	for _, from := range []string{"main", "linked"} {
		t.Run("run from the "+from+" checkout", func(t *testing.T) {
			r := ghNewRepo(t)
			dir := map[string]string{"main": r.main, "linked": r.linked}[from]
			require.Empty(t, r.setting(t))
			require.Empty(t, r.ran(t, r.main), "the control: no hook runs before the target does")

			out, err := r.target(t, dir, "install-git-hooks")
			require.NoError(t, err, out)
			hooks := filepath.Join(r.main, ".githooks")
			require.Equal(t, hooks, r.setting(t))
			require.Contains(t, out, hooks, "the target says whose hooks every worktree runs")

			require.Equal(t, "hooks of: main", r.ran(t, r.main))
			require.Equal(t, "hooks of: main", r.ran(t, r.linked), "never the branch's own copy")
			require.True(t, gitread.LockHooksActive(r.main))
			require.True(t, gitread.LockHooksActive(r.linked))

			r.git(t, r.main, "worktree", "remove", "--force", r.linked)
			require.Equal(t, "hooks of: main", r.ran(t, r.main), "a removed worktree takes no hooks with it")
		})
	}
}

func TestInstallGitHooks_ReplacesWhatWasSet(t *testing.T) {
	r := ghNewRepo(t)
	r.git(t, r.main, "config", "--add", "core.hooksPath", ".githooks")
	r.git(t, r.main, "config", "--add", "core.hooksPath", "elsewhere")
	out, err := r.target(t, r.linked, "install-git-hooks")
	require.NoError(t, err, out)
	require.Equal(t, filepath.Join(r.main, ".githooks"), r.setting(t), "one value, the full path")
}

// The target refuses, and changes nothing, unless the main checkout has every
// hook script and each may run: git skips one that may not.
func TestInstallGitHooks_RefusesAMainCheckoutWithoutThem(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("..", "..", ".githooks"))
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	r := ghNewRepo(t)
	r.git(t, r.main, "config", "core.hooksPath", "before")
	hooks := filepath.Join(r.main, ".githooks")
	refused := func(t *testing.T, names string) {
		t.Helper()
		out, err := r.target(t, r.linked, "install-git-hooks")
		require.Error(t, err, out)
		require.Contains(t, out, names)
		require.Contains(t, out, "nothing was changed")
		require.NotContains(t, out, "enabled")
		require.Equal(t, "before", r.setting(t))
	}
	// Every script this tree commits, so one added later is held to it too.
	for _, e := range entries {
		path := filepath.Join(hooks, e.Name())
		t.Run(e.Name()+" may not run", func(t *testing.T) {
			require.NoError(t, os.Chmod(path, 0o644))
			refused(t, ".githooks/"+e.Name())
			require.NoError(t, os.Chmod(path, 0o755))
		})
		t.Run(e.Name()+" is not there", func(t *testing.T) {
			require.NoError(t, os.Rename(path, path+".away"))
			refused(t, ".githooks/"+e.Name())
			require.NoError(t, os.Mkdir(path, 0o755))
			refused(t, ".githooks/"+e.Name()) // a folder of that name is no hook
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.Rename(path+".away", path))
		})
	}
	t.Run("the control: all of them back", func(t *testing.T) {
		out, err := r.target(t, r.linked, "install-git-hooks")
		require.NoError(t, err, out)
		require.Equal(t, hooks, r.setting(t))
	})
}

func TestInstallGitHooks_AFailedWriteIsNoSuccess(t *testing.T) {
	r := ghNewRepo(t)
	lock := filepath.Join(r.main, ".git", "config.lock")
	require.NoError(t, os.WriteFile(lock, nil, 0o600)) // another git is writing it
	out, err := r.target(t, r.linked, "install-git-hooks")
	require.Error(t, err, out)
	require.NotContains(t, out, "enabled")
	require.NoError(t, os.Remove(lock))
	require.Empty(t, r.setting(t))
}

func TestInstallGitHooks_SaysWhenThisWorktreesOwnConfigWins(t *testing.T) {
	r := ghNewRepo(t)
	r.git(t, r.main, "config", "extensions.worktreeConfig", "true")
	r.git(t, r.linked, "config", "--worktree", "core.hooksPath", ".githooks")

	out, err := r.target(t, r.linked, "install-git-hooks")
	require.NoError(t, err, out)
	require.Contains(t, out, "warning: not in this worktree")
	require.Equal(t, "hooks of: linked", r.ran(t, r.linked), "the warning is true")

	out, err = r.target(t, r.main, "install-git-hooks")
	require.NoError(t, err, out)
	require.NotContains(t, out, "warning", "the other worktrees run the main checkout's")
	require.Equal(t, "hooks of: main", r.ran(t, r.main))
}

func TestUninstallGitHooks_ClearsEveryValue(t *testing.T) {
	r := ghNewRepo(t)
	out, err := r.target(t, r.linked, "install-git-hooks")
	require.NoError(t, err, out)
	r.git(t, r.main, "config", "--add", "core.hooksPath", ".githooks")
	for range 2 { // the second finds nothing to clear
		out, err = r.target(t, r.linked, "uninstall-git-hooks")
		require.NoError(t, err, out)
		require.Empty(t, r.setting(t))
	}
	require.Empty(t, r.ran(t, r.linked))
}
