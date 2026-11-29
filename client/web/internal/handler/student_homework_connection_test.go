package handler_test

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A browser keeps several connections open: it loads the page on one, loads something else on that
// one, and posts the form on another. The form token must still belong to the homework.
func TestHandInFormTokenSurvivesOtherRequestsOfTheBrowser(t *testing.T) {
	gw := newHomeworkGateway()
	app := studentAssignmentsApp(t, gw)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	page := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 1}}
	form := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 1}}
	base := "http://" + ln.Addr().String()
	do := func(client *http.Client, method string, path string, body string) string {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("student", "student.user", "Sophea Lim", "Riverside Academy")})
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "en"})
		if method == http.MethodPost {
			req.Header.Set("Origin", base)
			req.Header.Set("HX-Request", "true")
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	// Whether a request buffer is reused is up to the runtime, so one round proves nothing.
	const rounds = 20
	refused := 0
	for range rounds {
		m := homeworkTokenRe.FindStringSubmatch(do(page, http.MethodGet, "/student/assignments/hw-future", ""))
		if m == nil {
			t.Fatal("no hand-in form")
		}
		do(page, http.MethodGet, "/student/assignments/hw-xxxxxx", "")
		if strings.Contains(do(form, http.MethodPost, "/student/assignments/hw-future/submission", url.Values{"form_token": {m[1]}, "text": {"answer"}}.Encode()), "out of date") {
			refused++
		}
	}
	if refused != 0 || len(gw.bodies) != rounds {
		t.Errorf("%d of %d hand-ins were refused as out of date, %d reached the backend", refused, rounds, len(gw.bodies))
	}
}
