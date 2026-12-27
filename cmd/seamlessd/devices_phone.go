package main

// The phones feature's daemon side (plan:phone-app; internal/devices
// phone.go): when it is on, doctor's rows, the phones under `seamlessd
// devices list`, and `seamlessd devices phone`, the one step that pairs a
// phone.

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// phonesOn reports whether the phones feature is on for this install:
// features.phones is set, in the file or the environment, and the install
// can serve a phone. That is a daemon (not role: client, not a client of a
// peer_auth socket) that serves TLS itself: nothing of a phone's crosses
// plain http, loopback included, so a proxy that ends TLS must dial this
// daemon over TLS as well. With TLS on the certificate a phone compares is
// known: the listener's own. The daemon decides this once, as it starts.
func phonesOn(cfg config.Config) bool {
	return features.Enabled(cfg.Features, features.Phones) && phonesWhyOff(cfg) == ""
}

// phonesWhyOff is why the phones feature does not start although
// features.phones asks for it: "" when it starts, and when nobody asked.
func phonesWhyOff(cfg config.Config) string {
	switch {
	case !features.Enabled(cfg.Features, features.Phones):
		return ""
	case cfg.IsClient() || cfg.SocketPath() != "":
		return "this install runs no server of its own: a phone pairs with the server"
	case !cfg.TLSEnabled():
		return "a phone's requests are served over TLS only, by this daemon itself: set tls.cert_file and tls.key_file " +
			"(a proxy that ends TLS must dial this daemon over TLS too), then restart the daemon"
	}
	return ""
}

// phonesOffRefusal is `seamlessd devices phone` on an install whose phones
// feature is off.
func phonesOffRefusal(cfg config.Config) string {
	if why := phonesWhyOff(cfg); why != "" {
		return "features.phones is on, but the feature did not start: " + why
	}
	return "this server pairs no phone: the phones feature is off. Set features.phones: true in the daemon's config " +
		"(it needs tls.cert_file and tls.key_file), then restart the daemon"
}

// phoneCheckName is doctor's row name for the phones feature.
const phoneCheckName = "phones"

// phoneChecks are doctor's rows for the phones feature: none unless the file
// or the environment asks for it, so a default doctor reads exactly as
// before. On, how a phone pairs, whether one can find this server, and how
// many are paired and waiting; asked for and unable to start, why. What a
// pairing left half behind is said either way (phoneHalvesCheck), wherever
// `seamlessd devices` answers, as the Devices page lists the phones of a
// server that turned the feature off.
func phoneChecks(ctx context.Context, cfg config.Config, db *sql.DB) []check {
	if !features.Enabled(cfg.Features, features.Phones) {
		if !pairingOn(cfg) {
			return nil
		}
		return phoneHalvesCheck(ctx, db)
	}
	if why := phonesWhyOff(cfg); why != "" {
		return append([]check{{statusWarn, phoneCheckName, "features.phones is on, but the feature did not start: " + why}},
			phoneHalvesCheck(ctx, db)...)
	}
	out := []check{{statusOK, phoneCheckName, "on: a phone pairs through the app, then waits until you pair it with " +
		"`seamlessd devices phone` in a terminal here; it opens sessions under " + devices.OwnerAPIPrefix + " and nowhere else"}}
	facts, err := phoneFacts(cfg)
	switch {
	case err != nil:
		out = append(out, check{statusFail, phoneCheckName, err.Error()})
	case facts.Why != "":
		out = append(out, check{statusWarn, phoneCheckName, "no phone can find this server: " + facts.Why})
	case facts.Loopback:
		out = append(out, check{statusWarn, phoneCheckName, "the address phones dial, " + facts.URL + ", is this computer's loopback, " +
			"which no phone reaches: set server_url to the https address phones reach this server at, then restart the daemon"})
	}
	if n := len(cfg.Phones.Leaves()); n > 0 {
		out = append(out, check{statusInfo, phoneCheckName, fmt.Sprintf("%d certificate(s) listed in phones.certificates are accepted "+
			"beside this daemon's own; the first one is the one the pairing text names", n)})
	}
	if db != nil {
		c, err := store.CountDevices(ctx, db, time.Now())
		if err != nil {
			return append(out, check{statusFail, phoneCheckName, "paired phones: " + err.Error()})
		}
		line := fmt.Sprintf("%d phone(s) paired", c.Phones)
		if c.PhonesPending > 0 {
			line += fmt.Sprintf("; %d waiting for `seamlessd devices phone`", c.PhonesPending)
		}
		out = append(out, check{statusInfo, phoneCheckName, line}, pushCheck(ctx, db))
	}
	return append(out, phoneHalvesCheck(ctx, db)...)
}

// phoneHalvesCheck is doctor's row about the halves of a pairing that stand
// alone (store.PhoneHalves), with what ends each; none when there is none.
// Only an earlier release, run on this database after a downgrade, leaves
// one. `seamlessd devices revoke` ends a phone without its key. No verb ends a
// key without its phone by itself: `approvers remove` refuses a phone's key,
// and only `approvers reset`, which ends every credential, deletes it. So the
// row says that the key does nothing where it is.
func phoneHalvesCheck(ctx context.Context, db *sql.DB) []check {
	if db == nil {
		return nil
	}
	phones, keys, err := store.PhoneHalves(ctx, db)
	if err != nil {
		return []check{{statusFail, phoneCheckName, "paired phones and their keys: " + err.Error()}}
	}
	if len(phones) == 0 && len(keys) == 0 {
		return nil
	}
	var parts []string
	if n := len(phones); n > 0 {
		parts = append(parts, fmt.Sprintf("%d paired phone(s) without an approver key: %s. Such a phone opens no session. "+
			"End it with `seamlessd devices revoke %s`, then pair it again from its app", n, phoneHalvesList(phones), phones[0].ID))
	}
	if n := len(keys); n > 0 {
		parts = append(parts, fmt.Sprintf("%d approver key(s) of a phone that is not paired: %s. Such a key approves nothing here "+
			"and can stay. Only `seamlessd approvers reset --yes` removes it, with every passkey, Touch ID key and phone", n,
			phoneHalvesList(keys)))
	}
	return []check{{statusWarn, phoneCheckName, strings.Join(parts, ". ") + ". An earlier release of Seamless left this, run on " +
		"this database: revoke every phone before you go back to one"}}
}

// phoneHalvesShown is how many halves doctor's row names.
const phoneHalvesShown = 3

// phoneHalvesList names the first of halves, each with its id.
func phoneHalvesList(halves []store.PhoneHalf) string {
	var out []string
	for _, h := range halves[:min(len(halves), phoneHalvesShown)] {
		out = append(out, h.Name+" ("+h.ID+")")
	}
	if more := len(halves) - phoneHalvesShown; more > 0 {
		out = append(out, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(out, ", ")
}

// phoneFacts are what a phone needs to find this server, as a one-shot
// command reads them: the address, and the certificate's fingerprint from
// phones.certificates or, with none listed, from the certificate file. The
// daemon serves with the certificate it loaded when it started; a file
// renewed since then names the next one, which the daemon serves after a
// restart.
func phoneFacts(cfg config.Config) (devices.PhoneFacts, error) {
	facts, err := pairingFacts(cfg)
	if err != nil {
		return devices.PhoneFacts{}, err
	}
	svc, err := devices.NewChecked(devices.Config{Server: facts, Phones: &devices.PhonesConfig{Certificates: cfg.Phones.Leaves()}})
	if err != nil {
		return devices.PhoneFacts{}, err
	}
	if facts.CertFingerprint != "" {
		if leaf, err := devices.NormalizeLeaf(facts.CertFingerprint); err == nil {
			svc.ServeLeafFingerprint(leaf)
		}
	}
	out, _ := svc.PhoneFacts()
	return out, nil
}

// printPhones lists the phones for a person.
func printPhones(out io.Writer, phones []store.Phone, now time.Time) error {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPHONE\tSTATUS\tTRANSPORT KEY\tAPPROVER KEY\tLAST SEEN")
	for _, p := range phones {
		seen := "-"
		if p.LastUsedAt != nil {
			seen = p.LastUsedAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, p.Name, p.StatusAt(now), p.Fingerprint, p.ApproverFingerprint, seen)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, "A phone that waits is paired with `seamlessd devices phone --code <the code it shows>`, in a terminal here.")
	return err
}

// errPhoneNoTerminal refuses `seamlessd devices phone --code` where no one
// can answer its question. Anyone who reaches the server can post a pairing,
// so a code someone sent the owner names their phone: the step shows the
// phone a code names and asks first, and no flag skips that (owner decision
// R-D7, as for `approvers approve`).
var errPhoneNoTerminal = errors.New("devices phone shows the phone a code would pair and asks you before it pairs it, " +
	"so it runs only at a terminal: run it in one (over ssh, ssh -t). Nothing changed")

// pairPhone is `seamlessd devices phone`: the one step that pairs a phone.
// Without a code it prints the text the app takes to find this server (no
// secret) and, at a terminal, asks for the code the phone then shows. With a
// code, typed or given as --code, it shows the phone that code
// names (its name, both keys' fingerprints, the address it came from, its
// deadline and what the app says of itself), asks, and on a yes makes the
// phone active and enrolls its approver key, in one transaction
// (devices.ApprovePhone). Any answer but yes changes nothing, and so does no
// terminal at all (errPhoneNoTerminal).
//
// Run as the daemon's account under peer_auth: opening the database directly
// is the proof, as for every approvers verb. Without peer_auth it is the
// owner's own account, whose every process is the owner anyway. now is the
// clock, read when the phone is shown and again when it is paired.
func pairPhone(ctx context.Context, db *sql.DB, cfg config.Config, tty unlockTerminal, code string, now func() time.Time) error {
	// One reader for both questions: a second one would lose what the first
	// buffered past its line.
	in := bufio.NewReader(tty.in)
	if strings.TrimSpace(code) == "" {
		facts, err := phoneFacts(cfg)
		if err != nil {
			return err
		}
		if facts.Text != "" {
			fmt.Fprintf(tty.out, "In the app, type or paste this to find this server (the console's Devices page shows it as a code to scan):\n\n  %s\n\n", facts.Text)
			fmt.Fprintln(tty.out, "It is not a secret: it names this server and its certificate, and pairs nothing.")
			if facts.Loopback {
				fmt.Fprintln(tty.out, "This address is this computer's loopback, which no phone reaches: set server_url to the https address "+
					"phones reach this server at, then restart the daemon.")
			}
		} else {
			fmt.Fprintf(tty.out, "No phone can find this server yet: %s.\n", facts.Why)
		}
		fmt.Fprintln(tty.out, "The phone then shows its name, a code and two key fingerprints. Pair it with: seamlessd devices phone --code <code>")
		if !tty.interactive {
			return nil
		}
		fmt.Fprint(tty.out, "Code the phone shows (Enter to stop here): ")
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintln(tty.out)
			return nil
		}
		if code = strings.TrimSpace(line); code == "" {
			return nil
		}
	}
	if !tty.interactive {
		return errPhoneNoTerminal
	}
	shownCode := store.FormatUnlockCode(code)
	if shownCode == "" {
		return &ownerError{msg: fmt.Sprintf("%q is not a code: a phone shows one as XXXX-XXXX, 8 letters and digits. Nothing changed.", code),
			cause: store.ErrPhoneCode}
	}
	p, err := store.PhoneByCode(ctx, db, code, now())
	if errors.Is(err, store.ErrPhoneCode) {
		return &ownerError{msg: fmt.Sprintf("no phone is waiting for code %s: it may be mistyped, already paired, denied, expired "+
			"(a phone waits %s), or crowded out by newer pairings from the same address. Nothing changed. Pair again from the app.",
			shownCode, minutesWords(store.DevicePendingTTL)), cause: err}
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(tty.out, "Phone %q, transport key %s, approver key %s; asked %s from %s, waits until %s.\n", p.Name, p.Fingerprint,
		p.ApproverFingerprint, p.CreatedAt.Local().Format("15:04"), phoneFrom(p.RemoteAddr), p.PendingUntil.Local().Format("15:04"))
	fmt.Fprintf(tty.out, "It says of itself: app %s, version %s, keys in %s. That is its own report: nothing checks it.\n",
		orUnnamed(p.AppID), orUnnamed(p.AppVersion), p.AppSecurity)
	fmt.Fprint(tty.out, "Are these the name and the two fingerprints your phone shows? Pair it [y/N]: ")
	answer, err := in.ReadString('\n')
	if err != nil && answer == "" {
		fmt.Fprintln(tty.out)
		return fmt.Errorf("no answer: nothing changed (%w)", err)
	}
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		fmt.Fprintf(tty.out, "Not paired. Nothing changed, and the phone waits on until %s. If it is not yours, deny it on the console's Devices page.\n",
			p.PendingUntil.Local().Format("15:04"))
		return nil
	}
	// The clock is read again: the phone's deadline may have passed while
	// the owner compared.
	at := now()
	paired, cred, err := devices.ApprovePhone(ctx, db, events.NewRecorder(db), code, p, at)
	var taken *store.PhoneNameTakenError
	switch {
	case errors.As(err, &taken):
		h := taken.Holder
		return &ownerError{msg: fmt.Sprintf("the name %q is taken: %s %s (%s) has it, %s. Nothing changed, and the phone still waits "+
			"until %s. Either revoke that one (seamlessd devices revoke %s) and run this command again, or pair the phone again "+
			"from the app under another name.", p.Name, deviceKindWord(h.Kind), h.Name, h.ID, h.StatusAt(at),
			p.PendingUntil.Local().Format("15:04"), h.ID), cause: err}
	case errors.Is(err, store.ErrPhoneCode), errors.Is(err, store.ErrPhoneChanged):
		return &ownerError{msg: fmt.Sprintf("the phone for code %s stopped waiting before it was paired (paired meanwhile, denied, "+
			"expired, or crowded out by newer pairings from the same address). Nothing changed.", shownCode), cause: err}
	case err != nil:
		return err
	}
	fmt.Fprintf(tty.out, "Paired phone %q (%s). Its approver key is enrolled (%s). It opens sessions on this server from now on; "+
		"revoke it with: seamlessd devices revoke %s\n", paired.Name, paired.ID, cred.ID, paired.ID)
	return nil
}

// phoneFrom names the address a pairing came from.
func phoneFrom(addr string) string {
	if addr == "" {
		return "an unrecorded address"
	}
	return addr
}

// orUnnamed is what the app reported, or that it reported nothing.
func orUnnamed(s string) string {
	if s == "" {
		return "(none given)"
	}
	return s
}

// deviceKindWord names a device kind for a person.
func deviceKindWord(kind string) string {
	switch kind {
	case store.DeviceRelayKind:
		return "relay"
	case store.DeviceKeyKind:
		return "key device"
	case store.DevicePhoneKind:
		return "phone"
	}
	return "device"
}
