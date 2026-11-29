package client_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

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
