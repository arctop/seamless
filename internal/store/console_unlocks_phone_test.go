package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/phonemsg"
)

// A paired phone's console unlocks in the store (console_unlocks_phone.go;
// plan:phone-app, step A12).

// unlockPhPoint is a stand-in for an uncompressed P-256 point: the store
// never parses a key.
func unlockPhPoint(seed string) []byte {
	b := make([]byte, 65)
	b[0] = 0x04
	sum := sha256.Sum256([]byte(seed))
	copy(b[1:], sum[:])
	copy(b[33:], sum[:])
	return b
}

// unlockPhPair pairs a phone named name with keys made of seed all the way,
// and returns it with the hash of its transport key, as the edge names it.
func unlockPhPair(t *testing.T, db *sql.DB, name, seed string, now time.Time) (Phone, string) {
	t.Helper()
	ctx := context.Background()
	transport, approver := unlockPhPoint("transport:"+seed), unlockPhPoint("approver:"+seed)
	waiting, code, err := BeginPhonePairing(ctx, db, NewPhone{Name: name, TransportKey: append([]byte("spki:"), transport...),
		TransportPoint: transport, ApproverKey: approver, ApproverSPKI: append([]byte("spki:"), approver...), From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: PhoneSecurityTEE}, now)
	require.NoError(t, err)
	active, _, err := ActivatePhone(ctx, db, code, waiting, now)
	require.NoError(t, err)
	return active, keyHashOf(active.PublicKey)
}

// unlockPhLive opens project for the phone: begun and granted at now.
func unlockPhLive(t *testing.T, db *sql.DB, p Phone, keyHash, project string, now time.Time) ConsoleUnlock {
	t.Helper()
	ctx := context.Background()
	u, err := BeginPhoneUnlock(ctx, db, project, p.ID, keyHash, 3*time.Hour, 5*time.Minute, now)
	require.NoError(t, err)
	live, err := GrantConsoleUnlock(ctx, db, u.ID, u.TokenHash, "01PHONECREDENTIAL", now)
	require.NoError(t, err)
	return live
}

func unlockPhStatus(t *testing.T, db *sql.DB, id string) (status, reason string) {
	t.Helper()
	err := db.QueryRow(`SELECT status, ended_reason FROM console_unlocks WHERE id = ?`, id).Scan(&status, &reason)
	if err == sql.ErrNoRows {
		return "gone", ""
	}
	require.NoError(t, err)
	return status, reason
}

// The token hash is the design's: hex SHA-256 over the unlock message's tag,
// the device id and the transport key's hash, each parted by a zero byte. It
// is a hash an unlock row takes, and never a browser's.
func TestHashPhoneUnlock_IsItsOwnDomain(t *testing.T) {
	const device = "01MAT0000000000000000PHONE"
	key := strings.Repeat("ab", 32)
	require.Equal(t, phonemsg.TagUnlock, phoneUnlockTag, "the hash's prefix is the tag of the message the phone signs")
	sum := sha256.Sum256([]byte("seamless phone unlock v1\x00" + device + "\x00" + key))
	got := HashPhoneUnlock(device, key)
	require.Equal(t, hex.EncodeToString(sum[:]), got)
	require.True(t, validTokenHash(got))

	// Never a browser's hash, whatever a browser sends as its cookie and key:
	// the same strings under a browser's prefixes hash to other values.
	for _, cookie := range []string{device, got, key, device + "\x00" + key, "seamless phone unlock v1\x00" + device} {
		require.NotEqual(t, got, HashBrowserUnlock(cookie, key), "cookie %q", cookie)
		require.NotEqual(t, got, HashBrowserUnlock(device, cookie), "key %q", cookie)
		require.NotEqual(t, got, HashConsoleToken(cookie), "token %q", cookie)
	}
	// Another phone, another key: another hash. A phone paired again has
	// both.
	require.NotEqual(t, got, HashPhoneUnlock("01MAT0000000000000000OTHER", key))
	require.NotEqual(t, got, HashPhoneUnlock(device, strings.Repeat("cd", 32)))

	// What is no phone has no hash, and "" names no row.
	for name, in := range map[string][2]string{
		"no device":               {"", key},
		"no key":                  {device, ""},
		"a short key hash":        {device, key[:62]},
		"an upper-case key hash":  {device, strings.ToUpper(key)},
		"a key hash that is text": {device, strings.Repeat("zz", 32)},
		"a zero byte in the id":   {"01MAT\x00" + key[:10], key},
		"a space in the id":       {"01MAT PHONE", key},
	} {
		require.Empty(t, HashPhoneUnlock(in[0], in[1]), name)
	}
	rows, err := LiveConsoleUnlocks(context.Background(), leaseDB(t), HashPhoneUnlock("", key), unlockT0)
	require.NoError(t, err)
	require.Empty(t, rows)

	// The mark names the phone and is no token hash of anyone.
	mark := PhoneUnlockMark(device)
	require.True(t, validTokenHash(mark))
	require.NotEqual(t, got, mark)
	require.NotEqual(t, mark, PhoneUnlockMark("01MAT0000000000000000OTHER"))
	require.Empty(t, PhoneUnlockMark(""))
}

// A phone begins its own unlock; the row waits under the phone's token hash
// with a challenge over its id, the project and that hash, and goes live for
// that phone alone.
func TestPhoneUnlock_BegunByThePhoneItOpens(t *testing.T) {
	db := leaseDB(t)
	ctx := context.Background()
	one, oneKey := unlockPhPair(t, db, "phone-one", "one", unlockT0)
	two, twoKey := unlockPhPair(t, db, "phone-two", "two", unlockT0)

	u, err := BeginPhoneUnlock(ctx, db, "example-finance", one.ID, oneKey, 3*time.Hour, 5*time.Minute, unlockT0)
	require.NoError(t, err)
	require.Equal(t, ConsoleUnlockPending, u.Status)
	require.Equal(t, HashPhoneUnlock(one.ID, oneKey), u.TokenHash)
	require.Len(t, u.Challenge, 32)
	require.Equal(t, unlockT0.Add(5*time.Minute), u.PendingUntil)
	var mark string
	require.NoError(t, db.QueryRow(`SELECT claim_hash FROM console_unlocks WHERE id = ?`, u.ID).Scan(&mark))
	require.Equal(t, PhoneUnlockMark(one.ID), mark)

	// Only its own phone finds it waiting: not another phone, not the phone
	// under another key, not another project, and no browser's finish.
	at := unlockT0.Add(time.Minute)
	got, err := PendingPhoneUnlock(ctx, db, u.ID, "example-finance", one.ID, oneKey, at)
	require.NoError(t, err)
	require.Equal(t, u.Challenge, got.Challenge)
	for name, ask := range map[string]func() error{
		"another phone": func() error {
			_, err := PendingPhoneUnlock(ctx, db, u.ID, "example-finance", two.ID, twoKey, at)
			return err
		},
		"another phone's id": func() error {
			_, err := PendingPhoneUnlock(ctx, db, u.ID, "example-finance", two.ID, oneKey, at)
			return err
		},
		"another key": func() error {
			_, err := PendingPhoneUnlock(ctx, db, u.ID, "example-finance", one.ID, twoKey, at)
			return err
		},
		"another project": func() error {
			_, err := PendingPhoneUnlock(ctx, db, u.ID, "example-legal", one.ID, oneKey, at)
			return err
		},
		"past its deadline": func() error {
			_, err := PendingPhoneUnlock(ctx, db, u.ID, "example-finance", one.ID, oneKey, unlockT0.Add(5*time.Minute))
			return err
		},
		"a browser's cookie": func() error {
			_, err := PendingConsoleUnlock(ctx, db, u.ID, "example-finance", HashBrowserUnlock(one.ID, oneKey), at)
			return err
		},
	} {
		require.ErrorIs(t, ask(), ErrConsoleUnlockNotFound, name)
	}
	// A browser's passkey ceremony is no phone's unlock, under any phone.
	ceremony, err := BeginConsoleUnlock(ctx, db, "example-finance", HashBrowserUnlock("cookie", "key"), 3*time.Hour, 5*time.Minute, unlockT0)
	require.NoError(t, err)
	_, err = PendingPhoneUnlock(ctx, db, ceremony.ID, "example-finance", one.ID, oneKey, at)
	require.ErrorIs(t, err, ErrConsoleUnlockNotFound)

	live, err := GrantConsoleUnlock(ctx, db, u.ID, u.TokenHash, "01PHONECREDENTIAL", at)
	require.NoError(t, err)
	require.Equal(t, ConsoleUnlockLive, live.Status)
	require.Nil(t, live.Challenge, "the challenge is cleared: the unlock goes live once")
	require.Equal(t, at.Add(3*time.Hour), *live.ExpiresAt)
	_, err = GrantConsoleUnlock(ctx, db, u.ID, u.TokenHash, "01PHONECREDENTIAL", at)
	require.ErrorIs(t, err, ErrConsoleUnlockNotFound, "a second grant finds nothing waiting")
	_, err = PendingPhoneUnlock(ctx, db, u.ID, "example-finance", one.ID, oneKey, at)
	require.ErrorIs(t, err, ErrConsoleUnlockNotFound)

	rows, err := LiveConsoleUnlocks(ctx, db, HashPhoneUnlock(one.ID, oneKey), at)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	for name, hash := range map[string]string{
		"another phone":            HashPhoneUnlock(two.ID, twoKey),
		"this phone, another key":  HashPhoneUnlock(one.ID, twoKey),
		"a browser with its words": HashBrowserUnlock(one.ID, oneKey),
		"the mark":                 PhoneUnlockMark(one.ID),
	} {
		rows, err := LiveConsoleUnlocks(ctx, db, hash, at)
		require.NoError(t, err)
		require.Empty(t, rows, name)
	}
	rows, err = LiveConsoleUnlocks(ctx, db, HashPhoneUnlock(one.ID, oneKey), at.Add(3*time.Hour))
	require.NoError(t, err)
	require.Empty(t, rows, "it ends at its time")

	_, err = BeginPhoneUnlock(ctx, db, "example-finance", "", oneKey, time.Hour, time.Minute, unlockT0)
	require.ErrorIs(t, err, ErrInvalidConsoleUnlock)
	_, err = BeginPhoneUnlock(ctx, db, "example-finance", one.ID, "not-a-hash", time.Hour, time.Minute, unlockT0)
	require.ErrorIs(t, err, ErrInvalidConsoleUnlock)
}

func unlockPhPending(t *testing.T, db *sql.DB, where string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM console_unlocks WHERE status = 'pending' AND `+where, args...).Scan(&n))
	return n
}

// A phone's pending unlocks are bounded, and counted apart from a browser's:
// a phone looping on begin displaces its own oldest and nothing else, and a
// browser's ceremonies displace no phone's.
func TestPhoneUnlock_PendingCapsAreThePhonesOwn(t *testing.T) {
	db := leaseDB(t)
	ctx := context.Background()
	one, oneKey := unlockPhPair(t, db, "phone-one", "one", unlockT0)
	two, twoKey := unlockPhPair(t, db, "phone-two", "two", unlockT0)
	oneHash, twoHash := HashPhoneUnlock(one.ID, oneKey), HashPhoneUnlock(two.ID, twoKey)
	browser := HashBrowserUnlock("cookie", "key")

	// A browser's ceremonies and terminal unlocks on the same project, one
	// short of each cap, and another phone's one unlock.
	var browserRows []string
	for i := range maxPendingConsoleUnlocksPerProject - 1 {
		u, err := BeginConsoleUnlock(ctx, db, "example-finance", browser, time.Hour, 5*time.Minute, unlockT0.Add(time.Duration(i)*time.Second))
		require.NoError(t, err)
		w, _, err := BeginTerminalUnlock(ctx, db, "example-finance", browser, time.Hour, 5*time.Minute, unlockT0.Add(time.Duration(i)*time.Second))
		require.NoError(t, err)
		browserRows = append(browserRows, u.ID, w.ID)
	}
	other, err := BeginPhoneUnlock(ctx, db, "example-finance", two.ID, twoKey, time.Hour, 5*time.Minute, unlockT0)
	require.NoError(t, err)

	// The phone loops on begin: it never holds more than its cap, its oldest
	// goes, and nobody else's row does.
	var mine []string
	for i := range 3 * maxPendingPhoneUnlocks {
		u, err := BeginPhoneUnlock(ctx, db, "example-finance", one.ID, oneKey, time.Hour, 5*time.Minute, unlockT0.Add(time.Duration(10+i)*time.Second))
		require.NoError(t, err)
		mine = append(mine, u.ID)
		require.LessOrEqual(t, unlockPhPending(t, db, `token_hash = ?`, oneHash), maxPendingPhoneUnlocks)
	}
	require.Equal(t, maxPendingPhoneUnlocks, unlockPhPending(t, db, `token_hash = ?`, oneHash))
	for i, id := range mine {
		status, _ := unlockPhStatus(t, db, id)
		want := "gone"
		if i >= len(mine)-maxPendingPhoneUnlocks {
			want = ConsoleUnlockPending
		}
		require.Equal(t, want, status, "the phone's unlock %d", i)
	}
	for _, id := range append(browserRows, other.ID) {
		status, _ := unlockPhStatus(t, db, id)
		require.Equal(t, ConsoleUnlockPending, status, "a phone's begins displaced a row that is not its own")
	}

	// The browser now begins past its own caps: its own oldest go, and no
	// phone's row.
	for i := range 2 * maxPendingConsoleUnlocksPerProject {
		_, err := BeginConsoleUnlock(ctx, db, "example-finance", browser, time.Hour, 5*time.Minute, unlockT0.Add(time.Duration(60+i)*time.Second))
		require.NoError(t, err)
		_, _, err = BeginTerminalUnlock(ctx, db, "example-finance", browser, time.Hour, 5*time.Minute, unlockT0.Add(time.Duration(60+i)*time.Second))
		require.NoError(t, err)
	}
	require.Equal(t, maxPendingConsoleUnlocksPerProject, unlockPhPending(t, db, string(pendingPasskey)))
	require.Equal(t, maxPendingConsoleUnlocksPerProject, unlockPhPending(t, db, string(pendingTerminal)))
	require.Equal(t, maxPendingPhoneUnlocks, unlockPhPending(t, db, `token_hash = ?`, oneHash))
	require.Equal(t, 1, unlockPhPending(t, db, `token_hash = ?`, twoHash))
	require.Equal(t, maxPendingPhoneUnlocks+1, unlockPhPending(t, db, string(pendingPhone)), "the three kinds are told apart")

	// All phones together hold at most the kind's cap: past it the phone
	// holding the most loses its oldest.
	var phones []Phone
	var keys []string
	for i := range maxPendingConsoleUnlocks/2 + 1 {
		p, k := unlockPhPair(t, db, fmt.Sprintf("phone-%d", 10+i), fmt.Sprintf("many-%d", i), unlockT0)
		phones, keys = append(phones, p), append(keys, k)
	}
	for round := range 2 {
		for i, p := range phones {
			_, err := BeginPhoneUnlock(ctx, db, "example-finance", p.ID, keys[i], time.Hour, 5*time.Minute,
				unlockT0.Add(time.Duration(200+round*40+i)*time.Second))
			require.NoError(t, err)
			require.LessOrEqual(t, unlockPhPending(t, db, string(pendingPhone)), maxPendingConsoleUnlocks)
		}
	}
	require.Equal(t, maxPendingConsoleUnlocks, unlockPhPending(t, db, string(pendingPhone)))
	require.Equal(t, maxPendingConsoleUnlocksPerProject, unlockPhPending(t, db, string(pendingPasskey)), "and still no browser's row went")
	require.Equal(t, maxPendingConsoleUnlocksPerProject, unlockPhPending(t, db, string(pendingTerminal)))

	// Rows past their deadline are purged by a begin, a phone's too.
	_, err = BeginPhoneUnlock(ctx, db, "example-finance", one.ID, oneKey, time.Hour, 5*time.Minute, unlockT0.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, unlockPhPending(t, db, `1 = 1`))
}

// Revoking a phone ends its unlocks in the revocation's own transaction, the
// live one and the one that waits, and nobody else's. A phone paired again
// names none of them.
func TestPhoneUnlock_EndsWithItsPhone(t *testing.T) {
	db := leaseDB(t)
	ctx := context.Background()
	one, oneKey := unlockPhPair(t, db, "phone-one", "one", unlockT0)
	two, twoKey := unlockPhPair(t, db, "phone-two", "two", unlockT0)
	live := unlockPhLive(t, db, one, oneKey, "example-finance", unlockT0)
	waiting, err := BeginPhoneUnlock(ctx, db, "example-legal", one.ID, oneKey, time.Hour, 5*time.Minute, unlockT0)
	require.NoError(t, err)
	others := unlockPhLive(t, db, two, twoKey, "example-finance", unlockT0)
	browser := terminalUnlock(t, db, "example-finance", HashBrowserUnlock("cookie", "key"), time.Hour, unlockT0)

	at := unlockT0.Add(time.Minute)
	d, _, err := RevokeDeviceEndingAccess(ctx, db, one.ID, DeviceByConsole, at)
	require.NoError(t, err)
	require.Equal(t, DeviceRevoked, d.Status)
	for _, id := range []string{live.ID, waiting.ID} {
		status, reason := unlockPhStatus(t, db, id)
		require.Equal(t, ConsoleUnlockEnded, status)
		require.Equal(t, ConsoleUnlockEndDevice, reason)
	}
	var challenge []byte
	require.NoError(t, db.QueryRow(`SELECT challenge FROM console_unlocks WHERE id = ?`, waiting.ID).Scan(&challenge))
	require.Nil(t, challenge, "nothing is left to sign")
	rows, err := LiveConsoleUnlocks(ctx, db, HashPhoneUnlock(one.ID, oneKey), at)
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = PendingPhoneUnlock(ctx, db, waiting.ID, "example-legal", one.ID, oneKey, at)
	require.ErrorIs(t, err, ErrConsoleUnlockNotFound)
	for _, id := range []string{others.ID, browser.ID} {
		status, _ := unlockPhStatus(t, db, id)
		require.Equal(t, ConsoleUnlockLive, status, "another holder's unlock ended with this phone")
	}

	// The same name paired again: a new device, new keys, and nothing
	// inherited. Its own unlock is its own.
	again, againKey := unlockPhPair(t, db, "phone-one", "one-again", at)
	require.NotEqual(t, one.ID, again.ID)
	rows, err = LiveConsoleUnlocks(ctx, db, HashPhoneUnlock(again.ID, againKey), at)
	require.NoError(t, err)
	require.Empty(t, rows)
	holders, err := PhoneUnlockHolders(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string]PhoneUnlockHolder{
		HashPhoneUnlock(again.ID, againKey): {DeviceID: again.ID, Name: "phone-one"},
		HashPhoneUnlock(two.ID, twoKey):     {DeviceID: two.ID, Name: "phone-two"},
	}, holders, "the revoked phone holds nothing; the page names the two that are paired")

	// The phone unpairing itself, and every device ending at once, end them
	// the same way.
	d, _, err = RevokeDeviceEndingAccess(ctx, db, two.ID, DeviceByPhone, at)
	require.NoError(t, err)
	require.Equal(t, DeviceRevoked, d.Status)
	status, reason := unlockPhStatus(t, db, others.ID)
	require.Equal(t, ConsoleUnlockEnded, status)
	require.Equal(t, ConsoleUnlockEndDevice, reason)
	last := unlockPhLive(t, db, again, againKey, "example-finance", at)
	_, err = RevokeAllDevices(ctx, db, DeviceByRestore, at.Add(time.Minute))
	require.NoError(t, err)
	status, _ = unlockPhStatus(t, db, last.ID)
	require.Equal(t, ConsoleUnlockEnded, status)
	status, _ = unlockPhStatus(t, db, browser.ID)
	require.Equal(t, ConsoleUnlockLive, status, "a browser's unlock is no device's")
}

// A phone's unlock ends where a browser's does: at Lock again by its id, at
// the phone's own Lock again, at an approver reset, and with its project's
// lock.
func TestPhoneUnlock_EndsAsABrowsersDoes(t *testing.T) {
	db := leaseDB(t)
	ctx := context.Background()
	one, oneKey := unlockPhPair(t, db, "phone-one", "one", unlockT0)
	two, twoKey := unlockPhPair(t, db, "phone-two", "two", unlockT0)
	oneHash := HashPhoneUnlock(one.ID, oneKey)
	at := unlockT0.Add(time.Minute)

	// Lock again on the access page: the row, by its id.
	fin := unlockPhLive(t, db, one, oneKey, "example-finance", unlockT0)
	ended, err := EndConsoleUnlock(ctx, db, fin.ID, ConsoleUnlockEndLocked, at)
	require.NoError(t, err)
	require.Equal(t, oneHash, ended.TokenHash, "the row still says whose it was")

	// Lock again from the phone: its own unlock of that project, the one that
	// waits included, and nothing of another project or another phone.
	fin = unlockPhLive(t, db, one, oneKey, "example-finance", unlockT0)
	finWaiting, err := BeginPhoneUnlock(ctx, db, "example-finance", one.ID, oneKey, time.Hour, 5*time.Minute, unlockT0)
	require.NoError(t, err)
	legal := unlockPhLive(t, db, one, oneKey, "example-legal", unlockT0)
	others := unlockPhLive(t, db, two, twoKey, "example-finance", unlockT0)
	n, err := EndPhoneUnlocks(ctx, db, oneHash, "example-finance", at)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	for id, want := range map[string]string{fin.ID: ConsoleUnlockEnded, finWaiting.ID: ConsoleUnlockEnded, legal.ID: ConsoleUnlockLive,
		others.ID: ConsoleUnlockLive} {
		status, _ := unlockPhStatus(t, db, id)
		require.Equal(t, want, status)
	}
	n, err = EndPhoneUnlocks(ctx, db, oneHash, "example-finance", at)
	require.NoError(t, err)
	require.Zero(t, n, "locking again what is locked ends nothing")
	n, err = EndPhoneUnlocks(ctx, db, "", "example-legal", at)
	require.NoError(t, err)
	require.Zero(t, n, "no token hash, no row")
	n, err = EndPhoneUnlocks(ctx, db, HashBrowserUnlock(one.ID, oneKey), "example-legal", at)
	require.NoError(t, err)
	require.Zero(t, n)

	// The project's lock set again from the console ends what was open on it.
	_, err = EnsureProject(ctx, db, "example-legal", "example-legal")
	require.NoError(t, err)
	require.NoError(t, SetProjectIsolation(ctx, db, "example-legal", core.IsolationConfidential))
	_, err = AddConsoleLockEndingAccess(ctx, db, "example-legal", "01PASSKEY", at)
	require.NoError(t, err)
	status, reason := unlockPhStatus(t, db, legal.ID)
	require.Equal(t, ConsoleUnlockEnded, status)
	require.Equal(t, ConsoleUnlockEndLocked, reason)

	// An approver reset ends every unlock, and every phone with it.
	_, err = ResetApproversAll(ctx, db, at.Add(time.Minute))
	require.NoError(t, err)
	status, _ = unlockPhStatus(t, db, others.ID)
	require.Equal(t, ConsoleUnlockEnded, status)
	all, err := AllLiveConsoleUnlocks(ctx, db, at.Add(time.Minute))
	require.NoError(t, err)
	require.Empty(t, all)
}
