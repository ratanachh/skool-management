package client

import (
	"context"
	"net/http"
	"sync/atomic"
)

// How the gateway marks a response that a page should replace with a notice, not show as an error.
const (
	GatewayNoticeHeader      = "X-Platform-Notice"
	GatewayNoticeMaintenance = "maintenance"
	GatewayNoticeParentOff   = "parent-portal-disabled"
	// GatewayNoticeTooLarge is recorded for a gateway answer of 413, which carries no header.
	GatewayNoticeTooLarge = "too-large"
)

// GatewayNotice remembers a notice the gateway gave while handling one page request. Gateway calls can
// run at once, so it's safe to share.
type GatewayNotice struct {
	kind atomic.Pointer[string]
}

// Kind returns the notice, or "" if there was none.
func (n *GatewayNotice) Kind() string {
	if kind := n.kind.Load(); kind != nil {
		return *kind
	}
	return ""
}

type gatewayNoticeKey struct{}

// WithGatewayNotice makes gateway calls using ctx record any notice in the returned GatewayNotice.
func WithGatewayNotice(ctx context.Context) (context.Context, *GatewayNotice) {
	notice := &GatewayNotice{}
	return context.WithValue(ctx, gatewayNoticeKey{}, notice), notice
}

func recordGatewayNotice(ctx context.Context, resp *http.Response) {
	kind := resp.Header.Get(GatewayNoticeHeader)
	if kind == "" && resp.StatusCode == http.StatusRequestEntityTooLarge {
		kind = GatewayNoticeTooLarge
	}
	if kind == "" {
		return
	}
	if notice, ok := ctx.Value(gatewayNoticeKey{}).(*GatewayNotice); ok {
		notice.kind.Store(&kind)
	}
}
