package config

// The phones feature's settings (features.phones; plan:phone-app). A phone
// pairs with a server and opens short sessions on its owner API, and checks
// the server's certificate itself: it signs the fingerprint of the
// certificate it saw into its pairing and into every session, and the server
// compares that with the certificate it serves. A daemon knows the
// certificate its own listener serves. Where TLS ends somewhere else, at a
// proxy in front of it, the phone sees the proxy's certificate, which the
// daemon cannot know: this block names it.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/arctop/seamless/internal/push/pushcfg"
)

// MaxPhoneCertificates bounds phones.certificates: the certificate in use
// and the ones about to replace it.
const MaxPhoneCertificates = 8

// Phones is the phones: block. Every key in it is read from the file alone:
// none has an environment override, and the console changes none.
type Phones struct {
	// Certificates are the server certificates a phone may see where TLS
	// ends somewhere else than this daemon, each as the SHA-256 fingerprint
	// of the certificate's DER form: 64 hex digits, or the upper-case pairs
	// joined by colons that `openssl x509 -noout -fingerprint -sha256`
	// prints. The certificate the daemon's own listener serves is always
	// accepted beside them. The first one listed is the one the pairing text
	// on the Devices page and `seamlessd devices phone` name, so list the
	// certificate phones see now first, and before a renewal the next one
	// after it. Empty, the default, accepts the daemon's own alone.
	Certificates []string `yaml:"certificates"`
	// KeepOutOfLockedProjects keeps every paired phone away from locked
	// projects: with it on, no phone approves anything that opens one (a
	// lock's access request or its refresh, and a read grant, a tab request
	// or a move whose target is locked), and no phone unlocks one to read it.
	// Those stay with a passkey, the Touch ID key and the terminal. A phone
	// decides nothing about an item of a locked project then, a denial
	// included, and still decides everything else. Off, the
	// default, a phone approves and opens what a passkey does. It is for an
	// owner who wants a phone for everyday decisions and keeps locked
	// projects at the computer. It means something only under peer_auth,
	// where projects are locked. Like every key here it is read from the file
	// alone, once, when the daemon starts.
	KeepOutOfLockedProjects bool `yaml:"keep_out_of_locked_projects"`
	// PushHosts are the push servers a phone may be woken through beyond the
	// public ones (UnifiedPush): each a host with its port when that is not
	// 443, or a range of a private network (pushcfg.ParseHosts). Listed, a
	// server may be on the owner's own network. Empty, the default, allows
	// public ones alone. Google's push service has a host of its own and
	// needs no entry.
	PushHosts []string `yaml:"push_hosts"`
	// PushContact is what every push tells its push service of the owner, a
	// mailto: or an https: address (RFC 8292's subject). Empty, the default,
	// tells it nothing.
	PushContact string `yaml:"push_contact"`
}

// PhoneLeaf reads a certificate fingerprint as phones.certificates may write
// it and returns it as a phone names it: 64 lowercase hex digits.
func PhoneLeaf(s string) (string, error) {
	leaf := strings.ToLower(strings.NewReplacer(":", "", " ", "").Replace(strings.TrimSpace(s)))
	raw, err := hex.DecodeString(leaf)
	if err != nil || len(raw) != sha256.Size {
		return "", fmt.Errorf("%q is not a certificate's SHA-256 fingerprint: 64 hex digits", s)
	}
	return leaf, nil
}

// Validate rejects a phones block that names something other than
// certificate fingerprints, push hosts and a contact, or too many of them.
func (p Phones) Validate() error {
	if len(p.Certificates) > MaxPhoneCertificates {
		return fmt.Errorf("config: phones.certificates lists %d certificates, at most %d", len(p.Certificates), MaxPhoneCertificates)
	}
	for _, c := range p.Certificates {
		if _, err := PhoneLeaf(c); err != nil {
			return fmt.Errorf("config: phones.certificates: %w", err)
		}
	}
	if _, err := pushcfg.ParseHosts(p.PushHosts); err != nil {
		return fmt.Errorf("config: phones.push_hosts: %w", err)
	}
	if err := pushcfg.CheckContact(p.PushContact); err != nil {
		return fmt.Errorf("config: phones.push_contact: %w", err)
	}
	return nil
}

// Leaves are Certificates as a phone names them, in the order listed, each
// once. An entry Validate would refuse is left out.
func (p Phones) Leaves() []string {
	var out []string
	for _, c := range p.Certificates {
		leaf, err := PhoneLeaf(c)
		if err != nil {
			continue
		}
		dup := false
		for _, have := range out {
			dup = dup || have == leaf
		}
		if !dup {
			out = append(out, leaf)
		}
	}
	return out
}
