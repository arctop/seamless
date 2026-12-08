package warrants

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/warrant"
)

// The digest names what an executor pins: not the generation time, the
// order or a passkey's name, but every key, the relying party and its
// origins.
func TestKeysDigest(t *testing.T) {
	keyA, err := passkeytest.ES256Key(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	keyB, err := passkeytest.ES256Key(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	coseA, err := keyA.COSEKey()
	require.NoError(t, err)
	coseB, err := keyB.COSEKey()
	require.NoError(t, err)
	build := func(rp string, origins []string, at time.Time, names [2]string, swap bool) string {
		k := warrant.NewKeys(rp, origins, at)
		add := [][3]any{{names[0], []byte("credential-a"), coseA}, {names[1], []byte("credential-b"), coseB}}
		if swap {
			add[0], add[1] = add[1], add[0]
		}
		for _, a := range add {
			require.NoError(t, k.AddPasskey(a[0].(string), a[1].([]byte), a[2].([]byte)))
		}
		return KeysDigest(k)
	}
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	base := build("localhost", []string{"http://localhost:8081", "https://localhost:8081"}, t0, [2]string{"laptop", "desk"}, false)
	require.Equal(t, base, build("localhost", []string{"https://localhost:8081", "http://localhost:8081"}, t0.Add(time.Hour),
		[2]string{"laptop", "desk"}, true), "order and generation time pin nothing")
	require.Equal(t, base, build("localhost", []string{"http://localhost:8081", "https://localhost:8081"}, t0,
		[2]string{"renamed", "desk"}, false), "a name pins nothing")
	require.NotEqual(t, base, build("localhost", []string{"http://localhost:8081"}, t0, [2]string{"laptop", "desk"}, false))
	require.NotEqual(t, base, build("example.test", []string{"http://localhost:8081", "https://localhost:8081"}, t0,
		[2]string{"laptop", "desk"}, false))
	one := warrant.NewKeys("localhost", []string{"http://localhost:8081", "https://localhost:8081"}, t0)
	require.NoError(t, one.AddPasskey("laptop", []byte("credential-a"), coseA))
	require.NotEqual(t, base, KeysDigest(one))
}

// An export is recorded; the state compares it with what an export would
// pin now, and moving the relying party's origins changes it.
func TestKeysExportState(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	origins := []string{"http://localhost:8081"}
	st, err := KeysExportState(ctx, db, "localhost", origins)
	require.NoError(t, err)
	require.False(t, st.Exported)
	require.False(t, st.Changed)
	_, found, err := LastExport(ctx, db)
	require.NoError(t, err)
	require.False(t, found)

	exp, err := ExportKeys(ctx, db, "localhost", origins, time.Now())
	require.NoError(t, err)
	_, err = warrant.ParseKeys(exp.Doc)
	require.NoError(t, err)
	at := time.Date(2026, 12, 7, 12, 30, 15, 500, time.UTC)
	require.NoError(t, RecordExport(ctx, db, exp, at))
	last, found, err := LastExport(ctx, db)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, at.Truncate(time.Second), last.At)
	require.Equal(t, exp.Digest, last.Digest)
	st, err = KeysExportState(ctx, db, "localhost", origins)
	require.NoError(t, err)
	require.True(t, st.Exported)
	require.False(t, st.Changed)
	st, err = KeysExportState(ctx, db, "localhost", []string{"https://seamless.example:8081"})
	require.NoError(t, err)
	require.True(t, st.Changed, "a moved origin needs a new export")

	require.NoError(t, store.SetSetting(ctx, db, SettingKeysExport, "not json"))
	_, _, err = LastExport(ctx, db)
	require.Error(t, err)
}
