// Package service holds the asset use cases: tenant-isolated uploads, downloads and presigned URLs
// on object storage. It is hosted by the API gateway (internal/gateway/router.go mounts its handler)
// and depends only on pkg/, so it can move into its own service without changes.
package service

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/storage"
)

// AssetServiceConfig holds service-level storage limits and configuration.
type AssetServiceConfig struct {
	PublicBucket       string
	PrivateBucket      string
	PresignedTTL       time.Duration
	MaxSmallUploadSize int64
	MaxLargeUploadSize int64
	// UploadRules applies the platform's upload settings on top of the sizes above. Optional.
	UploadRules UploadRules
}

// AssetService manages tenant-isolated asset storage operations.
type AssetService struct {
	storage            storage.Client
	publicBucket       string
	privateBucket      string
	presignedTTL       time.Duration
	maxSmallUploadSize int64
	maxLargeUploadSize int64
	uploadRules        UploadRules
}

func NewAssetService(storageCli storage.Client, cfg AssetServiceConfig) *AssetService {
	ttl := cfg.PresignedTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	smallLimit := config.DirectUploadLimit(cfg.MaxSmallUploadSize)
	largeLimit := cfg.MaxLargeUploadSize
	if largeLimit <= 0 {
		largeLimit = 5 * 1024 * 1024 * 1024
	}

	return &AssetService{
		storage:            storageCli,
		publicBucket:       cfg.PublicBucket,
		privateBucket:      cfg.PrivateBucket,
		presignedTTL:       ttl,
		maxSmallUploadSize: smallLimit,
		maxLargeUploadSize: largeLimit,
		uploadRules:        cfg.UploadRules,
	}
}

func (s *AssetService) PresignedTTL() time.Duration {
	return s.presignedTTL
}

func (s *AssetService) MaxSmallUploadSize() int64 {
	return s.maxSmallUploadSize
}

func (s *AssetService) MaxLargeUploadSize() int64 {
	return s.maxLargeUploadSize
}

// UploadSmallAssetDTO contains parameters for direct small file uploads.
type UploadSmallAssetDTO struct {
	TenantID    string
	Visibility  string
	Category    string
	EntityID    string
	Filename    string
	ContentType string
	Size        int64
	Body        io.Reader
}

// AssetMetadataDTO contains metadata of a created/retrieved asset.
type AssetMetadataDTO struct {
	ObjectKey    string    `json:"object_key"`
	Bucket       string    `json:"bucket"`
	URL          string    `json:"url"`
	Size         int64     `json:"size"`
	ETag         string    `json:"etag"`
	ContentType  string    `json:"content_type"`
	LastModified time.Time `json:"last_modified"`
}

// UploadRules decides whether the platform's settings allow an upload. A size that isn't positive means
// it isn't known. The API gateway, which hosts this package, passes its platform policy service.
type UploadRules interface {
	CheckUpload(contentType string, size int64) error
}

// activeTypes are file types a browser can run as a page, script, style or plug-in. They are never
// stored, whatever the platform settings allow; delivery also never shows them.
var activeTypes = map[string]bool{
	"text/html": true, "application/xhtml+xml": true, "text/xml": true, "application/xml": true,
	"text/javascript": true, "application/javascript": true, "application/ecmascript": true,
	"text/ecmascript": true, "application/x-javascript": true, "application/x-ecmascript": true,
	"text/jscript": true, "text/livescript": true, "text/xsl": true, "text/vbscript": true,
	"text/css": true, "text/cache-manifest": true, "multipart/related": true, "message/rfc822": true,
	"application/x-mimearchive": true, "application/x-shockwave-flash": true, "application/wasm": true,
}

// activeExtensions are file name endings a browser or the system opens as something that runs.
var activeExtensions = map[string]bool{
	".html": true, ".htm": true, ".xhtml": true, ".xht": true, ".shtml": true, ".shtm": true,
	".xml": true, ".xsl": true, ".xslt": true, ".rdf": true, ".xbl": true, ".svgz": true,
	".js": true, ".mjs": true, ".jse": true, ".css": true, ".mht": true, ".mhtml": true,
	".swf": true, ".hta": true, ".htc": true, ".vbs": true, ".wsf": true, ".wasm": true,
	".url": true, ".lnk": true,
}

// isActiveType reports whether any value of a declared or sniffed content type is active.
func isActiveType(contentType string) bool {
	for value := range strings.SplitSeq(contentType, ",") {
		mediaType, _, _ := strings.Cut(value, ";")
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		if activeTypes[mediaType] || strings.HasPrefix(mediaType, "text/javascript") ||
			(strings.HasSuffix(mediaType, "+xml") && mediaType != "image/svg+xml") {
			return true
		}
	}
	return false
}

// uploadExtension is a file name's extension as it would be stored: lower case, with every
// character the stored name drops removed and trailing dots cut, as Windows cuts them on saving.
func uploadExtension(filename string) string {
	name := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			return r
		}
		return -1
	}, strings.ToLower(filepath.Base(filename)))
	return filepath.Ext(strings.TrimRight(name, "."))
}

// refuseActiveUpload refuses a file that a browser could run, by its type or its name. An SVG that
// starts with an XML prolog is sniffed as text/xml and is accepted as before: delivery sends an SVG
// only as a download.
func refuseActiveUpload(contentType string, filename string) error {
	extension := uploadExtension(filename)
	mediaType, _, _ := strings.Cut(contentType, ";")
	svgWithProlog := extension == ".svg" && strings.EqualFold(strings.TrimSpace(mediaType), "text/xml")
	if activeExtensions[extension] || (isActiveType(contentType) && !svgWithProlog) {
		return fmt.Errorf("%w: active content", storage.ErrFileTypeNotAllowed)
	}
	return nil
}

func (s *AssetService) checkUploadRules(contentType string, size int64) error {
	if s.uploadRules == nil {
		return nil
	}
	return s.uploadRules.CheckUpload(contentType, size)
}

// UploadSmallAsset processes a direct multipart file upload scoped to the tenant.
func (s *AssetService) UploadSmallAsset(ctx context.Context, dto UploadSmallAssetDTO) (AssetMetadataDTO, error) {
	if dto.TenantID == "" {
		return AssetMetadataDTO{}, fmt.Errorf("tenant_id is required: %w", storage.ErrInvalidObjectKey)
	}

	if dto.Size > s.maxSmallUploadSize {
		return AssetMetadataDTO{}, fmt.Errorf("%w: file size %d exceeds limit of %d bytes", storage.ErrFileTooLarge, dto.Size, s.maxSmallUploadSize)
	}
	if err := refuseActiveUpload(dto.ContentType, dto.Filename); err != nil {
		return AssetMetadataDTO{}, err
	}
	if err := s.checkUploadRules(dto.ContentType, dto.Size); err != nil {
		return AssetMetadataDTO{}, err
	}

	var bucket string
	var objectKey string
	visibility := strings.ToLower(strings.TrimSpace(dto.Visibility))

	if visibility == "public" {
		bucket = s.publicBucket
		objectKey = storage.BuildPublicKey(dto.TenantID, dto.Category, dto.Filename)
	} else {
		bucket = s.privateBucket
		objectKey = storage.BuildPrivateKey(dto.TenantID, dto.Category, dto.EntityID, dto.Filename)
	}

	info, err := s.storage.UploadStream(ctx, bucket, objectKey, dto.Body, dto.Size, dto.ContentType)
	if err != nil {
		return AssetMetadataDTO{}, fmt.Errorf("failed to upload asset to storage: %w", err)
	}

	var accessURL string
	if visibility == "public" {
		accessURL = fmt.Sprintf("/api/v1/assets/public/%s/%s", dto.TenantID, strings.TrimPrefix(objectKey, dto.TenantID+"/"))
	}

	return AssetMetadataDTO{
		ObjectKey:    info.Key,
		Bucket:       info.Bucket,
		URL:          accessURL,
		Size:         info.Size,
		ETag:         info.ETag,
		ContentType:  info.ContentType,
		LastModified: info.LastModified,
	}, nil
}

// PresignUploadDTO input for generating pre-signed upload URL.
type PresignUploadDTO struct {
	TenantID    string `json:"-"`
	FileName    string `json:"file_name"`
	ContentType string `json:"content_type"`
	FileSize    int64  `json:"file_size"`
	Visibility  string `json:"visibility"`
	Category    string `json:"category"`
	EntityID    string `json:"entity_id"`
}

// PresignUploadResult contains the pre-signed URL and target object key.
type PresignUploadResult struct {
	ObjectKey string `json:"object_key"`
	Bucket    string `json:"bucket"`
	UploadURL string `json:"upload_url"`
	ExpiresIn int    `json:"expires_in"`
}

// GeneratePresignedUploadURL issues a pre-signed PUT URL strictly scoped to the tenant.
func (s *AssetService) GeneratePresignedUploadURL(ctx context.Context, dto PresignUploadDTO) (PresignUploadResult, error) {
	if dto.TenantID == "" {
		return PresignUploadResult{}, fmt.Errorf("tenant_id is required: %w", storage.ErrInvalidObjectKey)
	}

	if dto.FileSize > s.maxLargeUploadSize {
		return PresignUploadResult{}, fmt.Errorf("%w: file size %d exceeds limit of %d bytes", storage.ErrFileTooLarge, dto.FileSize, s.maxLargeUploadSize)
	}
	if err := refuseActiveUpload(dto.ContentType, dto.FileName); err != nil {
		return PresignUploadResult{}, err
	}
	if err := s.checkUploadRules(dto.ContentType, dto.FileSize); err != nil {
		return PresignUploadResult{}, err
	}

	var bucket string
	var objectKey string
	visibility := strings.ToLower(strings.TrimSpace(dto.Visibility))

	if visibility == "public" {
		bucket = s.publicBucket
		objectKey = storage.BuildPublicKey(dto.TenantID, dto.Category, dto.FileName)
	} else {
		bucket = s.privateBucket
		objectKey = storage.BuildPrivateKey(dto.TenantID, dto.Category, dto.EntityID, dto.FileName)
	}

	ttl := s.presignedTTL
	uploadURL, err := s.storage.PresignPutURL(ctx, bucket, objectKey, dto.ContentType, ttl)
	if err != nil {
		return PresignUploadResult{}, fmt.Errorf("failed to generate presigned upload url: %w", err)
	}

	return PresignUploadResult{
		ObjectKey: objectKey,
		Bucket:    bucket,
		UploadURL: uploadURL,
		ExpiresIn: int(ttl.Seconds()),
	}, nil
}

// PresignDownloadResult contains the temporary pre-signed download URL.
type PresignDownloadResult struct {
	DownloadURL string `json:"download_url"`
	ExpiresIn   int    `json:"expires_in"`
}

// GeneratePresignedDownloadURL creates a time-limited download link with tenant verification.
func (s *AssetService) GeneratePresignedDownloadURL(ctx context.Context, tenantID string, objectKey string) (PresignDownloadResult, error) {
	cleanKey := strings.TrimPrefix(objectKey, "/")
	extractedTenant, err := storage.ExtractTenantFromKey(cleanKey)
	if err != nil {
		return PresignDownloadResult{}, fmt.Errorf("invalid object key for download: %w", err)
	}

	if extractedTenant != tenantID {
		return PresignDownloadResult{}, fmt.Errorf("%w: requested tenant %s does not match asset tenant %s", storage.ErrTenantMismatch, tenantID, extractedTenant)
	}

	bucket := s.privateBucket
	if strings.HasPrefix(cleanKey, "public/") {
		bucket = s.publicBucket
	}

	ttl := s.presignedTTL
	downloadURL, err := s.storage.PresignGetURL(ctx, bucket, cleanKey, ttl)
	if err != nil {
		return PresignDownloadResult{}, fmt.Errorf("failed to generate presigned download url: %w", err)
	}

	return PresignDownloadResult{
		DownloadURL: downloadURL,
		ExpiresIn:   int(ttl.Seconds()),
	}, nil
}

// StoredAsset is a stored object the service has located and checked for the caller. Only the
// service makes one, so a body can only be opened for an object that passed its checks.
type StoredAsset struct {
	bucket string
	key    string
	// Info is the object's metadata as storage reported it.
	Info storage.ObjectInfo
}

// Key is the object's key in its bucket, for logs.
func (a StoredAsset) Key() string {
	return a.key
}

func (s *AssetService) statAsset(ctx context.Context, bucket string, objectKey string) (StoredAsset, error) {
	info, err := s.storage.StatObject(ctx, bucket, objectKey)
	if err != nil {
		return StoredAsset{}, fmt.Errorf("failed to stat asset [%s]: %w", objectKey, err)
	}
	return StoredAsset{bucket: bucket, key: objectKey, Info: info}, nil
}

// StatPublicAsset locates a tenant's public asset without authentication. Its body is not opened.
func (s *AssetService) StatPublicAsset(ctx context.Context, tenantID string, relativePath string) (StoredAsset, error) {
	cleanPath := strings.TrimPrefix(relativePath, "/")
	cleanPath = strings.TrimPrefix(cleanPath, "public/")
	cleanPath = strings.TrimPrefix(cleanPath, tenantID+"/")
	return s.statAsset(ctx, s.publicBucket, fmt.Sprintf("%s/%s", tenantID, cleanPath))
}

// StatSharedPublicAsset locates a shared object stored at the root of the public bucket (for example
// the platform fallback logo). Only a single file name is accepted, so it cannot address a tenant
// prefix or traverse into one.
func (s *AssetService) StatSharedPublicAsset(ctx context.Context, fileName string) (StoredAsset, error) {
	if fileName == "" || strings.Contains(fileName, "/") || strings.Contains(fileName, "..") {
		return StoredAsset{}, storage.ErrInvalidObjectKey
	}
	return s.statAsset(ctx, s.publicBucket, fileName)
}

// StatPrivateAsset locates a private asset of the caller's tenant. The tenant is checked before
// storage is asked anything.
func (s *AssetService) StatPrivateAsset(ctx context.Context, tenantID string, objectKey string) (StoredAsset, error) {
	cleanKey := strings.TrimPrefix(objectKey, "/")
	cleanKey = strings.TrimPrefix(cleanKey, "private/")
	extractedTenant, err := storage.ExtractTenantFromKey(cleanKey)
	if err != nil {
		return StoredAsset{}, fmt.Errorf("invalid private object key: %w", err)
	}
	if extractedTenant != tenantID {
		return StoredAsset{}, fmt.Errorf("%w: access forbidden to tenant %s", storage.ErrTenantMismatch, extractedTenant)
	}
	return s.statAsset(ctx, s.privateBucket, cleanKey)
}

// OpenAsset opens the body of a located asset from byte start to byte end, both included (0,0: all).
// It is the object that was located: a replaced object fails on the first read.
func (s *AssetService) OpenAsset(ctx context.Context, asset StoredAsset, start int64, end int64) (io.ReadCloser, error) {
	body, err := s.storage.GetObject(ctx, asset.bucket, asset.key, start, end, asset.Info.ETag)
	if err != nil {
		return nil, fmt.Errorf("failed to open asset [%s]: %w", asset.key, err)
	}
	return body, nil
}

// InitiateMultipartDTO input for initiating a chunked upload.
type InitiateMultipartDTO struct {
	TenantID    string
	FileName    string
	ContentType string
	Visibility  string
	Category    string
	EntityID    string
}

// InitiateMultipartResult response with upload ID.
type InitiateMultipartResult struct {
	UploadID  string `json:"upload_id"`
	ObjectKey string `json:"object_key"`
	Bucket    string `json:"bucket"`
}

// InitiateMultipart begins a chunked multipart upload session.
func (s *AssetService) InitiateMultipart(ctx context.Context, dto InitiateMultipartDTO) (InitiateMultipartResult, error) {
	if dto.TenantID == "" {
		return InitiateMultipartResult{}, fmt.Errorf("tenant_id is required: %w", storage.ErrInvalidObjectKey)
	}
	if err := refuseActiveUpload(dto.ContentType, dto.FileName); err != nil {
		return InitiateMultipartResult{}, err
	}
	if err := s.checkUploadRules(dto.ContentType, 0); err != nil {
		return InitiateMultipartResult{}, err
	}

	var bucket string
	var objectKey string
	visibility := strings.ToLower(strings.TrimSpace(dto.Visibility))

	if visibility == "public" {
		bucket = s.publicBucket
		objectKey = storage.BuildPublicKey(dto.TenantID, dto.Category, dto.FileName)
	} else {
		bucket = s.privateBucket
		objectKey = storage.BuildPrivateKey(dto.TenantID, dto.Category, dto.EntityID, dto.FileName)
	}

	uploadID, err := s.storage.InitiateMultipart(ctx, bucket, objectKey, dto.ContentType)
	if err != nil {
		return InitiateMultipartResult{}, fmt.Errorf("failed to initiate multipart upload: %w", err)
	}

	return InitiateMultipartResult{
		UploadID:  uploadID,
		ObjectKey: objectKey,
		Bucket:    bucket,
	}, nil
}

// PresignPartUpload generates a presigned URL for a chunk in a multipart session.
func (s *AssetService) PresignPartUpload(ctx context.Context, tenantID string, bucket string, objectKey string, uploadID string, partNumber int) (string, error) {
	extractedTenant, err := storage.ExtractTenantFromKey(objectKey)
	if err != nil {
		return "", fmt.Errorf("invalid object key: %w", err)
	}
	if extractedTenant != tenantID {
		return "", fmt.Errorf("%w: tenant %s cannot access asset for tenant %s", storage.ErrTenantMismatch, tenantID, extractedTenant)
	}

	url, err := s.storage.PresignPartUpload(ctx, bucket, objectKey, uploadID, partNumber, s.presignedTTL)
	if err != nil {
		return "", fmt.Errorf("failed to presign part %d: %w", partNumber, err)
	}

	return url, nil
}

// CompleteMultipart finalizes an assembled multipart upload.
func (s *AssetService) CompleteMultipart(ctx context.Context, tenantID string, bucket string, objectKey string, uploadID string, parts []storage.PartUploadResult) (AssetMetadataDTO, error) {
	extractedTenant, err := storage.ExtractTenantFromKey(objectKey)
	if err != nil {
		return AssetMetadataDTO{}, fmt.Errorf("invalid object key: %w", err)
	}
	if extractedTenant != tenantID {
		return AssetMetadataDTO{}, fmt.Errorf("%w: tenant %s cannot finalize asset for tenant %s", storage.ErrTenantMismatch, tenantID, extractedTenant)
	}

	info, err := s.storage.CompleteMultipart(ctx, bucket, objectKey, uploadID, parts)
	if err != nil {
		return AssetMetadataDTO{}, fmt.Errorf("failed to complete multipart upload: %w", err)
	}

	return AssetMetadataDTO{
		ObjectKey:    info.Key,
		Bucket:       info.Bucket,
		Size:         info.Size,
		ETag:         info.ETag,
		LastModified: info.LastModified,
	}, nil
}

// AbortMultipart cancels a multipart session.
func (s *AssetService) AbortMultipart(ctx context.Context, tenantID string, bucket string, objectKey string, uploadID string) error {
	extractedTenant, err := storage.ExtractTenantFromKey(objectKey)
	if err != nil {
		return fmt.Errorf("invalid object key: %w", err)
	}
	if extractedTenant != tenantID {
		return fmt.Errorf("%w: unauthorized abort attempt", storage.ErrTenantMismatch)
	}

	if err := s.storage.AbortMultipart(ctx, bucket, objectKey, uploadID); err != nil {
		return fmt.Errorf("failed to abort multipart upload: %w", err)
	}
	return nil
}

// DeleteAsset deletes an asset strictly checking tenant ownership.
func (s *AssetService) DeleteAsset(ctx context.Context, tenantID string, objectKey string) error {
	cleanKey := strings.TrimPrefix(objectKey, "/")
	extractedTenant, err := storage.ExtractTenantFromKey(cleanKey)
	if err != nil {
		return fmt.Errorf("invalid object key for deletion: %w", err)
	}

	if extractedTenant != tenantID {
		return fmt.Errorf("%w: tenant %s cannot delete asset of tenant %s", storage.ErrTenantMismatch, tenantID, extractedTenant)
	}

	bucket := s.privateBucket
	if strings.HasPrefix(cleanKey, "public/") {
		bucket = s.publicBucket
		cleanKey = strings.TrimPrefix(cleanKey, "public/")
	} else {
		cleanKey = strings.TrimPrefix(cleanKey, "private/")
	}

	if err := s.storage.DeleteObject(ctx, bucket, cleanKey); err != nil {
		return fmt.Errorf("failed to delete asset [%s]: %w", cleanKey, err)
	}
	return nil
}
