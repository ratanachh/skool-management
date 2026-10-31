// Package memberclient provides a lightweight internal HTTP client that other microservices
// (assessment-service, academic-service, ...) use to resolve which student records a calling
// platform user (STUDENT or PARENT role) is authorized to access. Ownership data (Student.UserID /
// Guardian.UserID links) lives exclusively in member-service, so cross-domain portal endpoints in
// other services must verify ownership through this client rather than trusting client-supplied IDs.
//
// Every call goes to member-service's /api/v1/internal routes and carries a service token (see
// pkg/servicetoken) naming the calling service and the tenant, so member-service can tell a
// genuine internal call from anyone else on the network.
package memberclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

// ErrAccessDenied is returned when the requested student ID is not among the caller's authorized set.
var ErrAccessDenied = errors.New("caller is not authorized to access this student's records")

// AuthorizedStudents mirrors member-service's domain.AuthorizedStudents response shape.
type AuthorizedStudents struct {
	Role       string   `json:"role"`
	StudentIDs []string `json:"student_ids"`
}

// Contains reports whether studentID is present in the resolved authorized set.
func (a *AuthorizedStudents) Contains(studentID string) bool {
	if a == nil {
		return false
	}
	return slices.Contains(a.StudentIDs, studentID)
}

type apiResponse struct {
	Success bool               `json:"success"`
	Data    AuthorizedStudents `json:"data"`
	Error   string             `json:"error"`
}

// Student mirrors the subset of member-service's domain.Student fields other services need for
// cross-domain composition (e.g. batch fee-invoice generation, guardian-contact denormalization).
type Student struct {
	ID              string `json:"id"`
	SchoolID        string `json:"school_id"`
	AdmissionNumber string `json:"admission_number"`
	FirstName       string `json:"first_name"`
	LastName        string `json:"last_name"`
	ClassID         string `json:"class_id"`
	ClassName       string `json:"class_name"`
	SectionID       string `json:"section_id"`
	SectionName     string `json:"section_name"`
	GuardianName    string `json:"guardian_name"`
	GuardianEmail   string `json:"guardian_email"`
	GuardianPhone   string `json:"guardian_phone"`
	Status          string `json:"status"`
}

// FullName returns the student's display name ("First Last").
func (s Student) FullName() string {
	name := strings.TrimSpace(s.FirstName + " " + s.LastName)
	if name == "" {
		return s.ID
	}
	return name
}

type studentsAPIResponse struct {
	Success bool      `json:"success"`
	Data    []Student `json:"data"`
	Error   string    `json:"error"`
}

type studentAPIResponse struct {
	Success bool    `json:"success"`
	Data    Student `json:"data"`
	Error   string  `json:"error"`
}

// memberServiceAudience is the audience member-service verifies service tokens against.
const memberServiceAudience = "member-service"

// ErrUnavailable means member-service couldn't be reached or kept failing: the request failed
// after its retries, or the circuit breaker is open and the call wasn't attempted.
var ErrUnavailable = errors.New("member-service is unavailable")

// defaultRetryDelays are the waits before the second and third attempts of a call.
var defaultRetryDelays = []time.Duration{100 * time.Millisecond, 400 * time.Millisecond}

// Client is a minimal HTTP client for member-service's internal endpoints. Every call is a GET,
// so it is safe to retry: a network error, a 5xx or a 429 is retried (see WithRetryDelays), and
// a circuit breaker fails calls fast while member-service is down instead of making every
// portal request wait out the timeouts and retries.
type Client struct {
	baseURL     string
	httpClient  *http.Client
	signer      *servicetoken.Signer
	breaker     *circuitbreaker.Breaker
	retryDelays []time.Duration
}

// Option customizes a Client.
type Option func(*Client)

// WithRetryDelays sets the waits between attempts; its length is the number of retries. No
// delays disables retrying.
func WithRetryDelays(delays ...time.Duration) Option {
	return func(c *Client) { c.retryDelays = delays }
}

// WithBreakerSettings configures the circuit breaker (defaults: open after 5 consecutive failed
// calls, try again after 30s).
func WithBreakerSettings(settings circuitbreaker.Settings) Option {
	return func(c *Client) {
		if settings.Name == "" {
			settings.Name = memberServiceAudience
		}
		c.breaker = circuitbreaker.New(settings)
	}
}

// NewClient builds a memberclient.Client targeting member-service's base URL (e.g.
// "http://member-service:8084"). signer mints the service token sent with every call; with a
// nil or unconfigured signer every call fails rather than going out unauthenticated.
func NewClient(baseURL string, signer *servicetoken.Signer, opts ...Option) *Client {
	c := &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		signer:      signer,
		breaker:     circuitbreaker.New(circuitbreaker.Settings{Name: memberServiceAudience}),
		retryDelays: defaultRetryDelays,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// get sends an authenticated GET to member-service's internal path for schoolID, retrying
// transient failures. If they persist past the last retry it returns ErrUnavailable, as it does
// while the breaker is open. Only failures that look like member-service being unhealthy
// (network errors, 5xx, 429) count against the breaker; a 4xx is an answer.
func (c *Client) get(ctx context.Context, schoolID string, path string, query url.Values) (*http.Response, error) {
	token, err := c.signer.Sign(memberServiceAudience, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate call to member-service: %w", err)
	}
	endpoint := c.baseURL + "/api/v1/internal" + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	done, err := c.breaker.Allow()
	if err != nil {
		return nil, fmt.Errorf("%w: not calling %s: %w", ErrUnavailable, path, err)
	}
	resp, err := c.getWithRetries(ctx, endpoint, token)
	if err != nil {
		// The caller giving up (its context ended) says nothing about member-service's health.
		done(ctx.Err() != nil)
		return nil, fmt.Errorf("%w: call to %s failed: %w", ErrUnavailable, path, err)
	}
	if isRetryableStatus(resp.StatusCode) {
		done(false)
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("%w: %s returned status %d", ErrUnavailable, path, resp.StatusCode)
	}
	done(true)
	return resp, nil
}

func (c *Client) getWithRetries(ctx context.Context, endpoint string, token string) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to build member-service request: %w", err)
		}
		req.Header.Set(servicetoken.Header, token)
		resp, err := c.httpClient.Do(req)

		retryable := (err != nil && ctx.Err() == nil) || (err == nil && isRetryableStatus(resp.StatusCode))
		if !retryable || attempt >= len(c.retryDelays) {
			return resp, err
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(c.retryDelays[attempt]):
		}
	}
}

func isRetryableStatus(status int) bool {
	return status >= http.StatusInternalServerError || status == http.StatusTooManyRequests
}

// GetAuthorizedStudents resolves the set of student IDs the given platform user (identified by their
// verified JWT user_id) is entitled to access, along with whether they are acting as STUDENT or PARENT.
func (c *Client) GetAuthorizedStudents(ctx context.Context, schoolID string, userID string) (*AuthorizedStudents, error) {
	if schoolID == "" || userID == "" {
		return nil, fmt.Errorf("school_id and user_id are required")
	}

	resp, err := c.get(ctx, schoolID, "/students/authorized", url.Values{"user_id": {userID}})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrAccessDenied
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("member-service authorized-students endpoint returned status %d", resp.StatusCode)
	}

	var body apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("failed to decode authorized-students response: %w", err)
	}
	if !body.Success {
		return nil, fmt.Errorf("member-service authorized-students lookup failed: %s", body.Error)
	}
	return &body.Data, nil
}

// VerifyStudentAccess resolves the caller's authorized students and confirms studentID is included.
// It returns ErrAccessDenied if the caller is not permitted to view that student's records.
func (c *Client) VerifyStudentAccess(ctx context.Context, schoolID string, userID string, studentID string) (*AuthorizedStudents, error) {
	authorized, err := c.GetAuthorizedStudents(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	if !authorized.Contains(studentID) {
		return nil, ErrAccessDenied
	}
	return authorized, nil
}

// ListStudents fetches the roster for a class/section (or the whole school if both are blank).
// Used by other services (e.g. finance-service) to compose cross-domain workflows, such as
// batch-generating fee invoices for every enrolled student in a class, without duplicating
// student/guardian data ownership.
func (c *Client) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]Student, error) {
	if schoolID == "" {
		return nil, fmt.Errorf("school_id is required")
	}

	resp, err := c.get(ctx, schoolID, "/students", url.Values{"class_id": {classID}, "section_id": {sectionID}, "status": {status}})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("member-service list-students endpoint returned status %d", resp.StatusCode)
	}

	var body studentsAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("failed to decode list-students response: %w", err)
	}
	if !body.Success {
		return nil, fmt.Errorf("member-service list-students lookup failed: %s", body.Error)
	}
	return body.Data, nil
}

// GetStudent fetches a single student's profile (including denormalized guardian contact fields)
// from member-service.
func (c *Client) GetStudent(ctx context.Context, schoolID string, studentID string) (*Student, error) {
	if schoolID == "" || studentID == "" {
		return nil, fmt.Errorf("school_id and student_id are required")
	}

	resp, err := c.get(ctx, schoolID, "/students/"+url.PathEscape(studentID), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("student %s not found", studentID)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("member-service get-student endpoint returned status %d", resp.StatusCode)
	}

	var body studentAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("failed to decode get-student response: %w", err)
	}
	if !body.Success {
		return nil, fmt.Errorf("member-service get-student lookup failed: %s", body.Error)
	}
	return &body.Data, nil
}

// post sends an authenticated POST to member-service's internal path for schoolID. Unlike get it
// doesn't retry, because the call changes data, and decodes the response's data into out.
func (c *Client) post(ctx context.Context, schoolID string, path string, body any, out any) error {
	token, err := c.signer.Sign(memberServiceAudience, schoolID)
	if err != nil {
		return fmt.Errorf("failed to authenticate call to member-service: %w", err)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("failed to encode request to %s: %w", path, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/internal"+path, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("failed to build request to %s: %w", path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(servicetoken.Header, token)

	done, err := c.breaker.Allow()
	if err != nil {
		return fmt.Errorf("%w: not calling %s: %w", ErrUnavailable, path, err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		done(ctx.Err() != nil)
		return fmt.Errorf("%w: call to %s failed: %w", ErrUnavailable, path, err)
	}
	defer resp.Body.Close()
	done(!isRetryableStatus(resp.StatusCode))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("member-service %s returned status %d", path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("failed to decode response of %s: %w", path, err)
	}
	return nil
}

// VerifyGuardianClaim asks member-service whether the details identify a student whose guardian email
// on file is email, returning that student.
func (c *Client) VerifyGuardianClaim(ctx context.Context, schoolID string, admissionNumber string, dateOfBirth string, email string) (string, bool, error) {
	var body struct {
		Data struct {
			Matched   bool   `json:"matched"`
			StudentID string `json:"student_id"`
		} `json:"data"`
	}
	request := map[string]string{"admission_number": admissionNumber, "date_of_birth": dateOfBirth, "email": email}
	if err := c.post(ctx, schoolID, "/guardians/verify-claim", request, &body); err != nil {
		return "", false, err
	}
	return body.Data.StudentID, body.Data.Matched, nil
}

// LinkGuardianUser records a new parent account on the student's guardian record.
func (c *Client) LinkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, firstName string, lastName string) error {
	request := map[string]string{"student_id": studentID, "email": email, "user_id": userID, "first_name": firstName, "last_name": lastName}
	return c.post(ctx, schoolID, "/guardians/link-user", request, nil)
}
