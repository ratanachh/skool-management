package handler

// NewManifestHandlerForStaticDir builds a ManifestHandler that serves and hashes the static files in dir.
var NewManifestHandlerForStaticDir = newManifestHandler

// NotificationRows exposes the event-to-switch mapping, with the noticeboard switch on or off.
var NotificationRows = notificationRows

// UserAgentLabel exposes the device label sent with a push subscription.
var UserAgentLabel = userAgentLabel
