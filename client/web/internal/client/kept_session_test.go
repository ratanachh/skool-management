package client_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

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

func TestGetMySchool_OnlyARefusedSessionLosesItsProfile(t *testing.T) {
	for status, kept := range map[int]bool{200: true, 401: false, 403: true, 404: true, 500: true} {
		c := keptClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, `{"success":true,"data":{"id":"s"}}`)
		})
		c.KeepProfileAt("a", time.Now())
		c.KeepProfileAt("b", time.Now())
		_, err := c.GetMySchool(context.Background(), "Bearer a", "s")
		if (err == nil) != (status == 200) {
			t.Errorf("%d: error = %v", status, err)
		}
		if c.ProfileKeptAt("a", time.Now()) != kept || !c.ProfileKeptAt("b", time.Now()) {
			t.Errorf("%d: wrong profiles dropped", status)
		}
	}
}

func TestGetMySchool_AsksTheGatewayEveryTime(t *testing.T) {
	calls := 0
	c := keptClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = fmt.Fprint(w, `{"success":true,"data":{"id":"s"}}`)
	})
	for range 3 {
		_, _ = c.GetMySchool(context.Background(), "a", "s")
	}
	if calls != 3 {
		t.Errorf("%d gateway calls for 3 reads", calls)
	}
}
