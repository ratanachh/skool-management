package client_test

import (
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

// keepingTransport keeps the headers it was asked to send, as a transport still writing them would.
type keepingTransport struct{ kept chan http.Header }

func (k *keepingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	k.kept <- req.Header
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":{"email":"e"}}`)), Request: req}, nil
}

// The school sent to the gateway must not change when the visitor's connection carries its next request.
func TestPublicAuthCalls_SendTheirOwnCopyOfTheSchool(t *testing.T) {
	calls := map[string]func(c *fiber.Ctx, gateway *client.GatewayClient) error{
		"registration request": func(c *fiber.Ctx, gateway *client.GatewayClient) error {
			_, err := gateway.RequestParentRegistration(c.UserContext(), c.Get("X-School-Id"), c.Get("X-School"), "A", "D", "E")
			return err
		},
		"sign-in hint": func(c *fiber.Ctx, gateway *client.GatewayClient) error {
			_, err := gateway.ResolveLoginHint(c.UserContext(), c.Get("X-School-Id"), c.Get("X-School"), "T")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			transport := &keepingTransport{kept: make(chan http.Header, 8)}
			gateway := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: "http://gateway"}, &http.Client{Transport: transport})
			// Without Immutable, so it is the client's own copies that are tested.
			app := fiber.New(fiber.Config{DisableStartupMessage: true})
			app.Get("/", func(c *fiber.Ctx) error { return call(c, gateway) })
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = app.Listener(ln) }()
			defer func() { _ = app.Shutdown() }()
			visitor := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
			defer visitor.CloseIdleConnections()
			for _, school := range []string{"alpha", "bravo", "gamma"} {
				req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
				req.Header.Set("X-School", school)
				req.Header.Set("X-School-Id", "id-"+school)
				resp, err := visitor.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, resp.Body) // read to the end, so the connection is used again
				resp.Body.Close()
			}
			sent := <-transport.kept
			if id, school := sent.Get("X-Tenant-ID"), sent.Get("X-Tenant-Subdomain"); id != "id-alpha" || school != "alpha" {
				t.Errorf("the first call's school became %q %q", id, school)
			}
		})
	}
}
