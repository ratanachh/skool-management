package deployments_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// serviceRef matches a downstream endpoint a service dials, such as
// cfg.Services.MemberService.TargetURL(...). The captured name maps to the
// <TARGET>_SERVICE_HOST variable pkg/config binds for that endpoint.
var serviceRef = regexp.MustCompile(`\.Services\.([A-Z][A-Za-z]*)Service\.TargetURL\(`)

// hostVar matches the downstream host variables pkg/config binds.
var hostVar = regexp.MustCompile(`^([A-Z]+)_SERVICE_HOST$`)

type composeFile struct {
	Services map[string]struct {
		Environment map[string]string `yaml:"environment"`
	} `yaml:"services"`
}

// TestComposeServiceHosts fails when a Go service in docker-compose.yml dials a
// downstream service whose <TARGET>_SERVICE_HOST is not set to that compose
// service's name. pkg/config defaults every host to 127.0.0.1, which inside a
// container is the caller's own loopback. It also fails on host variables a
// service sets but never uses.
func TestComposeServiceHosts(t *testing.T) {
	raw, err := os.ReadFile("docker-compose.yml")
	if err != nil {
		t.Fatalf("read docker-compose.yml: %v", err)
	}
	var compose composeFile
	if err := yaml.Unmarshal(raw, &compose); err != nil {
		t.Fatalf("parse docker-compose.yml: %v", err)
	}

	names := make([]string, 0, len(compose.Services))
	for name := range compose.Services {
		names = append(names, name)
	}
	sort.Strings(names)

	checked := 0
	for _, name := range names {
		if _, err := os.Stat(filepath.Join("..", "cmd", name, "main.go")); err != nil {
			continue // not a Go service of this module (postgres, zitadel, ...)
		}
		checked++
		env := compose.Services[name].Environment
		t.Run(name, func(t *testing.T) {
			used, err := dialedServices(name)
			if err != nil {
				t.Fatalf("scan %s: %v", name, err)
			}
			for target := range used {
				key := strings.ToUpper(strings.ReplaceAll(target, "-", "_")) + "_HOST"
				if _, ok := compose.Services[target]; !ok {
					t.Errorf("%s dials %s, which is not a compose service", name, target)
					continue
				}
				if got := env[key]; got != target {
					t.Errorf("%s dials %s but sets %s=%q; want %q", name, target, key, got, target)
				}
			}
			for key := range env {
				m := hostVar.FindStringSubmatch(key)
				if m == nil {
					continue
				}
				target := strings.ToLower(m[1]) + "-service"
				if !used[target] {
					t.Errorf("%s sets %s but never dials %s", name, key, target)
				}
			}
		})
	}
	if checked == 0 {
		t.Fatal("no Go services found in docker-compose.yml")
	}
}

// dialedServices returns the compose names of the downstream services the
// binary cmd/<name> dials, found by scanning the non-test sources of every
// package of this module it links. pkg/config is skipped: it declares the
// endpoints but dials none.
func dialedServices(name string) (map[string]bool, error) {
	cmd := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.Dir}}|{{join .GoFiles \",\"}}{{end}}", "./cmd/"+name)
	cmd.Dir = ".."
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	root, err := filepath.Abs("..")
	if err != nil {
		return nil, fmt.Errorf("module root: %w", err)
	}

	used := map[string]bool{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		dir, files, ok := strings.Cut(line, "|")
		if !ok || files == "" || !strings.HasPrefix(dir, root+string(filepath.Separator)) {
			continue // a dependency outside this module
		}
		if dir == filepath.Join(root, "pkg", "config") {
			continue
		}
		for f := range strings.SplitSeq(files, ",") {
			src, err := os.ReadFile(filepath.Join(dir, f))
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", f, err)
			}
			for _, m := range serviceRef.FindAllStringSubmatch(string(src), -1) {
				used[strings.ToLower(m[1])+"-service"] = true
			}
		}
	}
	return used, nil
}
