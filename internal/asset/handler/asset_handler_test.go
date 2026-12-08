package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/asset/handler"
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
	return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: size, ContentType: contentType, ETag: "test-etag"}, nil
}

func (m *mockStorageClient) GetObject(ctx context.Context, bucket string, objectKey string, start int64, end int64) (io.ReadCloser, storage.ObjectInfo, error) {
	if m.getObjectFunc != nil {
		return m.getObjectFunc(ctx, bucket, objectKey, start, end)
	}
	return io.NopCloser(bytes.NewReader([]byte("sample data"))), storage.ObjectInfo{
		Key:         objectKey,
		Bucket:      bucket,
		Size:        11,
		ContentType: "application/octet-stream",
		ETag:        "sample-etag",
	}, nil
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
	return "http://localhost:9000/" + bucket + "/" + objectKey + "?token=abc", nil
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
	return "upload-id-999", nil
}

func (m *mockStorageClient) PresignPartUpload(ctx context.Context, bucket string, objectKey string, uploadID string, partNumber int, expires time.Duration) (string, error) {
	if m.presignPartUploadFunc != nil {
		return m.presignPartUploadFunc(ctx, bucket, objectKey, uploadID, partNumber, expires)
	}
	return "http://localhost:9000/" + bucket + "/" + objectKey + "?part=1", nil
}

func (m *mockStorageClient) CompleteMultipart(ctx context.Context, bucket string, objectKey string, uploadID string, parts []storage.PartUploadResult) (storage.ObjectInfo, error) {
	if m.completeMultipartFunc != nil {
		return m.completeMultipartFunc(ctx, bucket, objectKey, uploadID, parts)
	}
	return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: 2048, ETag: "final-etag"}, nil
}

func (m *mockStorageClient) AbortMultipart(ctx context.Context, bucket string, objectKey string, uploadID string) error {
	if m.abortMultipartFunc != nil {
		return m.abortMultipartFunc(ctx, bucket, objectKey, uploadID)
	}
	return nil
}

func setupTestApp(mockCli *mockStorageClient, authTenantID string) *fiber.App {
	app := fiber.New()
	assetSvc := service.NewAssetService(mockCli, service.AssetServiceConfig{
		PublicBucket:       "skool-public",
		PrivateBucket:      "skool-private",
		PresignedTTL:       15 * time.Minute,
		MaxSmallUploadSize: 10 * 1024 * 1024,  // 10 MB limit for testing
		MaxLargeUploadSize: 100 * 1024 * 1024, // 100 MB limit for testing
	})
	assetHandler := handler.NewAssetHandler(assetSvc)

	// Middleware mocking authentication/tenant identification
	app.Use(func(c *fiber.Ctx) error {
		if authTenantID != "" {
			c.Locals("tenant_id", authTenantID)
			c.Locals("user_id", "user_test_1")
			c.Locals("user_role", "SCHOOL_ADMIN")
		}
		return c.Next()
	})

	api := app.Group("/api/v1")
	assetHandler.RegisterRoutes(api)

	return app
}

func TestGetPublicAsset(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "")

	req := httptest.NewRequest("GET", "/api/v1/assets/public/sch_greenwood_101/branding/logo.svg", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	if resp.Header.Get("ETag") != `"v2-sample-etag"` {
		t.Errorf("expected ETag \"v2-sample-etag\", got %s", resp.Header.Get("ETag"))
	}
}

func TestGetPublicAsset_NotModified(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "")

	req := httptest.NewRequest("GET", "/api/v1/assets/public/sch_greenwood_101/branding/logo.svg", nil)
	req.Header.Set("If-None-Match", `"v2-sample-etag"`)

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", resp.StatusCode)
	}
}

func TestGetPrivateAsset_Authorized(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "tenant_abc")

	req := httptest.NewRequest("GET", "/api/v1/assets/private/tenant_abc/reports/card.pdf", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
}

func TestGetPrivateAsset_ForbiddenOtherTenant(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "tenant_attacker")

	req := httptest.NewRequest("GET", "/api/v1/assets/private/tenant_victim/reports/card.pdf", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden, got %d", resp.StatusCode)
	}
}

func TestPresignDownload(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "tenant_abc")

	body := `{"object_key":"private/tenant_abc/finance/invoice.pdf"}`
	req := httptest.NewRequest("POST", "/api/v1/assets/private/presign-download", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var res struct {
		Success bool `json:"success"`
		Data    struct {
			DownloadURL string `json:"download_url"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res)
	if !strings.Contains(res.Data.DownloadURL, "token=abc") {
		t.Errorf("unexpected download url: %s", res.Data.DownloadURL)
	}
}

func TestUploadSmallAsset(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "tenant_abc")

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, _ := writer.CreateFormFile("file", "avatar.png")
	_, _ = part.Write([]byte("fake-png-content-stream"))
	_ = writer.WriteField("visibility", "public")
	_ = writer.WriteField("category", "avatars")
	_ = writer.Close()

	req := httptest.NewRequest("POST", "/api/v1/assets/upload", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
}

func TestPresignUpload(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "tenant_abc")

	body := `{"file_name":"lecture_1.mp4","content_type":"video/mp4","file_size":50000000,"visibility":"private","category":"lectures"}`
	req := httptest.NewRequest("POST", "/api/v1/assets/upload/presign", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
}

func TestPresignUpload_ExceedsLimit(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "tenant_abc")

	body := `{"file_name":"large_video.mp4","content_type":"video/mp4","file_size":200000000,"visibility":"private","category":"lectures"}`
	req := httptest.NewRequest("POST", "/api/v1/assets/upload/presign", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request, got %d", resp.StatusCode)
	}
}

func TestDeleteAsset(t *testing.T) {
	mockCli := &mockStorageClient{}
	app := setupTestApp(mockCli, "tenant_abc")

	req := httptest.NewRequest("DELETE", "/api/v1/assets/private/tenant_abc/docs/file.pdf", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
}

func TestGetPublicAsset_SharedRootObject(t *testing.T) {
	var gotBucket, gotKey string
	mockCli := &mockStorageClient{getObjectFunc: func(ctx context.Context, bucket string, objectKey string, start int64, end int64) (io.ReadCloser, storage.ObjectInfo, error) {
		gotBucket, gotKey = bucket, objectKey
		return io.NopCloser(bytes.NewReader([]byte("png"))), storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: 3, ContentType: "image/png", ETag: "e"}, nil
	}}
	app := setupTestApp(mockCli, "")

	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/assets/public/school-logo.png", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if gotBucket != "skool-public" || gotKey != "school-logo.png" {
		t.Errorf("read %s/%s, want skool-public/school-logo.png", gotBucket, gotKey)
	}
}

func TestGetPublicAsset_TenantScopedKeyUnchanged(t *testing.T) {
	var gotKey string
	mockCli := &mockStorageClient{getObjectFunc: func(ctx context.Context, bucket string, objectKey string, start int64, end int64) (io.ReadCloser, storage.ObjectInfo, error) {
		gotKey = objectKey
		return io.NopCloser(bytes.NewReader([]byte("png"))), storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: 3, ContentType: "image/png"}, nil
	}}
	app := setupTestApp(mockCli, "")

	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/assets/public/tenant-oakridge-uuid-002/branding/school-logo.png", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || gotKey != "tenant-oakridge-uuid-002/branding/school-logo.png" {
		t.Errorf("status %d key %q", resp.StatusCode, gotKey)
	}
}

func TestGetPublicAsset_RejectsTraversalInSharedName(t *testing.T) {
	app := setupTestApp(&mockStorageClient{}, "")
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/assets/public/..%2Fsecret.png", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == http.StatusOK {
		t.Errorf("traversal-style shared name must not be served, got %d", resp.StatusCode)
	}
}

// allowListRules stands in for the platform's upload settings: a size cap and the allowed types.
type allowListRules struct {
	maxBytes int64
	types    []string
}

func (r allowListRules) CheckUpload(contentType string, size int64) error {
	if size > r.maxBytes {
		return storage.ErrFileTooLarge
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = contentType
	}
	if !slices.Contains(r.types, mediaType) {
		return storage.ErrFileTypeNotAllowed
	}
	return nil
}

func TestUpload_FollowsPlatformRules(t *testing.T) {
	const docx = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	rules := allowListRules{maxBytes: 1 << 20, types: []string{"image/png", docx}}
	assetSvc := service.NewAssetService(&mockStorageClient{}, service.AssetServiceConfig{
		PublicBucket: "pub", PrivateBucket: "priv", MaxSmallUploadSize: 10 << 20, MaxLargeUploadSize: 100 << 20, UploadRules: rules,
	})
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", "tenant_abc")
		c.Locals("user_role", "TEACHER")
		return c.Next()
	})
	handler.NewAssetHandler(assetSvc).RegisterRoutes(app.Group("/api/v1"))

	zipBytes := []byte("PK\x03\x04 office files are zip containers")
	pngBytes := []byte("\x89PNG\r\n\x1a\n rest of a picture")
	tests := []struct {
		name     string
		filename string
		content  []byte
		want     int
		wantBody string
	}{
		{name: "allowed picture", filename: "a.png", content: pngBytes, want: http.StatusCreated},
		{name: "a Word file is recognized by its extension", filename: "a.docx", content: zipBytes, want: http.StatusCreated},
		{name: "a plain zip is not a Word file", filename: "a.zip", content: zipBytes, want: http.StatusBadRequest, wantBody: "not allowed"},
		{name: "renaming a picture type doesn't change what was sniffed", filename: "a.png", content: []byte("%PDF-1.7 a document"), want: http.StatusBadRequest, wantBody: "not allowed"},
		{name: "over the size", filename: "a.png", content: append(pngBytes, make([]byte, 2<<20)...), want: http.StatusBadRequest, wantBody: "exceeds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := &bytes.Buffer{}
			writer := multipart.NewWriter(body)
			part, err := writer.CreateFormFile("file", tt.filename)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(tt.content); err != nil {
				t.Fatal(err)
			}
			_ = writer.WriteField("visibility", "public")
			_ = writer.WriteField("category", "documents")
			_ = writer.Close()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/assets/upload", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want || !strings.Contains(string(got), tt.wantBody) {
				t.Errorf("status = %d, body = %s, want %d with %q", resp.StatusCode, got, tt.want, tt.wantBody)
			}
		})
	}
}

// A direct upload is judged by what its bytes are, so a page under a picture's name is refused with
// the type message and never stored, while an SVG with an XML prolog is still accepted.
func TestUploadSmallAsset_RefusesPagesByTheirBytes(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		content  string
		want     int
	}{
		{name: "page named as a picture", filename: "logo.png", content: "<!DOCTYPE html><html><script>alert(1)</script></html>", want: http.StatusBadRequest},
		{name: "xml named as a picture", filename: "logo.png", content: `<?xml version="1.0"?><x/>`, want: http.StatusBadRequest},
		{name: "svg with xml prolog", filename: "logo.svg", content: `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`, want: http.StatusCreated},
		{name: "png", filename: "logo.png", content: "\x89PNG\r\n\x1a\n picture", want: http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stored := 0
			app := setupTestApp(&mockStorageClient{
				uploadStreamFunc: func(_ context.Context, bucket string, objectKey string, _ io.Reader, size int64, contentType string) (storage.ObjectInfo, error) {
					stored++
					return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: size, ContentType: contentType}, nil
				},
			}, "tenant_abc")
			body := &bytes.Buffer{}
			writer := multipart.NewWriter(body)
			part, _ := writer.CreateFormFile("file", tt.filename)
			_, _ = part.Write([]byte(tt.content))
			_ = writer.Close()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/assets/upload", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())

			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, tt.want, got)
			}
			if tt.want == http.StatusBadRequest && (stored != 0 || !strings.Contains(string(got), storage.ErrFileTypeNotAllowed.Error())) {
				t.Errorf("stored %d times, body %s; want refused with the type message", stored, got)
			}
		})
	}
}
