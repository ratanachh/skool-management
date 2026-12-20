package tenantclient

import "time"

// SetNow replaces the clock a Gate reads its cache expiry from.
func (g *Gate) SetNow(now func() time.Time) { g.now = now }
