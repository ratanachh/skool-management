package handler_test

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
)

// TestGetMyCurrency_QA_StrictAllowList confirms that even when all tenant regional,
// branding, and policy fields are populated, only "currency" is exposed in the data payload.
func TestGetMyCurrency_QA_StrictAllowList(t *testing.T) {
	t.Parallel()
	repo := &fakeCurrencyRepo{
		tenants: map[string]*domain.SchoolTenant{
			currencySchoolA: {
				ID:             currencySchoolA,
				Name:           "Greenwood High",
				Email:          "admin@greenwood.edu",
				Phone:          "+855 12 345 678",
				Address:        "Phnom Penh, Cambodia",
				RegistrationNo: "REG-2026-001",
				Branding: domain.TenantBranding{
					LogoURL:      "https://assets.example.com/logo.png",
					PrimaryColor: "#1E40AF",
					AccentColor:  "#3B82F6",
					SchoolMotto:  "Excellence in Education",
				},
				Regional: domain.TenantRegional{
					Country:         "KH",
					Currency:        "KHR",
					Timezone:        "Asia/Phnom_Penh",
					DefaultLanguage: "km",
				},
				Policies: domain.TenantPolicies{
					RequireStaff2FA:        true,
					ParentSelfRegistration: false,
				},
			},
		},
	}

	app := newCurrencyApp(repo)
	req := httptest.NewRequest("GET", currencyPath, nil)
	req.Header.Set("X-Test-Role", "PARENT")
	req.Header.Set("X-Test-Tenant", currencySchoolA)

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	raw, _ := io.ReadAll(resp.Body)
	var body struct {
		Success bool                       `json:"success"`
		Data    map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("failed to decode response envelope: %v (%s)", err, raw)
	}
	if !body.Success {
		t.Errorf("expected success: true, got false")
	}

	// Exact key check: only "currency" must exist in Data.
	if len(body.Data) != 1 {
		t.Fatalf("expected data to contain exactly 1 key, got %d: %v", len(body.Data), keys(body.Data))
	}
	if _, ok := body.Data["currency"]; !ok {
		t.Fatalf("expected 'currency' key in data map, got: %v", keys(body.Data))
	}

	// Double check that none of the sensitive or extra settings were leaked in the JSON payload
	leakedStrings := []string{
		"Greenwood High", "admin@greenwood.edu", "+855 12 345 678",
		"REG-2026-001", "https://assets.example.com/logo.png",
		"#1E40AF", "#3B82F6", "Excellence in Education",
		"Asia/Phnom_Penh", "require_staff_2fa", "parent_self_registration",
	}
	for _, leaked := range leakedStrings {
		if string(raw) != "" && containsSubstring(string(raw), leaked) {
			t.Errorf("found leaked tenant setting %q in response: %s", leaked, raw)
		}
	}
}

// TestGetMyCurrency_QA_ParameterTampering ensures query parameters cannot spoof tenant context.
func TestGetMyCurrency_QA_ParameterTampering(t *testing.T) {
	t.Parallel()
	repo := &fakeCurrencyRepo{
		tenants: map[string]*domain.SchoolTenant{
			currencySchoolA: {ID: currencySchoolA, Regional: domain.TenantRegional{Currency: "KHR"}},
			currencySchoolB: {ID: currencySchoolB, Regional: domain.TenantRegional{Currency: "USD"}},
		},
	}

	app := newCurrencyApp(repo)
	// Caller claims School A in token, but attempts to request School B in query parameters
	req := httptest.NewRequest("GET", currencyPath+"?tenant_id="+currencySchoolB+"&school_id="+currencySchoolB, nil)
	req.Header.Set("X-Test-Role", "STUDENT")
	req.Header.Set("X-Test-Tenant", currencySchoolA)

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	raw, _ := io.ReadAll(resp.Body)
	var body struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}
	if got := body.Data["currency"]; got != "KHR" {
		t.Errorf("spoofed query param altered currency: got %q, want KHR (School A)", got)
	}
}

// TestGetMyCurrency_QA_NonGetMethodsRejected asserts that mutations to /tenants/me/currency are refused.
func TestGetMyCurrency_QA_NonGetMethodsRejected(t *testing.T) {
	t.Parallel()
	repo := &fakeCurrencyRepo{
		tenants: map[string]*domain.SchoolTenant{
			currencySchoolA: {ID: currencySchoolA, Regional: domain.TenantRegional{Currency: "KHR"}},
		},
	}
	app := newCurrencyApp(repo)

	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		req := httptest.NewRequest(method, currencyPath, nil)
		req.Header.Set("X-Test-Role", "SCHOOL_ADMIN")
		req.Header.Set("X-Test-Tenant", currencySchoolA)

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s request failed: %v", method, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Errorf("%s %s succeeded with 200, want 405 or 404", method, currencyPath)
		}
	}
}

// TestGetMyCurrency_QA_ConcurrentReads checks concurrency safety under data race detector.
func TestGetMyCurrency_QA_ConcurrentReads(t *testing.T) {
	t.Parallel()
	repo := &fakeCurrencyRepo{
		tenants: map[string]*domain.SchoolTenant{
			currencySchoolA: {ID: currencySchoolA, Regional: domain.TenantRegional{Currency: "KHR"}},
			currencySchoolB: {ID: currencySchoolB, Regional: domain.TenantRegional{Currency: "USD"}},
		},
	}
	app := newCurrencyApp(repo)

	var wg sync.WaitGroup
	roles := []string{"PARENT", "STUDENT", "TEACHER", "SCHOOL_ADMIN"}

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			role := roles[idx%len(roles)]
			tenantID := currencySchoolA
			wantCurrency := "KHR"
			if idx%2 == 1 {
				tenantID = currencySchoolB
				wantCurrency = "USD"
			}

			req := httptest.NewRequest("GET", currencyPath, nil)
			req.Header.Set("X-Test-Role", role)
			req.Header.Set("X-Test-Tenant", tenantID)

			resp, err := app.Test(req)
			if err != nil {
				t.Errorf("concurrent request failed: %v", err)
				return
			}
			defer resp.Body.Close()

			if resp.StatusCode != 200 {
				t.Errorf("concurrent request status = %d, want 200", resp.StatusCode)
				return
			}
			raw, _ := io.ReadAll(resp.Body)
			var body struct {
				Data map[string]string `json:"data"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("decode error: %v", err)
				return
			}
			if body.Data["currency"] != wantCurrency {
				t.Errorf("got %q, want %q", body.Data["currency"], wantCurrency)
			}
		}(i)
	}
	wg.Wait()
}

func containsSubstring(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
