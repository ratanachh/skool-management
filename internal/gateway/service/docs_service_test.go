package service_test

import (
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/service"
)

func TestDocsService_MissingAssetsReturnNotFound(t *testing.T) {
	t.Parallel()
	if _, err := service.NewDocsService().OpenAPISpec("no-such-service"); !errors.Is(err, service.ErrDocNotFound) {
		t.Errorf("got %v", err)
	}
}
