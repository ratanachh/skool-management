package handler_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

func qaFeeClassForm(token string, feeStructureID string, target string, classID string, sectionID string) url.Values {
	form := generateForm(token, target, classID, sectionID)
	form.Set("fee_structure_id", feeStructureID)
	return form
}

func qaFeeClassExtractToken(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`id="invoice-generate-token"[^>]*value="([^"]+)"`)
	matches := re.FindStringSubmatch(body)
	if len(matches) != 2 || matches[1] == "" {
		t.Fatalf("failed to extract fresh form_token from body: %s", body)
	}
	return matches[1]
}

func TestQA_FinanceInvoices_FeeClassRetryTokenAndErrors(t *testing.T) {
	t.Run("mismatch rejection issues fresh OOB token and allows retry with matching class", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.sections = append(gw.sections, domain.Section{ID: "s9", ClassID: "c1", Name: "A"})
		app := testFinanceApp(t, gw)

		firstToken := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
			qaFeeClassForm(firstToken, "fs-c1", "class", "c2", ""))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if len(gw.batchRequests(t)) != 0 {
			t.Fatalf("expected 0 backend batch-generate calls on web mismatch")
		}
		if !strings.Contains(body, `data-testid="generate-error"`) {
			t.Fatalf("expected generate-error container in body: %s", body)
		}
		freshToken := qaFeeClassExtractToken(t, body)
		if freshToken == firstToken {
			t.Fatal("expected a new OOB form token on rejection")
		}

		// Replaying the consumed first token must not execute a batch call.
		_, replayBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
			qaFeeClassForm(firstToken, "fs-c1", "class", "c1", ""))
		if !strings.Contains(replayBody, "already sent") || len(gw.batchRequests(t)) != 0 {
			t.Fatalf("expected consumed token replay to be blocked without backend call: %s", replayBody)
		}

		// Retrying with the fresh OOB token and matching class succeeds.
		_, retryBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
			qaFeeClassForm(freshToken, "fs-c1", "class", "c1", ""))
		if !strings.Contains(retryBody, "3 invoices created") {
			t.Fatalf("expected retry with fresh token to succeed, got: %s", retryBody)
		}
		if reqs := gw.batchRequests(t); len(reqs) != 1 || reqs[0].ClassID != "c1" {
			t.Fatalf("expected 1 batch call for c1, got %+v", reqs)
		}
	})

	t.Run("backend 422 class mismatch message is displayed without leaking success", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		const backendMsg = "fee structure applies to a different class than the one being billed"
		gw.overrides["POST /api/v1/invoices/batch-generate"] = func(w http.ResponseWriter, _ *http.Request) {
			writeGatewayError(w, http.StatusUnprocessableEntity, backendMsg)
		}
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
			qaFeeClassForm(token, "fs-1", "class", "c2", ""))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if !strings.Contains(body, backendMsg) || !strings.Contains(body, `data-testid="generate-error"`) {
			t.Fatalf("expected backend 422 message inside generate-error, got: %s", body)
		}
		if strings.Contains(body, `data-testid="generate-success"`) || strings.Contains(body, "invoices created") {
			t.Fatal("failed batch must not render success markers")
		}
	})

	t.Run("khmer locale translation exists for feeClassMismatch", func(t *testing.T) {
		en := i18n.T("en", "finance.invoices.validation.feeClassMismatch")
		km := i18n.T("km", "finance.invoices.validation.feeClassMismatch")
		if en == "" || en == "finance.invoices.validation.feeClassMismatch" {
			t.Fatalf("missing English translation for feeClassMismatch: %q", en)
		}
		if km == "" || km == "finance.invoices.validation.feeClassMismatch" || km == en {
			t.Fatalf("missing or untranslated Khmer translation for feeClassMismatch: %q", km)
		}
	})
}

func TestQA_FinanceInvoices_ModalClassAndSectionFilteringMarkup(t *testing.T) {
	gw := newFakeInvoiceGateway()
	gw.sections = append(gw.sections, domain.Section{ID: "s9", ClassID: "c1", Name: "A"})
	app := testFinanceApp(t, gw)

	resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	for _, want := range []string{
		`id="invoice-generate-result" aria-live="polite"`,
		`offersClass(option)`,
		`pickFee(select)`,
		`value="c1" data-class-id="c1" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
		`value="c2" data-class-id="c2" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
		`value="s9" data-class-id="c1" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
		`value="s1" data-class-id="c2" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("modal markup missing %q", want)
		}
	}
}
