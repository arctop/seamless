package approval

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// A paired phone's unlock of a locked project (phone_unlock.go; plan:phone-app,
// step A12, design section 7). The phones are proof's (phone_proof_test.go):
// real P-256 keys in software.

// unlockClock is a clock a test moves.
type unlockClock struct{ at time.Time }

func (c *unlockClock) now() time.Time { return c.at }

// unlockService is an approval service over db on clock, with its recorder.
// Every test here builds its service through it: the one place that turns
// the phones feature on (Config.Phones, once step A5's switch is merged).
func unlockService(t *testing.T, db *sql.DB, clock *unlockClock, tune func(*Config)) (*Service, *events.Recorder) {
	t.Helper()
	rec := events.NewRecorder(db)
	cfg := Config{DB: db, Events: rec, Now: clock.now}
	if tune != nil {
		tune(&cfg)
	}
	return New(cfg), rec
}

// unlockKeyHash is the hash of p's transport key, as the edge names it on a
// request of p's session.
func unlockKeyHash(p proofPhone) string { return devices.PublicKeyHash(p.phone.PublicKey) }

// unlockSigned is p's signature over the unlock tk, the message built from
// the ticket's own members as a phone builds it.
func unlockSigned(t *testing.T, p proofPhone, tk PhoneUnlockTicket) []byte {
	t.Helper()
	msg, err := phonemsg.Unlock{Challenge: tk.Challenge, Credential: tk.Credential, Device: tk.Device, Project: tk.Project,
		Unlock: tk.Unlock}.Message()
	require.NoError(t, err)
	return proofSign(t, p.key, msg)
}

func unlockLive(t *testing.T, db *sql.DB, at time.Time) []store.ConsoleUnlock {
	t.Helper()
	rows, err := store.AllLiveConsoleUnlocks(context.Background(), db, at)
	require.NoError(t, err)
	return rows
}

// The phone begins its own unlock, signs it once, and the project is open for
// that phone for three hours: a row under the phone's token hash, proven by
// the phone's credential, recorded with proof phone and the device. The same
// signature opens nothing a second time.
func TestPhoneUnlock_OpensOnceForThePhoneThatSigned(t *testing.T) {
	db := proofDB(t)
	ctx := context.Background()
	clock := &unlockClock{at: proofT0}
	svc, rec := unlockService(t, db, clock, nil)
	one := proofPairPhone(t, db, "phone-one", proofT0)

	tk, err := svc.BeginPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.NoError(t, err)
	require.Equal(t, "example-finance", tk.Project)
	require.Equal(t, one.phone.ID, tk.Device)
	require.Equal(t, one.cred.ID, tk.Credential, "the phone's own approver credential")
	require.Len(t, tk.Challenge, 32)
	require.Equal(t, proofT0.Add(5*time.Minute), tk.ExpiresAt, "five minutes to sign")
	require.Empty(t, unlockLive(t, db, proofT0), "begun is not open")

	clock.at = proofT0.Add(time.Minute)
	sig := unlockSigned(t, one, tk)
	got, err := svc.FinishPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance", tk.Unlock, sig)
	require.NoError(t, err)
	require.Equal(t, store.ConsoleUnlockLive, got.Status)
	require.Equal(t, store.HashPhoneUnlock(one.phone.ID, unlockKeyHash(one)), got.TokenHash)
	require.Equal(t, one.cred.ID, got.Credential)
	require.Equal(t, 3*time.Hour, got.Lease)
	require.Equal(t, clock.at.Add(3*time.Hour), *got.ExpiresAt)
	used := proofLastUsed(t, db, one.cred.ID)
	require.NotNil(t, used, "the key's use is recorded")

	evs, err := rec.ByKinds(ctx, []core.EventKind{EventConsoleUnlocked}, "", "", 10)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	require.Equal(t, got.ID, evs[0].ItemID)
	require.Equal(t, "example-finance", evs[0].ProjectSlug)
	require.Equal(t, ProofPhone, evs[0].Payload["proof"])
	require.Equal(t, one.phone.ID, evs[0].Payload["device"])
	require.Equal(t, one.cred.ID, evs[0].Payload["credential"])
	require.EqualValues(t, 3*60*60, evs[0].Payload["seconds"])

	// Replayed: the same body again, and the same signature for a fresh
	// begin of the same project.
	_, err = svc.FinishPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance", tk.Unlock, sig)
	require.ErrorIs(t, err, ErrPhoneTicket)
	again, err := svc.BeginPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.NoError(t, err)
	_, err = svc.FinishPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance", again.Unlock, sig)
	require.ErrorIs(t, err, ErrPhoneSignature, "a signature is for one unlock")
	require.Len(t, unlockLive(t, db, clock.at), 1)
	evs, err = rec.ByKinds(ctx, []core.EventKind{EventConsoleUnlocked}, "", "", 10)
	require.NoError(t, err)
	require.Len(t, evs, 1, "a refused finish records no unlock")

	// What the phone has open, until its time.
	open, err := svc.PhoneUnlocks(ctx, one.phone.ID, unlockKeyHash(one))
	require.NoError(t, err)
	require.Equal(t, []PhoneUnlocked{{Unlock: got.ID, Project: "example-finance", ExpiresAt: *got.ExpiresAt}}, open)
	clock.at = got.ExpiresAt.Add(-time.Second)
	open, err = svc.PhoneUnlocks(ctx, one.phone.ID, unlockKeyHash(one))
	require.NoError(t, err)
	require.Len(t, open, 1)
	clock.at = *got.ExpiresAt
	open, err = svc.PhoneUnlocks(ctx, one.phone.ID, unlockKeyHash(one))
	require.NoError(t, err)
	require.Empty(t, open, "it ends at its time")
}

// peer_auth.max_lease caps a phone's unlock as it caps a browser's.
func TestPhoneUnlock_IsCappedByMaxLease(t *testing.T) {
	db := proofDB(t)
	ctx := context.Background()
	clock := &unlockClock{at: proofT0}
	svc, _ := unlockService(t, db, clock, func(c *Config) { c.LeaseCap = 40 * time.Minute })
	one := proofPairPhone(t, db, "phone-one", proofT0)
	tk, err := svc.BeginPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.NoError(t, err)
	got, err := svc.FinishPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance", tk.Unlock, unlockSigned(t, one, tk))
	require.NoError(t, err)
	require.Equal(t, proofT0.Add(40*time.Minute), *got.ExpiresAt)
	require.Less(t, 40*time.Minute, config.DefaultMaxLease)
}

// Every signature that was not made by this phone's approver key over this
// unlock is refused, and opens nothing.
func TestPhoneUnlock_RefusesWhatWasSignedForSomethingElse(t *testing.T) {
	db := proofDB(t)
	ctx := context.Background()
	clock := &unlockClock{at: proofT0}
	svc, rec := unlockService(t, db, clock, nil)
	one := proofPairPhone(t, db, "phone-one", proofT0)
	two := proofPairPhone(t, db, "phone-two", proofT0)
	oneKey, twoKey := unlockKeyHash(one), unlockKeyHash(two)
	begin := func(p proofPhone, project string) PhoneUnlockTicket {
		tk, err := svc.BeginPhoneUnlock(ctx, p.phone.ID, unlockKeyHash(p), project)
		require.NoError(t, err)
		return tk
	}
	fin := begin(one, "example-finance")
	legal := begin(one, "example-legal")
	finAgain := begin(one, "example-finance")
	twos := begin(two, "example-finance")
	message := func(u phonemsg.Unlock) []byte {
		msg, err := u.Message()
		require.NoError(t, err)
		return msg
	}
	own := phonemsg.Unlock{Challenge: fin.Challenge, Credential: fin.Credential, Device: fin.Device, Project: fin.Project, Unlock: fin.Unlock}
	// A decision with the same members, as far as it has them: the decision's
	// tag makes it other bytes.
	decision, err := phonemsg.Decision{Challenge: fin.Challenge, Credential: fin.Credential, Device: fin.Device, Decision: "unlock",
		Items: []phonemsg.Item{{ID: fin.Unlock, Hash: fin.Project}}, Ticket: fin.Unlock}.Message()
	require.NoError(t, err)
	// The unlock's own JSON under the decision's tag: the same bytes after
	// the tag, signed for another purpose.
	body := message(own)[len(phonemsg.TagUnlock)+1:]
	crossed := append(append([]byte(phonemsg.TagDecision), 0), body...)

	type refusal struct {
		name    string
		device  string
		keyHash string
		project string
		unlock  string
		sig     []byte
		want    error
	}
	other := func(mutate func(*phonemsg.Unlock)) []byte {
		u := own
		mutate(&u)
		return proofSign(t, one.key, message(u))
	}
	for _, r := range []refusal{
		{"another project's signature", one.phone.ID, oneKey, "example-finance", fin.Unlock, unlockSigned(t, one, legal), ErrPhoneSignature},
		{"this unlock under another project", one.phone.ID, oneKey, "example-legal", fin.Unlock, unlockSigned(t, one, fin), ErrPhoneTicket},
		{"another unlock of the same project", one.phone.ID, oneKey, "example-finance", fin.Unlock, unlockSigned(t, one, finAgain), ErrPhoneSignature},
		{"another phone's key over this unlock", one.phone.ID, oneKey, "example-finance", fin.Unlock, unlockSigned(t, two, fin), ErrPhoneSignature},
		{"another phone's signature over its own unlock", one.phone.ID, oneKey, "example-finance", fin.Unlock, unlockSigned(t, two, twos), ErrPhoneSignature},
		{"another phone finishing this unlock", two.phone.ID, twoKey, "example-finance", fin.Unlock, unlockSigned(t, two, fin), ErrPhoneTicket},
		{"another phone with this phone's signature", two.phone.ID, twoKey, "example-finance", fin.Unlock, unlockSigned(t, one, fin), ErrPhoneTicket},
		{"this phone under another phone's key hash", one.phone.ID, twoKey, "example-finance", fin.Unlock, unlockSigned(t, one, fin), ErrPhoneTicket},
		{"a decision of the same members", one.phone.ID, oneKey, "example-finance", fin.Unlock, proofSign(t, one.key, decision), ErrPhoneSignature},
		{"the same bytes under the decision's tag", one.phone.ID, oneKey, "example-finance", fin.Unlock, proofSign(t, one.key, crossed), ErrPhoneSignature},
		{"the bytes without their tag", one.phone.ID, oneKey, "example-finance", fin.Unlock, proofSign(t, one.key, body), ErrPhoneSignature},
		{"another credential named", one.phone.ID, oneKey, "example-finance", fin.Unlock, other(func(u *phonemsg.Unlock) { u.Credential = two.cred.ID }), ErrPhoneSignature},
		{"another device named", one.phone.ID, oneKey, "example-finance", fin.Unlock, other(func(u *phonemsg.Unlock) { u.Device = two.phone.ID }), ErrPhoneSignature},
		{"another challenge", one.phone.ID, oneKey, "example-finance", fin.Unlock, other(func(u *phonemsg.Unlock) { u.Challenge = legal.Challenge }), ErrPhoneSignature},
		{"no signature", one.phone.ID, oneKey, "example-finance", fin.Unlock, nil, ErrPhoneSignature},
		{"an unlock that never was", one.phone.ID, oneKey, "example-finance", "01NOSUCHUNLOCK", unlockSigned(t, one, fin), ErrPhoneTicket},
	} {
		_, err := svc.FinishPhoneUnlock(ctx, r.device, r.keyHash, r.project, r.unlock, r.sig)
		require.ErrorIs(t, err, r.want, r.name)
		require.Empty(t, unlockLive(t, db, clock.at), "%s opened something", r.name)
	}
	evs, err := rec.ByKinds(ctx, []core.EventKind{EventConsoleUnlocked}, "", "", 10)
	require.NoError(t, err)
	require.Empty(t, evs)

	// An expired ceremony: the right signature, a second too late.
	clock.at = proofT0.Add(5 * time.Minute)
	_, err = svc.FinishPhoneUnlock(ctx, one.phone.ID, oneKey, "example-finance", fin.Unlock, unlockSigned(t, one, fin))
	require.ErrorIs(t, err, ErrPhoneTicket)
	require.Empty(t, unlockLive(t, db, clock.at))

	// The control: a second before that the same call opens it, so every
	// refusal above was of what was signed, not of the test's own mistake.
	clock.at = proofT0.Add(5*time.Minute - time.Second)
	_, err = svc.FinishPhoneUnlock(ctx, one.phone.ID, oneKey, "example-finance", fin.Unlock, unlockSigned(t, one, fin))
	require.NoError(t, err)
	require.Len(t, unlockLive(t, db, clock.at), 1)
}

// A server whose file keeps phones away from locked projects begins nothing
// and stores nothing, makes no unlock live that was begun before, and shows
// none as open.
func TestPhoneUnlock_KeptOutStoresNothing(t *testing.T) {
	db := proofDB(t)
	ctx := context.Background()
	clock := &unlockClock{at: proofT0}
	open, _ := unlockService(t, db, clock, nil)
	kept, rec := unlockService(t, db, clock, func(c *Config) { c.PhonesKeptOut = true })
	one := proofPairPhone(t, db, "phone-one", proofT0)
	require.False(t, open.PhoneUnlocksKeptOut())
	require.True(t, kept.PhoneUnlocksKeptOut())

	_, err := kept.BeginPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.ErrorIs(t, err, ErrPhoneKeptOut)
	var rows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM console_unlocks`).Scan(&rows))
	require.Zero(t, rows, "nothing is stored for a refused begin")

	// Begun and opened before the setting: a restart with it on.
	tk, err := open.BeginPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.NoError(t, err)
	_, err = kept.FinishPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance", tk.Unlock, unlockSigned(t, one, tk))
	require.ErrorIs(t, err, ErrPhoneKeptOut)
	require.Empty(t, unlockLive(t, db, proofT0))
	_, err = open.FinishPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance", tk.Unlock, unlockSigned(t, one, tk))
	require.NoError(t, err)
	shown, err := kept.PhoneUnlocks(ctx, one.phone.ID, unlockKeyHash(one))
	require.NoError(t, err)
	require.Empty(t, shown)
	// Locking it again is never held back: it only takes access away.
	n, err := kept.EndPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	evs, err := rec.ByKinds(ctx, []core.EventKind{EventConsoleUnlocked}, "", "", 10)
	require.NoError(t, err)
	require.Len(t, evs, 1, "only the service that lets phones in recorded one")
}

// Only an active phone, under the transport key it is paired with, begins an
// unlock; a restricted account never does.
func TestPhoneUnlock_OnlyAPairedPhoneBegins(t *testing.T) {
	db := proofDB(t)
	ctx := context.Background()
	clock := &unlockClock{at: proofT0}
	svc, _ := unlockService(t, db, clock, nil)
	one := proofPairPhone(t, db, "phone-one", proofT0)
	two := proofPairPhone(t, db, "phone-two", proofT0)
	waiting, _, _ := proofBeginPhone(t, db, "phone-three", proofT0)

	for name, ask := range map[string][2]string{
		"no device":                 {"", unlockKeyHash(one)},
		"a device that never was":   {"01NOSUCHDEVICE", unlockKeyHash(one)},
		"a phone that still waits":  {waiting.ID, devices.PublicKeyHash(waiting.PublicKey)},
		"another phone's key hash":  {one.phone.ID, unlockKeyHash(two)},
		"a key hash that is no one": {one.phone.ID, "not-a-hash"},
	} {
		_, err := svc.BeginPhoneUnlock(ctx, ask[0], ask[1], "example-finance")
		require.ErrorIs(t, err, ErrPhoneNotPaired, name)
	}
	_, _, err := store.RevokeDeviceEndingAccess(ctx, db, two.phone.ID, store.DeviceByConsole, proofT0)
	require.NoError(t, err)
	_, err = svc.BeginPhoneUnlock(ctx, two.phone.ID, unlockKeyHash(two), "example-finance")
	require.ErrorIs(t, err, ErrPhoneNotPaired, "a revoked phone")
	var rows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM console_unlocks`).Scan(&rows))
	require.Zero(t, rows)

	// A restricted account's request reaches none of it.
	policy, err := access.New(config.PeerAuth{Owner: "owner", Restricted: config.BareRestricted("_example_agent")},
		func(n string) (access.Account, error) {
			if n == "owner" {
				return access.Account{UID: 501, Name: "owner"}, nil
			}
			return access.Account{UID: 502, Name: n}, nil
		})
	require.NoError(t, err)
	v, ok := policy.PeerView(502)
	require.True(t, ok)
	rctx := access.WithView(ctx, v)
	_, err = svc.BeginPhoneUnlock(rctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.ErrorIs(t, err, ErrRestricted)
	_, err = svc.FinishPhoneUnlock(rctx, one.phone.ID, unlockKeyHash(one), "example-finance", "01X", nil)
	require.ErrorIs(t, err, ErrRestricted)
	_, err = svc.EndPhoneUnlock(rctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.ErrorIs(t, err, ErrRestricted)
}

// A revoked phone's unlock is over at once, the one it began and had not
// signed too: its signature, valid a moment ago, opens nothing.
func TestPhoneUnlock_ARevocationEndsItAndWhatWaits(t *testing.T) {
	db := proofDB(t)
	ctx := context.Background()
	clock := &unlockClock{at: proofT0}
	svc, _ := unlockService(t, db, clock, nil)
	one := proofPairPhone(t, db, "phone-one", proofT0)
	tk, err := svc.BeginPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance")
	require.NoError(t, err)
	_, err = svc.FinishPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-finance", tk.Unlock, unlockSigned(t, one, tk))
	require.NoError(t, err)
	waits, err := svc.BeginPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-legal")
	require.NoError(t, err)
	sig := unlockSigned(t, one, waits)

	_, _, err = store.RevokeDeviceEndingAccess(ctx, db, one.phone.ID, store.DeviceByConsole, proofT0)
	require.NoError(t, err)
	require.Empty(t, unlockLive(t, db, proofT0))
	open, err := svc.PhoneUnlocks(ctx, one.phone.ID, unlockKeyHash(one))
	require.NoError(t, err)
	require.Empty(t, open)
	_, err = svc.FinishPhoneUnlock(ctx, one.phone.ID, unlockKeyHash(one), "example-legal", waits.Unlock, sig)
	require.ErrorIs(t, err, ErrPhoneTicket)
	require.Empty(t, unlockLive(t, db, proofT0))
}
