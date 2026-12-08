// Package storage reads and writes tenant-scoped objects in S3-compatible storage (MinIO).
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrObjectNotFound     = errors.New("object not found")
	ErrInvalidObjectKey   = errors.New("invalid object key")
	ErrBucketNotFound     = errors.New("bucket not found")
	ErrTenantMismatch     = errors.New("tenant mismatch: unauthorized asset access")
	ErrFileTooLarge       = errors.New("file size exceeds maximum allowed limit")
	ErrFileTypeNotAllowed = errors.New("this file type is not allowed")
)

// ObjectInfo holds metadata about a stored asset.
type ObjectInfo struct {
	Key          string    `json:"key"`
	Bucket       string    `json:"bucket"`
	Size         int64     `json:"size"`
	ContentType  string    `json:"content_type"`
	ETag         string    `json:"etag"`
	LastModified time.Time `json:"last_modified"`
}

// PartUploadResult represents a successfully uploaded part in a multipart upload.
type PartUploadResult struct {
	PartNumber int    `json:"part_number"`
	ETag       string `json:"etag"`
}

// Client defines the contract for asset object storage.
type Client interface {
	// UploadStream streams an object into the target bucket.
	UploadStream(ctx context.Context, bucket string, objectKey string, reader io.Reader, size int64, contentType string) (ObjectInfo, error)

	// StatObject reads an object's metadata without opening its body.
	StatObject(ctx context.Context, bucket string, objectKey string) (ObjectInfo, error)

	// GetObject opens an object's body from byte start to byte end, both included; a start/end of 0,0
	// opens the entire object. A non-empty matchETag is the storage ETag the object must still have.
	// Nothing is fetched until the first Read, so a missing or replaced object is an error of that
	// Read, not of this call.
	GetObject(ctx context.Context, bucket string, objectKey string, start int64, end int64, matchETag string) (io.ReadCloser, error)

	// DeleteObject removes an object from the bucket.
	DeleteObject(ctx context.Context, bucket string, objectKey string) error

	// PresignGetURL generates a pre-signed GET URL valid for the specified duration.
	PresignGetURL(ctx context.Context, bucket string, objectKey string, expires time.Duration) (string, error)

	// PresignPutURL generates a pre-signed PUT URL for direct client upload.
	PresignPutURL(ctx context.Context, bucket string, objectKey string, contentType string, expires time.Duration) (string, error)

	// InitiateMultipart initiates a new S3 chunked multipart upload session.
	InitiateMultipart(ctx context.Context, bucket string, objectKey string, contentType string) (string, error)

	// PresignPartUpload generates a pre-signed URL for uploading a specific part in a multipart session.
	PresignPartUpload(ctx context.Context, bucket string, objectKey string, uploadID string, partNumber int, expires time.Duration) (string, error)

	// CompleteMultipart assembles all uploaded parts into the final object.
	CompleteMultipart(ctx context.Context, bucket string, objectKey string, uploadID string, parts []PartUploadResult) (ObjectInfo, error)

	// AbortMultipart cancels a multipart upload session and purges uploaded chunks.
	AbortMultipart(ctx context.Context, bucket string, objectKey string, uploadID string) error
}

// BuildPublicKey constructs an object key adhering to:
// {tenant_id}/{category}/{year_month}/{asset_uuid}_{filename}
func BuildPublicKey(tenantID string, category string, filename string) string {
	cleanName := sanitizeFilename(filename)
	now := time.Now().UTC()
	yearMonth := now.Format("2006-01")
	assetUUID := uuid.New().String()
	cleanCategory := sanitizeCategory(category, "general")

	return fmt.Sprintf("%s/%s/%s/%s_%s", tenantID, cleanCategory, yearMonth, assetUUID, cleanName)
}

// BuildPrivateKey constructs an object key adhering to:
// {tenant_id}/{category}/{entity_id}/{asset_uuid}_{filename}
func BuildPrivateKey(tenantID string, category string, entityID string, filename string) string {
	cleanName := sanitizeFilename(filename)
	cleanCategory := sanitizeCategory(category, "documents")
	if entityID == "" {
		entityID = "common"
	}
	assetUUID := uuid.New().String()

	return fmt.Sprintf("%s/%s/%s/%s_%s", tenantID, cleanCategory, entityID, assetUUID, cleanName)
}

// ExtractTenantFromKey retrieves the tenantID from an object key following the schema:
// {tenant_id}/... (or legacy (public|private)/{tenant_id}/...)
func ExtractTenantFromKey(objectKey string) (string, error) {
	parts := strings.Split(strings.TrimPrefix(objectKey, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return "", fmt.Errorf("%w: path is empty", ErrInvalidObjectKey)
	}
	// Support backwards compatibility for keys starting with public/ or private/
	if (parts[0] == "public" || parts[0] == "private") && len(parts) >= 2 {
		if parts[1] == "" {
			return "", fmt.Errorf("%w: missing tenant_id in object key", ErrInvalidObjectKey)
		}
		return parts[1], nil
	}
	return parts[0], nil
}

func sanitizeFilename(filename string) string {
	base := filepath.Base(filename)
	base = strings.ReplaceAll(base, " ", "_")
	base = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			return r
		}
		return -1
	}, base)
	if base == "" || base == "." {
		return "unnamed_file"
	}
	return base
}

func sanitizeCategory(category string, defaultCategory string) string {
	clean := strings.ToLower(strings.TrimSpace(category))
	clean = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return -1
	}, clean)
	if clean == "" {
		return defaultCategory
	}
	return clean
}
