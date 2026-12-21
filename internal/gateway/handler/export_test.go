package handler

import (
	"time"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/valyala/fasthttp"
)

// SetAssetWriteTimeout shortens the write limit of file answers for a test, and returns its undo.
func SetAssetWriteTimeout(d time.Duration) (restore func()) {
	before := assetWriteTimeout
	assetWriteTimeout = d
	return func() { assetWriteTimeout = before }
}

// NewBodyLimitWithTimeout builds a body-limit hook with a caller-supplied verification timeout so
// timeout-recovery tests do not sleep for seconds.
func NewBodyLimitWithTimeout(auth *service.AuthService, uploadLimit int64, verifyTimeout time.Duration) func(*fasthttp.RequestHeader) fasthttp.RequestConfig {
	return newBodyLimit(auth, uploadLimit, verifyTimeout)
}

// AnsweredHealthy is answeredHealthy, for the breaker rule of each service's answers.
func AnsweredHealthy(name service.ServiceName, status int) bool { return answeredHealthy(name, status) }

// MountedAtInAnyCase is mountedAtInAnyCase.
func MountedAtInAnyCase(mount string, path string) bool { return mountedAtInAnyCase(mount, path) }

// ForwardAsset is forwardAsset.
var ForwardAsset = forwardAsset
