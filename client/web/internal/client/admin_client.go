package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const (
	// schoolCacheTTL keeps /tenants/me off every page load; saving settings invalidates it at once.
	schoolCacheTTL = 60 * time.Second
	// adminRequestTimeout bounds one gateway call of an admin page.
	adminRequestTimeout = 8 * time.Second
)

// APIError is a non-success gateway response. Message is the API's explanation, which is safe to
// show to the admin: the services keep storage details out of their 4xx messages.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("gateway returned status %d: %s", e.Status, e.Message)
}

// ValidationMessage returns the API's explanation when err is a rejected request (4xx), for showing
// next to a form.
func ValidationMessage(err error) (string, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 && apiErr.Message != "" {
		return apiErr.Message, true
	}
	return "", false
}

type schoolCacheEntry struct {
	school    *domain.SchoolTenant
	expiresAt time.Time
}

func (c *GatewayClient) gatewayBaseURL() string {
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		return strings.TrimRight(c.cfg.GatewayURL, "/")
	}
	return "http://localhost:8000"
}

// callJSON sends a JSON request to the gateway and decodes the response envelope's data into out and
// its pagination into meta, each of which may be nil.
func (c *GatewayClient) callJSON(ctx context.Context, token string, method string, path string, body any, out any, meta *domain.PageMeta) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("failed to encode request for %s: %w", path, err)
		}
		reader = bytes.NewReader(encoded)
	}

	reqCtx, cancel := context.WithTimeout(ctx, adminRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, c.gatewayBaseURL()+path, reader)
	if err != nil {
		return fmt.Errorf("failed to create request for %s: %w", path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.sendForJSON(req, token, out, meta)
}

// sendForJSON authenticates req, sends it and decodes the response envelope.
func (c *GatewayClient) sendForJSON(req *http.Request, token string, out any, meta *domain.PageMeta) error {
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("gateway call to %s failed: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()

	var envelope struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error"`
		Meta    json.RawMessage `json:"meta"`
	}
	decodeErr := json.NewDecoder(resp.Body).Decode(&envelope)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Status: resp.StatusCode, Message: envelope.Error}
	}
	if decodeErr != nil {
		return fmt.Errorf("failed to decode response of %s: %w", req.URL.Path, decodeErr)
	}
	if out != nil {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("failed to decode data of %s: %w", req.URL.Path, err)
		}
	}
	if meta != nil && len(envelope.Meta) > 0 {
		if err := json.Unmarshal(envelope.Meta, meta); err != nil {
			return fmt.Errorf("failed to decode pagination of %s: %w", req.URL.Path, err)
		}
	}
	return nil
}

// GetMySchool returns the signed-in admin's school via GET /api/v1/tenants/me, cached briefly per
// tenant. The gateway decides which school from the token; tenantID only keys the cache.
func (c *GatewayClient) GetMySchool(ctx context.Context, token string, tenantID string) (*domain.SchoolTenant, error) {
	if tenantID != "" {
		if val, ok := c.schoolCache.Load(tenantID); ok {
			if entry, ok := val.(schoolCacheEntry); ok && time.Now().Before(entry.expiresAt) {
				return entry.school, nil
			}
		}
	}
	var school domain.SchoolTenant
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/tenants/me", nil, &school, nil); err != nil {
		return nil, err
	}
	if tenantID != "" {
		c.schoolCache.Store(tenantID, schoolCacheEntry{school: &school, expiresAt: time.Now().Add(schoolCacheTTL)})
	}
	return &school, nil
}

// UpdateMySchool saves a partial settings change via PATCH /api/v1/tenants/me and drops the cached
// copies, so the school's new name and branding show on the next page.
func (c *GatewayClient) UpdateMySchool(ctx context.Context, token string, tenantID string, update domain.TenantSettingsUpdate) (*domain.SchoolTenant, error) {
	var school domain.SchoolTenant
	if err := c.callJSON(ctx, token, http.MethodPatch, "/api/v1/tenants/me", update, &school, nil); err != nil {
		return nil, err
	}
	c.schoolCache.Delete(tenantID)
	if school.Subdomain != "" {
		c.tenantCache.Delete(strings.ToLower(school.Subdomain))
	}
	return &school, nil
}

// pageQuery adds the pagination parameters every directory page sends.
func pageQuery(page int, pageSize int) url.Values {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	return url.Values{"page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(pageSize)}}
}

// setIf adds a query parameter only when it has a value.
func setIf(query url.Values, key string, value string) {
	if value != "" {
		query.Set(key, value)
	}
}

// ListStudents returns a page of the student directory via GET /api/v1/students.
func (c *GatewayClient) ListStudents(ctx context.Context, token string, filter domain.StudentFilter) (*domain.StudentPage, error) {
	query := pageQuery(filter.Page, filter.PageSize)
	setIf(query, "q", filter.Query)
	setIf(query, "status", filter.Status)
	setIf(query, "class_id", filter.ClassID)

	page := &domain.StudentPage{}
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/students?"+query.Encode(), nil, &page.Students, &page.Meta); err != nil {
		return nil, err
	}
	return page, nil
}

// GetStudent returns one student via GET /api/v1/students/:id.
func (c *GatewayClient) GetStudent(ctx context.Context, token string, id string) (*domain.Student, error) {
	var student domain.Student
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/students/"+url.PathEscape(id), nil, &student, nil); err != nil {
		return nil, err
	}
	return &student, nil
}

// GetStudentStats returns the directory summary via GET /api/v1/students/stats.
func (c *GatewayClient) GetStudentStats(ctx context.Context, token string) (*domain.StudentStats, error) {
	var stats domain.StudentStats
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/students/stats", nil, &stats, nil); err != nil {
		return nil, err
	}
	return &stats, nil
}

// AdmitStudent creates a student via POST /api/v1/admissions.
func (c *GatewayClient) AdmitStudent(ctx context.Context, token string, admission domain.AdmitStudentRequest) (*domain.Student, error) {
	var student domain.Student
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/admissions", admission, &student, nil); err != nil {
		return nil, err
	}
	return &student, nil
}

// ListStaff returns a page of the staff directory via GET /api/v1/staff.
func (c *GatewayClient) ListStaff(ctx context.Context, token string, filter domain.StaffFilter) (*domain.StaffPage, error) {
	query := pageQuery(filter.Page, filter.PageSize)
	setIf(query, "q", filter.Query)
	setIf(query, "status", filter.Status)

	page := &domain.StaffPage{}
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/staff?"+query.Encode(), nil, &page.Staff, &page.Meta); err != nil {
		return nil, err
	}
	return page, nil
}

// ListTeachers returns every active teacher, for name lookups and pickers.
func (c *GatewayClient) ListTeachers(ctx context.Context, token string) ([]domain.StaffMember, error) {
	var staff []domain.StaffMember
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/staff?role=TEACHER&status=ACTIVE", nil, &staff, nil); err != nil {
		return nil, err
	}
	return staff, nil
}

// GetStaff returns one staff member via GET /api/v1/staff/:id.
func (c *GatewayClient) GetStaff(ctx context.Context, token string, id string) (*domain.StaffMember, error) {
	var staff domain.StaffMember
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/staff/"+url.PathEscape(id), nil, &staff, nil); err != nil {
		return nil, err
	}
	return &staff, nil
}

// GetStaffStats returns the directory summary via GET /api/v1/staff/stats.
func (c *GatewayClient) GetStaffStats(ctx context.Context, token string) (*domain.StaffStats, error) {
	var stats domain.StaffStats
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/staff/stats", nil, &stats, nil); err != nil {
		return nil, err
	}
	return &stats, nil
}

// CreateStaff creates a staff record via POST /api/v1/staff.
func (c *GatewayClient) CreateStaff(ctx context.Context, token string, staff domain.CreateStaffRequest) (*domain.StaffMember, error) {
	var created domain.StaffMember
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/staff", staff, &created, nil); err != nil {
		return nil, err
	}
	return &created, nil
}

// LinkStaffUser records a staff member's login via PUT /api/v1/staff/:id.
func (c *GatewayClient) LinkStaffUser(ctx context.Context, token string, staffID string, userID string) error {
	body := map[string]string{"user_id": userID}
	return c.callJSON(ctx, token, http.MethodPut, "/api/v1/staff/"+url.PathEscape(staffID), body, nil, nil)
}

// ProvisionUser creates a login via POST /api/v1/auth/users.
func (c *GatewayClient) ProvisionUser(ctx context.Context, token string, user domain.ProvisionUserRequest) (*domain.ProvisionedUser, error) {
	var created domain.ProvisionedUser
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/auth/users", user, &created, nil); err != nil {
		return nil, err
	}
	return &created, nil
}

// SendPasswordSetup emails a user a link to set their password via
// POST /api/v1/auth/users/:id/password-reset.
func (c *GatewayClient) SendPasswordSetup(ctx context.Context, token string, userID string) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/auth/users/"+url.PathEscape(userID)+"/password-reset", nil, nil, nil)
}

// ListClasses returns the school's grade classes via GET /api/v1/academic/classes.
func (c *GatewayClient) ListClasses(ctx context.Context, token string) ([]domain.GradeClass, error) {
	var classes []domain.GradeClass
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/academic/classes", nil, &classes, nil); err != nil {
		return nil, err
	}
	return classes, nil
}

// ListSections returns the school's class sections via GET /api/v1/academic/sections.
func (c *GatewayClient) ListSections(ctx context.Context, token string) ([]domain.Section, error) {
	var sections []domain.Section
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/academic/sections", nil, &sections, nil); err != nil {
		return nil, err
	}
	return sections, nil
}

// ListSubjects returns the school's subject catalog via GET /api/v1/academic/subjects.
func (c *GatewayClient) ListSubjects(ctx context.Context, token string) ([]domain.Subject, error) {
	var subjects []domain.Subject
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/academic/subjects", nil, &subjects, nil); err != nil {
		return nil, err
	}
	return subjects, nil
}

// CreateClass creates a grade class via POST /api/v1/academic/classes.
func (c *GatewayClient) CreateClass(ctx context.Context, token string, class domain.CreateClassRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/classes", class, nil, nil)
}

// CreateSection creates a class section via POST /api/v1/academic/sections.
func (c *GatewayClient) CreateSection(ctx context.Context, token string, section domain.CreateSectionRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/sections", section, nil, nil)
}

// GetActiveAcademicYear returns the current year via GET /api/v1/academic/years/active.
func (c *GatewayClient) GetActiveAcademicYear(ctx context.Context, token string) (*domain.AcademicYear, error) {
	var year domain.AcademicYear
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/academic/years/active", nil, &year, nil); err != nil {
		return nil, err
	}
	return &year, nil
}

// ListAcademicTerms returns a year's terms via GET /api/v1/academic/terms.
func (c *GatewayClient) ListAcademicTerms(ctx context.Context, token string, yearID string) ([]domain.AcademicTerm, error) {
	var terms []domain.AcademicTerm
	path := "/api/v1/academic/terms?" + url.Values{"year_id": {yearID}}.Encode()
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &terms, nil); err != nil {
		return nil, err
	}
	return terms, nil
}

// GetSchoolAttendance returns one day's attendance via GET /api/v1/attendance/summary.
func (c *GatewayClient) GetSchoolAttendance(ctx context.Context, token string, date string) (*domain.SchoolAttendance, error) {
	var summary domain.SchoolAttendance
	path := "/api/v1/attendance/summary?" + url.Values{"date": {date}}.Encode()
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &summary, nil); err != nil {
		return nil, err
	}
	return &summary, nil
}

// GetCollectionSummary returns fee collection for a period via
// GET /api/v1/finance-reports/collection-summary.
func (c *GatewayClient) GetCollectionSummary(ctx context.Context, token string, startDate string, endDate string) (*domain.CollectionSummary, error) {
	var summary domain.CollectionSummary
	path := "/api/v1/finance-reports/collection-summary?" + url.Values{"start_date": {startDate}, "end_date": {endDate}}.Encode()
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &summary, nil); err != nil {
		return nil, err
	}
	return &summary, nil
}

// ListRecentAuditLogs returns the school's latest audit entries via GET /api/v1/auth/audit-logs.
func (c *GatewayClient) ListRecentAuditLogs(ctx context.Context, token string, limit int) ([]domain.AuditLog, error) {
	var logs []domain.AuditLog
	path := fmt.Sprintf("/api/v1/auth/audit-logs?page=1&page_size=%d", limit)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &logs, nil); err != nil {
		return nil, err
	}
	return logs, nil
}

// UploadPublicImage stores an image in the school's public assets via POST /api/v1/assets/upload.
func (c *GatewayClient) UploadPublicImage(ctx context.Context, token string, fileName string, contentType string, data []byte) (*domain.UploadedAsset, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for field, value := range map[string]string{"visibility": "public", "category": "branding"} {
		if err := form.WriteField(field, value); err != nil {
			return nil, fmt.Errorf("failed to build upload form: %w", err)
		}
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, fileName))
	header.Set("Content-Type", contentType)
	part, err := form.CreatePart(header)
	if err != nil {
		return nil, fmt.Errorf("failed to build upload form: %w", err)
	}
	if _, err := part.Write(data); err != nil {
		return nil, fmt.Errorf("failed to build upload form: %w", err)
	}
	if err := form.Close(); err != nil {
		return nil, fmt.Errorf("failed to build upload form: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, adminRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.gatewayBaseURL()+"/api/v1/assets/upload", &body)
	if err != nil {
		return nil, fmt.Errorf("failed to create upload request: %w", err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())

	var asset domain.UploadedAsset
	if err := c.sendForJSON(req, token, &asset, nil); err != nil {
		return nil, err
	}
	return &asset, nil
}
