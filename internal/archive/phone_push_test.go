package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

// pushImportPhone pairs a phone in db at now and registers where it is woken.
func pushImportPhone(t *testing.T, db *sql.DB, now time.Time) store.Phone {
	t.Helper()
	ctx := context.Background()
	key := func(b byte) []byte { return append([]byte{0x04}, bytes.Repeat([]byte{b}, 64)...) }
	p, code, err := store.BeginPhonePairing(ctx, db, store.NewPhone{Name: "phone-one", TransportKey: append([]byte("spki:"), key(1)...),
		TransportPoint: key(1), ApproverKey: key(2), ApproverSPKI: append([]byte("spki:"), key(2)...), From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.2.3", AppSecurity: store.PhoneSecurityStrongBox}, now)
	require.NoError(t, err)
	p, _, err = store.ActivatePhone(ctx, db, code, p, now)
	require.NoError(t, err)
	_, err = store.RegisterPhonePush(ctx, db, store.PhonePush{DeviceID: p.ID, Kind: "fcm",
		Endpoint: "https://fcm.googleapis.com/fcm/send/example", P256dh: strings.Repeat("P", 87), Auth: strings.Repeat("a", 22)}, now)
	require.NoError(t, err)
	return p
}

// Where a phone is woken stays with the server it is paired with. An archive's
// database holds the row, as it holds the phone's, and neither way in brings it
// to another server: a merge leaves it behind, and a fresh import ends the
// phone and removes it.
func TestImport_BringsNoPushRegistration(t *testing.T) {
	ctx := context.Background()
	src := seedIndexed(t, specA)
	srcDB, err := store.Open(filepath.Join(src, DBName))
	require.NoError(t, err)
	phone := pushImportPhone(t, srcDB, time.Now().UTC())
	require.NoError(t, srcDB.Close())
	data := exportOf(t, src)
	require.Equal(t, 1, countsOf(t, src)["phone_push"])

	merged := seedIndexed(t, specB)
	_, err = Import(ctx, ImportOptions{DataDir: merged, Src: bytes.NewReader(data)})
	require.NoError(t, err)
	require.Zero(t, countsOf(t, merged)["phone_push"], "a merge brings none")
	require.Zero(t, countsOf(t, merged)["devices"])

	fresh := filepath.Join(t.TempDir(), "restored")
	_, err = Import(ctx, ImportOptions{DataDir: fresh, Src: bytes.NewReader(data)})
	require.NoError(t, err)
	require.Zero(t, countsOf(t, fresh)["phone_push"], "a restored database holds none")
	db, err := store.OpenExisting(filepath.Join(fresh, DBName))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	d, err := store.DeviceByID(ctx, db, phone.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceRevoked, d.Status)
}

// The key pair the pushes are signed with (<data_dir>/push) is in no archive:
// an export names the trees it takes, and this is none of them.
func TestExport_LeavesThePushKeyOut(t *testing.T) {
	src := seedIndexed(t, specA)
	const secret = "the push key's own bytes"
	require.NoError(t, os.MkdirAll(filepath.Join(src, "push"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(src, "push", "vapid.pem"), []byte(secret), 0o600))
	gz, err := gzip.NewReader(bytes.NewReader(exportOf(t, src)))
	require.NoError(t, err)
	tr, entries := tar.NewReader(gz), 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		entries++
		require.False(t, strings.HasPrefix(h.Name, "push"), h.Name)
		body, err := io.ReadAll(tr)
		require.NoError(t, err)
		require.NotContains(t, string(body), secret, h.Name)
	}
	require.Greater(t, entries, 3, "the archive holds the rest")
}
