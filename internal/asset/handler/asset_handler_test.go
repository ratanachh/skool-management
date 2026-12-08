package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/ratanachh/skool-management/internal/asset/handler"
	"github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/storage"
)

type mockStorageClient struct {
	uploadStreamFunc func(ctx context.Context, bucket string, objectKey string, reader io.Reader, size int64, contentType string) (storage.ObjectInfo, error)
	// getObjectFunc stands for a stored object: StatObject reports its info and GetObject opens its body.
	getObjectFunc         func(ctx context.Context, bucket string, objectKey string, start int64, end int64) (io.ReadCloser, storage.ObjectInfo, error)
	statObjectFunc        func(ctx context.Context, bucket string, objectKey string) (storage.ObjectInfo, error)
	openObjectFunc        func(ctx context.Context, bucket string, objectKey string, start int64, end int64, matchETag string) (io.ReadCloser, error)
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

func (m *mockStorageClient) object(ctx context.Context, bucket string, objectKey string, start int64, end int64) (io.ReadCloser, storage.ObjectInfo, error) {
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

func (m *mockStorageClient) StatObject(ctx context.Context, bucket string, objectKey string) (storage.ObjectInfo, error) {
	if m.statObjectFunc != nil {
		return m.statObjectFunc(ctx, bucket, objectKey)
	}
	body, info, err := m.object(ctx, bucket, objectKey, 0, 0)
	if body != nil {
		_ = body.Close()
	}
	return info, err
}

func (m *mockStorageClient) GetObject(ctx context.Context, bucket string, objectKey string, start int64, end int64, matchETag string) (io.ReadCloser, error) {
	if m.openObjectFunc != nil {
		return m.openObjectFunc(ctx, bucket, objectKey, start, end, matchETag)
	}
	body, _, err := m.object(ctx, bucket, objectKey, start, end)
	return body, err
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

// storedFile is one stored file with a byte-exact body. It counts what storage is asked and how
// each opened body ends.
type storedFile struct {
	data        []byte
	size        int64 // of a generated body of zeros, when data is nil
	contentType string
	etag        string
	statErr     error
	statPanic   bool
	statHangs   bool
	openErr     error
	// failAt fails a read once this many bytes were sent (-1: never); short ends the body early.
	failAt int64
	short  bool

	stats, opens, closes atomic.Int32
	mu                   sync.Mutex
	matchETags           []string
	contexts             []context.Context
}

func newStoredFile(data []byte) *storedFile {
	return &storedFile{data: data, contentType: "image/png", etag: "storage-etag-1", failAt: -1}
}

func (f *storedFile) length() int64 {
	if f.data != nil {
		return int64(len(f.data))
	}
	return f.size
}

type countedBody struct {
	io.Reader
	file *storedFile
}

func (b *countedBody) Close() error {
	b.file.closes.Add(1)
	return nil
}

type failAfter struct {
	r    io.Reader
	left int64
}

func (f *failAfter) Read(p []byte) (int, error) {
	if f.left <= 0 {
		return 0, errors.New("storage connection reset")
	}
	if int64(len(p)) > f.left {
		p = p[:f.left]
	}
	n, err := f.r.Read(p)
	f.left -= int64(n)
	return n, err
}

func (f *storedFile) client() *mockStorageClient {
	return &mockStorageClient{
		statObjectFunc: func(ctx context.Context, bucket string, objectKey string) (storage.ObjectInfo, error) {
			f.stats.Add(1)
			if f.statPanic {
				panic("stat failed")
			}
			if f.statHangs {
				<-ctx.Done()
				return storage.ObjectInfo{}, ctx.Err()
			}
			if f.statErr != nil {
				return storage.ObjectInfo{}, f.statErr
			}
			return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: f.length(), ContentType: f.contentType, ETag: f.etag}, nil
		},
		openObjectFunc: func(ctx context.Context, _ string, _ string, start int64, end int64, matchETag string) (io.ReadCloser, error) {
			f.mu.Lock()
			f.matchETags = append(f.matchETags, matchETag)
			f.contexts = append(f.contexts, ctx)
			f.mu.Unlock()
			if f.openErr != nil {
				return nil, f.openErr
			}
			f.opens.Add(1)
			var body io.Reader
			if f.data != nil {
				body = bytes.NewReader(f.data)
			} else {
				body = io.LimitReader(zeroReader{}, f.size)
			}
			if start != 0 || end != 0 {
				_, _ = io.CopyN(io.Discard, body, start)
				body = io.LimitReader(body, end-start+1)
			}
			if f.short {
				body = io.LimitReader(body, f.length()/2)
			}
			if f.failAt >= 0 {
				body = &failAfter{r: body, left: f.failAt}
			}
			return &countedBody{Reader: body, file: f}, nil
		},
	}
}

// allClosed reports whether every opened body was closed once and its context ended.
func (f *storedFile) allClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ctx := range f.contexts {
		if ctx.Err() == nil {
			return false
		}
	}
	return f.closes.Load() == f.opens.Load()
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// fileApp serves the delivery routes from f to a staff member of tenant_abc. X-Real-IP is the
// client's address and X-Test-User its user id. after, if set, runs around the routes.
func fileApp(f *storedFile, uploadSetting int64, after fiber.Handler) (*fiber.App, *handler.AssetHandler) {
	svc := service.NewAssetService(f.client(), service.AssetServiceConfig{
		PublicBucket: "skool-public", PrivateBucket: "skool-private", MaxSmallUploadSize: uploadSetting,
	})
	h := handler.NewAssetHandler(svc)
	app := fiber.New(fiber.Config{ProxyHeader: "X-Real-IP"})
	app.Use(recover.New())
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, "tenant_abc")
		c.Locals(middleware.LocalUserRole, "TEACHER")
		user := c.Get("X-Test-User")
		if user == "" {
			user = "user-1"
		}
		c.Locals(middleware.LocalUserID, user)
		return c.Next()
	})
	if after != nil {
		app.Use(after)
	}
	h.RegisterRoutes(app.Group("/api/v1"))
	return app, h
}

const (
	publicFile  = "/api/v1/assets/public/tenant_abc/branding/logo.png"
	privateFile = "/api/v1/assets/private/tenant_abc/docs/x/report.pdf"
)

// fetch sends one request and reads its whole answer; a cut answer gives an error.
func fetch(t *testing.T, app *fiber.App, method string, path string, header map[string]string) (*http.Response, []byte, error) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, 10000)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp, body, err
}

// slotsFree waits until h holds no slot.
func slotsFree(t *testing.T, h *handler.AssetHandler, f *storedFile) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		public, private := handler.SlotsInUse(h)
		if public == 0 && private == 0 && f.allClosed() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("slots in use: public %d, private %d; bodies opened %d, closed %d", public, private, f.opens.Load(), f.closes.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Every way a delivery ends gives its slot back, closes its body once and ends the body's context.
func TestFileDelivery_SlotsComeBackOnEveryPath(t *testing.T) {
	replaceBody := func(c *fiber.Ctx) error {
		err := c.Next()
		c.Response().SetBodyString("replaced")
		return err
	}
	failAfterHandler := func(c *fiber.Ctx) error {
		_ = c.Next()
		return fiber.ErrBadGateway
	}
	tests := []struct {
		name   string
		file   func(f *storedFile)
		after  fiber.Handler
		method string
		path   string
		header map[string]string
	}{
		{name: "public full read", path: publicFile},
		{name: "private full read", path: privateFile},
		{name: "private range", path: privateFile, header: map[string]string{"Range": "bytes=2-5"}},
		{name: "public HEAD", method: http.MethodHead, path: publicFile},
		{name: "private HEAD", method: http.MethodHead, path: privateFile},
		{name: "public 304", path: publicFile, header: map[string]string{"If-None-Match": `"v2-storage-etag-1"`}},
		{name: "not found", path: publicFile, file: func(f *storedFile) { f.statErr = storage.ErrObjectNotFound }},
		{name: "public too large", path: publicFile, file: func(f *storedFile) { f.data, f.size = nil, 10<<20+1 }},
		{name: "private too large", path: privateFile, file: func(f *storedFile) { f.data, f.size = nil, 10<<20+1 }},
		{name: "range not satisfiable", path: privateFile, header: map[string]string{"Range": "bytes=999-"}},
		{name: "stat fails", path: publicFile, file: func(f *storedFile) { f.statErr = errors.New("storage down") }},
		{name: "stat panics", path: publicFile, file: func(f *storedFile) { f.statPanic = true }},
		{name: "open fails", path: publicFile, file: func(f *storedFile) { f.openErr = errors.New("storage down") }},
		{name: "storage fails on the first byte", path: publicFile, file: func(f *storedFile) { f.failAt = 0 }},
		{name: "storage fails mid-file", path: privateFile, file: func(f *storedFile) { f.failAt = 5 }},
		{name: "object shorter than its stat", path: publicFile, file: func(f *storedFile) { f.short = true }},
		{name: "a later handler replaces the body", path: publicFile, after: replaceBody},
		{name: "a later handler fails", path: privateFile, after: failAfterHandler},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoredFile([]byte("0123456789abcdefghij"))
			if tt.file != nil {
				tt.file(f)
			}
			app, h := fileApp(f, 0, tt.after)
			method := tt.method
			if method == "" {
				method = http.MethodGet
			}
			_, _, _ = fetch(t, app, method, tt.path, tt.header)
			slotsFree(t, h, f)
			if f.closes.Load() > 1 {
				t.Errorf("body closed %d times", f.closes.Load())
			}
		})
	}
}

// A file whose limit is reached is answered 503 at once, without asking storage and without a
// file's headers; public and private files, addresses and users count apart.
func TestFileDelivery_BusyAnswers(t *testing.T) {
	tests := []struct {
		name     string
		occupy   func(h *handler.AssetHandler) func()
		path     string
		header   map[string]string
		wantBusy bool
	}{
		{name: "an address at its share", path: publicFile, header: map[string]string{"X-Real-IP": "203.0.113.7"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, false, "203.0.113.7", handler.PublicSlotsPerAddr)
			}},
		{name: "another address", path: publicFile, header: map[string]string{"X-Real-IP": "203.0.113.8"},
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, false, "203.0.113.7", handler.PublicSlotsPerAddr)
			}},
		{name: "an IPv6 /64 at its share", path: publicFile, header: map[string]string{"X-Real-IP": "2001:db8:1:2::99"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, false, handler.AddressKey("2001:db8:1:2::1"), handler.PublicSlotsPerAddr)
			}},
		{name: "all public slots", path: publicFile, header: map[string]string{"X-Real-IP": "198.51.100.1"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				var releases []func()
				for i := range handler.PublicSlots / handler.PublicSlotsPerAddr {
					releases = append(releases, handler.OccupySlots(h, false, fmt.Sprintf("10.0.0.%d", i), handler.PublicSlotsPerAddr))
				}
				return func() {
					for _, r := range releases {
						r()
					}
				}
			}},
		{name: "all public slots leave private free", path: privateFile,
			occupy: func(h *handler.AssetHandler) func() {
				var releases []func()
				for i := range handler.PublicSlots / handler.PublicSlotsPerAddr {
					releases = append(releases, handler.OccupySlots(h, false, fmt.Sprintf("10.0.0.%d", i), handler.PublicSlotsPerAddr))
				}
				return func() {
					for _, r := range releases {
						r()
					}
				}
			}},
		{name: "a user at their share", path: privateFile, header: map[string]string{"X-Test-User": "user-1"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, true, "user-1", handler.PrivateSlotsPerUser)
			}},
		{name: "another user", path: privateFile, header: map[string]string{"X-Test-User": "user-2"},
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, true, "user-1", handler.PrivateSlotsPerUser)
			}},
		{name: "all private slots", path: privateFile, header: map[string]string{"X-Test-User": "user-99"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				var releases []func()
				for i := range handler.PrivateSlots / handler.PrivateSlotsPerUser {
					releases = append(releases, handler.OccupySlots(h, true, fmt.Sprintf("user-%d", i), handler.PrivateSlotsPerUser))
				}
				return func() {
					for _, r := range releases {
						r()
					}
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoredFile([]byte("file"))
			app, h := fileApp(f, 0, nil)
			defer tt.occupy(h)()
			resp, _, err := fetch(t, app, http.MethodGet, tt.path, tt.header)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.wantBusy {
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				return
			}
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503", resp.StatusCode)
			}
			for name, want := range map[string]string{"Retry-After": "5", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "ETag": "", "Content-Disposition": ""} {
				if got := resp.Header.Get(name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			if f.stats.Load() != 0 || f.opens.Load() != 0 {
				t.Errorf("storage asked: %d stats, %d opens; want none", f.stats.Load(), f.opens.Load())
			}
		})
	}
}

// HEAD, 304, 416 and too-large answers never open a body; HEAD tells the length.
func TestFileDelivery_AnswersWithoutABodyOpenNone(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		size       int64
		header     map[string]string
		wantStatus int
		wantLength string
	}{
		{name: "public HEAD", method: http.MethodHead, path: publicFile, size: 20, wantStatus: http.StatusOK, wantLength: "20"},
		{name: "private HEAD ignores Range", method: http.MethodHead, path: privateFile, size: 20, header: map[string]string{"Range": "bytes=0-4"}, wantStatus: http.StatusOK, wantLength: "20"},
		{name: "public 304", method: http.MethodGet, path: publicFile, size: 20, header: map[string]string{"If-None-Match": `"v2-storage-etag-1"`}, wantStatus: http.StatusNotModified},
		{name: "416", method: http.MethodGet, path: privateFile, size: 20, header: map[string]string{"Range": "bytes=20-"}, wantStatus: http.StatusRequestedRangeNotSatisfiable},
		{name: "public too large", method: http.MethodGet, path: publicFile, size: 10<<20 + 1, wantStatus: http.StatusNotFound},
		{name: "public too large, HEAD", method: http.MethodHead, path: publicFile, size: 10<<20 + 1, wantStatus: http.StatusNotFound},
		{name: "private too large", method: http.MethodGet, path: privateFile, size: 10<<20 + 1, wantStatus: http.StatusUnprocessableEntity},
		{name: "private too large, first byte only", method: http.MethodGet, path: privateFile, size: 10<<20 + 1, header: map[string]string{"Range": "bytes=0-0"}, wantStatus: http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoredFile(nil)
			f.size = tt.size
			app, _ := fileApp(f, 0, nil)
			resp, _, err := fetch(t, app, tt.method, tt.path, tt.header)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if tt.wantLength != "" && resp.Header.Get("Content-Length") != tt.wantLength {
				t.Errorf("Content-Length = %q, want %q", resp.Header.Get("Content-Length"), tt.wantLength)
			}
			if f.opens.Load() != 0 {
				t.Errorf("bodies opened: %d, want 0", f.opens.Load())
			}
		})
	}
}

// One byte range of a private file is sent exactly; anything else sends the whole file.
func TestPrivateFileDelivery_Ranges(t *testing.T) {
	data := make([]byte, 100)
	for i := range data {
		data[i] = byte(i)
	}
	tests := []struct {
		name         string
		header       map[string]string
		wantStatus   int
		wantFrom     int
		wantTo       int // exclusive
		wantRangeHdr string
	}{
		{name: "closed", header: map[string]string{"Range": "bytes=5-9"}, wantStatus: 206, wantFrom: 5, wantTo: 10, wantRangeHdr: "bytes 5-9/100"},
		{name: "open end", header: map[string]string{"Range": "bytes=5-"}, wantStatus: 206, wantFrom: 5, wantTo: 100, wantRangeHdr: "bytes 5-99/100"},
		{name: "suffix", header: map[string]string{"Range": "bytes=-5"}, wantStatus: 206, wantFrom: 95, wantTo: 100, wantRangeHdr: "bytes 95-99/100"},
		{name: "clipped", header: map[string]string{"Range": "bytes=90-1000"}, wantStatus: 206, wantFrom: 90, wantTo: 100, wantRangeHdr: "bytes 90-99/100"},
		{name: "If-Range is the ETag", header: map[string]string{"Range": "bytes=5-9", "If-Range": `"v2-storage-etag-1"`}, wantStatus: 206, wantFrom: 5, wantTo: 10, wantRangeHdr: "bytes 5-9/100"},
		{name: "If-Range is another ETag", header: map[string]string{"Range": "bytes=5-9", "If-Range": `"v2-old"`}, wantStatus: 200, wantTo: 100},
		{name: "several ranges", header: map[string]string{"Range": "bytes=0-1,5-9"}, wantStatus: 200, wantTo: 100},
		{name: "first byte only", header: map[string]string{"Range": "bytes=0-0"}, wantStatus: 200, wantTo: 100},
		{name: "past the end", header: map[string]string{"Range": "bytes=100-"}, wantStatus: 416, wantRangeHdr: "bytes */100"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoredFile(data)
			app, _ := fileApp(f, 0, nil)
			resp, body, err := fetch(t, app, http.MethodGet, privateFile, tt.header)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if got := resp.Header.Get("Content-Range"); got != tt.wantRangeHdr {
				t.Errorf("Content-Range = %q, want %q", got, tt.wantRangeHdr)
			}
			if tt.wantStatus == 416 {
				if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("ETag") != "" {
					t.Errorf("416 carries file headers: %v", resp.Header)
				}
				return
			}
			if !bytes.Equal(body, data[tt.wantFrom:tt.wantTo]) {
				t.Errorf("body = %v, want bytes %d to %d", body, tt.wantFrom, tt.wantTo)
			}
			if got, want := resp.Header.Get("Content-Length"), fmt.Sprint(tt.wantTo-tt.wantFrom); got != want {
				t.Errorf("Content-Length = %s, want %s", got, want)
			}
		})
	}
}

// Files up to 10 MB are sent whatever the upload setting; above it a public file is not found and
// a private one says it is too large, unless a range of at most 10 MB is asked for.
func TestFileDelivery_SizeLimit(t *testing.T) {
	const limit = 10 << 20
	tests := []struct {
		name          string
		path          string
		size          int64
		uploadSetting int64
		header        map[string]string
		wantStatus    int
	}{
		{name: "public at the limit", path: publicFile, size: limit, wantStatus: http.StatusOK},
		{name: "public above the limit", path: publicFile, size: limit + 1, wantStatus: http.StatusNotFound},
		{name: "public under a lowered upload setting", path: publicFile, size: 2 << 20, uploadSetting: 1 << 20, wantStatus: http.StatusOK},
		{name: "private at the limit", path: privateFile, size: limit, wantStatus: http.StatusOK},
		{name: "private above the limit", path: privateFile, size: limit + 1, wantStatus: http.StatusUnprocessableEntity},
		{name: "private range within the limit", path: privateFile, size: 3 * limit, header: map[string]string{"Range": "bytes=0-1048575"}, wantStatus: http.StatusPartialContent},
		{name: "private range above the limit", path: privateFile, size: 3 * limit, header: map[string]string{"Range": "bytes=0-10485760"}, wantStatus: http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoredFile(nil)
			f.size = tt.size
			app, _ := fileApp(f, tt.uploadSetting, nil)
			resp, body, err := fetch(t, app, http.MethodGet, tt.path, tt.header)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusUnprocessableEntity {
				var answer struct {
					Error string `json:"error"`
				}
				_ = json.Unmarshal(body, &answer)
				if answer.Error != "This file is too large to open here." {
					t.Errorf("message = %q", answer.Error)
				}
			}
		})
	}
}

// A body is opened only while the file still has the storage ETag its stat reported, not the
// delivery validator.
func TestFileDelivery_OpensOnlyTheStatedVersion(t *testing.T) {
	for _, path := range []string{publicFile, privateFile} {
		f := newStoredFile([]byte("file"))
		app, _ := fileApp(f, 0, nil)
		if _, _, err := fetch(t, app, http.MethodGet, path, nil); err != nil {
			t.Fatal(err)
		}
		if len(f.matchETags) != 1 || f.matchETags[0] != "storage-etag-1" {
			t.Errorf("%s: matched ETags %q, want the storage ETag", path, f.matchETags)
		}
	}
}

// A stat that hangs holds its slot only until the stat's own limit, then gives it back.
func TestFileDelivery_HangingStatGivesItsSlotBack(t *testing.T) {
	defer handler.SetStatTimeout(200 * time.Millisecond)()
	f := newStoredFile([]byte("file"))
	f.statHangs = true
	app, h := fileApp(f, 0, nil)
	const n = 3
	statuses := make(chan int, n)
	for range n {
		go func() {
			resp, _, err := fetch(t, app, http.MethodGet, publicFile, nil)
			if err != nil {
				statuses <- 0
				return
			}
			statuses <- resp.StatusCode
		}()
	}
	deadline := time.Now().Add(2 * time.Second)
	for public, _ := handler.SlotsInUse(h); public != n; public, _ = handler.SlotsInUse(h) {
		if time.Now().After(deadline) {
			t.Fatalf("slots held during the stat = %d, want %d", public, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	for range n {
		if status := <-statuses; status != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", status)
		}
	}
	slotsFree(t, h, f)
}
