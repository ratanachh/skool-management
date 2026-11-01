// Package netguard keeps connections to addresses that users choose away from the platform's own
// network, so a saved mail server can't be used to reach internal services.
package netguard

import (
	"errors"
	"fmt"
	"net/netip"
	"syscall"
)

// ErrBlockedAddress means a connection was refused because its address isn't on the public internet.
var ErrBlockedAddress = errors.New("address is not on the public internet")

// blockedPrefixes are the non-public ranges netip's own checks don't cover. The IPv6 ones can tunnel to
// an IPv4 address inside them, so they could otherwise carry a private address past these checks.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

// IsPublic reports whether addr is a globally reachable address.
func IsPublic(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() || addr.IsMulticast() {
		return false
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// PublicOnlyControl is a net.Dialer Control function that refuses non-public addresses. It runs after
// the name is resolved, on the address actually being connected to, so a name that resolved to a public
// address when it was saved can't later point somewhere internal.
func PublicOnlyControl(_ string, address string, _ syscall.RawConn) error {
	addrPort, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: unreadable address", ErrBlockedAddress)
	}
	if !IsPublic(addrPort.Addr()) {
		return ErrBlockedAddress
	}
	return nil
}
