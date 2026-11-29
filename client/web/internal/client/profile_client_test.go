package client_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

// profileGateway serves GET /api/v1/auth/me for "token-robert" only, counting calls.
func profileGateway(t *testing.T) (*client.GatewayClient, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/auth/me" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer token-robert":
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":"u1","username":"greenwood.admin","full_name":"Robert Greenwood","email":"principal@greenwood.edu","role":"SCHOOL_ADMIN","tenant_id":"tenant-greenwood-uuid-001","subdomain":"greenwood"}}`))
		case "Bearer token-broken":
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"error":"invalid token"}`))
		}
	}))
	t.Cleanup(server.Close)
	return client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client()), &calls
}

func TestFetchProfile(t *testing.T) {
	tests := []struct {
		name     string
		token    string
		wantName string
		wantErr  bool
	}{
		{name: "returns the profile", token: "token-robert", wantName: "Robert Greenwood"},
		{name: "accepts a Bearer prefix", token: "Bearer token-robert", wantName: "Robert Greenwood"},
		{name: "rejected token", token: "token-forged", wantErr: true},
		{name: "response without data", token: "token-broken", wantErr: true},
		{name: "empty token", token: "  ", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gc, _ := profileGateway(t)
			profile, err := gc.FetchProfile(context.Background(), tt.token)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && (profile.FullName != tt.wantName || profile.Subdomain != "greenwood") {
				t.Errorf("profile = %+v", profile)
			}
		})
	}
}

func TestFetchProfile_CachesPerToken(t *testing.T) {
	gc, calls := profileGateway(t)
	for range 3 {
		if _, err := gc.FetchProfile(context.Background(), "token-robert"); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("gateway called %d times for one token, want 1", calls.Load())
	}

	// Failures aren't cached, and a different token never reads another token's entry.
	for range 2 {
		if _, err := gc.FetchProfile(context.Background(), "token-forged"); err == nil {
			t.Fatal("forged token got a profile")
		}
	}
	if calls.Load() != 3 {
		t.Errorf("gateway calls = %d, want 3 (failures must not be cached)", calls.Load())
	}
}

func keptClient(t *testing.T, h http.HandlerFunc) *client.GatewayClient {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return client.NewGatewayClient(&config.Config{GatewayURL: srv.URL}, nil)
}

func TestKeptProfiles_ExpireAndAreBoundedWithoutEvictingLiveOnes(t *testing.T) {
	c := client.NewGatewayClient(&config.Config{}, nil)
	now := time.Now()
	for i := range client.ProfileCacheMaxEntries {
		c.KeepProfileAt(fmt.Sprint(i), now)
	}
	c.KeepProfileAt("extra", now)
	if c.KeptProfiles() != client.ProfileCacheMaxEntries || c.ProfileKeptAt("extra", now) {
		t.Errorf("%d profiles kept", c.KeptProfiles())
	}
	for i := range client.ProfileCacheMaxEntries {
		if !c.ProfileKeptAt(fmt.Sprint(i), now) {
			t.Fatalf("live profile %d was evicted", i)
		}
	}
	later := now.Add(client.ProfileCacheTTL - time.Second)
	c.KeepProfileAt("0", later) // a session already kept is renewed even when full
	if !c.ProfileKeptAt("0", now.Add(client.ProfileCacheTTL+time.Second)) {
		t.Error("a kept profile could not be renewed")
	}
	expired := now.Add(client.ProfileCacheTTL + time.Second)
	if c.ProfileKeptAt("1", expired) {
		t.Error("a profile outlived its time")
	}
	c.KeepProfileAt("new", expired)
	if c.KeptProfiles() != 2 || !c.ProfileKeptAt("new", expired) {
		t.Errorf("%d profiles after the others expired", c.KeptProfiles())
	}
}

func TestFetchProfile_AnswersNormallyWhenNoMoreProfilesAreKept(t *testing.T) {
	c := keptClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"success":true,"data":{"username":"late"}}`)
	})
	for i := range client.ProfileCacheMaxEntries {
		c.KeepProfileAt(fmt.Sprint(i), time.Now())
	}
	if profile, err := c.FetchProfile(context.Background(), "late"); err != nil || profile.Username != "late" {
		t.Errorf("profile = %v, %v", profile, err)
	}
}

func TestFetchProfile_FailureCarriesTheGatewayStatus(t *testing.T) {
	for _, status := range []int{401, 403, 404, 500} {
		c := keptClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		_, err := c.FetchProfile(context.Background(), "a")
		var withStatus interface{ StatusCode() int }
		if !errors.As(err, &withStatus) || withStatus.StatusCode() != status || !strings.Contains(err.Error(), fmt.Sprint(status)) {
			t.Errorf("%d: error = %v", status, err)
		}
	}
}
