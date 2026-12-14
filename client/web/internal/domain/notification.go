package domain

// PushKeys are the browser's encryption keys of a push subscription.
type PushKeys struct {
	P256dh string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// PushSubscription is one device's push subscription as POST /notification/push/subscriptions takes it.
type PushSubscription struct {
	Endpoint       string   `json:"endpoint"`
	Keys           PushKeys `json:"keys"`
	Locale         string   `json:"locale"`
	UserAgentLabel string   `json:"user_agent_label"`
}

// NotificationPreference is one event the signed-in user may be told about, with their choice and
// the role's default (GET and PUT /notification/preferences).
type NotificationPreference struct {
	Event   string `json:"event"`
	Enabled bool   `json:"enabled"`
	Default bool   `json:"default"`
}
