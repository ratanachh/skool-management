package handler

import "time"

// SetAssetWriteTimeout shortens the write limit of file answers for a test, and returns its undo.
func SetAssetWriteTimeout(d time.Duration) (restore func()) {
	before := assetWriteTimeout
	assetWriteTimeout = d
	return func() { assetWriteTimeout = before }
}
