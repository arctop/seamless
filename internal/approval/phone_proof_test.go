package approval

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// A phone's signature (plan:phone-app, design sections 5 and 13): VerifyPhone
// and PhonePause. The keys here are real P-256 keys in software; a phone's
// live in its hardware.

var proofT0 = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

// proofPhone is a paired phone with the private half of its approver key.
type proofPhone struct {
	phone store.Phone
	cred  store.ApproverCredential
	key   *ecdsa.PrivateKey
}

func proofDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func proofKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return k
}

// proofBeginPhone records a phone named name as waiting, with two fresh keys,
// and returns it, its code and its approver key.
func proofBeginPhone(t *testing.T, db *sql.DB, name string, now time.Time) (store.Phone, string, *ecdsa.PrivateKey) {
	t.Helper()
	transport, approver := proofKey(t), proofKey(t)
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(t, err)
	p, code, err := store.BeginPhonePairing(context.Background(), db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, now)
	require.NoError(t, err)
	return p, code, approver
}

// proofPairPhone pairs a phone named name all the way, as the terminal step
// does.
func proofPairPhone(t *testing.T, db *sql.DB, name string, now time.Time) proofPhone {
	t.Helper()
	p, code, key := proofBeginPhone(t, db, name, now)
	active, cred, err := store.ActivatePhone(context.Background(), db, code, p, now)
	require.NoError(t, err)
	require.Equal(t, store.ApproverPhone, cred.Kind)
	require.Equal(t, active.ID, cred.DeviceID)
	return proofPhone{phone: active, cred: cred, key: key}
}

// proofSign is key's signature over message, as a phone's keystore makes one:
// ASN.1 ECDSA over SHA-256.
func proofSign(t *testing.T, key *ecdsa.PrivateKey, message []byte) []byte {
	t.Helper()
	digest := sha256.Sum256(message)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	return sig
}

// proofUnlockMessage is a message a phone signs, built by phonemsg as every
// one is.
func proofUnlockMessage(t *testing.T, p proofPhone, project string) []byte {
	t.Helper()
	msg, err := phonemsg.Unlock{Challenge: []byte("0123456789abcdef0123456789abcdef"), Credential: p.cred.ID,
		Device: p.phone.ID, Project: project, Unlock: "01JUNLOCK"}.Message()
	require.NoError(t, err)
	return msg
}

func proofLastUsed(t *testing.T, db *sql.DB, id string) *time.Time {
	t.Helper()
	c, err := store.ApproverByID(context.Background(), db, id)
	require.NoError(t, err)
	return c.LastUsedAt
}

func TestVerifyPhone_ThePhonesOwnKeyVerifiesAndItsUseIsRecorded(t *testing.T) {
	db := proofDB(t)
	ctx := context.Background()
	p := proofPairPhone(t, db, "phone-one", proofT0)
	require.Nil(t, proofLastUsed(t, db, p.cred.ID))

	msg := proofUnlockMessage(t, p, "example-ops")
	at := proofT0.Add(3 * time.Minute)
	cred, err := VerifyPhone(ctx, db, p.phone.ID, msg, proofSign(t, p.key, msg), at)
	require.NoError(t, err)
	require.Equal(t, p.cred.ID, cred.ID)
	require.Equal(t, store.ApproverPhone, cred.Kind)
	require.Equal(t, p.phone.ID, cred.DeviceID)
	require.NotNil(t, cred.LastUsedAt)
	require.True(t, cred.LastUsedAt.Equal(at))

	used := proofLastUsed(t, db, p.cred.ID)
	require.NotNil(t, used, "a verified signature records the key's use")
	require.True(t, used.Equal(at))

	// A phone's key has no counter, so a second signature verifies as the
	// first did: what stops a replay is the caller's nonce, not this function.
	_, err = VerifyPhone(ctx, db, p.phone.ID, msg, proofSign(t, p.key, msg), at.Add(time.Minute))
	require.NoError(t, err)
}

// Every refusal is the same error with the same text: a caller, and through
// it a phone, learns only that the signature did not verify.
func TestVerifyPhone_EveryRefusalIsTheOneError(t *testing.T) {
	ctx := context.Background()
	type world struct {
		db      *sql.DB
		one     proofPhone
		two     proofPhone
		msg     []byte
		touchID store.ApproverCredential
		touch   *ecdsa.PrivateKey
	}
	build := func(t *testing.T) world {
		db := proofDB(t)
		w := world{db: db, one: proofPairPhone(t, db, "phone-one", proofT0), two: proofPairPhone(t, db, "phone-two", proofT0)}
		w.msg = proofUnlockMessage(t, w.one, "example-ops")
		// A Touch ID key, enrolled by its own code as always.
		w.touch = proofKey(t)
		point, err := w.touch.PublicKey.Bytes()
		require.NoError(t, err)
		code, _, err := store.MintEnrollCode(ctx, db, store.ApproverTouchID, store.ApproverKeyFingerprint(point), proofT0)
		require.NoError(t, err)
		svc := New(Config{DB: db, Now: func() time.Time { return proofT0 }})
		w.touchID, err = svc.EnrollTouchID(ctx, "Touch ID on Mac one", code,
			point, proofSign(t, w.touch, TouchIDEnrollMessage(code, point)))
		require.NoError(t, err)
		return w
	}
	// The cases that change nothing share one world; a case that revokes a
	// phone or rewrites a row gets its own.
	shared := build(t)
	for _, tc := range []struct {
		name string
		// arrange changes the world and returns the device, message and
		// signature offered.
		arrange func(t *testing.T, w *world) (string, []byte, []byte)
		// changes marks a case that changes the world for the ones after it.
		changes bool
	}{
		{"another phone's key signs for this phone", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.one.phone.ID, w.msg, proofSign(t, w.two.key, w.msg)
		}, false},
		{"this phone's signature offered in another phone's session", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.two.phone.ID, w.msg, proofSign(t, w.one.key, w.msg)
		}, false},
		{"a Touch ID key signs for the phone", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.one.phone.ID, w.msg, proofSign(t, w.touch, w.msg)
		}, false},
		{"a Touch ID credential's id named as the device", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.touchID.ID, w.msg, proofSign(t, w.touch, w.msg)
		}, false},
		{"the credential's id named as the device", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.one.cred.ID, w.msg, proofSign(t, w.one.key, w.msg)
		}, false},
		{"no such device", func(t *testing.T, w *world) (string, []byte, []byte) {
			return "01JNOSUCHDEVICE", w.msg, proofSign(t, w.one.key, w.msg)
		}, false},
		{"no device named", func(t *testing.T, w *world) (string, []byte, []byte) {
			return "", w.msg, proofSign(t, w.one.key, w.msg)
		}, false},
		{"a phone that still waits for the terminal step", func(t *testing.T, w *world) (string, []byte, []byte) {
			p, _, key := proofBeginPhone(t, w.db, "phone-three", proofT0)
			return p.ID, w.msg, proofSign(t, key, w.msg)
		}, false},
		{"a revoked phone", func(t *testing.T, w *world) (string, []byte, []byte) {
			_, _, err := store.RevokeDeviceEndingAccess(ctx, w.db, w.one.phone.ID, "console", proofT0.Add(time.Minute))
			require.NoError(t, err)
			return w.one.phone.ID, w.msg, proofSign(t, w.one.key, w.msg)
		}, true},
		{"a phone no longer active whose credential row is still there", func(t *testing.T, w *world) (string, []byte, []byte) {
			_, err := w.db.ExecContext(ctx, `UPDATE devices SET status = ? WHERE id = ?`, store.DeviceRevoked, w.one.phone.ID)
			require.NoError(t, err)
			return w.one.phone.ID, w.msg, proofSign(t, w.one.key, w.msg)
		}, true},
		{"a credential row that holds another key than the phone's row", func(t *testing.T, w *world) (string, []byte, []byte) {
			other := proofKey(t)
			point, err := other.PublicKey.Bytes()
			require.NoError(t, err)
			_, err = w.db.ExecContext(ctx, `UPDATE approver_credentials SET public_key = ? WHERE id = ?`, point, w.one.cred.ID)
			require.NoError(t, err)
			return w.one.phone.ID, w.msg, proofSign(t, other, w.msg)
		}, true},
		{"one byte of the message changed", func(t *testing.T, w *world) (string, []byte, []byte) {
			sig := proofSign(t, w.one.key, w.msg)
			changed := append([]byte(nil), w.msg...)
			changed[len(changed)-2] ^= 0x01
			return w.one.phone.ID, changed, sig
		}, false},
		{"a signature over another message", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.one.phone.ID, w.msg, proofSign(t, w.one.key, proofUnlockMessage(t, w.one, "example-finance"))
		}, false},
		{"the same members under the Touch ID tag", func(t *testing.T, w *world) (string, []byte, []byte) {
			touch := TouchIDApproveMessage("01JREQ", []byte("challenge"), "digest", "read and write", For1h)
			return w.one.phone.ID, w.msg, proofSign(t, w.one.key, touch)
		}, false},
		{"no signature", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.one.phone.ID, w.msg, nil
		}, false},
		{"bytes that are no signature", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.one.phone.ID, w.msg, []byte("not a signature at all")
		}, false},
		{"a signature with a byte after it", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.one.phone.ID, w.msg, append(proofSign(t, w.one.key, w.msg), 0x00)
		}, false},
		{"an empty message", func(t *testing.T, w *world) (string, []byte, []byte) {
			return w.one.phone.ID, nil, proofSign(t, w.one.key, nil)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := shared
			if tc.changes {
				w = build(t)
			}
			device, msg, sig := tc.arrange(t, &w)
			_, err := VerifyPhone(ctx, w.db, device, msg, sig, proofT0.Add(2*time.Minute))
			require.ErrorIs(t, err, ErrPhoneSignature)
			require.Equal(t, "approval.VerifyPhone: "+ErrPhoneSignature.Error(), err.Error(),
				"a refusal says nothing but that the signature does not verify")
			// A refused signature records no use, of any credential.
			for _, id := range []string{w.one.cred.ID, w.two.cred.ID, w.touchID.ID} {
				if c, cerr := store.ApproverByID(ctx, w.db, id); cerr == nil {
					require.Nil(t, c.LastUsedAt, "credential %s", id)
				}
			}
		})
	}
}

// A store that cannot be read refuses, and is not a bad signature: the caller
// must not count it toward the pause.
func TestVerifyPhone_AFailedReadIsNoBadSignature(t *testing.T) {
	db := proofDB(t)
	p := proofPairPhone(t, db, "phone-one", proofT0)
	msg := proofUnlockMessage(t, p, "example-ops")
	sig := proofSign(t, p.key, msg)
	require.NoError(t, db.Close())
	_, err := VerifyPhone(context.Background(), db, p.phone.ID, msg, sig, proofT0)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrPhoneSignature)

	_, err = VerifyPhone(context.Background(), nil, p.phone.ID, msg, sig, proofT0)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrPhoneSignature)
}

// A phone revoked between the read of its key and the record of its use is
// refused: the use is written to the credential's own row, which the
// revocation deleted.
func TestVerifyPhone_ARevocationEndsTheKeyAtOnce(t *testing.T) {
	db := proofDB(t)
	ctx := context.Background()
	p := proofPairPhone(t, db, "phone-one", proofT0)
	msg := proofUnlockMessage(t, p, "example-ops")
	sig := proofSign(t, p.key, msg)
	_, err := VerifyPhone(ctx, db, p.phone.ID, msg, sig, proofT0)
	require.NoError(t, err)

	_, ended, err := store.RevokeDeviceEndingAccess(ctx, db, p.phone.ID, "console", proofT0.Add(time.Minute))
	require.NoError(t, err)
	require.EqualValues(t, 1, ended.Credentials)
	_, err = VerifyPhone(ctx, db, p.phone.ID, msg, sig, proofT0.Add(2*time.Minute))
	require.ErrorIs(t, err, ErrPhoneSignature)

	// Paired again under the same name, the phone has another key: the old
	// one signs nothing for the new device either.
	again := proofPairPhone(t, db, "phone-one", proofT0.Add(3*time.Minute))
	_, err = VerifyPhone(ctx, db, again.phone.ID, msg, sig, proofT0.Add(4*time.Minute))
	require.ErrorIs(t, err, ErrPhoneSignature)
}

func TestPhonePause_FiveBadSignaturesInTenMinutesPauseForFifteen(t *testing.T) {
	now := proofT0
	p := NewPhonePause(func() time.Time { return now })
	const phone, other = "01JPHONEONE", "01JPHONETWO"

	require.NoError(t, p.Check(phone))
	for i := range PhonePauseFailures - 1 {
		p.Failed(phone)
		require.NoError(t, p.Check(phone), "failure %d does not pause", i+1)
		now = now.Add(time.Minute)
	}
	p.Failed(phone)
	at := now
	err := p.Check(phone)
	var paused *PhonePausedError
	require.ErrorAs(t, err, &paused)
	require.True(t, paused.Until.Equal(at.Add(PhonePauseLength)), "the pause lasts fifteen minutes from the fifth failure")
	require.Equal(t, 15*time.Minute, PhonePauseLength)
	require.Equal(t, 10*time.Minute, PhonePauseWindow)
	require.Equal(t, 5, PhonePauseFailures)

	// Another phone decides on.
	require.NoError(t, p.Check(other))

	// More failures while paused neither count nor move the end.
	now = now.Add(5 * time.Minute)
	for range 20 {
		p.Failed(phone)
	}
	require.ErrorAs(t, p.Check(phone), &paused)
	require.True(t, paused.Until.Equal(at.Add(PhonePauseLength)))

	// One second before the end it holds; at the end it is over, and the
	// count starts again from nothing.
	now = at.Add(PhonePauseLength - time.Second)
	require.Error(t, p.Check(phone))
	now = at.Add(PhonePauseLength)
	require.NoError(t, p.Check(phone))
	for range PhonePauseFailures - 1 {
		p.Failed(phone)
	}
	require.NoError(t, p.Check(phone))
	p.Failed(phone)
	require.Error(t, p.Check(phone))
}

func TestPhonePause_TheWindowSlides(t *testing.T) {
	now := proofT0
	p := NewPhonePause(func() time.Time { return now })
	const phone = "01JPHONEONE"

	// Four failures, then one a full window after the first: that one finds
	// three still inside the window and does not pause.
	p.Failed(phone)
	for range PhonePauseFailures - 2 {
		now = now.Add(time.Minute)
		p.Failed(phone)
	}
	now = proofT0.Add(PhonePauseWindow)
	p.Failed(phone)
	require.NoError(t, p.Check(phone), "the first failure is ten minutes old and no longer counts")
	// One more inside the window of the second failure makes five.
	p.Failed(phone)
	require.Error(t, p.Check(phone))

	// A failure every three minutes never has five inside ten.
	now = proofT0
	slow := NewPhonePause(func() time.Time { return now })
	for range 40 {
		slow.Failed(phone)
		require.NoError(t, slow.Check(phone))
		now = now.Add(3 * time.Minute)
	}
}

func TestPhonePause_ItsMemoryIsBounded(t *testing.T) {
	now := proofT0
	p := NewPhonePause(func() time.Time { return now })
	const paused = "01JPHONEPAUSED"
	for range PhonePauseFailures {
		p.Failed(paused)
	}
	require.Error(t, p.Check(paused))

	for i := range 4 * phonePauseMax {
		p.Failed(fmt.Sprintf("01JPHONE%05d", i))
		now = now.Add(time.Millisecond)
	}
	p.mu.Lock()
	held := len(p.phones)
	p.mu.Unlock()
	require.LessOrEqual(t, held, phonePauseMax)
	require.Error(t, p.Check(paused), "a paused phone is not forgotten to make room for phones that only failed")

	// A phone whose failures aged out is forgotten at its next check.
	const once = "01JPHONEONCE"
	p.Failed(once)
	now = now.Add(PhonePauseWindow)
	require.NoError(t, p.Check(once))
	p.mu.Lock()
	_, kept := p.phones[once]
	p.mu.Unlock()
	require.False(t, kept)

	// No device, nothing counted.
	p.Failed("")
	require.NoError(t, p.Check(""))
}

func TestPhonePause_TheZeroValueAndManyCallersAtOnce(t *testing.T) {
	var p PhonePause
	require.NoError(t, p.Check("01JPHONEONE"))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 50 {
				p.Failed(fmt.Sprintf("01JPHONE%d", (i+j)%3))
				_ = p.Check(fmt.Sprintf("01JPHONE%d", j%3))
			}
		}()
	}
	wg.Wait()
	var paused *PhonePausedError
	require.True(t, errors.As(p.Check("01JPHONE0"), &paused))
}
