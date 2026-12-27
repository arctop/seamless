// Package pushcfg is what the config file says of the pushes: which push
// servers the owner allows beyond the public ones (phones.push_hosts) and what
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
	"slices"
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

// ownRanges are the ranges an entry's must lie in: the private networks and the
// shared range a tailnet uses, which are what capture.GuardedDialer may let a
// listed host be at. A public address needs no entry.
var ownRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fc00::/7"),
}

// Hosts are the push servers the owner lists. A listed one may be on the
// owner's own network; it is a grant that only the file gives. The zero value
// lists none.
type Hosts struct {
	named  map[string]bool // by hostPort
	ranges []netip.Prefix
}

// ParseHosts reads the list. An entry is one of three:
//
//   - a host name or an address, with ":port" when it is not 443 (an IPv6
//     address in brackets then). A name may lead to any address of a private
//     network; to this computer itself or a link's own range it never does, and
//     only an entry that is that address reaches one.
//   - a range, as in 10.20.0.0/16: every host all of whose addresses are in the
//     ranges listed, on port 443. It lies in a private network or in the range
//     a tailnet uses.
func ParseHosts(entries []string) (Hosts, error) {
	if len(entries) > MaxHosts {
		return Hosts{}, fmt.Errorf("%w: %d entries, at most %d", ErrHosts, len(entries), MaxHosts)
	}
	h := Hosts{named: map[string]bool{}}
	for _, e := range entries {
		if strings.Contains(e, "/") {
			r, err := netip.ParsePrefix(e)
			if err != nil || r != r.Masked() || !slices.ContainsFunc(ownRanges, func(own netip.Prefix) bool {
				return own.Bits() <= r.Bits() && own.Contains(r.Addr())
			}) {
				return Hosts{}, fmt.Errorf("%w: %q is no range of a private network, written from its first address (10.20.0.0/16)", ErrHosts, e)
			}
			h.ranges = append(h.ranges, r)
			continue
		}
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

// Has reports whether the owner listed host on port, however either is written:
// by itself, or as an address in a listed range.
func (h Hosts) Has(host, port string) bool {
	if h.named[hostPort(host, port)] {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && port == HTTPSPort && h.inRanges(addr)
}

// HasAll reports whether a host at addrs, all of its addresses, is in the
// listed ranges on port.
func (h Hosts) HasAll(addrs []net.IPAddr, port string) bool {
	return port == HTTPSPort && len(addrs) > 0 && !slices.ContainsFunc(addrs, func(a net.IPAddr) bool {
		addr, ok := netip.AddrFromSlice(a.IP)
		return !ok || !h.inRanges(addr)
	})
}

func (h Hosts) inRanges(addr netip.Addr) bool {
	return slices.ContainsFunc(h.ranges, func(r netip.Prefix) bool { return r.Contains(addr.Unmap()) })
}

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
