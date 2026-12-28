package main

// What wakes the owner's phones (plan:phone-app; internal/push and
// internal/notify): wired only while the phones feature is on, and even then
// nothing is read, sent or made before a phone registers.

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/push"
	"github.com/arctop/seamless/internal/push/pushcfg"
	"github.com/arctop/seamless/internal/store"
)

// phonePush is the daemon's pushes. It is nil while the phones feature is off.
type phonePush struct {
	// wakes is the daemon's one notify.Watch: whatever else tells a phone that
	// something waits follows this one.
	wakes *notify.Watch
	// handler serves push.Path, behind the devices edge.
	handler http.Handler
	worker  *push.Worker
	heard   chan struct{} // closed once hearRevocations returned
}

// startPhonePush starts the pushes, which end with ctx, or returns nil while
// the phones feature is off. queues are the owner's queues this daemon has.
func startPhonePush(ctx context.Context, cfg config.Config, db *sql.DB, rec *events.Recorder, queues ownerneeds.Daemon,
	logger *slog.Logger) (*phonePush, error) {
	if !phonesOn(cfg) {
		return nil, nil
	}
	hosts, err := pushcfg.ParseHosts(cfg.Phones.PushHosts)
	if err != nil {
		return nil, fmt.Errorf("phones.push_hosts: %w", err)
	}
	p := &phonePush{heard: make(chan struct{})}
	p.wakes = notify.New(ctx, notify.Config{DB: db, Events: rec, Logger: logger, Sources: func(ctx context.Context) ownerneeds.Sources {
		return ownerneeds.SourcesFor(liveFeatures(ctx, cfg, db, logger), queues)
	}})
	keys := push.NewKeys(cfg.DataDir)
	p.worker = push.New(push.Config{Watch: p.wakes, Store: push.NewStore(db), Logger: logger,
		Sender: push.NewSender(push.SenderConfig{Keys: keys, Hosts: hosts, Contact: cfg.Phones.PushContact})})
	p.handler = push.NewHandler(push.HandlerConfig{DB: db, Keys: keys, Hosts: hosts, Changed: p.worker.Changed, Events: rec, Logger: logger})
	p.worker.Run(ctx)
	revoked, leave := rec.Subscribe()
	go func() {
		defer close(p.heard)
		defer leave()
		hearRevocations(ctx, revoked, p.worker.Changed)
	}()
	return p, nil
}

// hearRevocations calls changed for every device this daemon revokes, until ctx
// ends. The worker reads the registrations before each push, so it needs no
// telling to leave a revoked phone alone; told, it also ends the push under way
// and, with the last phone, stops watching at once.
func hearRevocations(ctx context.Context, recorded <-chan core.Event, changed func()) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-recorded:
			if e.Kind == devices.EventRevoked {
				changed()
			}
		}
	}
}

// wait blocks until the pushes have ended, once ctx has.
func (p *phonePush) wait() {
	if p == nil {
		return
	}
	p.worker.Wait()
	p.wakes.Wait()
	<-p.heard
}

// pushCheck is doctor's row about the pushes, on a server whose phones feature
// is on: how many phones registered, of which kind, and the newest push that
// failed for a phone nothing has reached since, in internal/push's fixed words.
func pushCheck(ctx context.Context, db *sql.DB) check {
	states, err := push.States(ctx, db)
	if err != nil {
		return check{statusFail, phoneCheckName, "phones registered for push: " + err.Error()}
	}
	if len(states) == 0 {
		return check{statusInfo, phoneCheckName, "no phone is registered for push: nothing is sent, and an app learns what waits when it asks"}
	}
	kinds := map[string]int{}
	var failed push.State
	failures := 0
	for _, s := range states {
		kinds[s.Kind]++
		if s.Failed() {
			failures++
			if s.Last.At.After(failed.Last.At) {
				failed = s
			}
		}
	}
	var parts []string
	for _, k := range []string{push.KindFCM, push.KindUnifiedPush} {
		if kinds[k] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", kinds[k], k))
		}
	}
	line := fmt.Sprintf("%d phone(s) registered for push (%s)", len(states), strings.Join(parts, ", "))
	if failures == 0 {
		return check{statusInfo, phoneCheckName, line}
	}
	name := failed.Device
	if p, err := store.PhoneByID(ctx, db, failed.Device); err == nil {
		name = p.Name
	}
	why := failed.Last.Why
	if why == "" {
		why = fmt.Sprintf("status %d", failed.Last.Status)
	}
	line += fmt.Sprintf("; the newest push failed for %d of them, last for %s at %s: %s (%s)", failures, name,
		failed.Last.At.Local().Format(time.DateTime), failed.Last.Outcome, why)
	if failed.Last.Outcome == push.RegisterAgain {
		line += ". Its registration was made for another push key than this server's: open the app on it, which registers again"
	}
	return check{statusWarn, phoneCheckName, line}
}
