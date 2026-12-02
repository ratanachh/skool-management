package handler_test

import (
	"bytes"
	"context"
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

func storedAs(contentType string) *mockStorageClient {
	return &mockStorageClient{
		getObjectFunc: func(_ context.Context, bucket string, objectKey string, _ int64, _ int64) (io.ReadCloser, storage.ObjectInfo, error) {
			return io.NopCloser(strings.NewReader("<svg/>")), storage.ObjectInfo{Key: objectKey, Bucket: bucket, Size: 6, ContentType: contentType, ETag: "e"}, nil
		},
	}
}

// C-15 AC3: SVG deliveries carry CSP default-src 'none' and nosniff; other types get nosniff and
// no CSP, and keep their content type.
func TestAssetDelivery_Headers(t *testing.T) {
	tests := []struct {
		name        string
		path        string
		contentType string
		wantCSP     bool
	}{
		{name: "public svg", path: "/api/v1/assets/public/" + accessTenant + "/branding/logo.svg", contentType: "image/svg+xml", wantCSP: true},
		{name: "public svg with charset", path: "/api/v1/assets/public/" + accessTenant + "/branding/logo.svg", contentType: "image/svg+xml; charset=utf-8", wantCSP: true},
		{name: "public svg stored as octet-stream", path: "/api/v1/assets/public/" + accessTenant + "/branding/logo.SVG", contentType: "application/octet-stream", wantCSP: true},
		{name: "shared root svg", path: "/api/v1/assets/public/school-logo.svg", contentType: "image/svg+xml", wantCSP: true},
		{name: "private svg", path: "/api/v1/assets/private/" + accessTenant + "/docs/diagram.svg", contentType: "image/svg+xml", wantCSP: true},
		{name: "public png", path: "/api/v1/assets/public/" + accessTenant + "/branding/logo.png", contentType: "image/png"},
		{name: "private pdf", path: "/api/v1/assets/private/" + accessTenant + "/docs/report.pdf", contentType: "application/pdf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := appWithRole(storedAs(tt.contentType), "SCHOOL_ADMIN")
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, tt.path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			csp := resp.Header.Get("Content-Security-Policy")
			if tt.wantCSP && csp != "default-src 'none'" {
				t.Errorf("Content-Security-Policy = %q, want default-src 'none'", csp)
			}
			if !tt.wantCSP && csp != "" {
				t.Errorf("Content-Security-Policy = %q on a non-SVG delivery, want none", csp)
			}
			if got := resp.Header.Get("Content-Type"); got != tt.contentType {
				t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
			}
		})
	}
}

// A 304 for an SVG still carries both headers.
func TestPublicSVG_NotModifiedKeepsHeaders(t *testing.T) {
	app := appWithRole(storedAs("image/svg+xml"), "")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/public/"+accessTenant+"/branding/logo.svg", nil)
	req.Header.Set("If-None-Match", "e")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", resp.StatusCode)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Content-Security-Policy") != "default-src 'none'" {
		t.Errorf("headers = %v, want nosniff and CSP", resp.Header)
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
