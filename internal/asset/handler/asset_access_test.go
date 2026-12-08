package handler_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/asset/handler"
	"github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/storage"
)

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
	handler.NewAssetHandler(svc).RegisterRoutes(app.Group("/api/v1"))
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

// C-09 AC1/AC4: PARENT, STUDENT and a caller with no role get a generic 403 on every protected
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

// C-09 AC2: staff behaviour is unchanged on every protected route.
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
		{name: "public cut mid-file", app: appWithRole(failingStorage(nil, true), ""), path: publicLogoPath, status: http.StatusInternalServerError},
		{name: "private without tenant", app: newAssetSecurityApp(failingStorage(nil, false), "", "SCHOOL_ADMIN"), path: privateFilePath, status: http.StatusUnauthorized},
		{name: "private refused role", app: appWithRole(failingStorage(nil, false), "PARENT"), path: privateFilePath, status: http.StatusForbidden},
		{name: "private other tenant", app: appWithRole(failingStorage(nil, false), "TEACHER"), path: "/api/v1/assets/private/tenant_other/docs/report.pdf", status: http.StatusForbidden},
		{name: "private not found", app: appWithRole(failingStorage(storage.ErrObjectNotFound, false), "TEACHER"), path: privateFilePath, status: http.StatusNotFound},
		{name: "private cut mid-file", app: appWithRole(failingStorage(nil, true), "TEACHER"), path: privateFilePath, status: http.StatusInternalServerError},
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

func TestIsStaffRole(t *testing.T) {
	for role, want := range map[rbac.Role]bool{rbac.RoleSuperAdmin: true, rbac.RoleSchoolAdmin: true, rbac.RoleTeacher: true, rbac.RoleStudent: false, rbac.RoleParent: false, "": false, "teacher": false} {
		if handler.IsStaffRole(role) != want {
			t.Errorf("IsStaffRole(%q) = %v", role, !want)
		}
	}
}
