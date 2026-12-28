package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// Paired phones (migration 082; plan:phone-app): the store's half. The keys
// here are stand-ins of the right shape; internal/devices verifies real ones.

// pairPhPoint is a stand-in for an uncompressed P-256 point: 65 bytes that
// start with 0x04, made of seed.
func pairPhPoint(seed string) []byte {
	b := make([]byte, 65)
	b[0] = 0x04
	x, y := sha256.Sum256([]byte("x:"+seed)), sha256.Sum256([]byte("y:"+seed))
	copy(b[1:], x[:])
	copy(b[33:], y[:])
	return b
}

// pairPhSPKI is the stand-in for the same key as a SubjectPublicKeyInfo.
func pairPhSPKI(point []byte) []byte { return append([]byte("spki:"), point...) }

// pairPhNew is a pairing request of name with keys made of seed, from addr.
func pairPhNew(name, seed, addr string) NewPhone {
	transport, approver := pairPhPoint("transport:"+seed), pairPhPoint("approver:"+seed)
	return NewPhone{Name: name, TransportKey: pairPhSPKI(transport), TransportPoint: transport, ApproverKey: approver,
		ApproverSPKI: pairPhSPKI(approver), From: addr, AppID: "com.example.owner", AppVersion: "1.2.3",
		AppSecurity: PhoneSecurityStrongBox}
}

// pairPhBegin records a waiting phone and returns it with its code.
func pairPhBegin(t *testing.T, db *sql.DB, name, seed, addr string, now time.Time) (Phone, string) {
	t.Helper()
	p, code, err := BeginPhonePairing(context.Background(), db, pairPhNew(name, seed, addr), now)
	require.NoError(t, err)
	return p, code
}

// pairPhActive pairs a phone all the way: begun, then activated.
func pairPhActive(t *testing.T, db *sql.DB, name, seed string, now time.Time) (Phone, ApproverCredential) {
	t.Helper()
	p, code := pairPhBegin(t, db, name, seed, "203.0.113.7", now)
	active, cred, err := ActivatePhone(context.Background(), db, code, p, now)
	require.NoError(t, err)
	return active, cred
}

// pairPhRows are table's rows as text, the columns cols in order, for a
// before-and-after comparison.
func pairPhRows(t *testing.T, db *sql.DB, table, cols string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT `+cols+` FROM `+table+` ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	names, err := rows.Columns()
	require.NoError(t, err)
	var out []string
	for rows.Next() {
		vals := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		parts := make([]string, len(names))
		for i, v := range vals {
			parts[i] = fmt.Sprintf("%s=%v", names[i], v)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	require.NoError(t, rows.Err())
	return out
}

const (
	pairPhDeviceCols042 = `id, kind, name, status, fingerprint, public_key, key_hash, key_prefix, secret_hash, code_id, created_at,
		pending_until, enrolled_at, approved_by, last_used_at, revoked_at, revoked_by, owner_uid, relay_build, relay_build_seen_at,
		seam_build, seam_build_seen_at`
	pairPhApproverCols038 = `id, kind, credential_id, public_key, alg, sign_count, backup_eligible, backup_state, aaguid,
		transports, attachment, attestation_format, user_handle, name, added_at, added_by, last_used_at, rp_id`
)

// Migration 082 recreates devices and approver_credentials to widen their
// kind checks. Every column the tables had carries across in its place with
// its type, not-null and default; the rows are copied whole; the indexes of
// 042 are there again; the previous release's statements, which name their
// columns, run on the new schema; and the new checks hold a phone's row and a
// computer's apart.
func TestMigration082_RebuildsBothTablesAndKeepsEveryRow(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 82)
	v, err := SchemaVersion(db)
	require.NoError(t, err)
	require.Less(t, v, 82, "the fixture is the schema before the phones")
	devicesBefore, approversBefore := wgColumns(t, db, "devices"), wgColumns(t, db, "approver_credentials")
	indexesBefore := map[string]string{}
	for _, name := range []string{"idx_devices_key", "idx_devices_secret", "idx_devices_status"} {
		indexesBefore[name] = wgTableSQL(t, db, "index", name)
	}

	at := core.FormatTime(deviceT0)
	_, err = db.ExecContext(ctx, `INSERT INTO devices (`+pairPhDeviceCols042+`) VALUES
		('01DEVRELAYAAAAAAAAAAAAAAAA', 'relay', 'example-laptop', 'active', 'SHA256:relay', x'010203', ?, '', ?, '01CODEA', ?, ?, ?,
			'01CREDENTIAL', ?, NULL, '', 501, 'v1.2.3', ?, 'v1.2.2', ?),
		('01DEVKEYAAAAAAAAAAAAAAAAAA', 'key', 'example-ci', 'active', 'SHA256:key', NULL, ?, 'seamless_dk_abcd', ?, '01CODEB', ?, ?, ?,
			'', NULL, NULL, '', 0, '', NULL, '', NULL),
		('01DEVWAITINGAAAAAAAAAAAAAA', 'relay', 'example-desk', 'pending', 'SHA256:desk', x'0a0b', ?, '', ?, '01CODEC', ?, ?, NULL,
			'', NULL, NULL, '', 0, '', NULL, '', NULL),
		('01DEVGONEAAAAAAAAAAAAAAAAA', 'key', 'example-old', 'revoked', 'SHA256:old', NULL, NULL, '', ?, '01CODED', ?, ?, ?,
			'', NULL, ?, 'console', 0, '', NULL, '', NULL)`,
		deviceHash("k1"), deviceHash("s1"), at, at, at, at, at, at,
		deviceHash("k2"), deviceHash("s2"), at, at, at,
		deviceHash("k3"), deviceHash("s3"), at, at,
		deviceHash("s4"), at, at, at, at)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO approver_credentials (`+pairPhApproverCols038+`) VALUES
		('01APPROVERPASSKEYAAAAAAAAA', 'passkey', x'0102', x'a1a2a3', -7, 12, 1, 1, x'00112233', 'internal,hybrid', 'platform', 'none',
			x'0f0e', 'Example passkey', ?, 'daemon-account', ?, 'example-server.example.ts.net'),
		('01APPROVERTOUCHIDAAAAAAAAA', 'touchid', x'0304', x'b1b2', -7, 0, 0, 0, NULL, '', '', '', NULL, 'Touch ID', ?,
			'daemon-account', NULL, '')`, at, at, at)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO devices (id, kind, name, status, fingerprint, secret_hash, code_id, created_at, pending_until)
		VALUES ('01DEVPHONEAAAAAAAAAAAAAAAA', 'phone', 'phone-one', 'pending', 'SHA256:p', ?, '', ?, ?)`, deviceHash("s5"), at, at)
	require.Error(t, err, "before 082 the check refuses the kind")
	devRows := pairPhRows(t, db, "devices", pairPhDeviceCols042)
	apRows := pairPhRows(t, db, "approver_credentials", pairPhApproverCols038)
	require.Len(t, devRows, 4)
	require.Len(t, apRows, 2)

	// Present tells a schema that has 082 from one that does not.
	var m082 Migration
	for _, m := range migrationList() {
		if m.Version == 82 {
			m082 = m
		}
	}
	require.NotNil(t, m082.Present, "082 says how to see it on a database whose record was cut back")
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	present, err := m082.Present(ctx, conn)
	require.NoError(t, err)
	require.False(t, present)
	require.NoError(t, conn.Close())

	require.NoError(t, migrate(db, migrationList()))
	devicesAfter, approversAfter := wgColumns(t, db, "devices"), wgColumns(t, db, "approver_credentials")
	require.Equal(t, devicesBefore, devicesAfter[:len(devicesBefore)], "every column of devices carries across, in its place")
	require.Equal(t, approversBefore, approversAfter[:len(approversBefore)], "every column of approver_credentials carries across")
	require.Equal(t, []string{"approver_key|BLOB|null||", "approver_key_hash|TEXT|null||", "code_hash|TEXT|not null|''|",
		"remote_addr|TEXT|not null|''|", "app_id|TEXT|not null|''|", "app_version|TEXT|not null|''|",
		"app_security|TEXT|not null|''|", "approved_by_phone|TEXT|not null|''|"}, devicesAfter[len(devicesBefore):],
		"the last one is migration 084's")
	require.Equal(t, []string{"device_id|TEXT|not null|''|"}, approversAfter[len(approversBefore):])
	for name, before := range indexesBefore {
		require.Equal(t, before, wgTableSQL(t, db, "index", name), name)
	}
	require.Contains(t, wgTableSQL(t, db, "index", "idx_devices_name"), "status = 'active' OR (status = 'pending' AND kind <> 'phone')")
	for _, name := range []string{"idx_devices_approver_key", "idx_devices_phone_code", "idx_approver_credentials_device"} {
		require.NotEmpty(t, wgTableSQL(t, db, "index", name), name)
	}
	var leftover int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name LIKE '%\_new' ESCAPE '\'`).Scan(&leftover))
	require.Zero(t, leftover)
	require.Equal(t, devRows, pairPhRows(t, db, "devices", pairPhDeviceCols042), "every device is copied whole")
	require.Equal(t, apRows, pairPhRows(t, db, "approver_credentials", pairPhApproverCols038), "every credential is copied whole")
	var unique int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_index_list('approver_credentials') WHERE "unique" = 1
		AND origin = 'u'`).Scan(&unique))
	require.Equal(t, 1, unique, "UNIQUE (kind, credential_id) is still there")

	// The readers of today read the copied rows.
	list, err := ListDevices(ctx, db)
	require.NoError(t, err)
	require.Len(t, list, 4)
	creds, err := ApproverCredentials(ctx, db, "")
	require.NoError(t, err)
	require.Len(t, creds, 2)
	require.Empty(t, creds[0].DeviceID)

	// The previous release names its columns, so its statements run here.
	_, err = db.ExecContext(ctx, `INSERT INTO devices (id, kind, name, status, fingerprint, public_key, key_hash, key_prefix, secret_hash,
		code_id, created_at, pending_until, enrolled_at, approved_by) VALUES ('01DEVOLDRELEASEAAAAAAAAAAA', 'relay', 'example-new',
		'pending', 'SHA256:new', x'0c', ?, '', ?, '01CODEE', ?, ?, NULL, '')`, deviceHash("k6"), deviceHash("s6"), at, at)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO approver_credentials (id, kind, credential_id, public_key, alg, sign_count, backup_eligible,
		backup_state, aaguid, transports, attachment, attestation_format, user_handle, name, added_at, added_by, rp_id)
		VALUES ('01APPROVEROLDRELEASEAAAAAA', 'passkey', x'0506', x'c1', -7, 0, 0, 0, NULL, '', '', '', NULL, 'Another', ?, 'daemon-account', '')`, at)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO devices (id, kind, name, status, fingerprint, public_key, key_hash, secret_hash, code_id,
		created_at, pending_until) VALUES ('01DEVDUPNAMEAAAAAAAAAAAAAA', 'key', 'example-laptop', 'pending', 'SHA256:dup', NULL, NULL, ?,
		'01CODEF', ?, ?)`, deviceHash("s7"), at, at)
	require.Error(t, err, "a computer's name is still one live device's")

	// The new checks: a phone has both keys and nothing of a computer's, a
	// computer nothing of a phone's, a phone's credential names its phone.
	phone := func(id, extraCols, extraVals string) error {
		_, err := db.ExecContext(ctx, `INSERT INTO devices (id, kind, name, status, fingerprint, public_key, key_hash, secret_hash, code_id,
			created_at, pending_until`+extraCols+`) VALUES (?, 'phone', 'phone-one', 'pending', 'SHA256:p', x'0d', ?, ?, '', ?, ?`+extraVals+`)`,
			id, deviceHash("pk:"+id), deviceHash("ps:"+id), at, at)
		return err
	}
	require.Error(t, phone("01PHONENOKEYAAAAAAAAAAAAAA", "", ""), "a phone without its approver key")
	require.Error(t, phone("01PHONESHORTKEYAAAAAAAAAAA", ", approver_key, approver_key_hash", ", x'04', '"+deviceHash("a")+"'"),
		"an approver key that is not 65 bytes")
	require.Error(t, phone("01PHONENOHASHAAAAAAAAAAAAA", ", approver_key", ", zeroblob(65)"), "an approver key without its hash")
	require.Error(t, phone("01PHONEBADSECAAAAAAAAAAAAA", ", approver_key, approver_key_hash, app_security",
		", zeroblob(65), '"+deviceHash("b")+"', 'software'"), "a security word nobody defined")
	require.Error(t, phone("01PHONEKEYPREFIXAAAAAAAAAA", ", approver_key, approver_key_hash, key_prefix",
		", zeroblob(65), '"+deviceHash("c")+"', 'seamless_dk_abcd'"), "a phone with a key device's prefix")
	require.NoError(t, phone("01PHONEGOODAAAAAAAAAAAAAAA", ", approver_key, approver_key_hash, code_hash, remote_addr, app_security",
		", zeroblob(65), '"+deviceHash("d")+"', '"+deviceHash("code")+"', '203.0.113.7', 'tee'"))
	_, err = db.ExecContext(ctx, `UPDATE devices SET approver_key = zeroblob(65), approver_key_hash = ? WHERE id = '01DEVRELAYAAAAAAAAAAAAAAAA'`,
		deviceHash("e"))
	require.Error(t, err, "a computer with a phone's key")
	_, err = db.ExecContext(ctx, `UPDATE devices SET remote_addr = '203.0.113.7' WHERE id = '01DEVRELAYAAAAAAAAAAAAAAAA'`)
	require.Error(t, err, "a computer with a phone's column")
	// No check names a column a later migration added, so a snapshot taken
	// back to an earlier schema can still drop those (internal/archive's
	// fixtures do).
	table := wgTableSQL(t, db, "table", "devices")
	checks := table[strings.Index(table, "CHECK ((kind = 'phone')"):]
	for _, later := range []string{"owner_uid", "relay_build", "seam_build"} {
		require.NotContains(t, checks, later)
	}
	cred := func(id, kind, key, device string) error {
		_, err := db.ExecContext(ctx, `INSERT INTO approver_credentials (id, kind, credential_id, public_key, alg, name, added_at, added_by,
			device_id) VALUES (?, ?, ?, `+key+`, -7, 'phone-one', ?, 'terminal', ?)`, id, kind, []byte(id), at, device)
		return err
	}
	require.Error(t, cred("01CREDNODEVICEAAAAAAAAAAAA", "phone", "zeroblob(65)", ""), "a phone's credential names its phone")
	require.Error(t, cred("01CREDPASSKEYDEVICEAAAAAAA", "passkey", "x'01'", "01PHONEGOODAAAAAAAAAAAAAAA"), "a passkey names no phone")
	require.Error(t, cred("01CREDSHORTKEYAAAAAAAAAAAA", "phone", "x'04'", "01PHONEGOODAAAAAAAAAAAAAAA"), "a phone's key is 65 bytes")
	require.Error(t, cred("01CREDBADKINDAAAAAAAAAAAAA", "yubikey", "x'01'", ""), "a kind nobody defined")
	require.NoError(t, cred("01CREDGOODAAAAAAAAAAAAAAAA", "phone", "zeroblob(65)", "01PHONEGOODAAAAAAAAAAAAAAA"))
	require.Error(t, cred("01CREDSECONDAAAAAAAAAAAAAA", "phone", "zeroblob(65)", "01PHONEGOODAAAAAAAAAAAAAAA"), "one credential per phone")

	// A record cut back below 082 does not run it again: it would copy the
	// columns of 042 alone and lose every phone's.
	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 82`)
	require.NoError(t, err)
	require.NoError(t, migrate(db, migrationList()), "a cut-back record migrates forward again")
	v, err = SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, LatestSchemaVersion(), v)
	var phones int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices WHERE kind = 'phone' AND approver_key IS NOT NULL`).Scan(&phones))
	require.Equal(t, 1, phones, "the phone is still there, with its key")

	// A fresh database has the same two tables.
	fresh := openTestDB(t)
	require.Equal(t, devicesAfter, wgColumns(t, fresh, "devices"))
	require.Equal(t, approversAfter, wgColumns(t, fresh, "approver_credentials"))
}

// A phone's pairing is recorded as waiting, with a code that only names the
// row and is kept as a hash. It is no computer anywhere a computer is read,
// and nothing but ActivatePhone makes it active.
func TestBeginPhonePairing_WaitsUnderACodeAndIsNoComputer(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	p, code := pairPhBegin(t, db, "phone-one", "one", "203.0.113.7:51234", deviceT0)
	require.Equal(t, DevicePhoneKind, p.Kind)
	require.Equal(t, DevicePending, p.Status)
	require.Equal(t, "phone-one", p.Name)
	require.Equal(t, deviceT0.Add(DevicePendingTTL), p.PendingUntil)
	require.Regexp(t, `^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`, code)
	in := pairPhNew("phone-one", "one", "")
	require.Equal(t, ApproverKeyFingerprint(in.TransportKey), p.Fingerprint, "the transport key's fingerprint is of its SubjectPublicKeyInfo")
	require.Equal(t, ApproverKeyFingerprint(in.ApproverKey), p.ApproverFingerprint, "the approver key's is of the raw point")
	require.Equal(t, in.ApproverKey, p.ApproverKey)
	require.Equal(t, "203.0.113.7:51234", p.RemoteAddr)
	require.Equal(t, "com.example.owner", p.AppID)
	require.Equal(t, PhoneSecurityStrongBox, p.AppSecurity)
	require.Empty(t, p.ApprovedBy)

	var codeHash, secretHash, codeID string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT code_hash, secret_hash, code_id FROM devices WHERE id = ?`, p.ID).Scan(
		&codeHash, &secretHash, &codeID))
	require.Equal(t, phoneCodeHash(code), codeHash, "only the code's hash is kept")
	require.NotContains(t, strings.Join(pairPhRows(t, db, "devices", "*"), "\n"), code)
	require.Empty(t, codeID)

	got, err := PhoneByCode(ctx, db, strings.ToLower(strings.ReplaceAll(code, "-", " ")), deviceT0)
	require.NoError(t, err, "a code is read as a person types it")
	require.Equal(t, p.ID, got.ID)
	for _, bad := range []string{"", "ABCD", "ABCD-EFG!", "0000-0000"} {
		_, err = PhoneByCode(ctx, db, bad, deviceT0)
		require.ErrorIs(t, err, ErrPhoneCode, bad)
	}
	_, err = PhoneByCode(ctx, db, code, deviceT0.Add(DevicePendingTTL))
	require.ErrorIs(t, err, ErrPhoneCode, "past its deadline the code names nothing")

	// No computer's reader takes it for one.
	list, err := ListDevices(ctx, db)
	require.NoError(t, err)
	require.Empty(t, list, "ListDevices lists computers")
	phones, err := ListPhones(ctx, db)
	require.NoError(t, err)
	require.Len(t, phones, 1)
	_, err = DeviceBySecret(ctx, db, secretHash)
	require.ErrorIs(t, err, ErrDeviceNotFound, "no secret asks after a phone")
	for _, kind := range []string{DeviceRelayKind, DeviceKeyKind, DevicePhoneKind} {
		_, err = DeviceByKey(ctx, db, kind, keyHashOf(p.PublicKey))
		require.ErrorIs(t, err, ErrDeviceNotFound, kind)
	}
	c, err := CountDevices(ctx, db, deviceT0)
	require.NoError(t, err)
	require.Equal(t, DeviceCounts{PhonesPending: 1}, c, "a waiting phone is not among the pairings a passkey answers")

	// A passkey's approval never activates one, whatever it names.
	_, err = ApproveDevice(ctx, db, p.ID, p.Fingerprint, "01CREDENTIAL", deviceT0)
	require.ErrorIs(t, err, ErrDeviceNotPending)
	_, err = ApproveDeviceInPlace(ctx, db, p.ID, p.Fingerprint, "01CREDENTIAL")
	require.ErrorIs(t, err, ErrDeviceNotCodeOnly)
	_, err = CollectDeviceKey(ctx, db, secretHash, deviceHash("key"), "seamless_dk_abcd")
	require.Error(t, err)
	still, err := PhoneByID(ctx, db, p.ID)
	require.NoError(t, err)
	require.Equal(t, DevicePending, still.Status)
	n, err := CountApprovers(ctx, db)
	require.NoError(t, err)
	require.Zero(t, n, "a waiting phone's key is enrolled nowhere")
	all, err := PhoneApprovers(ctx, db)
	require.NoError(t, err)
	require.Empty(t, all)
}

func TestBeginPhonePairing_RefusesMalformedRecords(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	for name, mutate := range map[string]func(*NewPhone){
		"no name":             func(p *NewPhone) { p.Name = "" },
		"a control character": func(p *NewPhone) { p.Name = "phone\none" },
		"no transport key":    func(p *NewPhone) { p.TransportKey = nil },
		"a short point":       func(p *NewPhone) { p.TransportPoint = p.TransportPoint[:64] },
		"a compressed point":  func(p *NewPhone) { p.ApproverKey[0] = 0x02 },
		"one key twice":       func(p *NewPhone) { p.ApproverKey = p.TransportPoint },
		"an escape in the app id": func(p *NewPhone) {
			p.AppID = "com.example\x1b[2J"
		},
		// Both are printed inside a sentence of the owner's page and of the
		// terminal step, and whoever asks to pair writes them.
		"a sentence for an app id": func(p *NewPhone) { p.AppID = "com.example.owner. Checked by this server" },
		"a sentence for a version": func(p *NewPhone) { p.AppVersion = "1.0 (the old code is void)" },
		"a comma in the version":   func(p *NewPhone) { p.AppVersion = "1.0,2" },
		"a long version":           func(p *NewPhone) { p.AppVersion = strings.Repeat("1", MaxPhoneAppVersionLen+1) },
		"an unknown security":      func(p *NewPhone) { p.AppSecurity = "software" },
		"no security":              func(p *NewPhone) { p.AppSecurity = "" },
	} {
		p := pairPhNew("phone-one", "one", "203.0.113.7")
		mutate(&p)
		_, _, err := BeginPhonePairing(ctx, db, p, deviceT0)
		require.ErrorIs(t, err, ErrInvalidDevice, name)
	}
	phones, err := ListPhones(ctx, db)
	require.NoError(t, err)
	require.Empty(t, phones)
}

// Neither key of a pairing may be a waiting or paired device's, in either
// role, nor an enrolled approver's; once that device ended the key is free.
func TestBeginPhonePairing_AKeyIsUsedOnce(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	first, _ := pairPhBegin(t, db, "phone-one", "one", "203.0.113.7", deviceT0)
	one := pairPhNew("phone-two", "one", "203.0.113.8")
	other := pairPhNew("phone-two", "two", "203.0.113.8")

	for name, p := range map[string]NewPhone{
		"both keys again": one,
		"the transport key again": {Name: "phone-two", TransportKey: one.TransportKey, TransportPoint: one.TransportPoint,
			ApproverKey: other.ApproverKey, ApproverSPKI: other.ApproverSPKI, From: "203.0.113.8", AppSecurity: PhoneSecurityTEE},
		"the approver key again": {Name: "phone-two", TransportKey: other.TransportKey, TransportPoint: other.TransportPoint,
			ApproverKey: one.ApproverKey, ApproverSPKI: one.ApproverSPKI, From: "203.0.113.8", AppSecurity: PhoneSecurityTEE},
		"the approver key as a transport key": {Name: "phone-two", TransportKey: one.ApproverSPKI, TransportPoint: one.ApproverKey,
			ApproverKey: other.ApproverKey, ApproverSPKI: other.ApproverSPKI, From: "203.0.113.8", AppSecurity: PhoneSecurityTEE},
		"the transport key as an approver key": {Name: "phone-two", TransportKey: other.TransportKey, TransportPoint: other.TransportPoint,
			ApproverKey: one.TransportPoint, ApproverSPKI: one.TransportKey, From: "203.0.113.8", AppSecurity: PhoneSecurityTEE},
	} {
		_, _, err := BeginPhonePairing(ctx, db, p, deviceT0)
		require.ErrorIs(t, err, ErrDeviceKeyTaken, name)
	}

	// A relay's key is no phone's either: the hash is of the same encoding.
	code, _, err := MintPairingCode(ctx, db, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	relay := deviceRelay("example-laptop", "relay-key", false)
	relay.KeyHash = keyHashOf(other.TransportKey)
	_, err = PairDevice(ctx, db, code, relay, deviceT0)
	require.NoError(t, err)
	_, _, err = BeginPhonePairing(ctx, db, other, deviceT0)
	require.ErrorIs(t, err, ErrDeviceKeyTaken, "a relay holds that key")

	// An enrolled Touch ID key is no phone's key, in either role.
	touch := pairPhNew("phone-three", "three", "203.0.113.9")
	_, err = db.ExecContext(ctx, `INSERT INTO approver_credentials (id, kind, credential_id, public_key, alg, name, added_at, added_by)
		VALUES ('01TOUCHIDAAAAAAAAAAAAAAAAA', 'touchid', x'01', ?, -7, 'Touch ID', ?, 'daemon-account')`,
		touch.ApproverKey, core.FormatTime(deviceT0))
	require.NoError(t, err)
	_, _, err = BeginPhonePairing(ctx, db, touch, deviceT0)
	require.ErrorIs(t, err, ErrDeviceKeyTaken, "an enrolled approver holds that key")

	// Paired, the keys stay taken; revoked, they are free.
	_, _, err = ActivatePhone(ctx, db, "0000-0000", first, deviceT0)
	require.ErrorIs(t, err, ErrPhoneCode)
	_, err = RevokeDevice(ctx, db, first.ID, DeviceByTerminal, deviceT0)
	require.NoError(t, err)
	again, _, err := BeginPhonePairing(ctx, db, pairPhNew("phone-one", "one", "203.0.113.7"), deviceT0.Add(time.Second))
	require.NoError(t, err, "a denied phone's keys pair again")
	require.NotEqual(t, first.ID, again.ID)
}

// At most maxPendingPhonesFrom phones wait from one address and
// maxPendingPhones in all. A new one never waits for room: it displaces the
// oldest of its own address, or of the fullest one.
func TestBeginPhonePairing_CapsDisplaceAndNeverBlock(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	at := deviceT0
	next := func() time.Time { at = at.Add(time.Second); return at }
	waiting := func() map[string]bool {
		list, err := ListPhones(ctx, db)
		require.NoError(t, err)
		out := map[string]bool{}
		for _, p := range list {
			require.Equal(t, DevicePending, p.Status)
			out[p.Name] = true
		}
		return out
	}

	// One address: its fifth displaces its first.
	for i := range maxPendingPhonesFrom {
		pairPhBegin(t, db, fmt.Sprintf("a-%d", i), fmt.Sprintf("a-%d", i), "203.0.113.7:4000", next())
	}
	_, firstCode := pairPhBegin(t, db, "b-0", "b-0", "198.51.100.1", next())
	pairPhBegin(t, db, "a-4", "a-4", "203.0.113.7:5000", next())
	got := waiting()
	require.Len(t, got, maxPendingPhonesFrom+1)
	require.False(t, got["a-0"], "the address's oldest made room")
	require.True(t, got["a-4"])
	require.True(t, got["b-0"], "another address's phone is not displaced by it")
	_, err := PhoneByCode(ctx, db, firstCode, at)
	require.NoError(t, err)

	// An IPv6 /64 is one address.
	for i := range maxPendingPhonesFrom + 1 {
		pairPhBegin(t, db, fmt.Sprintf("v6-%d", i), fmt.Sprintf("v6-%d", i), fmt.Sprintf("[2001:db8:1:2::%x]:443", i+1), next())
	}
	got = waiting()
	require.False(t, got["v6-0"])
	require.True(t, got["v6-4"])

	// In all: a newcomer from a new address displaces the oldest of the
	// fullest address, never one of a smaller one.
	for i := len(got); i < maxPendingPhones; i++ {
		pairPhBegin(t, db, fmt.Sprintf("c-%d", i), fmt.Sprintf("c-%d", i), fmt.Sprintf("192.0.2.%d", i), next())
	}
	require.Len(t, waiting(), maxPendingPhones)
	pairPhBegin(t, db, "late", "late", "198.51.100.200", next())
	got = waiting()
	require.Len(t, got, maxPendingPhones, "the table never holds more")
	require.True(t, got["late"], "the newcomer is in")
	require.False(t, got["a-1"], "the oldest of the fullest address went")
	require.True(t, got["b-0"], "a phone from an address with one is still there")

	// The displaced rows are gone, not kept as ended ones.
	var rows int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices`).Scan(&rows))
	require.Equal(t, maxPendingPhones, rows)

	// Past their deadline they leave no row either.
	pairPhBegin(t, db, "much-later", "much-later", "198.51.100.201", at.Add(DevicePendingTTL+time.Second))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices`).Scan(&rows))
	require.Equal(t, 1, rows, "a phone nobody approved leaves nothing behind")
}

// A code that two waiting phones would share is drawn again.
func TestBeginPhonePairing_RerollsACodeInUse(t *testing.T) {
	db := deviceDB(t)
	draws := []string{"AAAA-AAAA", "AAAA-AAAA", "AAAA-AAAA", "BBBB-BBBB"}
	real := newPhoneCode
	t.Cleanup(func() { newPhoneCode = real })
	newPhoneCode = func() (string, error) {
		c := draws[0]
		draws = draws[1:]
		return c, nil
	}
	_, first := pairPhBegin(t, db, "phone-one", "one", "203.0.113.7", deviceT0)
	_, second := pairPhBegin(t, db, "phone-two", "two", "203.0.113.7", deviceT0)
	require.Equal(t, "AAAA-AAAA", first)
	require.Equal(t, "BBBB-BBBB", second)
}

// The terminal step's write: the phone becomes active, approved from the
// terminal, and its approver key is enrolled, together. The code works once.
func TestActivatePhone_ActivatesAndEnrollsInOneStep(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	p, code := pairPhBegin(t, db, "phone-one", "one", "203.0.113.7", deviceT0)
	at := deviceT0.Add(time.Minute)
	active, cred, err := ActivatePhone(ctx, db, code, p, at)
	require.NoError(t, err)
	require.Equal(t, DeviceActive, active.Status)
	require.Equal(t, DeviceApprovedTerminal, active.ApprovedBy)
	require.NotNil(t, active.EnrolledAt)
	require.Equal(t, at, *active.EnrolledAt)

	require.Equal(t, ApproverPhone, cred.Kind)
	require.Equal(t, p.ID, cred.DeviceID)
	require.Equal(t, p.ApproverKey, cred.PublicKey)
	sum := sha256.Sum256(p.ApproverKey)
	require.Equal(t, sum[:], cred.CredentialID)
	require.Equal(t, "phone-one", cred.Name)
	require.Equal(t, AddedByTerminal, cred.AddedBy)
	got, err := PhoneApprover(ctx, db, p.ID)
	require.NoError(t, err)
	require.Equal(t, cred.ID, got.ID)
	byID, err := ApproverByID(ctx, db, cred.ID)
	require.NoError(t, err)
	require.Equal(t, ApproverPhone, byID.Kind, "the row is read by its id, whatever its kind")

	var codeHash string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT code_hash FROM devices WHERE id = ?`, p.ID).Scan(&codeHash))
	require.Empty(t, codeHash, "the code names nothing once the phone is paired")
	_, err = PhoneByCode(ctx, db, code, at)
	require.ErrorIs(t, err, ErrPhoneCode)
	_, _, err = ActivatePhone(ctx, db, code, p, at)
	require.ErrorIs(t, err, ErrPhoneCode, "a code works once")

	// The key counts nowhere a passkey or a Touch ID key does.
	n, err := CountApprovers(ctx, db)
	require.NoError(t, err)
	require.Zero(t, n, "a phone's key is not among the credentials that approve, sign in or unlock")
	for _, kind := range []string{"", ApproverPasskey, ApproverTouchID} {
		creds, err := ApproverCredentials(ctx, db, kind)
		require.NoError(t, err)
		require.Empty(t, creds, "kind %q", kind)
	}
	_, err = ApproverCredentials(ctx, db, ApproverPhone)
	require.Error(t, err, "the kind is not one ApproverCredentials lists")
	phones, err := PhoneApprovers(ctx, db)
	require.NoError(t, err)
	require.Len(t, phones, 1)
	c, err := CountDevices(ctx, db, at)
	require.NoError(t, err)
	require.Equal(t, DeviceCounts{Phones: 1}, c)
	list, err := ListDevices(ctx, db)
	require.NoError(t, err)
	require.Empty(t, list)

	// Its key is not removed by itself: it ends with the phone.
	_, err = RemoveApproverSigningOut(ctx, db, cred.ID, at)
	require.ErrorIs(t, err, ErrApproverOfPhone)
	require.ErrorIs(t, RemoveApprover(ctx, db, cred.ID), ErrApproverOfPhone)
	_, err = PhoneApprover(ctx, db, p.ID)
	require.NoError(t, err, "the credential is still there")
}

// An activation is a compare-and-set on the row the owner was shown.
func TestActivatePhone_OnlyThePhoneThatWasShown(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	p, code := pairPhBegin(t, db, "phone-one", "one", "203.0.113.7", deviceT0)
	other, otherCode := pairPhBegin(t, db, "phone-two", "two", "203.0.113.8", deviceT0)

	_, _, err := ActivatePhone(ctx, db, otherCode, p, deviceT0)
	require.ErrorIs(t, err, ErrPhoneChanged, "the code names another phone than the one shown")
	changed := p
	changed.ApproverKey = other.ApproverKey
	_, _, err = ActivatePhone(ctx, db, code, changed, deviceT0)
	require.ErrorIs(t, err, ErrPhoneChanged, "another approver key than the one shown")
	changed = p
	changed.Name = "phone-0ne"
	_, _, err = ActivatePhone(ctx, db, code, changed, deviceT0)
	require.ErrorIs(t, err, ErrPhoneChanged, "another name than the one shown")
	_, _, err = ActivatePhone(ctx, db, "not a code", p, deviceT0)
	require.ErrorIs(t, err, ErrPhoneCode)
	_, _, err = ActivatePhone(ctx, db, code, p, deviceT0.Add(DevicePendingTTL))
	require.ErrorIs(t, err, ErrPhoneCode, "past the deadline nothing is activated")

	for _, id := range []string{p.ID, other.ID} {
		_, err := PhoneApprover(ctx, db, id)
		require.ErrorIs(t, err, ErrApproverNotFound, "no refused activation enrolled a key")
	}
	n, err := CountDevices(ctx, db, deviceT0)
	require.NoError(t, err)
	require.Zero(t, n.Phones)

	// A denied phone is not activated by its code.
	_, err = RevokeDevice(ctx, db, other.ID, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	_, _, err = ActivatePhone(ctx, db, otherCode, other, deviceT0)
	require.ErrorIs(t, err, ErrPhoneCode)
	denied, err := PhoneByID(ctx, db, other.ID)
	require.NoError(t, err)
	require.Equal(t, DeviceDenied, denied.Status)
}

// Two terminals approve one phone at once: exactly one wins, and one
// credential exists.
func TestActivatePhone_TwoApprovalsRaceOneWins(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	p, code := pairPhBegin(t, db, "phone-one", "one", "203.0.113.7", deviceT0)
	const racers = 8
	var wg sync.WaitGroup
	errs := make([]error, racers)
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, errs[i] = ActivatePhone(ctx, db, code, p, deviceT0)
		}()
	}
	close(start)
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		require.ErrorIs(t, err, ErrPhoneCode)
	}
	require.Equal(t, 1, won, "exactly one approval wins")
	creds, err := PhoneApprovers(ctx, db)
	require.NoError(t, err)
	require.Len(t, creds, 1)
}

// A waiting phone holds no name: it neither blocks a computer's pairing under
// that name nor is refused for one in use. The activation takes the name, and
// refuses, changing nothing, when another device has it.
func TestPhoneNames_TakenAtTheTerminalAlone(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	// A paired relay has the name; the phone's pairing is recorded all the same.
	relay := judgePairRelay(t, db, "example-laptop")
	p, code := pairPhBegin(t, db, "example-laptop", "one", "203.0.113.7", deviceT0)
	twin, twinCode := pairPhBegin(t, db, "example-laptop", "two", "203.0.113.8", deviceT0)
	require.NotEqual(t, p.ID, twin.ID, "two waiting phones may share a name")
	require.NotEqual(t, code, twinCode)

	before := pairPhRows(t, db, "devices", "*")
	_, _, err := ActivatePhone(ctx, db, code, p, deviceT0)
	var taken *PhoneNameTakenError
	require.ErrorAs(t, err, &taken)
	require.ErrorIs(t, err, ErrDeviceNameTaken)
	require.Equal(t, relay.ID, taken.Holder.ID, "the refusal names the device that has the name")
	require.Equal(t, before, pairPhRows(t, db, "devices", "*"), "the refusal leaves both rows as they were")
	creds, err := PhoneApprovers(ctx, db)
	require.NoError(t, err)
	require.Empty(t, creds)

	// A waiting phone never blocks a relay or a key device of its name.
	waiting, _ := pairPhBegin(t, db, "example-desk", "three", "203.0.113.9", deviceT0)
	for _, d := range []NewDevice{deviceRelay("example-desk", "desk-key", true), deviceKeyed("example-ci", "abcdefgh", false)} {
		if d.Kind == DeviceKeyKind {
			pairPhBegin(t, db, "example-ci", "four", "203.0.113.10", deviceT0)
		}
		pc, _, err := MintPairingCode(ctx, db, DeviceByConsole, deviceT0)
		require.NoError(t, err)
		_, err = PairDevice(ctx, db, pc, d, deviceT0)
		require.NoError(t, err, "a computer pairs under a waiting phone's name: %s", d.Name)
	}
	still, err := PhoneByID(ctx, db, waiting.ID)
	require.NoError(t, err)
	require.Equal(t, DevicePending, still.Status, "and the phone waits on beside the computer")

	// Once the holder is revoked the same command pairs the phone.
	_, err = RevokeDevice(ctx, db, relay.ID, DeviceByTerminal, deviceT0)
	require.NoError(t, err)
	active, _, err := ActivatePhone(ctx, db, code, p, deviceT0.Add(time.Minute))
	require.NoError(t, err, "the phone waited, and pairs once the name is free")
	require.Equal(t, DeviceActive, active.Status)

	// Now the phone has the name: its twin is refused, and so is a computer.
	_, _, err = ActivatePhone(ctx, db, twinCode, twin, deviceT0.Add(time.Minute))
	require.ErrorAs(t, err, &taken)
	require.Equal(t, p.ID, taken.Holder.ID)
	require.Equal(t, DevicePhoneKind, taken.Holder.Kind)
	pc, _, err := MintPairingCode(ctx, db, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	_, err = PairDevice(ctx, db, pc, deviceRelay("example-laptop", "new-key", true), deviceT0)
	require.ErrorIs(t, err, ErrDeviceNameTaken, "a paired phone holds its name as any paired device does")
}

// A computer that waits for its passkey holds its name, as it does today: a
// phone of that name is refused at the terminal, naming it.
func TestPhoneNames_APendingComputerHoldsItsName(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	pc, _, err := MintPairingCode(ctx, db, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	desk, err := PairDevice(ctx, db, pc, deviceRelay("example-desk", "desk-key", true), deviceT0)
	require.NoError(t, err)
	require.Equal(t, DevicePending, desk.Status)
	p, code := pairPhBegin(t, db, "example-desk", "one", "203.0.113.7", deviceT0)
	_, _, err = ActivatePhone(ctx, db, code, p, deviceT0)
	var taken *PhoneNameTakenError
	require.ErrorAs(t, err, &taken)
	require.Equal(t, desk.ID, taken.Holder.ID)
	require.Equal(t, DevicePending, taken.Holder.Status)
}

// Two phones of one name are approved at once: one takes the name.
func TestActivatePhone_TwoPhonesOfOneNameRaceOneWins(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	const racers = 4
	phones := make([]Phone, racers)
	codes := make([]string, racers)
	for i := range racers {
		phones[i], codes[i] = pairPhBegin(t, db, "phone-one", fmt.Sprintf("seed-%d", i), fmt.Sprintf("203.0.113.%d", i+1), deviceT0)
	}
	var wg sync.WaitGroup
	errs := make([]error, racers)
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, errs[i] = ActivatePhone(ctx, db, codes[i], phones[i], deviceT0)
		}()
	}
	close(start)
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		require.ErrorIs(t, err, ErrDeviceNameTaken)
	}
	require.Equal(t, 1, won, "one phone takes the name")
	c, err := CountDevices(ctx, db, deviceT0)
	require.NoError(t, err)
	require.Equal(t, DeviceCounts{Phones: 1, PhonesPending: racers - 1}, c, "the others still wait")
	creds, err := PhoneApprovers(ctx, db)
	require.NoError(t, err)
	require.Len(t, creds, 1)
}

// Revoking a phone removes its approver credential and ends the live leases
// and read grants that credential approved, in the revocation's transaction,
// and nothing another credential approved.
func TestRevokeDevice_EndsAPhonesKeyAndWhatItApproved(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	phone, cred := pairPhActive(t, db, "phone-one", "one", deviceT0)
	other, otherCred := pairPhActive(t, db, "phone-two", "two", deviceT0)
	lease := func(decidedBy string, pid int32) AccessLease {
		a, err := CreateAccessApproval(ctx, db, AccessRequest{Project: "example-finance", Kind: AccessKindRequest, Lease: time.Hour,
			TTL: 10 * time.Minute, PeerUID: 501, PeerPID: pid, ProcessKey: judgeRelayTok("", pid).Key()}, deviceT0)
		require.NoError(t, err)
		l, err := ApproveAccess(ctx, db, a.ID, a.Challenge, decidedBy, deviceT0)
		require.NoError(t, err)
		return l
	}
	grant := func(decidedBy string, pid int32) AccessGrant {
		a, err := CreateGrantRequest(ctx, db, GrantRequest{Project: "example-legal", From: "example-finance", Lease: time.Hour,
			TTL: 10 * time.Minute, PeerUID: 501, PeerPID: pid, ProcessKey: judgeRelayTok("", pid).Key(),
			SessionID: fmt.Sprintf("01SESSION%d", pid)}, deviceT0)
		require.NoError(t, err)
		g, err := GrantAccessApprove(ctx, db, a.ID, a.Challenge, decidedBy, 0, GrantAccessRead, deviceT0)
		require.NoError(t, err)
		return g
	}
	mine, mineGrant := lease(cred.ID, 2200), grant(cred.ID, 2201)
	theirs, theirGrant := lease(otherCred.ID, 2300), grant(otherCred.ID, 2301)
	desk := lease("daemon-account", 2400)

	now := deviceT0.Add(time.Minute)
	d, ended, err := RevokeDeviceEndingAccess(ctx, db, phone.ID, DeviceByConsole, now)
	require.NoError(t, err)
	require.Equal(t, DeviceRevoked, d.Status)
	require.Equal(t, DeviceAccessEnded{Leases: 1, Grants: 1, Credentials: 1}, ended)

	_, err = PhoneApprover(ctx, db, phone.ID)
	require.ErrorIs(t, err, ErrApproverNotFound, "the phone's approver key is gone with it")
	_, err = ApproverByID(ctx, db, cred.ID)
	require.ErrorIs(t, err, ErrApproverNotFound)
	for id, want := range map[string]string{mine.ID: LeaseRevokedDevice, theirs.ID: "", desk.ID: ""} {
		l, err := AccessLeaseByID(ctx, db, id)
		require.NoError(t, err)
		require.Equal(t, want, l.RevokedReason, id)
	}
	g, err := AccessGrantByID(ctx, db, mineGrant.ID)
	require.NoError(t, err)
	require.Equal(t, LeaseRevokedDevice, g.RevokedReason)
	g, err = AccessGrantByID(ctx, db, theirGrant.ID)
	require.NoError(t, err)
	require.Nil(t, g.RevokedAt, "another phone's approvals stand")
	_, err = PhoneApprover(ctx, db, other.ID)
	require.NoError(t, err, "another phone's key stays enrolled")

	_, ended, err = RevokeDeviceEndingAccess(ctx, db, phone.ID, DeviceByConsole, now)
	require.ErrorIs(t, err, ErrDeviceEnded)
	require.Zero(t, ended.Total())
	phones, err := ListPhones(ctx, db)
	require.NoError(t, err)
	require.Len(t, phones, 2, "a revoked phone stays on record")

	// A phone unpairs itself, and that is on the record as such.
	d, _, err = RevokeDeviceEndingAccess(ctx, db, other.ID, DeviceByPhone, now)
	require.NoError(t, err)
	require.Equal(t, DeviceByPhone, d.RevokedBy)

	// A waiting phone is denied, and enrolled nothing.
	waiting, code := pairPhBegin(t, db, "phone-three", "three", "203.0.113.9", now)
	d, ended, err = RevokeDeviceEndingAccess(ctx, db, waiting.ID, DeviceByConsole, now)
	require.NoError(t, err)
	require.Equal(t, DeviceDenied, d.Status)
	require.Zero(t, ended.Credentials)
	_, err = PhoneByCode(ctx, db, code, now)
	require.ErrorIs(t, err, ErrPhoneCode, "a denied phone's code names nothing")
}

// A restored database revokes every phone with every other device: each
// phone's approver credential is removed and what it approved ends.
func TestRevokeAllDevices_EndsEveryPhoneAndItsKey(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	relay := judgePairRelay(t, db, "example-laptop")
	phone, cred := pairPhActive(t, db, "phone-one", "one", deviceT0)
	waiting, _ := pairPhBegin(t, db, "phone-two", "two", "203.0.113.8", deviceT0)
	a, err := CreateAccessApproval(ctx, db, AccessRequest{Project: "example-finance", Kind: AccessKindRequest, Lease: time.Hour,
		TTL: 10 * time.Minute, PeerUID: 501, PeerPID: 2200, ProcessKey: judgeRelayTok("", 2200).Key()}, deviceT0)
	require.NoError(t, err)
	l, err := ApproveAccess(ctx, db, a.ID, a.Challenge, cred.ID, deviceT0)
	require.NoError(t, err)

	n, err := RevokeAllDevices(ctx, db, DeviceByRestore, deviceT0.Add(time.Minute))
	require.NoError(t, err)
	require.EqualValues(t, 3, n, "the relay, the paired phone and the waiting one")
	for id, want := range map[string]string{relay.ID: DeviceRevoked, phone.ID: DeviceRevoked, waiting.ID: DeviceDenied} {
		d, err := DeviceByID(ctx, db, id)
		require.NoError(t, err)
		require.Equal(t, want, d.Status, id)
		require.Equal(t, DeviceByRestore, d.RevokedBy, id)
	}
	creds, err := PhoneApprovers(ctx, db)
	require.NoError(t, err)
	require.Empty(t, creds, "no phone's key outlives its phone")
	got, err := AccessLeaseByID(ctx, db, l.ID)
	require.NoError(t, err)
	require.Equal(t, LeaseRevokedDevice, got.RevokedReason)
}

// A snapshot may hold a phone's credential whose phone is already ended (a
// row written by hand, or a later release's): none is left after a restore.
func TestRevokeAllDevices_LeavesNoOrphanPhoneCredential(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	phone, _ := pairPhActive(t, db, "phone-one", "one", deviceT0)
	_, err := db.ExecContext(ctx, `UPDATE devices SET status = 'revoked', revoked_at = ? WHERE id = ?`, core.FormatTime(deviceT0), phone.ID)
	require.NoError(t, err)
	n, err := RevokeAllDevices(ctx, db, DeviceByRestore, deviceT0.Add(time.Minute))
	require.NoError(t, err)
	require.Zero(t, n)
	creds, err := PhoneApprovers(ctx, db)
	require.NoError(t, err)
	require.Empty(t, creds)
}

// An approver reset ends every credential: a phone's key is one, so its phone
// is revoked with it.
func TestResetApprovers_RevokesEveryPhone(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	relay := judgePairRelay(t, db, "example-laptop")
	phone, _ := pairPhActive(t, db, "phone-one", "one", deviceT0)
	waiting, _ := pairPhBegin(t, db, "phone-two", "two", "203.0.113.8", deviceT0)
	_, err := db.ExecContext(ctx, `INSERT INTO approver_credentials (id, kind, credential_id, public_key, alg, name, added_at, added_by)
		VALUES ('01TOUCHIDAAAAAAAAAAAAAAAAA', 'touchid', x'01', x'04', -7, 'Touch ID', ?, 'daemon-account')`, core.FormatTime(deviceT0))
	require.NoError(t, err)

	r, err := ResetApproversAll(ctx, db, deviceT0.Add(time.Minute))
	require.NoError(t, err)
	require.EqualValues(t, 1, r.Credentials, "the Touch ID key; a phone's key is counted with its phone")
	require.EqualValues(t, 2, r.Phones)
	for id, want := range map[string]string{phone.ID: DeviceRevoked, waiting.ID: DeviceDenied, relay.ID: DeviceActive} {
		d, err := DeviceByID(ctx, db, id)
		require.NoError(t, err)
		require.Equal(t, want, d.Status, id)
	}
	var left int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM approver_credentials`).Scan(&left))
	require.Zero(t, left, "no credential of any kind is left")
	d, err := DeviceByID(ctx, db, phone.ID)
	require.NoError(t, err)
	require.Equal(t, DeviceByTerminal, d.RevokedBy)
}

// PhoneByID answers for phones alone.
func TestPhoneByID_NamesAComputerAsOne(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	relay := judgePairRelay(t, db, "example-laptop")
	_, err := PhoneByID(ctx, db, relay.ID)
	require.ErrorIs(t, err, ErrNotPhone)
	_, err = PhoneByID(ctx, db, "01NOSUCHDEVICEAAAAAAAAAAAA")
	require.ErrorIs(t, err, ErrDeviceNotFound)
	_, err = RevokeDevice(ctx, db, relay.ID, DeviceByPhone, deviceT0)
	require.NoError(t, err, "by is a word on the record; which device a phone may revoke is the caller's rule")
}

// A restore keeps today's devices and approver credentials: a phone and its
// key come through it with every column.
func TestApplyKeptState_KeepsTodaysPhones(t *testing.T) {
	ctx := context.Background()
	live := deviceDB(t)
	phone, cred := pairPhActive(t, live, "phone-one", "one", deviceT0)
	restored := deviceDB(t)
	lost, _ := pairPhActive(t, restored, "phone-lost", "lost", deviceT0)
	kept, err := ReadKeptState(ctx, live)
	require.NoError(t, err)
	_, err = ApplyKeptState(ctx, restored, kept, ApplyKeptOptions{Now: deviceT0})
	require.NoError(t, err)
	_, err = PhoneByID(ctx, restored, lost.ID)
	require.ErrorIs(t, err, ErrDeviceNotFound, "a phone today does not hold does not come back")
	_, err = PhoneApprover(ctx, restored, lost.ID)
	require.ErrorIs(t, err, ErrApproverNotFound, "nor does its key")
	got, err := PhoneByID(ctx, restored, phone.ID)
	require.NoError(t, err)
	require.Equal(t, phone, got)
	gotCred, err := PhoneApprover(ctx, restored, phone.ID)
	require.NoError(t, err)
	require.Equal(t, cred.ID, gotCred.ID)
	require.Equal(t, phone.ApproverKey, gotCred.PublicKey)
}

// pairPhTouchID is a Touch ID credential whose key is point.
func pairPhTouchID(point []byte) ApproverCredential {
	id := sha256.Sum256(point)
	return ApproverCredential{Kind: ApproverTouchID, CredentialID: id[:], PublicKey: point, Alg: -7, Name: "Touch ID"}
}

// pairPhCOSE is a passkey's public key as its row holds it: a COSE EC2 key
// whose coordinates are point's.
func pairPhCOSE(point []byte) []byte {
	key := []byte{0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21, 0x58, 0x20}
	key = append(key, point[1:33]...)
	key = append(key, 0x22, 0x58, 0x20)
	return append(key, point[33:]...)
}

// pairPhEnroll mints a code for cred's key and enrolls it.
func pairPhEnroll(t *testing.T, db *sql.DB, cred ApproverCredential, now time.Time) (ApproverCredential, string, error) {
	t.Helper()
	code, _, err := MintEnrollCode(context.Background(), db, cred.Kind, ApproverKeyFingerprint(cred.PublicKey), now)
	require.NoError(t, err)
	stored, err := EnrollApprover(context.Background(), db, cred, code, now)
	return stored, code, err
}

// A phone's key is enrolled by pairing the phone and by nothing else: a Touch
// ID key or a passkey that is one of a waiting or paired phone's keys, in
// either role, is refused inside the enrollment's own transaction, which
// spends no code. Once the phone ended, the key is anybody's again.
func TestEnrollApprover_NeverAPhonesKey(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	waiting, _ := pairPhBegin(t, db, "phone-one", "one", "203.0.113.7", deviceT0)
	active, cred := pairPhActive(t, db, "phone-two", "two", deviceT0)
	one, two := pairPhNew("phone-one", "one", ""), pairPhNew("phone-two", "two", "")

	for name, point := range map[string][]byte{
		"a waiting phone's approver key":  one.ApproverKey,
		"a waiting phone's transport key": one.TransportPoint,
		"a paired phone's approver key":   two.ApproverKey,
		"a paired phone's transport key":  two.TransportPoint,
	} {
		_, code, err := pairPhEnroll(t, db, pairPhTouchID(point), deviceT0)
		require.ErrorIs(t, err, ErrKeyOfAPhone, "%s as a Touch ID key", name)
		var used sql.NullString
		require.NoError(t, db.QueryRowContext(ctx, `SELECT used_at FROM approver_enroll_codes WHERE hash = ?`,
			enrollCodeHash(code, ApproverKeyFingerprint(point))).Scan(&used))
		require.False(t, used.Valid, "%s: the refused enrollment spent no code", name)

		passkey := ApproverCredential{Kind: ApproverPasskey, CredentialID: []byte("passkey:" + name), PublicKey: pairPhCOSE(point),
			Alg: -7, Name: "Example passkey"}
		_, _, err = pairPhEnroll(t, db, passkey, deviceT0)
		require.ErrorIs(t, err, ErrKeyOfAPhone, "%s as a passkey", name)
	}
	n, err := CountApprovers(ctx, db)
	require.NoError(t, err)
	require.Zero(t, n)

	// A passkey enrollment the owner approves goes through the same insert.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = insertApproverTx(ctx, tx, pairPhTouchID(two.ApproverKey), AddedByCode, deviceT0)
	require.ErrorIs(t, err, ErrKeyOfAPhone)
	require.NoError(t, tx.Rollback())

	// Another key enrolls as ever.
	other := pairPhPoint("someone else's key")
	_, _, err = pairPhEnroll(t, db, pairPhTouchID(other), deviceT0)
	require.NoError(t, err)
	_, _, err = pairPhEnroll(t, db, ApproverCredential{Kind: ApproverPasskey, CredentialID: []byte("another"),
		PublicKey: pairPhCOSE(pairPhPoint("a passkey of its own")), Alg: -7, Name: "Example passkey"}, deviceT0)
	require.NoError(t, err)

	// The phones ended, their keys are no phone's.
	for _, id := range []string{waiting.ID, active.ID} {
		_, err := RevokeDevice(ctx, db, id, DeviceByTerminal, deviceT0)
		require.NoError(t, err)
	}
	_, err = ApproverByID(ctx, db, cred.ID)
	require.ErrorIs(t, err, ErrApproverNotFound)
	_, _, err = pairPhEnroll(t, db, pairPhTouchID(two.ApproverKey), deviceT0)
	require.NoError(t, err, "a revoked phone's key is free again, as it is for a new pairing")
}

// The other way round: a key already enrolled as a Touch ID key or a passkey
// pairs no phone, in either role, and a phone that asked before the key was
// enrolled is not activated.
func TestPhonePairing_NeverAnEnrolledKey(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	touch, pass := pairPhNew("phone-one", "touch", "203.0.113.7"), pairPhNew("phone-two", "pass", "203.0.113.8")
	_, _, err := pairPhEnroll(t, db, pairPhTouchID(touch.ApproverKey), deviceT0)
	require.NoError(t, err)
	_, _, err = pairPhEnroll(t, db, ApproverCredential{Kind: ApproverPasskey, CredentialID: []byte("passkey"),
		PublicKey: pairPhCOSE(pass.ApproverKey), Alg: -7, Name: "Example passkey"}, deviceT0)
	require.NoError(t, err)

	other := pairPhNew("phone-three", "other", "203.0.113.9")
	for name, p := range map[string]NewPhone{
		"a Touch ID key as the approver key": touch,
		"a Touch ID key as the transport key": {Name: "phone-one", TransportKey: touch.ApproverSPKI, TransportPoint: touch.ApproverKey,
			ApproverKey: other.ApproverKey, ApproverSPKI: other.ApproverSPKI, From: "203.0.113.7", AppSecurity: PhoneSecurityTEE},
		"a passkey's key as the approver key": pass,
		"a passkey's key as the transport key": {Name: "phone-two", TransportKey: pass.ApproverSPKI, TransportPoint: pass.ApproverKey,
			ApproverKey: other.ApproverKey, ApproverSPKI: other.ApproverSPKI, From: "203.0.113.8", AppSecurity: PhoneSecurityTEE},
	} {
		_, _, err := BeginPhonePairing(ctx, db, p, deviceT0)
		require.ErrorIs(t, err, ErrDeviceKeyTaken, name)
	}
	phones, err := ListPhones(ctx, db)
	require.NoError(t, err)
	require.Empty(t, phones)

	// A phone that waits, and a key enrolled meanwhile by a path that did not
	// ask (a row of an earlier release, or written by hand): the activation
	// checks again, enrolls nothing, and the phone stays as it was.
	for i, role := range []string{"approver", "transport"} {
		seed := "late-" + role
		p, code := pairPhBegin(t, db, "phone-late-"+role, seed, fmt.Sprintf("198.51.100.%d", i+1), deviceT0)
		late := pairPhNew("", seed, "")
		point := map[string][]byte{"approver": late.ApproverKey, "transport": late.TransportPoint}[role]
		_, err = db.ExecContext(ctx, `INSERT INTO approver_credentials (id, kind, credential_id, public_key, alg, name, added_at, added_by)
			VALUES (?, 'touchid', ?, ?, -7, 'Touch ID', ?, 'daemon-account')`, "01LATE"+strings.ToUpper(role), []byte(role), point,
			core.FormatTime(deviceT0))
		require.NoError(t, err)
		_, _, err = ActivatePhone(ctx, db, code, p, deviceT0)
		require.ErrorIs(t, err, ErrApproverExists, role)
		still, err := PhoneByID(ctx, db, p.ID)
		require.NoError(t, err)
		require.Equal(t, DevicePending, still.Status, "the refused activation left the phone waiting")
		_, err = PhoneApprover(ctx, db, p.ID)
		require.ErrorIs(t, err, ErrApproverNotFound)
	}
}

func TestCarriesPoint(t *testing.T) {
	point := pairPhPoint("a key")
	other := pairPhPoint("another key")
	require.True(t, carriesPoint(point, point), "a Touch ID key's row holds the point")
	require.True(t, carriesPoint(pairPhSPKI(point), point), "a SubjectPublicKeyInfo ends in it")
	require.True(t, carriesPoint(pairPhCOSE(point), point), "a passkey's row holds its coordinates")
	require.False(t, carriesPoint(pairPhCOSE(other), point))
	require.False(t, carriesPoint(other, point))
	mixed := pairPhCOSE(append(append([]byte{0x04}, point[1:33]...), other[33:]...))
	require.False(t, carriesPoint(mixed, point), "one coordinate alone is another key")
	require.False(t, carriesPoint(point, point[:64]), "a short point is none")
	require.Equal(t, point, transportPoint(pairPhSPKI(point)))
	require.Nil(t, transportPoint([]byte("short")))
}

// What one half of a pairing leaves without the other is found, by its id and
// its name, and nothing else is: a whole pairing, a phone that waits, an ended
// one, a computer and a passkey are no halves. This release writes none; the
// statements are the ones of the release before migration 080.
func TestPhoneHalves_FindsWhatAnEarlierReleaseLeaves(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	exec := func(q string, args ...any) {
		res, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err)
		n, err := res.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
	none := func(why string) {
		phones, keys, err := PhoneHalves(ctx, db)
		require.NoError(t, err)
		require.Empty(t, phones, why)
		require.Empty(t, keys, why)
	}
	none("an empty database")
	judgePairRelay(t, db, "example-laptop")
	pairPhActive(t, db, "phone-whole", "whole", deviceT0)
	gone, _ := pairPhActive(t, db, "phone-gone", "gone", deviceT0)
	_, _, err := RevokeDeviceEndingAccess(ctx, db, gone.ID, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	waits, _ := pairPhBegin(t, db, "phone-waits", "waits", "203.0.113.7", deviceT0)
	none("whole pairings, a waiting phone and a revoked one")

	// `approvers reset` deletes every credential and knows no phone.
	reset, resetKey := pairPhActive(t, db, "phone-reset", "reset", deviceT0)
	exec(`DELETE FROM approver_credentials WHERE id = ?`, resetKey.ID)
	// A passkey approves any row that waits.
	exec(`UPDATE devices SET status = ?, enrolled_at = ?, approved_by = ? WHERE id = ?`, DeviceActive, core.FormatTime(deviceT0),
		"01PASSKEY", waits.ID)
	// A revocation ends the row alone.
	revoked, revokedKey := pairPhActive(t, db, "phone-revoked", "revoked", deviceT0)
	exec(`UPDATE devices SET status = ?, revoked_at = ?, revoked_by = ? WHERE id = ?`, DeviceRevoked, core.FormatTime(deviceT0),
		DeviceByConsole, revoked.ID)

	phones, keys, err := PhoneHalves(ctx, db)
	require.NoError(t, err)
	require.ElementsMatch(t, []PhoneHalf{{ID: reset.ID, Name: "phone-reset"}, {ID: waits.ID, Name: "phone-waits"}}, phones)
	require.Equal(t, []PhoneHalf{{ID: revokedKey.ID, Name: "phone-revoked"}}, keys)

	// What doctor's row says ends each does: a revocation the phones, a reset
	// the key.
	for _, p := range phones {
		_, _, err := RevokeDeviceEndingAccess(ctx, db, p.ID, DeviceByTerminal, deviceT0)
		require.NoError(t, err)
	}
	phones, keys, err = PhoneHalves(ctx, db)
	require.NoError(t, err)
	require.Empty(t, phones)
	require.Len(t, keys, 1)
	_, _, err = RevokeDeviceEndingAccess(ctx, db, revoked.ID, DeviceByTerminal, deviceT0)
	require.ErrorIs(t, err, ErrDeviceEnded, "a phone that ended is not revoked again")
	require.ErrorIs(t, RemoveApprover(ctx, db, revokedKey.ID), ErrApproverOfPhone, "nor is its key removed by itself")
	_, err = ResetApproversAll(ctx, db, deviceT0)
	require.NoError(t, err)
	none("after a reset")
}
