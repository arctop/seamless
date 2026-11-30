package store

// Migration 059 (plan:client-updates): the builds a paired computer reports,
// recorded per device by the edge.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A database from before 059 migrates with no build recorded on any device,
// the previous release's insert (which names its columns) keeps working on
// the new schema, the columns hold at most 32 characters, and a database
// whose migration record was cut back below 059 migrates forward again
// rather than failing on a duplicate column.
func TestDevBuildMigration059_Builds(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 59)
	v, err := SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, 58, v, "the fixture is the previous release's schema")
	at := core.FormatTime(deviceT0)
	insert := func(id, name string) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO devices (id, kind, name, status, fingerprint, public_key, key_hash, key_prefix,
			secret_hash, code_id, created_at, pending_until, enrolled_at, owner_uid) VALUES (?, 'relay', ?, 'active', ?, x'00', ?, '', ?,
			'01CODE', ?, ?, ?, 501)`,
			id, name, ApproverKeyFingerprint([]byte(name)), deviceHash("pub:"+name), deviceHash("secret:"+name), at, at, at)
		require.NoError(t, err)
	}
	insert("01OLDRELAY", "example-old")

	require.NoError(t, migrate(db, migrationList()))
	old, err := DeviceByID(ctx, db, "01OLDRELAY")
	require.NoError(t, err)
	require.Empty(t, old.RelayBuild)
	require.Nil(t, old.RelayBuildSeenAt, "nothing was recorded before 059")
	require.Empty(t, old.SeamBuild)
	require.Nil(t, old.SeamBuildSeenAt)

	insert("01ROLLEDBACK", "example-rolled")
	back, err := DeviceByID(ctx, db, "01ROLLEDBACK")
	require.NoError(t, err, "the previous release's insert, on the new schema")
	require.Nil(t, back.RelayBuildSeenAt)

	for _, col := range []string{"relay_build", "seam_build"} {
		_, err := db.ExecContext(ctx, `UPDATE devices SET `+col+` = ? WHERE id = '01OLDRELAY'`, strings.Repeat("9", 33))
		require.Error(t, err, "%s holds a build, never a header's text", col)
	}

	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 59`)
	require.NoError(t, err)
	require.NoError(t, migrate(db, migrationList()), "a cut-back record migrates forward again")
	v, err = SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, LatestSchemaVersion(), v)
}

// A build is recorded in one of three forms: none, source, or a release's
// version in its one spelling.
func TestDevBuildValidDeviceBuild(t *testing.T) {
	for _, ok := range []string{"", DeviceBuildSource, "0.12.3", "1.0.0", "10.20.30", "0.0.0"} {
		require.True(t, ValidDeviceBuild(ok), ok)
	}
	for _, bad := range []string{"v0.12.3", "0.12", "0.12.3.4", "0.12.3+source", "0.12.3-rc1", "01.2.3", "0.12.x", " 0.12.3",
		"0..3", "Source", "1234567890.0.0", strings.Repeat("1", 40)} {
		require.False(t, ValidDeviceBuild(bad), bad)
	}
}

// RecordDeviceBuilds writes each build at most once a minute per device, on
// a stamp of its own: a relay's build is due on its own schedule, so the
// requests that carry no seam build never hold the seam's write off, and the
// other way round. A build recorded within the minute stays as it was,
// whatever a request said. A device that is not active records nothing, and a
// build in no recorded form is refused.
func TestDevBuildRecordDeviceBuilds_RateLimitedPerBuild(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	code, _, err := MintPairingCode(ctx, db, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	d, err := PairDevice(ctx, db, code, deviceRelay("example-laptop", "relay-key-build", false), deviceT0)
	require.NoError(t, err)
	require.Nil(t, d.RelayBuildSeenAt, "a new pairing has reported nothing")
	read := func() Device {
		t.Helper()
		got, err := DeviceByID(ctx, db, d.ID)
		require.NoError(t, err)
		return got
	}
	t1 := deviceT0.Add(time.Minute)

	require.NoError(t, RecordDeviceBuilds(ctx, db, d.ID, DeviceBuilds{HasRelay: true, Relay: "0.12.3", HasSeam: true, Seam: "0.12.1"}, t1))
	got := read()
	require.Equal(t, "0.12.3", got.RelayBuild)
	require.Equal(t, "0.12.1", got.SeamBuild)
	require.Equal(t, t1, *got.RelayBuildSeenAt)
	require.Equal(t, t1, *got.SeamBuildSeenAt)

	// Within the minute: nothing moves.
	require.NoError(t, RecordDeviceBuilds(ctx, db, d.ID, DeviceBuilds{HasRelay: true, Relay: "0.12.4", HasSeam: true, Seam: "0.12.4"},
		t1.Add(59*time.Second)))
	got = read()
	require.Equal(t, "0.12.3", got.RelayBuild)
	require.Equal(t, "0.12.1", got.SeamBuild)
	require.Equal(t, t1, *got.RelayBuildSeenAt)

	// A minute on, a request carrying the relay's build alone moves the
	// relay's and leaves seam's.
	t2 := t1.Add(time.Minute)
	require.NoError(t, RecordDeviceBuilds(ctx, db, d.ID, DeviceBuilds{HasRelay: true, Relay: ""}, t2))
	got = read()
	require.Empty(t, got.RelayBuild, "a relay that named none is recorded as naming none")
	require.Equal(t, t2, *got.RelayBuildSeenAt)
	require.Equal(t, "0.12.1", got.SeamBuild)
	require.Equal(t, t1, *got.SeamBuildSeenAt)

	// Seam's build is due on its own stamp: the relay's write above did not
	// hold it off.
	t3 := t2.Add(10 * time.Second)
	require.NoError(t, RecordDeviceBuilds(ctx, db, d.ID, DeviceBuilds{HasRelay: true, Relay: "0.12.4", HasSeam: true,
		Seam: DeviceBuildSource}, t3))
	got = read()
	require.Empty(t, got.RelayBuild, "the relay's is within its minute")
	require.Equal(t, DeviceBuildSource, got.SeamBuild)
	require.Equal(t, t3, *got.SeamBuildSeenAt)

	require.NoError(t, RecordDeviceBuilds(ctx, db, d.ID, DeviceBuilds{}, t3.Add(time.Hour)), "a request that reported nothing")
	require.Equal(t, t2, *read().RelayBuildSeenAt)

	for _, bad := range []DeviceBuilds{{HasRelay: true, Relay: "0.12.3+source"}, {HasSeam: true, Seam: "v0.12.3"},
		{HasSeam: true, Seam: strings.Repeat("1", 40)}} {
		require.ErrorIs(t, RecordDeviceBuilds(ctx, db, d.ID, bad, t3.Add(time.Hour)), ErrInvalidDevice)
	}

	_, err = RevokeDevice(ctx, db, d.ID, DeviceByConsole, t3)
	require.NoError(t, err)
	require.NoError(t, RecordDeviceBuilds(ctx, db, d.ID, DeviceBuilds{HasRelay: true, Relay: "0.13.0"}, t3.Add(time.Hour)))
	require.Empty(t, read().RelayBuild, "a revoked device records nothing")

	code, _, err = MintPairingCode(ctx, db, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	p, err := PairDevice(ctx, db, code, deviceRelay("example-waiting", "relay-key-wait", true), deviceT0)
	require.NoError(t, err)
	require.NoError(t, RecordDeviceBuilds(ctx, db, p.ID, DeviceBuilds{HasRelay: true, Relay: "0.13.0"}, deviceT0))
	w, err := DeviceByID(ctx, db, p.ID)
	require.NoError(t, err)
	require.Nil(t, w.RelayBuildSeenAt, "nor does a pending one")

	list, err := ListDevices(ctx, db)
	require.NoError(t, err)
	require.Len(t, list, 2)
	byKey, err := DeviceByKey(ctx, db, DeviceRelayKind, deviceHash("pub:relay-key-build"))
	require.NoError(t, err)
	require.Equal(t, DeviceBuildSource, byKey.SeamBuild, "every reader scans the builds")
}
