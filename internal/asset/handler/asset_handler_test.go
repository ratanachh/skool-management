package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	assetHandler := handler.NewAssetHandler(assetSvc, handler.WithPresignedRoutes(true))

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

const accessTenant = "tenant_abc"

// countingStorage wraps the mock so a test can prove a refused caller never reached storage.
func countingStorage(calls *atomic.Int32) *mockStorageClient {
	return &mockStorageClient{
		uploadStreamFunc: func(_ context.Context, bucket string, objectKey string, _ io.Reader, size int64, contentType string) (storage.ObjectInfo, error) {
			calls.Add(1)
			return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: size, ContentType: contentType, ETag: "e"}, nil
		},
		getObjectFunc: func(_ context.Context, bucket string, objectKey string, _ int64, _ int64) (io.ReadCloser, storage.ObjectInfo, error) {
			calls.Add(1)
			return io.NopCloser(strings.NewReader("secret file bytes")), storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: 17, ContentType: "application/pdf", ETag: "e"}, nil
		},
		deleteObjectFunc: func(_ context.Context, _ string, _ string) error {
			calls.Add(1)
			return nil
		},
		presignGetURLFunc: func(_ context.Context, bucket string, objectKey string, _ time.Duration) (string, error) {
			calls.Add(1)
			return "http://minio/" + bucket + "/" + objectKey + "?sig=1", nil
		},
		presignPutURLFunc: func(_ context.Context, bucket string, objectKey string, _ string, _ time.Duration) (string, error) {
			calls.Add(1)
			return "http://minio/" + bucket + "/" + objectKey + "?put=1", nil
		},
		initiateMultipartFunc: func(_ context.Context, _ string, _ string, _ string) (string, error) {
			calls.Add(1)
			return "upload-1", nil
		},
		presignPartUploadFunc: func(_ context.Context, bucket string, objectKey string, _ string, _ int, _ time.Duration) (string, error) {
			calls.Add(1)
			return "http://minio/" + bucket + "/" + objectKey + "?part=1", nil
		},
		completeMultipartFunc: func(_ context.Context, bucket string, objectKey string, _ string, _ []storage.PartUploadResult) (storage.ObjectInfo, error) {
			calls.Add(1)
			return storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: 1, ETag: "e"}, nil
		},
		abortMultipartFunc: func(_ context.Context, _ string, _ string, _ string) error {
			calls.Add(1)
			return nil
		},
	}
}

// appWithRole serves the asset routes to a caller authenticated in accessTenant with role.
func appWithRole(cli *mockStorageClient, role string) *fiber.App {
	svc := service.NewAssetService(cli, service.AssetServiceConfig{
		PublicBucket:       "skool-public",
		PrivateBucket:      "skool-private",
		PresignedTTL:       15 * time.Minute,
		MaxSmallUploadSize: 10 << 20,
		MaxLargeUploadSize: 100 << 20,
	})
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", accessTenant)
		c.Locals("user_id", "user_1")
		if role != "" {
			c.Locals("user_role", role)
		}
		return c.Next()
	})
	handler.NewAssetHandler(svc, handler.WithPresignedRoutes(true)).RegisterRoutes(app.Group("/api/v1"))
	return app
}

type assetRoute struct {
	name    string
	method  string
	path    string
	body    func() (io.Reader, string)
	allowed int // status a staff caller gets
}

func jsonBody(s string) func() (io.Reader, string) {
	return func() (io.Reader, string) { return strings.NewReader(s), "application/json" }
}

func uploadBody() (io.Reader, string) {
	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	part, _ := w.CreateFormFile("file", "avatar.png")
	_, _ = part.Write([]byte("\x89PNG\r\n\x1a\n picture"))
	_ = w.WriteField("visibility", "private")
	_ = w.WriteField("category", "documents")
	_ = w.Close()
	return buf, w.FormDataContentType()
}

const privateKey = "private/" + accessTenant + "/kyc/passport.pdf"

// protectedRoutes lists every non-public /assets route with a valid request for it.
func protectedRoutes() []assetRoute {
	return []assetRoute{
		{name: "private GET", method: http.MethodGet, path: "/api/v1/assets/private/" + accessTenant + "/kyc/passport.pdf", allowed: http.StatusOK},
		{name: "presign download", method: http.MethodPost, path: "/api/v1/assets/private/presign-download", body: jsonBody(`{"object_key":"` + privateKey + `"}`), allowed: http.StatusOK},
		{name: "upload", method: http.MethodPost, path: "/api/v1/assets/upload", body: uploadBody, allowed: http.StatusCreated},
		{name: "presign upload", method: http.MethodPost, path: "/api/v1/assets/upload/presign", body: jsonBody(`{"file_name":"a.pdf","content_type":"application/pdf","file_size":1000,"visibility":"private","category":"documents"}`), allowed: http.StatusOK},
		{name: "multipart initiate", method: http.MethodPost, path: "/api/v1/assets/upload/multipart/initiate", body: jsonBody(`{"file_name":"a.mp4","content_type":"video/mp4","file_size":50000000,"visibility":"private","category":"lectures"}`), allowed: http.StatusOK},
		{name: "multipart presign parts", method: http.MethodPost, path: "/api/v1/assets/upload/multipart/presign-parts", body: jsonBody(`{"object_key":"` + privateKey + `","upload_id":"upload-1","part_numbers":[1]}`), allowed: http.StatusOK},
		{name: "multipart complete", method: http.MethodPost, path: "/api/v1/assets/upload/multipart/complete", body: jsonBody(`{"object_key":"` + privateKey + `","upload_id":"upload-1","parts":[{"part_number":1,"etag":"e"}]}`), allowed: http.StatusOK},
		{name: "multipart abort", method: http.MethodPost, path: "/api/v1/assets/upload/multipart/abort", body: jsonBody(`{"object_key":"` + privateKey + `","upload_id":"upload-1"}`), allowed: http.StatusOK},
		{name: "delete", method: http.MethodDelete, path: "/api/v1/assets/" + privateKey, allowed: http.StatusOK},
	}
}

func send(t *testing.T, app *fiber.App, r assetRoute) (int, string) {
	t.Helper()
	var body io.Reader
	contentType := ""
	if r.body != nil {
		body, contentType = r.body()
	}
	req := httptest.NewRequest(r.method, r.path, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(got)
}

// PARENT, STUDENT and a caller with no role get a generic 403 on every protected
// route, storage is never touched, and the body carries no file data, key or tenant.
func TestProtectedAssetRoutes_RefuseNonStaff(t *testing.T) {
	for _, role := range []string{"PARENT", "STUDENT", "", "UNKNOWN"} {
		for _, r := range protectedRoutes() {
			t.Run(role+"/"+r.name, func(t *testing.T) {
				var calls atomic.Int32
				status, body := send(t, appWithRole(countingStorage(&calls), role), r)
				if status != http.StatusForbidden {
					t.Fatalf("status = %d, want 403 (body %s)", status, body)
				}
				if calls.Load() != 0 {
					t.Errorf("storage was called %d times for a refused caller", calls.Load())
				}
				if !strings.Contains(body, `"Forbidden"`) {
					t.Errorf("body = %s, want the generic Forbidden message", body)
				}
				for _, leak := range []string{"secret file bytes", "passport", accessTenant, "minio", "upload-1"} {
					if strings.Contains(body, leak) {
						t.Errorf("body leaks %q: %s", leak, body)
					}
				}
			})
		}
	}
}

// Staff behaviour is unchanged on every protected route.
func TestProtectedAssetRoutes_AllowStaff(t *testing.T) {
	for _, role := range []string{"SCHOOL_ADMIN", "TEACHER", "SUPER_ADMIN"} {
		for _, r := range protectedRoutes() {
			t.Run(role+"/"+r.name, func(t *testing.T) {
				var calls atomic.Int32
				status, body := send(t, appWithRole(countingStorage(&calls), role), r)
				if status != r.allowed {
					t.Fatalf("status = %d, want %d (body %s)", status, r.allowed, body)
				}
				if calls.Load() == 0 {
					t.Error("staff request never reached storage")
				}
			})
		}
	}
}

// The public logo read stays open to anyone, including callers with no identity at all.
func TestPublicAsset_StaysOpen(t *testing.T) {
	for _, role := range []string{"", "PARENT", "STUDENT"} {
		t.Run("role="+role, func(t *testing.T) {
			app := appWithRole(&mockStorageClient{}, role)
			if role == "" {
				app = setupTestApp(&mockStorageClient{}, "")
			}
			status, body := send(t, app, assetRoute{method: http.MethodGet, path: "/api/v1/assets/public/" + accessTenant + "/branding/logo.png"})
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", status, body)
			}
		})
	}
}

// activeBytes is what an attacker stores: a page that runs script if a browser shows it.
const activeBytes = "<html><script>alert(document.cookie)</script></html>"

// storedAs serves every object with the given stored type, active bytes and storage ETag e.
func storedAs(contentType string) *mockStorageClient {
	return &mockStorageClient{
		getObjectFunc: func(_ context.Context, bucket string, objectKey string, _ int64, _ int64) (io.ReadCloser, storage.ObjectInfo, error) {
			return io.NopCloser(strings.NewReader(activeBytes)), storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: int64(len(activeBytes)), ContentType: contentType, ETag: "e"}, nil
		},
	}
}

// deliveryRequest is one way a stored file is asked for.
type deliveryRequest struct {
	name         string
	method       string
	path         string
	header       map[string]string
	wantStatus   int
	cacheControl string
	private      bool
}

const (
	publicLogoPath  = "/api/v1/assets/public/" + accessTenant + "/branding/logo.png"
	sharedRootPath  = "/api/v1/assets/public/school-logo.png"
	privateFilePath = "/api/v1/assets/private/" + accessTenant + "/docs/report.pdf"
	publicCaching   = "public, max-age=86400, stale-while-revalidate=3600"
	privateCaching  = "private, no-store"
)

// deliveryRequests covers public, shared root and private delivery with GET and HEAD, a 304 where
// the route revalidates and a 206 where it serves ranges.
func deliveryRequests() []deliveryRequest {
	revalidate := map[string]string{"If-None-Match": `"v2-e"`}
	return []deliveryRequest{
		{name: "public GET", method: http.MethodGet, path: publicLogoPath, wantStatus: http.StatusOK, cacheControl: publicCaching},
		{name: "public HEAD", method: http.MethodHead, path: publicLogoPath, wantStatus: http.StatusOK, cacheControl: publicCaching},
		{name: "public 304", method: http.MethodGet, path: publicLogoPath, header: revalidate, wantStatus: http.StatusNotModified, cacheControl: publicCaching},
		{name: "shared root GET", method: http.MethodGet, path: sharedRootPath, wantStatus: http.StatusOK, cacheControl: publicCaching},
		{name: "shared root HEAD", method: http.MethodHead, path: sharedRootPath, wantStatus: http.StatusOK, cacheControl: publicCaching},
		{name: "shared root 304", method: http.MethodGet, path: sharedRootPath, header: revalidate, wantStatus: http.StatusNotModified, cacheControl: publicCaching},
		{name: "private GET", method: http.MethodGet, path: privateFilePath, wantStatus: http.StatusOK, cacheControl: privateCaching, private: true},
		{name: "private HEAD", method: http.MethodHead, path: privateFilePath, wantStatus: http.StatusOK, cacheControl: privateCaching, private: true},
		{name: "private 206", method: http.MethodGet, path: privateFilePath, header: map[string]string{"Range": "bytes=0-3"}, wantStatus: http.StatusPartialContent, cacheControl: privateCaching, private: true},
	}
}

func deliver(t *testing.T, app *fiber.App, r deliveryRequest) *http.Response {
	t.Helper()
	req := httptest.NewRequest(r.method, r.path, nil)
	for name, value := range r.header {
		req.Header.Set(name, value)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// Only an exactly known picture type is shown in place; every other stored type, whatever the
// bytes, is a download of unknown type, and SVG keeps its type only so an <img> can draw it. Every
// answer that carries a file, and every 304, blocks sniffing and running anything.
func TestAssetDelivery_ShowsOnlyKnownPicturesInPlace(t *testing.T) {
	const download = "application/octet-stream"
	tests := []struct {
		stored          string
		wantType        string
		wantDisposition string
	}{
		{stored: "image/png", wantType: "image/png"},
		{stored: "image/jpeg", wantType: "image/jpeg"},
		{stored: "image/webp", wantType: "image/webp"},
		{stored: "image/gif", wantType: "image/gif"},
		{stored: "IMAGE/PNG; x=y", wantType: "image/png"},
		{stored: "image/jpg", wantType: "image/jpeg"},
		{stored: "image/pjpeg", wantType: "image/jpeg"},
		{stored: "image/x-png", wantType: "image/png"},
		{stored: "image/svg+xml", wantType: "image/svg+xml", wantDisposition: "attachment"},
		{stored: "image/svg+xml; charset=utf-8", wantType: "image/svg+xml", wantDisposition: "attachment"},
		{stored: "text/html", wantType: download, wantDisposition: "attachment"},
		{stored: "text/html; charset=utf-8", wantType: download, wantDisposition: "attachment"},
		{stored: "application/xhtml+xml", wantType: download, wantDisposition: "attachment"},
		{stored: "text/javascript", wantType: download, wantDisposition: "attachment"},
		{stored: "text/css", wantType: download, wantDisposition: "attachment"},
		{stored: "application/pdf", wantType: download, wantDisposition: "attachment"},
		{stored: "image/bmp", wantType: download, wantDisposition: "attachment"},
		{stored: "", wantType: download, wantDisposition: "attachment"},
		{stored: "image/png, text/html", wantType: download, wantDisposition: "attachment"},
		{stored: "image/png\ttext/html", wantType: download, wantDisposition: "attachment"},
		{stored: "image/png text/html", wantType: download, wantDisposition: "attachment"},
		{stored: "image/png\x00", wantType: download, wantDisposition: "attachment"},
		{stored: "image/pngé", wantType: download, wantDisposition: "attachment"},
		{stored: "image/png;", wantType: "image/png"},
		{stored: "image/png\t", wantType: download, wantDisposition: "attachment"},
		{stored: "image/png; charset=utf-8, text/html", wantType: download, wantDisposition: "attachment"},
	}
	for _, tt := range tests {
		for _, r := range deliveryRequests() {
			t.Run(r.name+"/"+tt.stored, func(t *testing.T) {
				resp := deliver(t, appWithRole(storedAs(tt.stored), "SCHOOL_ADMIN"), r)
				if resp.StatusCode != r.wantStatus {
					t.Fatalf("status = %d, want %d", resp.StatusCode, r.wantStatus)
				}
				want := map[string]string{
					"Content-Type":            tt.wantType,
					"Content-Disposition":     tt.wantDisposition,
					"X-Content-Type-Options":  "nosniff",
					"Content-Security-Policy": "default-src 'none'; sandbox",
					"Cache-Control":           r.cacheControl,
					"ETag":                    `"v2-e"`,
				}
				if r.private {
					want["Cross-Origin-Resource-Policy"] = "same-origin"
				}
				for name, value := range want {
					if got := resp.Header.Get(name); got != value {
						t.Errorf("%s = %q, want %q", name, got, value)
					}
				}
			})
		}
	}
}

// The validator changed with the delivery rules: a validator issued before them never matches, so
// an answer cached with old headers is fetched again in full. The current one matches weakly.
func TestPublicDelivery_RevalidatesOnlyCurrentValidators(t *testing.T) {
	tests := []struct {
		ifNoneMatch string
		want        int
	}{
		{ifNoneMatch: "e", want: http.StatusOK},
		{ifNoneMatch: `"e"`, want: http.StatusOK},
		{ifNoneMatch: `"v2-other"`, want: http.StatusOK},
		{ifNoneMatch: `"v2-e"`, want: http.StatusNotModified},
		{ifNoneMatch: `W/"v2-e"`, want: http.StatusNotModified},
		{ifNoneMatch: `"x", "v2-e"`, want: http.StatusNotModified},
		{ifNoneMatch: `*`, want: http.StatusNotModified},
	}
	for _, tt := range tests {
		t.Run(tt.ifNoneMatch, func(t *testing.T) {
			r := deliveryRequest{method: http.MethodGet, path: publicLogoPath, header: map[string]string{"If-None-Match": tt.ifNoneMatch}}
			resp := deliver(t, appWithRole(storedAs("text/html"), ""), r)
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
			}
			body, _ := io.ReadAll(resp.Body)
			if tt.want == http.StatusOK && string(body) != activeBytes {
				t.Errorf("body = %q, want the stored file", body)
			}
		})
	}
}

// failingReader gives some bytes of a file and then fails, as a storage connection cut mid-file.
type failingReader struct{ sent bool }

func (r *failingReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "<html>"), nil
	}
	return 0, errors.New("connection reset")
}

func failingStorage(err error, readFails bool) *mockStorageClient {
	return &mockStorageClient{
		getObjectFunc: func(_ context.Context, bucket string, objectKey string, _ int64, _ int64) (io.ReadCloser, storage.ObjectInfo, error) {
			if err != nil {
				return nil, storage.ObjectInfo{}, err
			}
			var body io.Reader = strings.NewReader(activeBytes)
			if readFails {
				body = &failingReader{}
			}
			return io.NopCloser(body), storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: int64(len(activeBytes)), ContentType: "image/png", ETag: "e"}, nil
		},
	}
}

// A failure of a delivery route carries nothing of a file, so a cache never keeps a refusal in place
// of the file and a browser never treats it as one.
func TestAssetDeliveryFailures_CarryNoFileHeaders(t *testing.T) {
	tests := []struct {
		name   string
		app    *fiber.App
		path   string
		status int
	}{
		{name: "public not found", app: appWithRole(failingStorage(storage.ErrObjectNotFound, false), ""), path: publicLogoPath, status: http.StatusNotFound},
		{name: "public invalid key", app: appWithRole(failingStorage(storage.ErrInvalidObjectKey, false), ""), path: publicLogoPath, status: http.StatusBadRequest},
		{name: "public storage failure", app: appWithRole(failingStorage(errors.New("storage down"), false), ""), path: sharedRootPath, status: http.StatusInternalServerError},
		{name: "private without tenant", app: newAssetSecurityApp(failingStorage(nil, false), "", "SCHOOL_ADMIN"), path: privateFilePath, status: http.StatusUnauthorized},
		{name: "private refused role", app: appWithRole(failingStorage(nil, false), "PARENT"), path: privateFilePath, status: http.StatusForbidden},
		{name: "private other tenant", app: appWithRole(failingStorage(nil, false), "TEACHER"), path: "/api/v1/assets/private/tenant_other/docs/report.pdf", status: http.StatusForbidden},
		{name: "private not found", app: appWithRole(failingStorage(storage.ErrObjectNotFound, false), "TEACHER"), path: privateFilePath, status: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := deliver(t, tt.app, deliveryRequest{method: http.MethodGet, path: tt.path, header: map[string]string{"Range": "bytes=0-3"}})
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.status)
			}
			want := map[string]string{
				"X-Content-Type-Options":       "nosniff",
				"Cache-Control":                "no-store",
				"ETag":                         "",
				"Content-Disposition":          "",
				"Content-Security-Policy":      "",
				"Content-Range":                "",
				"Accept-Ranges":                "",
				"Cross-Origin-Resource-Policy": "",
			}
			for name, value := range want {
				if got := resp.Header.Get(name); got != value {
					t.Errorf("%s = %q, want %q", name, got, value)
				}
			}
			if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
				t.Errorf("Content-Type = %q, want the JSON error", got)
			}
			body, _ := io.ReadAll(resp.Body)
			if strings.Contains(string(body), "<html>") {
				t.Errorf("body %q carries file bytes", body)
			}
		})
	}
}

// Staff callers in one tenant are strictly forbidden from accessing private assets of another tenant.
func TestProtectedAssetRoutes_TenantIsolation(t *testing.T) {
	otherTenantKey := "private/tenant_other/kyc/passport.pdf"
	routes := []assetRoute{
		{name: "private GET other tenant", method: http.MethodGet, path: "/api/v1/assets/" + otherTenantKey},
		{name: "presign download other tenant", method: http.MethodPost, path: "/api/v1/assets/private/presign-download", body: jsonBody(`{"object_key":"` + otherTenantKey + `"}`)},
		{name: "multipart presign parts other tenant", method: http.MethodPost, path: "/api/v1/assets/upload/multipart/presign-parts", body: jsonBody(`{"object_key":"` + otherTenantKey + `","upload_id":"upload-1","part_numbers":[1]}`)},
		{name: "multipart complete other tenant", method: http.MethodPost, path: "/api/v1/assets/upload/multipart/complete", body: jsonBody(`{"object_key":"` + otherTenantKey + `","upload_id":"upload-1","parts":[{"part_number":1,"etag":"e"}]}`)},
		{name: "multipart abort other tenant", method: http.MethodPost, path: "/api/v1/assets/upload/multipart/abort", body: jsonBody(`{"object_key":"` + otherTenantKey + `","upload_id":"upload-1"}`)},
		{name: "delete other tenant", method: http.MethodDelete, path: "/api/v1/assets/" + otherTenantKey},
	}
	for _, role := range []string{"SCHOOL_ADMIN", "TEACHER"} {
		for _, r := range routes {
			t.Run(role+"/"+r.name, func(t *testing.T) {
				app := appWithRole(&mockStorageClient{}, role)
				status, body := send(t, app, r)
				if status != http.StatusForbidden {
					t.Fatalf("status = %d, want 403 (body %s)", status, body)
				}
				if !strings.Contains(body, "Forbidden") {
					t.Errorf("body = %s, want Forbidden message", body)
				}
			})
		}
	}
}

func newAssetSecurityApp(cli storage.Client, tenantID, role string) *fiber.App {
	svc := service.NewAssetService(cli, service.AssetServiceConfig{
		PublicBucket:       "skool-public",
		PrivateBucket:      "skool-private",
		PresignedTTL:       15 * time.Minute,
		MaxSmallUploadSize: 10 << 20,
		MaxLargeUploadSize: 100 << 20,
	})
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if tenantID != "" {
			c.Locals(middleware.LocalTenantID, tenantID)
		}
		c.Locals(middleware.LocalUserID, "usr-isolation")
		if role != "" {
			c.Locals(middleware.LocalUserRole, role)
		}
		return c.Next()
	})
	handler.NewAssetHandler(svc, handler.WithPresignedRoutes(true)).RegisterRoutes(app.Group("/api/v1"))
	return app
}

// A caller going around the gateway, with no verified identity at all, gets 401 on every protected
// route before storage is touched; the public route still answers anonymously.
func TestAssetSecurity_ProtectedRoutesWithoutIdentityAre401(t *testing.T) {
	var calls atomic.Int32
	svc := service.NewAssetService(countingStorage(&calls), service.AssetServiceConfig{
		PublicBucket: "skool-public", PrivateBucket: "skool-private", PresignedTTL: 15 * time.Minute, MaxSmallUploadSize: 10 << 20,
	})
	app := fiber.New()
	handler.NewAssetHandler(svc, handler.WithPresignedRoutes(true)).RegisterRoutes(app.Group("/api/v1"))
	for _, route := range protectedRoutes() {
		t.Run(route.name, func(t *testing.T) {
			status, body := send(t, app, route)
			if status != http.StatusUnauthorized || !strings.Contains(body, "Authentication required") {
				t.Fatalf("status = %d (%s), want 401", status, body)
			}
		})
	}
	if calls.Load() != 0 {
		t.Errorf("storage touched %d times without an identity", calls.Load())
	}
}

// TestAssetSecurity_PrivateFileAccessAndHeaders re-runs the role guard on private files, CSP + nosniff on
// every file delivery (SVG opens as a download), and cross-tenant private asset key isolation.
func TestAssetSecurity_PrivateFileAccessAndHeaders(t *testing.T) {
	t.Run("PARENT and STUDENT receive 403 on all private asset operations", func(t *testing.T) {
		for _, role := range []string{"PARENT", "STUDENT"} {
			for _, route := range protectedRoutes() {
				t.Run(role+"/"+route.name, func(t *testing.T) {
					var calls atomic.Int32
					app := newAssetSecurityApp(countingStorage(&calls), accessTenant, role)
					st, body := send(t, app, route)
					if st != http.StatusForbidden {
						t.Fatalf("status = %d, want 403 (%s)", st, body)
					}
					if calls.Load() != 0 {
						t.Errorf("storage touched %d times by %s", calls.Load(), role)
					}
				})
			}
		}
	})

	t.Run("SVG asset delivery is a sandboxed download with nosniff", func(t *testing.T) {
		svgStorage := &mockStorageClient{
			getObjectFunc: func(_ context.Context, bucket, key string, _, _ int64) (io.ReadCloser, storage.ObjectInfo, error) {
				const svg = `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
				return io.NopCloser(strings.NewReader(svg)),
					storage.ObjectInfo{Key: key, Bucket: bucket, Size: int64(len(svg)), ContentType: "image/svg+xml"}, nil
			},
		}
		for _, path := range []string{
			"/api/v1/assets/public/" + accessTenant + "/branding/logo.svg",
			"/api/v1/assets/private/" + accessTenant + "/docs/diagram.svg",
		} {
			app := newAssetSecurityApp(svgStorage, accessTenant, "SCHOOL_ADMIN")
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), 5000)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s status = %d, want 200", path, resp.StatusCode)
			}
			if got := resp.Header.Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
				t.Errorf("%s CSP = %q, want \"default-src 'none'; sandbox\"", path, got)
			}
			if got := resp.Header.Get("Content-Disposition"); got != "attachment" {
				t.Errorf("%s Content-Disposition = %q, want attachment", path, got)
			}
			if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("%s X-Content-Type-Options = %q, want nosniff", path, got)
			}
		}
	})

	t.Run("cross-tenant private asset key is rejected", func(t *testing.T) {
		var calls atomic.Int32
		app := newAssetSecurityApp(countingStorage(&calls), "tenant_other", "SCHOOL_ADMIN")
		for _, r := range []assetRoute{
			{name: "private GET other tenant", method: http.MethodGet, path: "/api/v1/assets/private/" + accessTenant + "/kyc/passport.pdf"},
			{name: "presign download other tenant", method: http.MethodPost, path: "/api/v1/assets/private/presign-download", body: jsonBody(`{"object_key":"` + privateKey + `"}`)},
			{name: "delete other tenant", method: http.MethodDelete, path: "/api/v1/assets/" + privateKey},
		} {
			st, _ := send(t, app, r)
			if st != http.StatusForbidden && st != http.StatusNotFound {
				t.Errorf("%s status = %d, want 403/404", r.name, st)
			}
			if calls.Load() != 0 {
				t.Errorf("%s touched storage %d times", r.name, calls.Load())
			}
		}
	})
}

func TestRegisterRoutes_PresignedDisabledByDefault(t *testing.T) {
	mockCli := &mockStorageClient{
		getObjectFunc: func(_ context.Context, _ string, _ string, _ int64, _ int64) (io.ReadCloser, storage.ObjectInfo, error) {
			return io.NopCloser(strings.NewReader("ok")), storage.ObjectInfo{ContentType: "text/plain", Size: 2}, nil
		},
	}
	svc := service.NewAssetService(mockCli, service.AssetServiceConfig{
		PublicBucket:  "pub",
		PrivateBucket: "priv",
	})
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, "tenant_1")
		c.Locals(middleware.LocalUserID, "user_1")
		c.Locals(middleware.LocalUserRole, "SCHOOL_ADMIN")
		return c.Next()
	})
	handler.NewAssetHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	disabled := []struct {
		name string
		path string
		body string
	}{
		{"presign download", "/api/v1/assets/private/presign-download", `{"object_key":"tenant_1/docs/a.pdf"}`},
		{"presign upload", "/api/v1/assets/upload/presign", `{"file_name":"a.pdf","content_type":"application/pdf","file_size":100,"visibility":"private","category":"docs"}`},
		{"multipart initiate", "/api/v1/assets/upload/multipart/initiate", `{"file_name":"a.mp4","content_type":"video/mp4","file_size":1000,"visibility":"private","category":"docs"}`},
		{"multipart presign parts", "/api/v1/assets/upload/multipart/presign-parts", `{"object_key":"tenant_1/docs/a.mp4","upload_id":"u1","part_numbers":[1]}`},
		{"multipart complete", "/api/v1/assets/upload/multipart/complete", `{"object_key":"tenant_1/docs/a.mp4","upload_id":"u1","parts":[{"part_number":1,"etag":"e"}]}`},
		{"multipart abort", "/api/v1/assets/upload/multipart/abort", `{"object_key":"tenant_1/docs/a.mp4","upload_id":"u1"}`},
	}
	for _, tc := range disabled {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("%s: status = %d, want 404 or 405 when presigned routes are off by default", tc.path, resp.StatusCode)
			}
		})
	}

	t.Run("private download remains mounted", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/private/tenant_1/docs/a.pdf", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET private asset: status = %d, want 200", resp.StatusCode)
		}
	})
}
