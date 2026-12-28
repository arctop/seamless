package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/push"
	"github.com/arctop/seamless/internal/store"
)

// pushRig is the terminal step's rig with a data dir of its own.
func pushRig(t *testing.T) *pairPhTerminalRig {
	t.Helper()
	r := pairPhNewTerminalRig(t)
	r.cfg.DataDir = t.TempDir()
	return r
}

func pushQuiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// pushPhone pairs a phone named name and registers it at endpoint, past the rule
// for one: these tests send nothing to anyone.
func pushPhone(t *testing.T, r *pairPhTerminalRig, name, kind, endpoint string) store.PhonePush {
	t.Helper()
	ctx := context.Background()
	_, code := r.begin(t, name, "203.0.113.7")
	_, err := r.run(code, "y\n", true)
	require.NoError(t, err)
	phones, err := store.ListPhones(ctx, r.db)
	require.NoError(t, err)
	for _, p := range phones {
		if p.Name == name {
			_, err := store.RegisterPhonePush(ctx, r.db, store.PhonePush{DeviceID: p.ID, Kind: kind, Endpoint: endpoint,
				P256dh: strings.Repeat("P", 87), Auth: strings.Repeat("a", 22)}, time.Now())
			require.NoError(t, err)
			reg, ok, err := store.PhonePushOf(ctx, r.db, p.ID)
			require.NoError(t, err)
			require.True(t, ok)
			return reg
		}
	}
	t.Fatalf("no phone %s", name)
	return store.PhonePush{}
}

// pushAccess makes an access request to a locked project, which waits on the
// owner, and records it as the daemon does.
func pushAccess(t *testing.T, r *pairPhTerminalRig, rec *events.Recorder) {
	t.Helper()
	_, err := store.EnsureProject(t.Context(), r.db, "example-finance", "example-finance")
	require.NoError(t, err)
	a, err := store.CreateAccessApproval(t.Context(), r.db, store.AccessRequest{Project: "example-finance", Kind: store.AccessKindRequest,
		Lease: time.Hour, TTL: 15 * time.Minute, ProcessKey: "501:1:1", PeerUID: 501, PeerPID: 41}, time.Now().UTC())
	require.NoError(t, err)
	_, err = rec.Record(t.Context(), core.Event{Kind: core.EventAccessRequested, ProjectSlug: "example-finance", ItemID: a.ID})
	require.NoError(t, err)
}

// With the phones off there are no pushes at all, and waiting for none ends at
// once.
func TestStartPhonePush_OffIsNothing(t *testing.T) {
	r := pushRig(t)
	r.cfg.Features.Phones = false
	p, err := startPhonePush(t.Context(), r.cfg, r.db, events.NewRecorder(r.db), ownerneeds.Daemon{}, pushQuiet())
	require.NoError(t, err)
	require.Nil(t, p)
	p.wait()
}

// With the phones on and a phone paired, but none registered: something begins
// to wait and no wake row is written, no key is made and nothing is sent. What
// it serves is a phone's alone. It ends with the daemon.
func TestStartPhonePush_OnMakesNothingBeforeAPhoneRegisters(t *testing.T) {
	r := pushRig(t)
	_, code := r.begin(t, "phone-one", "203.0.113.7")
	_, err := r.run(code, "y\n", true)
	require.NoError(t, err)
	rec := events.NewRecorder(r.db)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	p, err := startPhonePush(ctx, r.cfg, r.db, rec, ownerneeds.Daemon{Locked: true}, pushQuiet())
	require.NoError(t, err)
	pushAccess(t, r, rec)
	rr := httptest.NewRecorder()
	p.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, push.Path, nil))
	require.Equal(t, http.StatusUnauthorized, rr.Code)
	stop()
	p.wait()
	_, err = os.Stat(filepath.Join(r.cfg.DataDir, "push"))
	require.ErrorIs(t, err, os.ErrNotExist)
	var rows int
	require.NoError(t, r.db.QueryRow(`SELECT COUNT(*) FROM events WHERE kind LIKE 'need.%'`).Scan(&rows))
	require.Zero(t, rows, "nobody watched")
}

// The daemon's own pieces fit together: with a phone registered, what begins to
// wait reaches the worker, which writes down what became of the push. This one
// was registered at an address no push may go to, so nothing is dialed.
func TestStartPhonePush_WakesARegisteredPhone(t *testing.T) {
	r := pushRig(t)
	reg := pushPhone(t, r, "phone-one", push.KindUnifiedPush, "https://10.0.0.7/up")
	rec := events.NewRecorder(r.db)
	ctx, stop := context.WithCancel(context.Background())
	p, err := startPhonePush(ctx, r.cfg, r.db, rec, ownerneeds.Daemon{Locked: true}, pushQuiet())
	require.NoError(t, err)
	defer func() { stop(); p.wait() }()
	now := func() store.PhonePush {
		row, _, err := store.PhonePushOf(ctx, r.db, reg.DeviceID)
		require.NoError(t, err)
		return row
	}
	require.Eventually(t, func() bool { return now().Cursor != "" }, time.Minute, 10*time.Millisecond, "it starts from now")

	pushAccess(t, r, rec)
	require.Eventually(t, func() bool { return now().Last.Outcome != "" }, time.Minute, 10*time.Millisecond)
	last := now().Last
	require.Equal(t, [2]string{"not-sent", "endpoint"}, [2]string{last.Outcome, last.Why})
}

// The daemon's handler writes into the daemon's own event log: a phone that
// names an address, through the edge and in its own session, is in it.
func TestStartPhonePush_ANewAddressIsInTheEventLog(t *testing.T) {
	d, phone, token := pairPhDaemon(t)
	rec := events.NewRecorder(d.db)
	ctx, stop := context.WithCancel(context.Background())
	cfg := pushRig(t).cfg
	cfg.Phones.PushHosts = []string{"push.example.net"} // the file's list is the one that is asked
	p, err := startPhonePush(ctx, cfg, d.db, rec, ownerneeds.Daemon{}, pushQuiet())
	require.NoError(t, err)
	defer func() { stop(); p.wait() }()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	b64 := base64.RawURLEncoding.EncodeToString
	req := httptest.NewRequest(http.MethodPost, "https://example-server"+push.Path, strings.NewReader(`{"kind":"unifiedpush",`+
		`"endpoint":"https://push.example.net/up/PATH","p256dh":"`+b64(key.PublicKey().Bytes())+`","auth":"`+b64(make([]byte, 16))+`"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	d.pairing.Edge(p.handler).ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	evs, err := rec.ByKinds(ctx, []core.EventKind{core.EventPhonePush}, "", "", 10)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	require.Equal(t, phone.ID, evs[0].ItemID)
	require.Equal(t, map[string]any{"kind": "unifiedpush", "host": "push.example.net"}, evs[0].Payload)
}

// A device this daemon revokes is told to the worker; nothing else is.
func TestHearRevocations(t *testing.T) {
	r := pushRig(t)
	rec := events.NewRecorder(r.db)
	recorded, leave := rec.Subscribe()
	defer leave()
	ctx, stop := context.WithCancel(context.Background())
	changed, done := make(chan struct{}, 8), make(chan struct{})
	go func() {
		defer close(done)
		hearRevocations(ctx, recorded, func() { changed <- struct{}{} })
	}()
	for _, kind := range []core.EventKind{devices.EventPaired, devices.EventRevoked, devices.EventPaired} {
		_, err := rec.Record(ctx, core.Event{Kind: kind, ItemID: "01THING"})
		require.NoError(t, err)
	}
	select {
	case <-changed:
	case <-time.After(time.Minute):
		t.Fatal("the worker was not told")
	}
	stop()
	<-done
	require.Empty(t, changed)
}

// Doctor's row: how many phones, of which kind, and the newest failure in
// fixed words with the phone's name, and nothing a push could be sent with.
func TestPushCheck(t *testing.T) {
	ctx := context.Background()
	r := pushRig(t)
	require.Equal(t, statusInfo, pushCheck(ctx, r.db).status)
	require.Contains(t, pushCheck(ctx, r.db).detail, "no phone is registered for push")

	one := pushPhone(t, r, "phone-one", push.KindFCM, "https://fcm.googleapis.com/fcm/send/SECRET")
	two := pushPhone(t, r, "phone-two", push.KindUnifiedPush, "https://push.example.net/up/SECRET")
	require.Equal(t, check{statusInfo, phoneCheckName, "2 phone(s) registered for push (1 fcm, 1 unifiedpush)"}, pushCheck(ctx, r.db))

	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	record := func(reg store.PhonePush, at time.Time, outcome push.Outcome, status int, why string) {
		require.NoError(t, store.RecordPhonePush(ctx, r.db, reg.ID, store.PhonePushResult{At: at, Outcome: string(outcome), Status: status, Why: why}))
	}
	record(one, at, push.Sent, 201, "")
	record(two, at, push.Later, 0, push.WhyTimeout)
	got := pushCheck(ctx, r.db)
	require.Equal(t, statusWarn, got.status)
	require.Equal(t, "2 phone(s) registered for push (1 fcm, 1 unifiedpush); the newest push failed for 1 of them, "+
		"last for phone-two at 2026-12-26 10:00:00: later (timeout)", got.detail)

	record(one, at.Add(time.Hour), push.RegisterAgain, 403, "")
	got = pushCheck(ctx, r.db)
	require.Contains(t, got.detail, "failed for 2 of them, last for phone-one at 2026-12-26 11:00:00: register-again (status 403). ")
	require.Contains(t, got.detail, "open the app on it")
	for _, secret := range []string{"SECRET", strings.Repeat("P", 87), strings.Repeat("a", 22)} {
		require.NotContains(t, got.detail, secret)
	}

	// The row is a server's with phones on, and no other's.
	count := func(cfgOn bool) (n int) {
		cfg := r.cfg
		cfg.Features.Phones = cfgOn
		for _, c := range phoneChecks(ctx, cfg, r.db) {
			if strings.Contains(c.detail, "registered for push") {
				n++
			}
		}
		return n
	}
	require.Equal(t, 1, count(true))
	require.Zero(t, count(false))
}
