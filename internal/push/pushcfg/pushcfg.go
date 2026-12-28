// Package pushcfg is what the config file says of the pushes: which push
// servers the owner allows, and no other is used (phones.push_hosts), and what
// a push tells its push service of the owner (phones.push_contact).
// internal/config checks both when it reads the file and internal/push goes by
// them, and config is below push: so they are here, over the standard library
// alone.
package pushcfg

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// HTTPSPort is the port of an endpoint, and of an entry, that names none.
const HTTPSPort = "443"

// MaxHosts bounds the list.
const MaxHosts = 64

// ErrHosts is ParseHosts' refusal of the list.
var ErrHosts = errors.New("not a push host")

// ErrContact is CheckContact's refusal.
var ErrContact = errors.New("a push contact is a mailto: or an https: address")

// Hosts are the push servers the owner lists. No push goes anywhere else. A
// listed one may be on the owner's own network; it is a grant that only the
// file gives. The zero value lists none, so nothing is sent.
type Hosts struct {
	named map[string]bool // by hostPort
}

// ParseHosts reads the list. An entry is one host: its name or its address, with
// ":port" when that is not 443 (an IPv6 address in brackets then). There is no
// pattern and no range: a phone names its push server, and only one the owner
// wrote down is used, or even looked up. A name may lead to any address of a
// private network; to this computer itself or a link's own range it never does,
// and only an entry that is that address reaches one.
func ParseHosts(entries []string) (Hosts, error) {
	if len(entries) > MaxHosts {
		return Hosts{}, fmt.Errorf("%w: %d entries, at most %d", ErrHosts, len(entries), MaxHosts)
	}
	h := Hosts{named: map[string]bool{}}
	for _, e := range entries {
		host, port := e, HTTPSPort
		if _, err := netip.ParseAddr(e); err != nil {
			if name, p, err := net.SplitHostPort(e); err == nil {
				host, port = name, p
			}
		}
		if !ValidHost(host) || !ValidPort(port) {
			return Hosts{}, fmt.Errorf("%w: %q is neither a host name nor an address, with an optional :port and nothing else", ErrHosts, e)
		}
		h.named[hostPort(host, port)] = true
	}
	return h, nil
}

// Has reports whether the owner listed host on port, however either is written.
func (h Hosts) Has(host, port string) bool { return h.named[hostPort(host, port)] }

// hostPort is the one form of a host and its port.
func hostPort(host, port string) string {
	if addr, err := netip.ParseAddr(host); err == nil {
		host = addr.Unmap().String()
	}
	return net.JoinHostPort(strings.ToLower(host), port)
}

// ValidPort accepts a port in its one spelling.
func ValidPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == port
}

// ValidHost accepts an address without a zone, and a name of letters, digits,
// hyphens and dots with no empty label.
func ValidHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Zone() == ""
	}
	if host == "" || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" || len(label) > 63 || strings.ContainsFunc(label, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-'
		}) {
			return false
		}
	}
	return true
}

// CheckContact reports whether contact may be a push token's "sub": empty (no
// claim), or a mailto: or https: address the push service can reach the
// server's owner at (RFC 8292, section 2.1).
func CheckContact(contact string) error {
	if contact == "" {
		return nil
	}
	rest, mail := strings.CutPrefix(contact, "mailto:")
	if !mail {
		var web bool
		if rest, web = strings.CutPrefix(contact, "https://"); !web {
			return ErrContact
		}
	}
	if rest == "" || len(contact) > 256 || strings.ContainsFunc(contact, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ErrContact
	}
	return nil
}
