package storage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// MinioConfig holds the configuration required to initialize MinIO storage.
type MinioConfig struct {
	Endpoint       string
	PublicEndpoint string
	AccessKey      string
	SecretKey      string
	UseSSL         bool
}

type minioClient struct {
	client         *minio.Client
	core           *minio.Core
	publicEndpoint *url.URL
}

// NewMinioClient instantiates a new Client backed by MinIO.
func NewMinioClient(cfg MinioConfig) (Client, error) {
	cleanEndpoint := strings.TrimPrefix(strings.TrimPrefix(cfg.Endpoint, "http://"), "https://")
	cleanEndpoint = strings.TrimRight(cleanEndpoint, "/")

	cli, err := minio.New(cleanEndpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create minio client: %w", err)
	}

	coreCli, err := minio.NewCore(cleanEndpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create minio core client: %w", err)
	}

	var pubURL *url.URL
	if cfg.PublicEndpoint != "" {
		pURL := cfg.PublicEndpoint
		if !strings.HasPrefix(pURL, "http://") && !strings.HasPrefix(pURL, "https://") {
			pURL = "http://" + pURL
		}
		parsed, err := url.Parse(pURL)
		if err == nil {
			pubURL = parsed
		}
	}

	return &minioClient{
		client:         cli,
		core:           coreCli,
		publicEndpoint: pubURL,
	}, nil
}

func (m *minioClient) UploadStream(ctx context.Context, bucket string, objectKey string, reader io.Reader, size int64, contentType string) (ObjectInfo, error) {
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	uploadInfo, err := m.client.PutObject(ctx, bucket, objectKey, reader, size, minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return ObjectInfo{}, fmt.Errorf("minio PutObject failed for key [%s] in bucket [%s]: %w", objectKey, bucket, err)
	}

	return ObjectInfo{
		Key:          objectKey,
		Bucket:       bucket,
		Size:         uploadInfo.Size,
		ContentType:  contentType,
		ETag:         uploadInfo.ETag,
		LastModified: time.Now().UTC(),
	}, nil
}

func (m *minioClient) StatObject(ctx context.Context, bucket string, objectKey string) (ObjectInfo, error) {
	stat, err := m.client.StatObject(ctx, bucket, objectKey, minio.StatObjectOptions{})
	if err != nil {
		switch minio.ToErrorResponse(err).Code {
		case "NoSuchKey":
			return ObjectInfo{}, fmt.Errorf("%w: %s", ErrObjectNotFound, objectKey)
		case "NoSuchBucket":
			return ObjectInfo{}, fmt.Errorf("%w: %s", ErrBucketNotFound, bucket)
		}
		return ObjectInfo{}, fmt.Errorf("failed to stat object [%s]: %w", objectKey, err)
	}
	return ObjectInfo{
		Key:          objectKey,
		Bucket:       bucket,
		Size:         stat.Size,
		ContentType:  stat.ContentType,
		ETag:         stat.ETag,
		LastModified: stat.LastModified,
	}, nil
}

func (m *minioClient) GetObject(ctx context.Context, bucket string, objectKey string, start int64, end int64, matchETag string) (io.ReadCloser, error) {
	opts := minio.GetObjectOptions{}
	if end > 0 && end >= start {
		if err := opts.SetRange(start, end); err != nil {
			return nil, fmt.Errorf("invalid byte range: %w", err)
		}
	}
	if matchETag != "" {
		if err := opts.SetMatchETag(matchETag); err != nil {
			return nil, fmt.Errorf("invalid etag to match: %w", err)
		}
	}

	// Lazy: the request is made by the first Read, which also reports a missing or replaced object.
	obj, err := m.client.GetObject(ctx, bucket, objectKey, opts)
	if err != nil {
		return nil, fmt.Errorf("minio GetObject failed for [%s]: %w", objectKey, err)
	}
	return obj, nil
}

func (m *minioClient) DeleteObject(ctx context.Context, bucket string, objectKey string) error {
	err := m.client.RemoveObject(ctx, bucket, objectKey, minio.RemoveObjectOptions{})
	if err != nil {
		return fmt.Errorf("minio RemoveObject failed for [%s]: %w", objectKey, err)
	}
	return nil
}

func (m *minioClient) PresignGetURL(ctx context.Context, bucket string, objectKey string, expires time.Duration) (string, error) {
	if expires <= 0 {
		expires = 15 * time.Minute
	}
	// Storage answers a signed link as a download of unknown type, whatever type the object was
	// stored with. The values are part of the signature, so the link's holder cannot drop them.
	downloadOnly := url.Values{
		"response-content-disposition": {"attachment"},
		"response-content-type":        {"application/octet-stream"},
	}
	u, err := m.client.PresignedGetObject(ctx, bucket, objectKey, expires, downloadOnly)
	if err != nil {
		return "", fmt.Errorf("failed to generate presigned get url for [%s]: %w", objectKey, err)
	}

	return m.rewriteToPublicEndpoint(u.String()), nil
}

func (m *minioClient) PresignPutURL(ctx context.Context, bucket string, objectKey string, contentType string, expires time.Duration) (string, error) {
	if expires <= 0 {
		expires = 15 * time.Minute
	}
	u, err := m.client.PresignedPutObject(ctx, bucket, objectKey, expires)
	if err != nil {
		return "", fmt.Errorf("failed to generate presigned put url for [%s]: %w", objectKey, err)
	}

	return m.rewriteToPublicEndpoint(u.String()), nil
}

func (m *minioClient) InitiateMultipart(ctx context.Context, bucket string, objectKey string, contentType string) (string, error) {
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	uploadID, err := m.core.NewMultipartUpload(ctx, bucket, objectKey, minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return "", fmt.Errorf("failed to initiate multipart upload for [%s]: %w", objectKey, err)
	}
	return uploadID, nil
}

func (m *minioClient) PresignPartUpload(ctx context.Context, bucket string, objectKey string, uploadID string, partNumber int, expires time.Duration) (string, error) {
	if expires <= 0 {
		expires = 15 * time.Minute
	}
	queryParams := make(url.Values)
	queryParams.Set("uploadId", uploadID)
	queryParams.Set("partNumber", strconv.Itoa(partNumber))

	u, err := m.client.Presign(ctx, http.MethodPut, bucket, objectKey, expires, queryParams)
	if err != nil {
		return "", fmt.Errorf("failed to presign part upload for [%s] part %d: %w", objectKey, partNumber, err)
	}

	return m.rewriteToPublicEndpoint(u.String()), nil
}

func (m *minioClient) CompleteMultipart(ctx context.Context, bucket string, objectKey string, uploadID string, parts []PartUploadResult) (ObjectInfo, error) {
	var completeParts []minio.CompletePart
	for _, p := range parts {
		completeParts = append(completeParts, minio.CompletePart{
			PartNumber: p.PartNumber,
			ETag:       p.ETag,
		})
	}

	uploadInfo, err := m.core.CompleteMultipartUpload(ctx, bucket, objectKey, uploadID, completeParts, minio.PutObjectOptions{})
	if err != nil {
		return ObjectInfo{}, fmt.Errorf("failed to complete multipart upload for [%s]: %w", objectKey, err)
	}

	return ObjectInfo{
		Key:          objectKey,
		Bucket:       bucket,
		Size:         uploadInfo.Size,
		ETag:         uploadInfo.ETag,
		LastModified: time.Now().UTC(),
	}, nil
}

func (m *minioClient) AbortMultipart(ctx context.Context, bucket string, objectKey string, uploadID string) error {
	err := m.core.AbortMultipartUpload(ctx, bucket, objectKey, uploadID)
	if err != nil {
		return fmt.Errorf("failed to abort multipart upload for [%s]: %w", objectKey, err)
	}
	return nil
}

// rewriteToPublicEndpoint replaces internal host and scheme with configured public endpoint (Option 2).
func (m *minioClient) rewriteToPublicEndpoint(rawURL string) string {
	if m.publicEndpoint == nil {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}

	parsed.Scheme = m.publicEndpoint.Scheme
	parsed.Host = m.publicEndpoint.Host
	if m.publicEndpoint.Path != "" && m.publicEndpoint.Path != "/" {
		cleanBase := strings.TrimRight(m.publicEndpoint.Path, "/")
		parsed.Path = cleanBase + parsed.Path
	}
	return parsed.String()
}
