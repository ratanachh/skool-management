package service

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

var ErrDocNotFound = errors.New("documentation asset not found")

// DocsService locates the Swagger UI page and generated OpenAPI specs on disk. The search paths
// cover running from the repo root or from a cmd/ sub-directory.
type DocsService struct{}

func NewDocsService() *DocsService { return &DocsService{} }

// DocsHTML returns the Swagger UI index page.
func (s *DocsService) DocsHTML() ([]byte, error) {
	return readFirst([]string{
		"./api/openapi/index.html",
		"../api/openapi/index.html",
		"../../api/openapi/index.html",
	})
}

// OpenAPISpec returns the unified spec for ""/"all"/"swagger"/"openapi", otherwise the per-service
// spec (e.g. "auth", "member"). A ".json" suffix is tolerated.
func (s *DocsService) OpenAPISpec(service string) ([]byte, error) {
	service = strings.TrimSuffix(service, ".json")
	var candidates []string
	if service == "" || service == "all" || service == "swagger" || service == "openapi" {
		candidates = []string{
			"./api/openapi/swagger.json",
			"../api/openapi/swagger.json",
			"../../api/openapi/swagger.json",
		}
	} else {
		candidates = []string{
			fmt.Sprintf("./api/openapi/services/%s/%s_swagger.json", service, service),
			fmt.Sprintf("../api/openapi/services/%s/%s_swagger.json", service, service),
			fmt.Sprintf("../../api/openapi/services/%s/%s_swagger.json", service, service),
			fmt.Sprintf("./api/openapi/services/%s/swagger.json", service),
			fmt.Sprintf("../api/openapi/services/%s/swagger.json", service),
		}
	}
	data, err := readFirst(candidates)
	if err != nil {
		return nil, fmt.Errorf("openapi specification for %q: %w", service, err)
	}
	return data, nil
}

func readFirst(paths []string) ([]byte, error) {
	for _, p := range paths {
		if data, err := os.ReadFile(p); err == nil {
			return data, nil
		}
	}
	return nil, ErrDocNotFound
}
