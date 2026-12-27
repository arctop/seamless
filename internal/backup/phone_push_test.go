package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The key pair the pushes are signed with is this install's and not the
// data's: a restore moves the entries it names and leaves <data_dir>/push
// alone, whether it goes through or stops half way and is rolled back. Every
// phone's address was made for that key, so none is lost to a restore.
func TestRestore_LeavesThePushKeyAlone(t *testing.T) {
	for stop, want := range map[string]string{"": RestoreDone, "move-in:notes": RestoreFailed} {
		sc := newScene(t)
		key := filepath.Join(sc.dataDir, "push", "vapid.pem")
		require.NoError(t, os.MkdirAll(filepath.Dir(key), 0o700))
		require.NoError(t, os.WriteFile(key, []byte("this install's key"), 0o600))
		before, err := os.Stat(key)
		require.NoError(t, err)
		sc.stage(t, ModeReplace)
		sc.restart(t)
		a := applier(sc.dataDir)
		a.hook = func(step string) error {
			if step == stop {
				return errSimulatedStop
			}
			return nil
		}
		out, err := a.Apply(context.Background())
		if stop != "" {
			require.ErrorIs(t, err, errSimulatedStop)
			out, err = applier(sc.dataDir).Apply(context.Background()) // the next start
		}
		require.NoError(t, err)
		require.Equal(t, want, out.Result.Outcome)
		after, err := os.Stat(key)
		require.NoError(t, err)
		require.True(t, os.SameFile(before, after), "the file itself, not a copy of it")
		raw, err := os.ReadFile(key)
		require.NoError(t, err)
		require.Equal(t, "this install's key", string(raw))
	}
}
