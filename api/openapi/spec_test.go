package openapi_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/api/openapi"
)

// The gateway never forwards /internal routes (they are service-to-service only, see
// pkg/servicetoken), so its spec must not advertise them. `make openapi-gen` excludes them by
// generating the gateway spec with --tags "!internal"; internal endpoints must carry
// `@Tags internal`.
func TestGatewaySpecHasNoInternalEndpoints(t *testing.T) {
	raw, err := os.ReadFile("swagger.json")
	if err != nil {
		t.Fatal(err)
	}
	specs := map[string]string{"swagger.json": string(raw), "docs.go (served)": openapi.SwaggerInfo.ReadDoc()}
	for name, doc := range specs {
		var spec struct {
			Paths map[string]map[string]struct {
				Tags []string `json:"tags"`
			} `json:"paths"`
		}
		if err := json.Unmarshal([]byte(doc), &spec); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(spec.Paths) == 0 {
			t.Fatalf("%s has no paths", name)
		}
		for path, methods := range spec.Paths {
			if strings.HasPrefix(path, "/internal") {
				t.Errorf("%s lists %s, which the gateway never routes", name, path)
			}
			for method, op := range methods {
				for _, tag := range op.Tags {
					if tag == "internal" {
						t.Errorf("%s lists internal-tagged %s %s", name, strings.ToUpper(method), path)
					}
				}
			}
		}
	}
}
