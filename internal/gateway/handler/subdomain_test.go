package handler_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/handler"
)

func TestExtractSubdomain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		hostname string
		want     string
	}{
		{name: "school subdomain", hostname: "greenwood.skoolsaas.com", want: "greenwood"},
		{name: "school subdomain with port", hostname: "greenwood.skoolsaas.com:8000", want: "greenwood"},
		{name: "mixed case is normalized", hostname: "GreenWood.SkoolSaaS.com", want: "greenwood"},
		{name: "trailing dot", hostname: "greenwood.skoolsaas.com.", want: "greenwood"},
		{name: "bare domain", hostname: "skoolsaas.com"},
		{name: "bare domain with trailing dot", hostname: "skoolsaas.com."},
		{name: "www is not a school", hostname: "www.skoolsaas.com"},
		{name: "single label", hostname: "api-gateway"},
		{name: "single label with port", hostname: "localhost:8000"},
		{name: "IPv4", hostname: "127.0.0.1"},
		{name: "IPv4 with port", hostname: "10.0.12.7:8000"},
		{name: "IPv6", hostname: "::1"},
		{name: "bracketed IPv6", hostname: "[::1]"},
		{name: "bracketed IPv6 with port", hostname: "[2001:db8::1]:8000"},
		{name: "empty", hostname: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := handler.ExtractSubdomain(tt.hostname); got != tt.want {
				t.Errorf("ExtractSubdomain(%q) = %q, want %q", tt.hostname, got, tt.want)
			}
		})
	}
}
