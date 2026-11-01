package netguard_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"

	"github.com/ratanachh/skool-management/pkg/netguard"
)

func TestIsPublic(t *testing.T) {
	tests := map[string]bool{
		"8.8.8.8": true, "1.1.1.1": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "10.0.0.5": false, "172.16.0.1": false, "192.168.1.1": false,
		"169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false, "224.0.0.1": false, "255.255.255.255": false,
		"198.18.0.1": false, "::1": false, "::": false, "fe80::1": false, "fc00::1": false, "ff02::1": false,
		"::ffff:127.0.0.1": false, "::ffff:10.0.0.1": false, "64:ff9b::a00:1": false, "2002:a00:1::": false, "2001:db8::1": false,
	}
	for address, want := range tests {
		if got := netguard.IsPublic(netip.MustParseAddr(address)); got != want {
			t.Errorf("IsPublic(%s) = %v, want %v", address, got, want)
		}
	}
	if netguard.IsPublic(netip.Addr{}) {
		t.Error("an invalid address must not count as public")
	}
}

func TestPublicOnlyControl_RefusesARealConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	dialer := net.Dialer{Control: netguard.PublicOnlyControl}
	_, err = dialer.DialContext(context.Background(), "tcp", listener.Addr().String())
	if !errors.Is(err, netguard.ErrBlockedAddress) {
		t.Errorf("err = %v, want the connection refused before it's made", err)
	}
}
