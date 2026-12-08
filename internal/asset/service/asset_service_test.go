package service_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/pkg/storage"
)

type mockStorageClient struct {
	uploadStreamFunc      func(ctx context.Context, bucket string, objectKey string, reader io.Reader, size int64, contentType string) (storage.ObjectInfo, error)
	getObjectFunc         func(ctx context.Context, bucket string, objectKey string, start int64, end int64) (io.ReadCloser, storage.ObjectInfo, error)
	deleteObjectFunc      func(ctx context.Context, bucket string, objectKey string) error
	presignGetURLFunc     func(ctx context.Context, bucket string, objectKey string, expires time.Duration) (string, error)
	presignPutURLFunc     func(ctx context.Context, bucket string, objectKey string, contentType string, expires time.Duration) (string, error)
	initiateMultipartFunc func(ctx context.Context, bucket string, objectKey string, contentType string) (string, error)
	presignPartUploadFunc func(ctx context.Context, bucket string, objectKey string, uploadID string, partNumber int, expires time.Duration) (string, error)
	completeMultipartFunc func(ctx context.Context, bucket string, objectKey string, uploadID string, parts []storage.PartUploadResult) (storage.ObjectInfo, error)
	abortMultipartFunc    func(ctx context.Context, bucket string, objectKey string, uploadID string) error
}

func (m *mockStorageClient) UploadStream(ctx context.Context, bucket string, objectKey string, reader io.Reader, size int64, contentType string) (storage.ObjectInfo, error) {
	if m.uploadStreamFunc != nil {
		return m.uploadStreamFunc(ctx, bucket, objectKey, reader, size, contentType)
	}
	return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: size, ContentType: contentType}, nil
}

func (m *mockStorageClient) GetObject(ctx context.Context, bucket string, objectKey string, start int64, end int64) (io.ReadCloser, storage.ObjectInfo, error) {
	if m.getObjectFunc != nil {
		return m.getObjectFunc(ctx, bucket, objectKey, start, end)
	}
	return io.NopCloser(bytes.NewReader([]byte("sample content"))), storage.ObjectInfo{Key: objectKey, Size: 14}, nil
}

func (m *mockStorageClient) DeleteObject(ctx context.Context, bucket string, objectKey string) error {
	if m.deleteObjectFunc != nil {
		return m.deleteObjectFunc(ctx, bucket, objectKey)
	}
	return nil
}

func (m *mockStorageClient) PresignGetURL(ctx context.Context, bucket string, objectKey string, expires time.Duration) (string, error) {
	if m.presignGetURLFunc != nil {
		return m.presignGetURLFunc(ctx, bucket, objectKey, expires)
	}
	return "http://localhost:9000/" + bucket + "/" + objectKey + "?token=sig", nil
}

func (m *mockStorageClient) PresignPutURL(ctx context.Context, bucket string, objectKey string, contentType string, expires time.Duration) (string, error) {
	if m.presignPutURLFunc != nil {
		return m.presignPutURLFunc(ctx, bucket, objectKey, contentType, expires)
	}
	return "http://localhost:9000/" + bucket + "/" + objectKey + "?upload=true", nil
}

func (m *mockStorageClient) InitiateMultipart(ctx context.Context, bucket string, objectKey string, contentType string) (string, error) {
	if m.initiateMultipartFunc != nil {
		return m.initiateMultipartFunc(ctx, bucket, objectKey, contentType)
	}
	return "upload-12345", nil
}

func (m *mockStorageClient) PresignPartUpload(ctx context.Context, bucket string, objectKey string, uploadID string, partNumber int, expires time.Duration) (string, error) {
	if m.presignPartUploadFunc != nil {
		return m.presignPartUploadFunc(ctx, bucket, objectKey, uploadID, partNumber, expires)
	}
	return "http://localhost:9000/" + bucket + "/" + objectKey + "?part=" + string(rune(partNumber)), nil
}

func (m *mockStorageClient) CompleteMultipart(ctx context.Context, bucket string, objectKey string, uploadID string, parts []storage.PartUploadResult) (storage.ObjectInfo, error) {
	if m.completeMultipartFunc != nil {
		return m.completeMultipartFunc(ctx, bucket, objectKey, uploadID, parts)
	}
	return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: 1024}, nil
}

func (m *mockStorageClient) AbortMultipart(ctx context.Context, bucket string, objectKey string, uploadID string) error {
	if m.abortMultipartFunc != nil {
		return m.abortMultipartFunc(ctx, bucket, objectKey, uploadID)
	}
	return nil
}

func defaultTestAssetConfig() service.AssetServiceConfig {
	return service.AssetServiceConfig{
		PublicBucket:       "skool-public",
		PrivateBucket:      "skool-private",
		PresignedTTL:       30 * time.Minute,
		MaxSmallUploadSize: 10 * 1024 * 1024,  // 10 MB
		MaxLargeUploadSize: 100 * 1024 * 1024, // 100 MB
	}
}

func TestAssetService_UploadSmallAsset_Public(t *testing.T) {
	mockCli := &mockStorageClient{}
	svc := service.NewAssetService(mockCli, defaultTestAssetConfig())

	dto := service.UploadSmallAssetDTO{
		TenantID:    "tenant_100",
		Visibility:  "public",
		Category:    "branding",
		Filename:    "school_badge.png",
		ContentType: "image/png",
		Size:        512,
		Body:        strings.NewReader("fake-png-data"),
	}

	res, err := svc.UploadSmallAsset(context.Background(), dto)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Bucket != "skool-public" {
		t.Errorf("expected bucket skool-public, got %s", res.Bucket)
	}
	if !strings.HasPrefix(res.ObjectKey, "tenant_100/branding/") {
		t.Errorf("unexpected object key: %s", res.ObjectKey)
	}
	if !strings.HasPrefix(res.URL, "/api/v1/assets/public/tenant_100/") {
		t.Errorf("unexpected public URL: %s", res.URL)
	}
}

func TestAssetService_UploadSmallAsset_ExceedsLimit(t *testing.T) {
	mockCli := &mockStorageClient{}
	svc := service.NewAssetService(mockCli, defaultTestAssetConfig())

	dto := service.UploadSmallAssetDTO{
		TenantID:    "tenant_100",
		Visibility:  "public",
		Category:    "branding",
		Filename:    "huge.png",
		ContentType: "image/png",
		Size:        20 * 1024 * 1024, // 20MB exceeds 10MB limit
		Body:        strings.NewReader("oversized"),
	}

	_, err := svc.UploadSmallAsset(context.Background(), dto)
	if err == nil {
		t.Fatal("expected error for file exceeding limit, got nil")
	}
	if !errors.Is(err, storage.ErrFileTooLarge) {
		t.Errorf("expected ErrFileTooLarge, got %v", err)
	}
}

func TestAssetService_UploadSmallAsset_Private(t *testing.T) {
	mockCli := &mockStorageClient{}
	svc := service.NewAssetService(mockCli, defaultTestAssetConfig())

	dto := service.UploadSmallAssetDTO{
		TenantID:    "tenant_100",
		Visibility:  "private",
		Category:    "grades",
		EntityID:    "std_456",
		Filename:    "report.pdf",
		ContentType: "application/pdf",
		Size:        1024,
		Body:        strings.NewReader("fake-pdf-data"),
	}

	res, err := svc.UploadSmallAsset(context.Background(), dto)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Bucket != "skool-private" {
		t.Errorf("expected bucket skool-private, got %s", res.Bucket)
	}
	if !strings.HasPrefix(res.ObjectKey, "tenant_100/grades/std_456/") {
		t.Errorf("unexpected private object key: %s", res.ObjectKey)
	}
}

func TestAssetService_GeneratePresignedUploadURL(t *testing.T) {
	mockCli := &mockStorageClient{}
	svc := service.NewAssetService(mockCli, defaultTestAssetConfig())

	dto := service.PresignUploadDTO{
		TenantID:    "tenant_100",
		FileName:    "lecture.mp4",
		ContentType: "video/mp4",
		FileSize:    50000000,
		Visibility:  "private",
		Category:    "lectures",
		EntityID:    "crs_12",
	}

	res, err := svc.GeneratePresignedUploadURL(context.Background(), dto)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Bucket != "skool-private" {
		t.Errorf("expected bucket skool-private, got %s", res.Bucket)
	}
	if res.ExpiresIn != int((30 * time.Minute).Seconds()) {
		t.Errorf("expected configured TTL 1800s, got %d", res.ExpiresIn)
	}
	if !strings.Contains(res.UploadURL, "upload=true") {
		t.Errorf("expected upload url with upload=true, got %s", res.UploadURL)
	}
}

func TestAssetService_GeneratePresignedUploadURL_ExceedsLimit(t *testing.T) {
	mockCli := &mockStorageClient{}
	svc := service.NewAssetService(mockCli, defaultTestAssetConfig())

	dto := service.PresignUploadDTO{
		TenantID:    "tenant_100",
		FileName:    "huge_archive.zip",
		ContentType: "application/zip",
		FileSize:    200 * 1024 * 1024, // 200MB exceeds 100MB limit
		Visibility:  "private",
	}

	_, err := svc.GeneratePresignedUploadURL(context.Background(), dto)
	if err == nil {
		t.Fatal("expected error for file exceeding limit, got nil")
	}
	if !errors.Is(err, storage.ErrFileTooLarge) {
		t.Errorf("expected ErrFileTooLarge, got %v", err)
	}
}

func TestAssetService_TenantIsolationOnDownload(t *testing.T) {
	mockCli := &mockStorageClient{}
	svc := service.NewAssetService(mockCli, defaultTestAssetConfig())

	// Attempt to download asset belonging to tenant_victim while authenticated as tenant_attacker
	objectKey := "private/tenant_victim/grades/std_1/report.pdf"
	_, err := svc.GeneratePresignedDownloadURL(context.Background(), "tenant_attacker", objectKey)
	if err == nil {
		t.Fatal("expected tenant mismatch error, got nil")
	}
	if !errors.Is(err, storage.ErrTenantMismatch) {
		t.Errorf("expected ErrTenantMismatch, got %v", err)
	}

	// Legitimate tenant download
	res, err := svc.GeneratePresignedDownloadURL(context.Background(), "tenant_victim", objectKey)
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if res.ExpiresIn != int((30 * time.Minute).Seconds()) {
		t.Errorf("expected configured TTL 1800s, got %d", res.ExpiresIn)
	}
	if !strings.Contains(res.DownloadURL, "token=sig") {
		t.Errorf("expected presigned download url, got %s", res.DownloadURL)
	}
}

func TestAssetService_PrivateStreamTenantMismatch(t *testing.T) {
	mockCli := &mockStorageClient{}
	svc := service.NewAssetService(mockCli, defaultTestAssetConfig())

	_, _, err := svc.GetPrivateAssetStream(context.Background(), "tenant_attacker", "private/tenant_victim/docs/secret.pdf", 0, 0)
	if err == nil {
		t.Fatal("expected tenant mismatch error on streaming, got nil")
	}
	if !errors.Is(err, storage.ErrTenantMismatch) {
		t.Errorf("expected ErrTenantMismatch, got %v", err)
	}
}

// fakeUploadRules stands in for the gateway's platform policy: files up to 1 MiB, PNG only.
type fakeUploadRules struct{}

func (fakeUploadRules) CheckUpload(contentType string, size int64) error {
	if contentType != "image/png" {
		return storage.ErrFileTypeNotAllowed
	}
	if size > 1<<20 {
		return storage.ErrFileTooLarge
	}
	return nil
}

func TestAssetService_AppliesUploadRules(t *testing.T) {
	ctx := context.Background()
	cfg := defaultTestAssetConfig()
	cfg.UploadRules = fakeUploadRules{}
	svc := service.NewAssetService(&mockStorageClient{}, cfg)

	// Below the service's own limits, so only the upload rules can refuse these.
	if _, err := svc.GeneratePresignedUploadURL(ctx, service.PresignUploadDTO{TenantID: "t", FileName: "a.png", ContentType: "image/png", FileSize: 2 << 20}); !errors.Is(err, storage.ErrFileTooLarge) {
		t.Errorf("presign over the size: err = %v", err)
	}
	if _, err := svc.GeneratePresignedUploadURL(ctx, service.PresignUploadDTO{TenantID: "t", FileName: "a.mp4", ContentType: "video/mp4", FileSize: 1}); !errors.Is(err, storage.ErrFileTypeNotAllowed) {
		t.Errorf("presign blocked type: err = %v", err)
	}
	if _, err := svc.InitiateMultipart(ctx, service.InitiateMultipartDTO{TenantID: "t", FileName: "a.mp4", ContentType: "video/mp4"}); !errors.Is(err, storage.ErrFileTypeNotAllowed) {
		t.Errorf("multipart blocked type: err = %v", err)
	}
	if _, err := svc.UploadSmallAsset(ctx, service.UploadSmallAssetDTO{TenantID: "t", Visibility: "public", Category: "c", Filename: "a.png", ContentType: "image/png", Size: 2 << 20}); !errors.Is(err, storage.ErrFileTooLarge) {
		t.Errorf("small upload over the size: err = %v", err)
	}
	if _, err := svc.GeneratePresignedUploadURL(ctx, service.PresignUploadDTO{TenantID: "t", FileName: "a.png", ContentType: "image/png", FileSize: 1024}); err != nil {
		t.Errorf("an allowed upload was refused: %v", err)
	}
}

// The service keeps the ceiling by itself, whatever the gateway passes to it and lets through.
func TestAssetService_DirectUploadCeilingHoldsForEverySetting(t *testing.T) {
	for setting, want := range map[int64]int64{32 << 20: 10 << 20, 10<<20 + 1: 10 << 20, 10 << 20: 10 << 20, 1 << 20: 1 << 20, 0: 10 << 20, -1: 10 << 20} {
		svc := service.NewAssetService(&mockStorageClient{}, service.AssetServiceConfig{PublicBucket: "pub", PrivateBucket: "priv", MaxSmallUploadSize: setting})
		upload := func(size int64) error {
			_, err := svc.UploadSmallAsset(context.Background(), service.UploadSmallAssetDTO{TenantID: "t", Filename: "a.png", ContentType: "image/png", Size: size, Body: strings.NewReader("x")})
			return err
		}
		if err := upload(want + 1); !errors.Is(err, storage.ErrFileTooLarge) {
			t.Errorf("setting %d: a file of %d bytes: %v, want it refused", setting, want+1, err)
		}
		if err := upload(want); err != nil || svc.MaxSmallUploadSize() != want {
			t.Errorf("setting %d: a file of %d bytes: %v, limit %d", setting, want, err, svc.MaxSmallUploadSize())
		}
	}
}

// allowUpTo stands in for the platform's upload setting.
type allowUpTo int64

func (a allowUpTo) CheckUpload(_ string, size int64) error {
	if size > int64(a) {
		return storage.ErrFileTooLarge
	}
	return nil
}

// A platform setting above the ceiling does not raise it; one below it lowers it.
func TestAssetService_PlatformSettingCanOnlyLowerTheLimit(t *testing.T) {
	for setting, want := range map[int64]int64{25 << 20: 10 << 20, 1 << 20: 1 << 20} {
		svc := service.NewAssetService(&mockStorageClient{}, service.AssetServiceConfig{PublicBucket: "pub", PrivateBucket: "priv", UploadRules: allowUpTo(setting)})
		for size, ok := range map[int64]bool{want: true, want + 1: false} {
			_, err := svc.UploadSmallAsset(context.Background(), service.UploadSmallAssetDTO{TenantID: "t", Filename: "a.png", ContentType: "image/png", Size: size, Body: strings.NewReader("x")})
			if (err == nil) != ok {
				t.Errorf("platform setting %d, a file of %d bytes: %v", setting, size, err)
			}
		}
	}
}

// allowEverything is a platform setting that allows any type, text/html included.
type allowEverything struct{}

func (allowEverything) CheckUpload(_ string, _ int64) error { return nil }

// A file a browser could run is refused by its type or its name on every upload route, whatever the
// platform settings allow, and nothing reaches storage. Pictures, SVG and documents still upload.
func TestAssetService_RefusesActiveUploadsOnEveryRoute(t *testing.T) {
	const docx = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	tests := []struct {
		name        string
		filename    string
		contentType string
		refused     bool
	}{
		{name: "html type", filename: "page.png", contentType: "text/html; charset=utf-8", refused: true},
		{name: "html name", filename: "page.html", contentType: "image/png", refused: true},
		{name: "upper case name", filename: "page.HTML", contentType: "application/octet-stream", refused: true},
		{name: "name with a space", filename: "page.ht ml", contentType: "application/octet-stream", refused: true},
		{name: "name with trailing dots", filename: "page.html..", contentType: "application/octet-stream", refused: true},
		{name: "xhtml", filename: "page.bin", contentType: "application/xhtml+xml", refused: true},
		{name: "xml type", filename: "data.bin", contentType: "application/xml", refused: true},
		{name: "xml name", filename: "data.xml", contentType: "text/plain", refused: true},
		{name: "other xml family", filename: "feed.bin", contentType: "application/rss+xml", refused: true},
		{name: "versioned javascript", filename: "a.bin", contentType: "text/javascript1.5", refused: true},
		{name: "javascript name", filename: "a.mjs", contentType: "text/plain", refused: true},
		{name: "css", filename: "a.bin", contentType: "text/css", refused: true},
		{name: "web archive", filename: "a.mht", contentType: "application/octet-stream", refused: true},
		{name: "second value", filename: "a.png", contentType: "image/png, text/html", refused: true},
		{name: "compressed svg", filename: "logo.svgz", contentType: "image/svg+xml", refused: true},
		{name: "xml sniffed for a non-svg", filename: "logo.png", contentType: "text/xml; charset=utf-8", refused: true},
		{name: "svg", filename: "logo.svg", contentType: "image/svg+xml"},
		{name: "svg with xml prolog", filename: "logo.svg", contentType: "text/xml; charset=utf-8"},
		{name: "svg without prolog", filename: "logo.svg", contentType: "text/plain; charset=utf-8"},
		{name: "png", filename: "logo.png", contentType: "image/png"},
		{name: "pdf", filename: "report.pdf", contentType: "application/pdf"},
		{name: "csv", filename: "marks.csv", contentType: "text/csv"},
		{name: "docx", filename: "letter.docx", contentType: docx},
	}
	settings := map[string]service.UploadRules{"no platform setting": nil, "setting allows everything": allowEverything{}}
	for settingName, rules := range settings {
		for _, tt := range tests {
			t.Run(settingName+"/"+tt.name, func(t *testing.T) {
				calls := 0
				mockCli := &mockStorageClient{
					uploadStreamFunc: func(_ context.Context, bucket string, objectKey string, _ io.Reader, size int64, contentType string) (storage.ObjectInfo, error) {
						calls++
						return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: size, ContentType: contentType}, nil
					},
					presignPutURLFunc: func(_ context.Context, _ string, _ string, _ string, _ time.Duration) (string, error) {
						calls++
						return "http://storage/put", nil
					},
					initiateMultipartFunc: func(_ context.Context, _ string, _ string, _ string) (string, error) {
						calls++
						return "upload-1", nil
					},
				}
				cfg := defaultTestAssetConfig()
				cfg.UploadRules = rules
				svc := service.NewAssetService(mockCli, cfg)
				ctx := context.Background()

				_, directErr := svc.UploadSmallAsset(ctx, service.UploadSmallAssetDTO{TenantID: "t1", Filename: tt.filename, ContentType: tt.contentType, Size: 4, Body: strings.NewReader("data")})
				_, presignErr := svc.GeneratePresignedUploadURL(ctx, service.PresignUploadDTO{TenantID: "t1", FileName: tt.filename, ContentType: tt.contentType, FileSize: 4})
				_, multipartErr := svc.InitiateMultipart(ctx, service.InitiateMultipartDTO{TenantID: "t1", FileName: tt.filename, ContentType: tt.contentType})

				for route, err := range map[string]error{"direct": directErr, "presign": presignErr, "multipart": multipartErr} {
					if tt.refused && !errors.Is(err, storage.ErrFileTypeNotAllowed) {
						t.Errorf("%s: err = %v, want ErrFileTypeNotAllowed", route, err)
					}
					if !tt.refused && err != nil {
						t.Errorf("%s: err = %v, want accepted", route, err)
					}
				}
				wantCalls := 3
				if tt.refused {
					wantCalls = 0
				}
				if calls != wantCalls {
					t.Errorf("storage calls = %d, want %d", calls, wantCalls)
				}
			})
		}
	}
}
