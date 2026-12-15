package infrastructure

import (
	"context"
	"net/http"
)

// DialForTest opens a connection the way the sender's HTTP client would, to check its dialer.
func DialForTest(ctx context.Context, s *WebPushSender, addr string) error {
	conn, err := s.client.Transport.(*http.Transport).DialContext(ctx, "tcp", addr)
	if err == nil {
		_ = conn.Close()
	}
	return err
}
