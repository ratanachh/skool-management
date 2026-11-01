package client

import "context"

type clientIPKey struct{}

// WithClientIP records the browser's IP so calls to the API gateway made for this request carry it.
// Everything reaches the gateway from this server, so without it the gateway's per-IP limits would
// count all users as one.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPKey{}, ip)
}

func clientIPFrom(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return ip
}
