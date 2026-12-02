package middleware_test

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/valyala/fasthttp"
)

// Every Content-Encoding header counts: the one fiber decodes by is not the one it shows first.
func TestRefuseContentEncoding(t *testing.T) {
	tests := []struct {
		name    string
		headers []string
		refused bool
	}{
		{"none", nil, false},
		{"empty", []string{""}, false},
		{"identity", []string{"identity"}, false},
		{"identity twice", []string{"identity", "identity"}, false},
		{"empty and identity", []string{"", "identity"}, false},
		{"surrounding space", []string{" identity "}, false},
		{"gzip", []string{"gzip"}, true},
		{"x-gzip", []string{"x-gzip"}, true},
		{"deflate", []string{"deflate"}, true},
		{"br", []string{"br"}, true},
		{"brotli", []string{"brotli"}, true},
		{"zstd", []string{"zstd"}, true},
		{"unknown", []string{"unknown"}, true},
		{"upper case", []string{"GZIP"}, true},
		{"identity in another case", []string{"IDENTITY"}, true},
		{"list", []string{"identity, gzip"}, true},
		{"list, gzip first", []string{"gzip, identity"}, true},
		{"list of identity", []string{"identity, identity"}, true},
		{"tab", []string{"\tgzip"}, true},
		{"identity then gzip", []string{"identity", "gzip"}, true},
		{"gzip then identity", []string{"gzip", "identity"}, true},
		{"empty then gzip", []string{"", "gzip"}, true},
		{"gzip then empty", []string{"gzip", ""}, true},
		{"empty then br", []string{"", "br"}, true},
		{"identity then deflate", []string{"identity", "deflate"}, true},
		{"three, last encoded", []string{"identity", "", "gzip"}, true},
		{"three, middle encoded", []string{"identity", "gzip", "identity"}, true},
	}
	for _, name := range []string{"Content-Encoding", "content-encoding", "CONTENT-ENCODING", "cOnTeNt-EnCoDiNg"} {
		for _, tt := range tests {
			t.Run(name+" "+tt.name, func(t *testing.T) {
				reached := false
				app := fiber.New()
				app.Use(middleware.RefuseContentEncoding)
				app.Post("/", func(c *fiber.Ctx) error { reached = true; return c.Send(c.Body()) })
				var raw bytes.Buffer
				raw.WriteString("POST / HTTP/1.1\r\nHost: a\r\nConnection: close\r\nContent-Length: 2\r\n")
				for _, value := range tt.headers {
					raw.WriteString(name + ":" + value + "\r\n")
				}
				raw.WriteString("\r\nhi")
				var ctx fasthttp.RequestCtx
				if err := ctx.Request.Read(bufio.NewReader(&raw)); err != nil {
					t.Fatal(err)
				}
				app.Handler()(&ctx)
				if status := ctx.Response.StatusCode(); (status == http.StatusUnsupportedMediaType) != tt.refused || reached == tt.refused {
					t.Errorf("%d, handler reached: %v", status, reached)
				}
				if want := `{"success":false,"error":"Compressed requests are not supported"}`; tt.refused && string(ctx.Response.Body()) != want {
					t.Errorf("answered %s", ctx.Response.Body())
				}
			})
		}
	}
}

// Nothing is unpacked, measured by what the request allocates.
func TestRefuseContentEncoding_AllocatesNothingForTheContent(t *testing.T) {
	var zipped, deflated bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write(make([]byte, 16<<20))
	_ = zw.Close()
	fw, _ := flate.NewWriter(&deflated, flate.BestCompression)
	_, _ = fw.Write(make([]byte, 16<<20))
	_ = fw.Close()
	app := fiber.New()
	app.Use(middleware.RefuseContentEncoding)
	app.Post("/", func(c *fiber.Ctx) error {
		_ = c.FormValue("a")
		return c.SendString(fmt.Sprint(len(c.Body())))
	})
	for encoding, body := range map[string][]byte{"gzip": zipped.Bytes(), "deflate": deflated.Bytes()} {
		for _, first := range []string{"", "identity"} {
			for _, contentType := range []string{"application/json", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
				head := fmt.Sprintf("POST / HTTP/1.1\r\nHost: a\r\nContent-Type: %s\r\nContent-Encoding: %s\r\nContent-Encoding: %s\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n", contentType, first, encoding, len(body))
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				var ctx fasthttp.RequestCtx
				if err := ctx.Request.Read(bufio.NewReader(bytes.NewReader(append(append([]byte(head), body...), "\r\n0\r\n\r\n"...)))); err != nil {
					t.Fatal(err)
				}
				app.Handler()(&ctx)
				runtime.ReadMemStats(&after)
				if status, used := ctx.Response.StatusCode(), after.TotalAlloc-before.TotalAlloc; status != http.StatusUnsupportedMediaType || used > 2<<20 {
					t.Errorf("%s after %q, %s: %d, %d bytes allocated", encoding, first, contentType, status, used)
				}
			}
		}
	}
}

// readRequest reads a request as an app that parses no form early does.
func readRequest(t *testing.T, req *fasthttp.Request, raw string) {
	t.Helper()
	r := bufio.NewReader(strings.NewReader(raw))
	if err := req.Header.Read(r); err != nil {
		t.Fatal(err)
	}
	if err := req.ContinueReadBody(r, 0, false); err != nil {
		t.Fatal(err)
	}
}

// askJSON sends a raw request to an app with RequireJSON in front, and reports the status and whether the
// handler was reached.
func askJSON(t *testing.T, check fiber.Handler, raw string) (int, bool) {
	t.Helper()
	reached := false
	app := fiber.New(fiber.Config{DisablePreParseMultipartForm: true})
	app.Use(check)
	app.All("/*", func(c *fiber.Ctx) error { reached = true; return nil })
	var ctx fasthttp.RequestCtx
	readRequest(t, &ctx.Request, raw)
	app.Handler()(&ctx)
	return ctx.Response.StatusCode(), reached
}

func TestRequireJSON_ByContentType(t *testing.T) {
	tests := []struct {
		name  string
		types []string
		want  int
	}{
		{"json", []string{"application/json"}, 200},
		{"parameters", []string{"application/json; charset=utf-8"}, 200},
		{"broken parameters", []string{"application/json;"}, 200},
		{"case", []string{"Application/JSON"}, 200},
		{"spaces", []string{"  application/json ; x=y"}, 200},
		{"multipart parameter", []string{"application/json; boundary=x"}, 200},
		{"missing", nil, 415},
		{"empty", []string{""}, 415},
		{"only a parameter", []string{"; application/json"}, 415},
		{"suffix", []string{"application/problem+json"}, 415},
		{"longer name", []string{"application/jsonx"}, 415},
		{"list", []string{"application/json, text/plain"}, 415},
		{"form", []string{"application/x-www-form-urlencoded"}, 415},
		{"form, case", []string{"Application/X-WWW-Form-Urlencoded"}, 415},
		{"form, longer name", []string{"application/x-www-form-urlencodedx"}, 415},
		{"form naming json", []string{"application/x-www-form-urlencoded; x=application/json"}, 415},
		{"multipart", []string{"multipart/form-data; boundary=x"}, 415},
		{"xml", []string{"application/xml"}, 415},
		{"text xml", []string{"text/xml"}, 415},
		{"text", []string{"text/plain"}, 415},
		// fasthttp keeps the last one, and so does everything that reads it.
		{"two, json last", []string{"application/x-www-form-urlencoded", "application/json"}, 200},
		{"two, form last", []string{"application/json", "application/x-www-form-urlencoded"}, 415},
	}
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "GET"} {
		for _, chunked := range []bool{false, true} {
			for _, tt := range tests {
				t.Run(fmt.Sprintf("%s %s chunked %v", method, tt.name, chunked), func(t *testing.T) {
					raw := method + " /x HTTP/1.1\r\nHost: a\r\n"
					for _, v := range tt.types {
						raw += "Content-Type: " + v + "\r\n"
					}
					if chunked {
						raw += "Transfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n"
					} else {
						raw += "Content-Length: 2\r\n\r\n{}"
					}
					for name, check := range map[string]fiber.Handler{"service": middleware.RequireJSON(nil), "gateway": middleware.RequireGatewayJSON(nil)} {
						if status, reached := askJSON(t, check, raw); status != tt.want || reached != (tt.want == 200) {
							t.Errorf("%s: %d, reached %v, want %d", name, status, reached, tt.want)
						}
					}
				})
			}
		}
	}
	for _, raw := range []string{"GET /x HTTP/1.1\r\nHost: a\r\n\r\n", "DELETE /x HTTP/1.1\r\nHost: a\r\n\r\n", "POST /x HTTP/1.1\r\nHost: a\r\nContent-Length: 0\r\n\r\n",
		"POST /x HTTP/1.1\r\nHost: a\r\nContent-Type: text/plain\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n"} {
		if status, reached := askJSON(t, middleware.RequireJSON(nil), raw); status != 200 || !reached {
			t.Errorf("no body: %d for %q", status, raw)
		}
	}
}

func jsonRequest(path string, body string) string {
	return fmt.Sprintf("POST %s HTTP/1.1\r\nHost: a\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", path, len(body), body)
}

func TestRequireJSON_BoundsTheNumberOfValues(t *testing.T) {
	for _, token := range []string{",", "{", "["} {
		for n, want := range map[int]int{20000: 200, 20001: 413} {
			for name, body := range map[string]string{"bare": strings.Repeat(token, n), "in a string": `"` + strings.Repeat(token, n) + `"`} {
				for at, check := range map[string]fiber.Handler{"service": middleware.RequireJSON(nil), "gateway": middleware.RequireGatewayJSON(nil)} {
					if status, reached := askJSON(t, check, jsonRequest("/api/v1/students", body)); status != want || reached != (want == 200) {
						t.Errorf("%d of %q, %s, %s: %d", n, token, name, at, status)
					}
				}
			}
		}
	}
	if status, _ := askJSON(t, middleware.RequireJSON(nil), jsonRequest("/x", strings.Repeat("{[,", 6667))); status != 413 {
		t.Errorf("the three together: %d", status)
	}
}

func TestRequireGatewayJSON_BoundsPublicRoutes(t *testing.T) {
	var paths []string
	for _, p := range middleware.PublicRoutes {
		paths = append(paths, p, p+"/below")
	}
	for _, path := range paths {
		for _, tt := range []struct {
			body string
			want int
		}{
			{strings.Repeat(" ", 16<<10), 200}, {strings.Repeat(" ", 16<<10+1), 413},
			{strings.Repeat(",", 200), 200}, {strings.Repeat("{", 100) + strings.Repeat("[", 101), 413},
		} {
			status, reached := askJSON(t, middleware.RequireGatewayJSON(nil), jsonRequest(path, tt.body))
			if status != tt.want || reached != (tt.want == 200) {
				t.Errorf("%s with %d bytes: %d, want %d", path, len(tt.body), status, tt.want)
			}
		}
	}
	// Elsewhere, and at the services, the larger limits apply.
	body := strings.Repeat(",", 19000)
	for _, path := range []string{"/api/v1/students", "/api/v1/AUTH/login", "/api/v1/auth/loginx"} {
		if status, _ := askJSON(t, middleware.RequireGatewayJSON(nil), jsonRequest(path, body)); status != 200 {
			t.Errorf("%s: %d", path, status)
		}
	}
	if status, _ := askJSON(t, middleware.RequireJSON(nil), jsonRequest("/api/v1/auth/login", body)); status != 200 {
		t.Errorf("a service: %d", status)
	}
}

func TestRequireJSON_MultipartOnlyWhereSaid(t *testing.T) {
	check := middleware.RequireGatewayJSON(func(c *fiber.Ctx) bool { return c.Path() == "/upload" })
	for path, want := range map[string]int{"/upload": 200, "/upload/x": 415, "/x": 415} {
		// Far more of the counted bytes than JSON may have.
		body := "--x\r\nContent-Disposition: form-data; name=\"a\"\r\n\r\n" + strings.Repeat(",{[", 30000) + "\r\n--x--\r\n"
		raw := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: a\r\nContent-Type: multipart/form-data; boundary=x\r\nContent-Length: %d\r\n\r\n%s", path, len(body), body)
		if status, _ := askJSON(t, check, raw); status != want {
			t.Errorf("%s: %d, want %d", path, status, want)
		}
	}
	for _, contentType := range []string{"application/json", "application/x-www-form-urlencoded", "", "multipart/form-datax"} {
		raw := "POST /upload HTTP/1.1\r\nHost: a\r\nContent-Type: " + contentType + "\r\nContent-Length: 2\r\n\r\n{}"
		if status, _ := askJSON(t, check, raw); status != 415 {
			t.Errorf("the upload with %q: %d", contentType, status)
		}
	}
}

// A form of many small fields is refused before it is parsed, measured by what the request allocates.
func TestRequireJSON_AllocatesNothingForFields(t *testing.T) {
	app := fiber.New(fiber.Config{DisablePreParseMultipartForm: true})
	app.Use(middleware.RequireJSON(nil))
	app.Post("/", func(c *fiber.Ctx) error { _ = c.FormValue("z"); return nil })
	for _, contentType := range []string{"application/x-www-form-urlencoded", "application/x-www-form-urlencodedx", "multipart/form-data; boundary=x", "application/xml"} {
		body := strings.Repeat("a&", 512<<10)
		if strings.HasPrefix(contentType, "multipart/") {
			body = strings.Repeat("--x\r\nContent-Disposition: form-data; name=\"a\"\r\n\r\n\r\n", 900) + "--x--\r\n"
		}
		var ctx fasthttp.RequestCtx
		readRequest(t, &ctx.Request, fmt.Sprintf("POST / HTTP/1.1\r\nHost: a\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", contentType, len(body), body))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		app.Handler()(&ctx)
		runtime.ReadMemStats(&after)
		if used := after.TotalAlloc - before.TotalAlloc; ctx.Response.StatusCode() != 415 || used > 256<<10 {
			t.Errorf("%s: %d, %d bytes allocated", contentType, ctx.Response.StatusCode(), used)
		}
	}
}
