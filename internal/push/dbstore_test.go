package push

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// dbPhone pairs a phone in db, and returns its device id.
func dbPhone(t *testing.T, db *sql.DB, name string, seed byte) string {
	t.Helper()
	point := func(b byte) []byte { return append([]byte{0x04}, bytes.Repeat([]byte{b}, 64)...) }
	p, code, err := store.BeginPhonePairing(t.Context(), db, store.NewPhone{Name: name, TransportKey: append([]byte("spki:"), point(seed)...),
		TransportPoint: point(seed), ApproverKey: point(seed + 1), ApproverSPKI: append([]byte("spki:"), point(seed+1)...), From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.2.3", AppSecurity: store.PhoneSecurityTEE}, time.Now())
	require.NoError(t, err)
	p, _, err = store.ActivatePhone(t.Context(), db, code, p, time.Now())
	require.NoError(t, err)
	return p.ID
}

func dbRegister(t *testing.T, db *sql.DB, device string, r Registration) {
	t.Helper()
	_, err := store.RegisterPhonePush(t.Context(), db,
		store.PhonePush{DeviceID: device, Kind: r.Kind, Endpoint: r.Endpoint, P256dh: r.P256dh, Auth: r.Auth}, time.Now())
	require.NoError(t, err)
}

// What the Store promises, asked of both: the daemon's own and the one the
// Worker's tests run on, so those hold for the daemon's.
func TestStore_BothKeepItsPromises(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	one, two := dbPhone(t, db, "phone-one", 1), dbPhone(t, db, "phone-two", 3)
	mem, regs := NewMemoryStore(), 0
	for name, c := range map[string]struct {
		store    Store
		register func(device string, r Registration)
		revoke   func(device string)
		last     func(device string) Result
	}{
		"memory": {mem, func(device string, r Registration) {
			regs++
			mem.Register(Subscription{ID: fmt.Sprintf("01REG%d", regs), Device: device, Registration: r})
		}, mem.Revoke, func(device string) Result { _, last, _ := mem.Phone(device); return last }},
		"database": {NewStore(db), func(device string, r Registration) { dbRegister(t, db, device, r) }, func(device string) {
			_, err := store.RevokeDevice(t.Context(), db, device, store.DeviceByConsole, time.Now())
			require.NoError(t, err)
		}, func(device string) Result {
			states, err := States(t.Context(), db)
			require.NoError(t, err)
			for _, s := range states {
				if s.Device == device {
					return s.Last
				}
			}
			return Result{}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, s := t.Context(), c.store
			list := func() map[string]Subscription {
				subs, err := s.PushSubscriptions(ctx)
				require.NoError(t, err)
				out := map[string]Subscription{}
				for _, sub := range subs {
					out[sub.Device] = sub
				}
				require.Len(t, out, len(subs), "one a phone")
				return out
			}
			require.Empty(t, list())
			first := ppNewPhone(t).registration(KindFCM, "https://fcm.googleapis.com/wp/one")
			c.register(one, first)
			c.register(two, first)
			old := list()[one]
			require.Equal(t, Subscription{ID: old.ID, Device: one, Registration: first}, old)
			require.NotEqual(t, old.ID, list()[two].ID)
			res := Result{At: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC), Outcome: Later, Status: 503}
			require.NoError(t, s.AdvancePush(ctx, old.ID, "01CURSOR"))
			require.NoError(t, s.RecordPush(ctx, old.ID, res))
			require.Equal(t, res, c.last(one))
			require.Zero(t, c.last(two))
			require.Equal(t, "01CURSOR", list()[one].Cursor)
			require.Empty(t, list()[two].Cursor)

			second := ppNewPhone(t).registration(KindUnifiedPush, "https://push.example.net/up")
			c.register(one, second)
			now := list()[one]
			require.NotEqual(t, old.ID, now.ID)
			require.Equal(t, Subscription{ID: now.ID, Device: one, Registration: second, Cursor: "01CURSOR"}, now)
			require.Zero(t, c.last(one))
			require.NoError(t, s.AdvancePush(ctx, old.ID, "01LATE"))
			require.NoError(t, s.RecordPush(ctx, old.ID, res))
			require.NoError(t, s.DeletePush(ctx, old.ID))
			require.Equal(t, now, list()[one], "an answer of the old one is not about the new one")
			require.Zero(t, c.last(one))

			require.NoError(t, s.DeletePush(ctx, now.ID))
			c.revoke(two)
			require.Empty(t, list())
		})
	}
}

// With the daemon's own store and no phone registered, one read of the
// registrations as it starts is all it ever asks the database, whatever begins
// to wait; and nothing leaves the computer.
func TestWorker_NothingRegisteredInTheDatabase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		dbPhone(t, r.db, "phone-one", 1) // paired, and not registered
		r.inDB = true
		r.start()
		defer r.halt()
		asked := r.stmts.take()
		require.Len(t, asked, 1)
		require.Contains(t, asked[0], "FROM phone_push")
		r.gate()
		r.access()
		r.pass(24 * time.Hour)
		pwNothing(r)
	})
}

// The same daemon with a phone registered: it is woken; and once it is revoked
// and the worker is told, not a statement more.
func TestWorker_TheDatabasesPhoneIsWokenUntilItIsRevoked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		device := dbPhone(t, r.db, "phone-one", 1)
		r.inDB = true
		r.start()
		defer r.halt()
		dbRegister(t, r.db, device, r.sub("", "").Registration)
		r.worker.Changed()
		synctest.Wait()
		id := r.gate()
		require.Equal(t, []string{r.signal(id)}, r.pushed())
		states, err := States(context.Background(), r.db)
		require.NoError(t, err)
		require.Len(t, states, 1)
		require.Equal(t, State{Device: device, Kind: KindUnifiedPush, Host: "push.example.net",
			Last: Result{At: states[0].Last.At, Outcome: Sent, Status: 201}}, states[0])
		require.False(t, states[0].Failed())

		_, err = store.RevokeDevice(context.Background(), r.db, device, store.DeviceByConsole, time.Now())
		require.NoError(t, err)
		r.worker.Changed()
		synctest.Wait()
		r.stmts.take()
		r.gate()
		r.pass(24 * time.Hour)
		require.Len(t, r.pushed(), 1)
		require.Empty(t, r.stmts.take())
	})
}

// 403: the push service does not take this install's key for that endpoint. The
// registration stays and says so until the phone makes another one; each signal
// is tried once, and the first after that goes through.
func TestWorker_AnotherKeysEndpointAsksForAnotherRegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwOne(t)
		defer r.halt()
		r.svc.answers(403)
		r.gate()
		r.pass(time.Hour)
		require.Len(t, r.svc.requests(), 1, "not tried again")
		sub, last, ok := r.mem.Phone(pwPhone)
		require.True(t, ok, "and not deleted")
		require.Equal(t, Result{At: last.At, Outcome: RegisterAgain, Status: 403}, last)
		require.NotEmpty(t, sub.Cursor)
		r.gate()
		require.Len(t, r.svc.requests(), 2, "what waits next is tried too")

		again := r.sub("01REGTWO", pwPhone)
		again.Endpoint = "https://push2.example.net" + pwPath
		r.mem.Register(again)
		r.worker.Changed()
		r.svc.answers(201)
		r.pass(time.Minute)
		r.gate()
		_, last, _ = r.mem.Phone(pwPhone)
		require.Equal(t, Sent, last.Outcome)
	})
}
