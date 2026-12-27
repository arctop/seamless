package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ppReg is a registration of the phone device, made of seed.
func ppReg(device, seed string) PhonePush {
	return PhonePush{DeviceID: device, Kind: "unifiedpush", Endpoint: "https://push.example.org/up/" + seed,
		P256dh: strings.Repeat("P", 87-len(seed)) + seed, Auth: strings.Repeat("a", 22-len(seed)) + seed}
}

// ppRegister registers it at now and returns the row.
func ppRegister(t *testing.T, db *sql.DB, device, seed string, now time.Time) PhonePush {
	t.Helper()
	_, err := RegisterPhonePush(context.Background(), db, ppReg(device, seed), now)
	require.NoError(t, err)
	reg, ok, err := PhonePushOf(context.Background(), db, device)
	require.NoError(t, err)
	require.True(t, ok)
	return reg
}

// ppCount is how many rows the table holds, whoever's they are.
func ppCount(t *testing.T, db *sql.DB) (n int) {
	t.Helper()
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM phone_push`).Scan(&n))
	return n
}

// One row a phone. Another address replaces the old one under a new id with
// nothing pushed to it yet, and keeps the cursor; the same one again changes
// nothing, so an app that registers at every start neither ends a push under
// way nor hides why the last one failed.
func TestRegisterPhonePush_OneRowAPhoneWhoseCursorStays(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	phone, _ := pairPhActive(t, db, "phone-one", "one", deviceT0)
	other, _ := pairPhActive(t, db, "phone-two", "two", deviceT0)

	first := ppRegister(t, db, phone.ID, "one", deviceT0)
	require.Len(t, first.ID, 26)
	want := ppReg(phone.ID, "one")
	want.ID, want.CreatedAt = first.ID, deviceT0
	require.Empty(t, first.Cursor)
	require.True(t, first.Last.At.IsZero())
	require.Equal(t, [4]string{want.Kind, want.Endpoint, want.P256dh, want.Auth}, [4]string{first.Kind, first.Endpoint, first.P256dh, first.Auth})
	require.True(t, first.CreatedAt.Equal(deviceT0))

	last := PhonePushResult{At: deviceT0.Add(time.Minute), Outcome: "later", Status: 503}
	require.NoError(t, AdvancePhonePush(ctx, db, first.ID, "01SIGNAL"))
	require.NoError(t, RecordPhonePush(ctx, db, first.ID, last))
	same := ppRegister(t, db, phone.ID, "one", deviceT0.Add(time.Hour))
	first.Cursor, first.Last = "01SIGNAL", last
	require.Equal(t, first, same, "the same registration again changes nothing")

	second := ppRegister(t, db, phone.ID, "two", deviceT0.Add(2*time.Hour))
	require.NotEqual(t, first.ID, second.ID)
	require.Equal(t, "https://push.example.org/up/two", second.Endpoint)
	require.Equal(t, "01SIGNAL", second.Cursor, "what began to wait meanwhile is still told")
	require.Zero(t, second.Last, "nothing was pushed there yet")
	require.True(t, second.CreatedAt.Equal(deviceT0.Add(2*time.Hour)))

	theirs := ppRegister(t, db, other.ID, "three", deviceT0)
	list, err := PhonePushes(ctx, db)
	require.NoError(t, err)
	require.ElementsMatch(t, []PhonePush{second, theirs}, list)
	require.Equal(t, 2, ppCount(t, db))
}

// Each field of a registration makes another one of it.
func TestRegisterPhonePush_AnyChangeIsAnotherRegistration(t *testing.T) {
	db := deviceDB(t)
	phone, _ := pairPhActive(t, db, "phone-one", "one", deviceT0)
	id := ppRegister(t, db, phone.ID, "one", deviceT0).ID
	reg := ppReg(phone.ID, "one")
	for name, change := range map[string]func(){
		"kind":     func() { reg.Kind = "fcm" },
		"endpoint": func() { reg.Endpoint += "x" },
		"p256dh":   func() { reg.P256dh = strings.Repeat("Q", 87) },
		"auth":     func() { reg.Auth = strings.Repeat("b", 22) },
	} {
		change()
		changed, err := RegisterPhonePush(context.Background(), db, reg, deviceT0)
		require.NoError(t, err)
		require.True(t, changed)
		changed, err = RegisterPhonePush(context.Background(), db, reg, deviceT0)
		require.NoError(t, err)
		require.False(t, changed)
		now, ok, err := PhonePushOf(context.Background(), db, phone.ID)
		require.NoError(t, err)
		require.True(t, ok)
		require.NotEqual(t, id, now.ID, name)
		id = now.ID
	}
}

// A row is for an active phone alone: none is written for a waiting phone, a
// revoked one, a computer or nobody, and a row left behind by hand is read by
// nothing.
func TestPhonePush_IsAnActivePhonesAlone(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	relay := judgePairRelay(t, db, "example-laptop")
	waiting, _ := pairPhBegin(t, db, "phone-one", "one", "203.0.113.8", deviceT0)
	revoked, _ := pairPhActive(t, db, "phone-two", "two", deviceT0)
	_, err := RevokeDevice(ctx, db, revoked.ID, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	for name, id := range map[string]string{"a computer": relay.ID, "a waiting phone": waiting.ID, "a revoked phone": revoked.ID,
		"nobody": "01NOBODYAAAAAAAAAAAAAAAAAA"} {
		changed, err := RegisterPhonePush(ctx, db, ppReg(id, "one"), deviceT0)
		require.ErrorIs(t, err, ErrDeviceNotFound, name)
		require.False(t, changed, name)
	}
	require.Zero(t, ppCount(t, db))

	_, err = db.Exec(`INSERT INTO phone_push (device_id, id, kind, endpoint, p256dh, auth, created_at)
		SELECT ?, '01LEFTBEHIND', 'fcm', 'https://example.org/', ?, ?, '2026-01-01T00:00:00Z'`,
		revoked.ID, strings.Repeat("P", 87), strings.Repeat("a", 22))
	require.NoError(t, err)
	list, err := PhonePushes(ctx, db)
	require.NoError(t, err)
	require.Empty(t, list)
	_, ok, err := PhonePushOf(ctx, db, revoked.ID)
	require.NoError(t, err)
	require.False(t, ok)
	_, err = RegisterPhonePush(ctx, db, ppReg(revoked.ID, "one"), deviceT0)
	require.ErrorIs(t, err, ErrDeviceNotFound)
}

// What a push service answered about an address is written to that
// registration alone: replaced, forgotten or revoked, nothing of it comes back
// and nothing of the new one changes.
func TestPhonePush_AnAnswerAboutARegistrationThatIsGoneChangesNothing(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	phone, _ := pairPhActive(t, db, "phone-one", "one", deviceT0)
	old := ppRegister(t, db, phone.ID, "one", deviceT0)
	writes := func() {
		t.Helper()
		require.NoError(t, AdvancePhonePush(ctx, db, old.ID, "01LATE"))
		require.NoError(t, RecordPhonePush(ctx, db, old.ID, PhonePushResult{At: deviceT0, Outcome: "gone", Status: 410}))
		require.NoError(t, DeletePhonePush(ctx, db, old.ID))
	}

	now := ppRegister(t, db, phone.ID, "two", deviceT0)
	writes()
	still, ok, err := PhonePushOf(ctx, db, phone.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, now, still)

	require.NoError(t, ForgetPhonePush(ctx, db, phone.ID))
	require.NoError(t, ForgetPhonePush(ctx, db, phone.ID), "forgetting twice is no error")
	old = now
	writes()
	require.Zero(t, ppCount(t, db))

	old = ppRegister(t, db, phone.ID, "three", deviceT0)
	require.NoError(t, DeletePhonePush(ctx, db, old.ID))
	require.Zero(t, ppCount(t, db), "its own answer removes it")
}

// Revoking a phone removes its registration in the same transaction, and
// counts it; another phone's stays.
func TestRevokeDevice_EndsAPhonesPushRegistration(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	phone, _ := pairPhActive(t, db, "phone-one", "one", deviceT0)
	other, _ := pairPhActive(t, db, "phone-two", "two", deviceT0)
	ppRegister(t, db, phone.ID, "one", deviceT0)
	theirs := ppRegister(t, db, other.ID, "two", deviceT0)

	_, ended, err := RevokeDeviceEndingAccess(ctx, db, phone.ID, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	require.Equal(t, DeviceAccessEnded{Credentials: 1, Pushes: 1}, ended)
	require.Zero(t, ended.Total(), "a registration is no permission")
	list, err := PhonePushes(ctx, db)
	require.NoError(t, err)
	require.Equal(t, []PhonePush{theirs}, list)
	require.Equal(t, 1, ppCount(t, db), "the row itself is gone, not only out of sight")
}

// A registration, a revocation and the answers to pushes race: whatever wins,
// no row is left once the phone is revoked.
func TestPhonePush_RacesARevocation(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	for i := range 20 {
		phone, _ := pairPhActive(t, db, fmt.Sprintf("phone-%d", i), fmt.Sprintf("seed-%d", i), deviceT0)
		reg := ppRegister(t, db, phone.ID, "one", deviceT0)
		var all sync.WaitGroup
		race := func(f func() error, allowed error) {
			all.Go(func() {
				if err := f(); allowed == nil || err != nil {
					assert.ErrorIs(t, err, allowed)
				}
			})
		}
		race(func() error { _, err := RegisterPhonePush(ctx, db, ppReg(phone.ID, "two"), deviceT0); return err }, ErrDeviceNotFound)
		race(func() error { return AdvancePhonePush(ctx, db, reg.ID, "01SIGNAL") }, nil)
		race(func() error {
			return RecordPhonePush(ctx, db, reg.ID, PhonePushResult{At: deviceT0, Outcome: "sent", Status: 201})
		}, nil)
		race(func() error { _, err := RevokeDevice(ctx, db, phone.ID, DeviceByConsole, deviceT0); return err }, nil)
		all.Wait()
		require.Zero(t, ppCount(t, db))
	}
}

// A database restored on another computer has lost its phones, and with them
// where they are woken: none is left, one with no phone included. An approver
// reset revokes every phone too.
func TestRevokeAllDevices_LeavesNoPushRegistration(t *testing.T) {
	ctx := context.Background()
	for name, end := range map[string]func(*sql.DB) error{
		"a restored database": func(db *sql.DB) error { _, err := RevokeAllDevices(ctx, db, DeviceByRestore, deviceT0); return err },
		"an approver reset":   func(db *sql.DB) error { _, err := ResetApproversAll(ctx, db, deviceT0); return err },
	} {
		db := deviceDB(t)
		for _, seed := range []string{"one", "two"} {
			phone, _ := pairPhActive(t, db, "phone-"+seed, seed, deviceT0)
			ppRegister(t, db, phone.ID, seed, deviceT0)
		}
		_, err := db.Exec(`INSERT INTO phone_push (device_id, id, kind, endpoint, p256dh, auth, created_at)
			VALUES ('01NOPHONE', '01LEFTBEHIND', 'fcm', 'https://example.org/', ?, ?, '2026-01-01T00:00:00Z')`,
			strings.Repeat("P", 87), strings.Repeat("a", 22))
		require.NoError(t, err)
		require.Equal(t, 3, ppCount(t, db))
		require.NoError(t, end(db), name)
		require.Zero(t, ppCount(t, db), name)
	}
}

// A restore on this server keeps today's registrations with today's phones,
// and never brings the backup's back: the phone may have registered another
// address since, or be revoked.
func TestApplyKeptState_KeepsTodaysPushRegistrations(t *testing.T) {
	ctx := context.Background()
	today := deviceDB(t)
	phone, _ := pairPhActive(t, today, "phone-one", "one", deviceT0)
	silent, _ := pairPhActive(t, today, "phone-two", "two", deviceT0)
	was := ppRegister(t, today, phone.ID, "then", deviceT0)
	ppRegister(t, today, silent.ID, "gone", deviceT0)

	// The backup: the same two phones, as they were registered then.
	backup := deviceDB(t)
	state, err := ReadKeptState(ctx, today)
	require.NoError(t, err)
	_, err = ApplyKeptState(ctx, backup, state, ApplyKeptOptions{Now: deviceT0})
	require.NoError(t, err)
	require.Equal(t, 2, ppCount(t, backup))

	// Since then one registered another address and one forgot its own.
	now := ppRegister(t, today, phone.ID, "now", deviceT0.Add(time.Hour))
	require.NotEqual(t, was.ID, now.ID)
	require.NoError(t, ForgetPhonePush(ctx, today, silent.ID))
	state, err = ReadKeptState(ctx, today)
	require.NoError(t, err)
	_, err = ApplyKeptState(ctx, backup, state, ApplyKeptOptions{Now: deviceT0.Add(time.Hour)})
	require.NoError(t, err)
	list, err := PhonePushes(ctx, backup)
	require.NoError(t, err)
	require.Equal(t, []PhonePush{now}, list)
	require.Equal(t, 1, ppCount(t, backup))
}

// The endpoint and the keys are in nothing a row prints, logs or marshals as.
func TestPhonePush_PrintsNoSecret(t *testing.T) {
	reg := ppReg("01PHONE", "secret")
	reg.ID, reg.Cursor = "01REG", "01SIGNAL"
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "reg", reg, "list", []PhonePush{reg})
	slog.New(slog.NewTextHandler(&log, nil)).Info("x", "reg", reg, "list", []PhonePush{reg})
	raw, err := json.Marshal([]PhonePush{reg})
	require.NoError(t, err)
	for _, text := range []string{log.String(), string(raw), fmt.Sprintf("%v %+v %#v %s", reg, reg, reg, []PhonePush{reg})} {
		require.Contains(t, text, "01REG")
		for _, secret := range []string{"push.example.org", "up/secret", reg.P256dh, reg.Auth} {
			require.NotContains(t, text, secret)
		}
	}
}
