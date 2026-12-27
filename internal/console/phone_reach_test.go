package console

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// A paired phone's reach and its unlocks (phone_reach.go; plan:phone-app,
// step A12). The phones here hold real P-256 keys in software; a phone's
// live in its hardware. The fixture is the locked console's: example-finance
// is locked, example-ops is open.

// unlockPhoneDevice is a paired phone as a test holds it: what the edge puts
// on its requests, its approver credential and that key's private half.
type unlockPhoneDevice struct {
	dev  devices.Phone
	cred store.ApproverCredential
	key  *ecdsa.PrivateKey
}

// unlockPhonePair pairs a phone named name all the way, as the terminal step
// does, and returns it as the edge names it on a request of its session.
func unlockPhonePair(t *testing.T, db *sql.DB, name string) unlockPhoneDevice {
	t.Helper()
	ctx := context.Background()
	gen := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		return k
	}
	transport, approver := gen(), gen()
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(t, err)
	now := time.Now()
	waiting, code, err := store.BeginPhonePairing(ctx, db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, now)
	require.NoError(t, err)
	active, cred, err := store.ActivatePhone(ctx, db, code, waiting, now)
	require.NoError(t, err)
	sum := sha256.Sum256(active.PublicKey)
	return unlockPhoneDevice{
		dev:  devices.Phone{DeviceID: active.ID, Name: active.Name, KeyHash: hex.EncodeToString(sum[:]), Session: "s-" + active.ID, ExpiresAt: now.Add(devices.SessionTTL)},
		cred: cred, key: approver,
	}
}

// unlockPhoneSign is the phone's signature over the unlock tk, made as its
// keystore makes one: the message built from the ticket's own members, ASN.1
// ECDSA over SHA-256.
func unlockPhoneSign(t *testing.T, key *ecdsa.PrivateKey, tk approval.PhoneUnlockTicket) []byte {
	t.Helper()
	msg, err := phonemsg.Unlock{Challenge: tk.Challenge, Credential: tk.Credential, Device: tk.Device, Project: tk.Project,
		Unlock: tk.Unlock}.Message()
	require.NoError(t, err)
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	return sig
}

// unlockPhoneApprovals is the approval service of these tests' console, over
// db: the fixture's own (unlock_test.go) with what a phone needs. Every test
// here gets its service from it: the one place that turns the phones feature
// on (approval.Config.Phones).
func unlockPhoneApprovals(t *testing.T, db *sql.DB, keptOut bool) *approval.Service {
	t.Helper()
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	return approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin}, Events: events.NewRecorder(db),
		ForceLocked: []string{lockedSlug}, Phones: true, PhonesKeptOut: keptOut})
}

// unlockPhoneConsole is the locked console (example-finance locked,
// example-ops open) whose approval service is unlockPhoneApprovals', with
// feats on when one is given.
func unlockPhoneConsole(t *testing.T, feats ...config.Features) *lockedConsole {
	t.Helper()
	return signinNewLockedConsole(t, func(cfg *Config) {
		cfg.Approvals = unlockPhoneApprovals(t, cfg.WriteDB, false)
		for _, f := range feats {
			cfg.Features = f
		}
	})
}

// unlockPhoneCtx is a request's context as the daemon hands the owner API
// one: the owner's view on TCP, and no reach.
func unlockPhoneCtx(lc *lockedConsole) context.Context {
	return access.WithView(context.Background(), lc.policy.OwnerView())
}

// unlockPhoneOpen opens the locked project on p: begin, sign, finish.
func unlockPhoneOpen(t *testing.T, lc *lockedConsole, p unlockPhoneDevice) approval.PhoneUnlocked {
	t.Helper()
	ctx := unlockPhoneCtx(lc)
	tk, err := lc.cs.PhoneUnlockBegin(ctx, p.dev, lockedSlug)
	require.NoError(t, err)
	got, err := lc.cs.PhoneUnlockFinish(ctx, p.dev, lockedSlug, tk.Unlock, unlockPhoneSign(t, p.key, tk))
	require.NoError(t, err)
	return got
}

// unlockPhoneReads reports whether db holds the locked project's task: the
// one row that tells a handle that reads the project from one that hides it.
func unlockPhoneReads(t *testing.T, lc *lockedConsole, db *sql.DB) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE id = ?`, lc.taskID).Scan(&n))
	return n == 1
}

// A phone's reach is the base handle until its own unlock is live, then the
// handle that reads the project, for that phone and until its end.
func TestPhoneReach_OpensWhatThePhonesOwnUnlockOpens(t *testing.T) {
	lc := unlockPhoneConsole(t)
	one := unlockPhonePair(t, lc.db, "phone-one")
	ctx := unlockPhoneCtx(lc)

	pctx, reach, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Empty(t, reach.Open)
	require.Equal(t, []string{lockedSlug}, reach.Locked)
	require.True(t, reach.Until.IsZero())
	require.Same(t, lc.cs.cfg.DB, reach.DB, "nothing open: the base handle")
	require.Same(t, reach.DB, lc.cs.db(pctx))
	require.False(t, unlockPhoneReads(t, lc, reach.DB))
	require.True(t, lockedHere(pctx, lockedSlug))
	require.Equal(t, []string{lockedSlug}, lockedProjects(pctx))

	got := unlockPhoneOpen(t, lc, one)
	require.Equal(t, lockedSlug, got.Project)
	require.WithinDuration(t, time.Now().Add(3*time.Hour), got.ExpiresAt, time.Minute)

	pctx, reach, err = lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Equal(t, []string{lockedSlug}, reach.Open)
	require.Empty(t, reach.Locked)
	require.WithinDuration(t, got.ExpiresAt, reach.Until, time.Second)
	require.NotSame(t, lc.cs.cfg.DB, reach.DB)
	require.Same(t, reach.DB, lc.cs.db(pctx), "every console read answers for the phone")
	require.True(t, unlockPhoneReads(t, lc, reach.DB))
	require.False(t, lockedHere(pctx, lockedSlug))
	require.True(t, unlockedHere(pctx, lockedSlug))
	require.NotSame(t, lc.cs.cfg.Events, lc.cs.eventLog(pctx), "the event log reads from the phone's handle")
}

// unlockPhoneRows counts the console_unlocks rows.
func unlockPhoneRows(t *testing.T, lc *lockedConsole) int {
	t.Helper()
	var n int
	require.NoError(t, lc.db.QueryRow(`SELECT COUNT(*) FROM console_unlocks`).Scan(&n))
	return n
}

// The reach fails closed, and is for a paired phone's own request alone:
// whatever is not one reads the base handle and gets the error, whatever
// rows exist.
func TestPhoneReach_FailsClosed(t *testing.T) {
	lc := unlockPhoneConsole(t)
	one := unlockPhonePair(t, lc.db, "phone-one")
	two := unlockPhonePair(t, lc.db, "phone-two")
	ctx := unlockPhoneCtx(lc)
	unlockPhoneOpen(t, lc, one)

	shut := func(name string, ctx context.Context, p devices.Phone, wantErr bool) {
		t.Helper()
		pctx, reach, err := lc.cs.WithPhone(ctx, p)
		if wantErr {
			require.ErrorIs(t, err, errNotAPhone, name)
		} else {
			require.NoError(t, err, name)
		}
		require.Empty(t, reach.Open, name)
		require.Equal(t, []string{lockedSlug}, reach.Locked, name)
		require.Same(t, lc.cs.cfg.DB, reach.DB, name)
		require.Same(t, lc.cs.cfg.DB, lc.cs.db(pctx), "%s: the context reads the base handle too", name)
		require.True(t, lockedHere(pctx, lockedSlug), name)
		require.False(t, unlockPhoneReads(t, lc, lc.cs.db(pctx)), name)
	}
	shut("another phone", ctx, two.dev, false)
	shut("no phone", ctx, devices.Phone{}, true)
	shut("a device id alone", ctx, devices.Phone{DeviceID: one.dev.DeviceID}, true)
	shut("another phone's key hash", ctx, devices.Phone{DeviceID: one.dev.DeviceID, KeyHash: two.dev.KeyHash}, false)
	shut("another phone's id under this key", ctx, devices.Phone{DeviceID: two.dev.DeviceID, KeyHash: one.dev.KeyHash}, false)
	// A request that carries anything beside the phone is not the phone's.
	shut("a paired computer's credential", devices.WithCredential(ctx, devices.Credential{DeviceID: "01RELAY", Kind: devices.KindRelay, Name: "example-laptop"}), one.dev, true)
	agent, ok := lc.policy.PeerChainView(501, []access.ProcessToken{{PID: 700, Version: 7000, Boot: "b"}})
	require.True(t, ok)
	shut("the owner's agent on the socket", access.WithView(context.Background(), agent), one.dev, true)
	// A reach the context already carried is replaced, never kept: a browser's
	// unlocked reach in ctx opens nothing for a phone that holds none.
	_, wide, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Equal(t, []string{lockedSlug}, wide.Open, "the control: the phone that unlocked reads")
	borrowed := context.WithValue(ctx, reachKey{}, &reach{db: wide.DB, lockable: []string{lockedSlug}, open: []string{lockedSlug},
		unlocked: []string{lockedSlug}})
	require.True(t, unlockPhoneReads(t, lc, lc.cs.db(borrowed)))
	shut("a borrowed reach", borrowed, two.dev, false)

	// An unlock past its time, and one for a project that is no longer
	// locked here, open nothing.
	_, err = lc.db.Exec(`UPDATE console_unlocks SET expires_at = ? WHERE status = 'live'`, core.FormatTime(time.Now().Add(-time.Second)))
	require.NoError(t, err)
	shut("past its time", ctx, one.dev, false)
	_, err = lc.db.Exec(`UPDATE console_unlocks SET expires_at = ?, project_slug = ? WHERE status = 'live'`,
		core.FormatTime(time.Now().Add(time.Hour)), openSlug)
	require.NoError(t, err)
	shut("a project that is not locked", ctx, one.dev, false)
}

// On a server that keeps phones away from locked projects nothing opens,
// whatever rows exist, and nothing begins.
func TestPhoneReach_KeptOutOpensNothing(t *testing.T) {
	lc := unlockPhoneConsole(t)
	// The same daemon after a restart with the setting on: the rows of before
	// are still there.
	kept := unlockPhoneApprovals(t, lc.db, true)
	one := unlockPhonePair(t, lc.db, "phone-one")
	ctx := unlockPhoneCtx(lc)
	unlockPhoneOpen(t, lc, one)
	_, reach, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Equal(t, []string{lockedSlug}, reach.Open, "the control: with phones let in, it is open")

	lc.cs.cfg.Approvals = kept
	pctx, reach, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Empty(t, reach.Open)
	require.Equal(t, []string{lockedSlug}, reach.Locked)
	require.Same(t, lc.cs.cfg.DB, lc.cs.db(pctx))
	before := unlockPhoneRows(t, lc)
	_, err = lc.cs.PhoneUnlockBegin(ctx, one.dev, lockedSlug)
	require.ErrorIs(t, err, approval.ErrPhoneKeptOut)
	_, err = lc.cs.PhoneUnlockFinish(ctx, one.dev, lockedSlug, "01X", nil)
	require.ErrorIs(t, err, approval.ErrPhoneKeptOut)
	require.Equal(t, before, unlockPhoneRows(t, lc), "nothing is stored")
	open, err := lc.cs.PhoneUnlocks(ctx, one.dev)
	require.NoError(t, err)
	require.Empty(t, open)
	require.NoError(t, lc.cs.PhoneUnlockEnd(ctx, one.dev, lockedSlug), "locking again is never held back")
}

// A project that is not locked answers as such, and no row is made for it;
// on a server where nothing is locked every project does, and the reach is
// the one handle.
func TestPhoneUnlock_AProjectThatIsNotLockedMakesNoRow(t *testing.T) {
	lc := unlockPhoneConsole(t)
	one := unlockPhonePair(t, lc.db, "phone-one")
	ctx := unlockPhoneCtx(lc)
	for _, project := range []string{openSlug, "example-no-such", "", lockedSlug + "/", "../" + lockedSlug} {
		_, err := lc.cs.PhoneUnlockBegin(ctx, one.dev, project)
		require.ErrorIs(t, err, approval.ErrPhoneNotLocked, "begin %q", project)
		_, err = lc.cs.PhoneUnlockFinish(ctx, one.dev, project, "01X", []byte("sig"))
		require.ErrorIs(t, err, approval.ErrPhoneNotLocked, "finish %q", project)
	}
	require.Zero(t, unlockPhoneRows(t, lc))
	// Not a phone's own request: refused before the project is looked at.
	_, err := lc.cs.PhoneUnlockBegin(ctx, devices.Phone{}, lockedSlug)
	require.ErrorIs(t, err, errNotAPhone)
	_, err = lc.cs.PhoneUnlockBegin(devices.WithCredential(ctx, devices.Credential{DeviceID: "01KEY", Kind: devices.KindKey, Name: "example-ci"}), one.dev, lockedSlug)
	require.ErrorIs(t, err, errNotAPhone)
	require.Zero(t, unlockPhoneRows(t, lc))

	// Nothing locked at all.
	af := newAccessFixture(t)
	plain, err := New(Config{DB: af.db, APIKey: testKey, Level: "advanced"})
	require.NoError(t, err)
	p := unlockPhonePair(t, af.db, "phone-one")
	pctx, reach, err := plain.WithPhone(context.Background(), p.dev)
	require.NoError(t, err)
	require.Same(t, af.db, reach.DB)
	require.Empty(t, reach.Open)
	require.Empty(t, reach.Locked)
	require.Same(t, af.db, plain.db(pctx))
	_, err = plain.PhoneUnlockBegin(context.Background(), p.dev, "example-finance")
	require.ErrorIs(t, err, approval.ErrPhoneNotLocked)
	open, err := plain.PhoneUnlocks(context.Background(), p.dev)
	require.NoError(t, err)
	require.Empty(t, open)
}

// Five bad signatures in ten minutes pause the phone's unlocks for fifteen.
// The pause is asked before a signature is looked at: while it holds, the
// right signature opens nothing and nothing begins. Reads go on.
func TestPhoneUnlock_ThePauseCoversIt(t *testing.T) {
	lc := unlockPhoneConsole(t)
	one := unlockPhonePair(t, lc.db, "phone-one")
	two := unlockPhonePair(t, lc.db, "phone-two")
	ctx := unlockPhoneCtx(lc)
	now := time.Now()
	lc.cs.phonePause = approval.NewPhonePause(func() time.Time { return now })

	tk, err := lc.cs.PhoneUnlockBegin(ctx, one.dev, lockedSlug)
	require.NoError(t, err)
	good := unlockPhoneSign(t, one.key, tk)
	bad := unlockPhoneSign(t, two.key, tk)
	for i := range approval.PhonePauseFailures {
		_, err = lc.cs.PhoneUnlockFinish(ctx, one.dev, lockedSlug, tk.Unlock, bad)
		require.ErrorIs(t, err, approval.ErrPhoneSignature, "bad signature %d", i+1)
	}
	var paused *approval.PhonePausedError
	_, err = lc.cs.PhoneUnlockFinish(ctx, one.dev, lockedSlug, tk.Unlock, good)
	require.ErrorAs(t, err, &paused, "the right signature, while paused")
	require.Equal(t, now.Add(approval.PhonePauseLength), paused.Until)
	_, err = lc.cs.PhoneUnlockBegin(ctx, one.dev, lockedSlug)
	require.ErrorAs(t, err, &paused, "nothing begins while paused")
	live, err := store.AllLiveConsoleUnlocks(ctx, lc.db, time.Now())
	require.NoError(t, err)
	require.Empty(t, live)
	// A dead ticket is no bad signature, and another phone is not paused.
	_, reach, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err, "reads go on")
	require.Empty(t, reach.Open)
	unlockPhoneOpen(t, lc, two)

	// The pause over, the unlock it began still waits and its signature is
	// good: the bad ones used nothing up.
	now = now.Add(approval.PhonePauseLength)
	_, err = lc.cs.PhoneUnlockFinish(ctx, one.dev, lockedSlug, tk.Unlock, good)
	require.NoError(t, err)

	// Four bad ones do not pause, and tickets that are dead count for nothing.
	three := unlockPhonePair(t, lc.db, "phone-three")
	tk3, err := lc.cs.PhoneUnlockBegin(ctx, three.dev, lockedSlug)
	require.NoError(t, err)
	for range approval.PhonePauseFailures - 1 {
		_, err = lc.cs.PhoneUnlockFinish(ctx, three.dev, lockedSlug, tk3.Unlock, bad)
		require.ErrorIs(t, err, approval.ErrPhoneSignature)
	}
	for range 2 * approval.PhonePauseFailures {
		_, err = lc.cs.PhoneUnlockFinish(ctx, three.dev, lockedSlug, "01NOSUCHUNLOCK", bad)
		require.ErrorIs(t, err, approval.ErrPhoneTicket)
	}
	_, err = lc.cs.PhoneUnlockFinish(ctx, three.dev, lockedSlug, tk3.Unlock, unlockPhoneSign(t, three.key, tk3))
	require.NoError(t, err)
}

// unlockPhoneKinds is the kinds of the items that wait on the owner as ctx
// reads them, with how many of each block.
func unlockPhoneKinds(lc *lockedConsole, ctx context.Context) map[string]int {
	out := map[string]int{}
	for _, it := range lc.cs.needsModel(ctx, time.Now(), false).Items {
		out[it.Kind]++
	}
	return out
}

// Before its unlock a phone gets of a locked project what a browser without
// one gets: the project's name, and the owner's own queue of access requests,
// which no handle hides. A gate inside the project is neither listed nor
// counted. With the unlock it is; at the unlock's end it is gone again, also
// for a read that began while the unlock was live.
func TestPhoneReach_BeforeDuringAndAfterAnUnlock(t *testing.T) {
	lc := unlockPhoneConsole(t)
	one := unlockPhonePair(t, lc.db, "phone-one")
	two := unlockPhonePair(t, lc.db, "phone-two")
	ctx := unlockPhoneCtx(lc)
	bg := context.Background()
	now := time.Now().UTC()

	// A gate that waits on the owner inside the locked project, an access
	// request for it, and something that happened in it.
	gateID, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateTask(bg, lc.db, core.Task{ID: gateID, ProjectSlug: lockedSlug, Title: "sign off " + lockedSecret,
		Kind: core.TaskKindGate, Status: core.TaskOpen, CreatedBy: "test", CreatedAt: now, UpdatedAt: now,
		Gate: core.TaskGate{Who: "owner", What: "sign " + lockedSecret}}))
	asker := access.ProcessToken{PID: 640, Version: 6400, Boot: accessBoot}
	_, err = store.CreateAccessApproval(bg, lc.db, store.AccessRequest{Project: lockedSlug, Kind: store.AccessKindRequest, Lease: time.Hour,
		TTL: 10 * time.Minute, PeerUID: 501, PeerPID: asker.PID, ProcessKey: asker.Key(), Program: "/opt/example/claude"}, time.Now())
	require.NoError(t, err)
	eventID, err := lc.rec.Record(bg, core.Event{Kind: core.EventTaskTransition, ProjectSlug: lockedSlug, ItemID: gateID})
	require.NoError(t, err)
	happened, found, err := lc.rec.ByID(bg, eventID)
	require.NoError(t, err)
	require.True(t, found)

	// browser is a fresh request of a signed-in browser with no unlock, with
	// the reach the console gives it now.
	browser := func() context.Context {
		req := lc.browser(http.MethodGet, "/console/", "", nil)
		return lc.cs.withReach(req.WithContext(access.WithView(req.Context(), lc.policy.OwnerView())), credCookie).Context()
	}
	desk := unlockPhoneKinds(lc, browser())
	require.Equal(t, map[string]int{"access": 1}, desk, "the desk, with nothing unlocked: the request, and no gate")

	before, reach, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Equal(t, []string{lockedSlug}, reach.Locked, "the name")
	require.Equal(t, desk, unlockPhoneKinds(lc, before), "before an unlock a phone lists and counts what the desk does")
	require.Equal(t, lc.cs.needsModel(browser(), time.Now(), false).Blocking(), lc.cs.needsModel(before, time.Now(), false).Blocking())
	require.False(t, lc.cs.liveEventVisible(before, happened))
	_, err = store.TaskByID(before, lc.cs.db(before), gateID)
	require.Error(t, err, "the gate does not exist on the phone's handle")

	unlockPhoneOpen(t, lc, one)
	during, reach, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Empty(t, reach.Locked)
	require.Equal(t, map[string]int{"access": 1, "gates": 1}, unlockPhoneKinds(lc, during))
	require.True(t, lc.cs.liveEventVisible(during, happened))
	got, err := store.TaskByID(during, lc.cs.db(during), gateID)
	require.NoError(t, err)
	require.Contains(t, got.Title, lockedSecret)
	// The other phone and the desk, meanwhile: as before.
	others, _, err := lc.cs.WithPhone(ctx, two.dev)
	require.NoError(t, err)
	require.Equal(t, desk, unlockPhoneKinds(lc, others))
	require.False(t, lc.cs.liveEventVisible(others, happened))
	require.Equal(t, desk, unlockPhoneKinds(lc, browser()))
	require.False(t, lc.cs.liveEventVisible(browser(), happened))
	require.True(t, lockedHere(browser(), lockedSlug))

	// Lock again from the phone. A new request reads the base handle; the
	// read that began under the unlock is told nothing more of the project.
	require.NoError(t, lc.cs.PhoneUnlockEnd(ctx, one.dev, lockedSlug))
	after, reach, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Equal(t, []string{lockedSlug}, reach.Locked)
	require.Equal(t, desk, unlockPhoneKinds(lc, after))
	require.False(t, lc.cs.liveEventVisible(after, happened))
	require.False(t, lc.cs.liveEventVisible(during, happened), "a running read asks after the unlock again, as a browser's does")
	open, err := lc.cs.PhoneUnlocks(ctx, one.dev)
	require.NoError(t, err)
	require.Empty(t, open)
	require.NoError(t, lc.cs.PhoneUnlockEnd(ctx, one.dev, lockedSlug), "locked already: no error")
}

// The access page lists a phone's unlock by the phone's name, in its row, in
// what Lock again confirms and in the notice after it: never as a browser.
// Lock again there ends it for the phone.
func TestAccessPage_NamesThePhoneWhoseUnlockItIs(t *testing.T) {
	lc := unlockPhoneConsole(t)
	one := unlockPhonePair(t, lc.db, "phone-one")
	ctx := unlockPhoneCtx(lc)
	cookie := lc.unlockByTerminal(t)
	got := unlockPhoneOpen(t, lc, one)

	status, page := lc.get(t, "/console/access", cookie)
	require.Equal(t, http.StatusOK, status)
	row := page[strings.Index(page, `data-unlock-row="`+got.Unlock+`"`):]
	row = row[:strings.Index(row, "</li>")]
	require.Contains(t, row, "<strong>The phone phone-one</strong>")
	require.Contains(t, row, "by the phone&#39;s own key")
	require.Contains(t, row, `data-confirm="Lock `+lockedSlug+` again? It closes on the phone phone-one until it is unlocked again."`)
	require.NotContains(t, row, "browser")
	require.Contains(t, page, "<strong>This browser</strong>", "the browser's own unlock keeps its words")
	require.Equal(t, 1, strings.Count(page, "The phone phone-one"))

	req := lc.browser(http.MethodPost, "/console/access/unlocks/"+got.Unlock+"/end", cookie, url.Values{})
	rr := lc.do(req)
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	notice, err := url.QueryUnescape(rr.Header().Get("Location"))
	require.NoError(t, err)
	require.Contains(t, notice, lockedSlug+" is locked again on the phone phone-one.")
	require.NotContains(t, notice, "browser")

	_, reach, err := lc.cs.WithPhone(ctx, one.dev)
	require.NoError(t, err)
	require.Empty(t, reach.Open, "Lock again on the access page ends it for the phone")
	status, page = lc.get(t, "/console/access", cookie)
	require.Equal(t, http.StatusOK, status)
	require.NotContains(t, page, "phone-one")
	require.Contains(t, page, "<strong>This browser</strong>", "and the browser's unlock is untouched")
	status, body := lc.get(t, "/console/memories/"+lc.memID, cookie)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, body, lockedSecret)

	// A phone revoked while its row is on a page that was already drawn: the
	// row is gone with the phone, and Lock again says it already ended.
	two := unlockPhonePair(t, lc.db, "phone-two")
	held := unlockPhoneOpen(t, lc, two)
	_, _, err = store.RevokeDeviceEndingAccess(ctx, lc.db, two.dev.DeviceID, store.DeviceByConsole, time.Now())
	require.NoError(t, err)
	rr = lc.do(lc.browser(http.MethodPost, "/console/access/unlocks/"+held.Unlock+"/end", cookie, url.Values{}))
	require.Equal(t, http.StatusNotFound, rr.Code)
	_, reach, err = lc.cs.WithPhone(ctx, two.dev)
	require.NoError(t, err)
	require.Empty(t, reach.Open)
}
