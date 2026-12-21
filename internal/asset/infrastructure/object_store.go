package infrastructure

import (
	"fmt"

	"github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/storage"
)

// defaultStorageEndpoint is used when no storage endpoint is configured, as for a local run.
const defaultStorageEndpoint = "localhost:9000"

// NewObjectStore connects to the configured object storage (MinIO or any S3 API). Only asset-service
// holds the storage credentials.
func NewObjectStore(cfg config.StorageConfig) (service.ObjectStore, error) {
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = defaultStorageEndpoint
	}
	client, err := storage.NewMinioClient(storage.MinioConfig{
		Endpoint:       endpoint,
		PublicEndpoint: cfg.PublicEndpoint,
		AccessKey:      cfg.AccessKey,
		SecretKey:      cfg.SecretKey,
		UseSSL:         cfg.UseSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to object storage: %w", err)
	}
	return client, nil
}
