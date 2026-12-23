export PATH := $(PATH):$(HOME)/sdk/go1.26.6/bin:$(HOME)/go/bin:/usr/local/go/bin:/opt/homebrew/bin:/opt/local/bin:/usr/local/bin

.PHONY: all build tidy lint identity-keys service-keys openapi-gen openapi-check clean docker-up docker-down build-images migrate-create test test-auth test-tenant test-academic test-assessment test-notification test-finance test-asset test-billing test-gateway test-bench run dev generate check verify

GOLANGCI_LINT_VERSION = v2.15.0

SERVICES = api-gateway auth-service tenant-service academic-service member-service assessment-service notification-service finance-service asset-service billing-service
.PHONY: all build tidy lint identity-keys service-keys openapi-gen openapi-check clean docker-up docker-down build-images migrate-create test test-auth test-tenant test-academic test-assessment test-notification test-finance test-asset test-payroll test-gateway test-bench run dev generate check verify

GOLANGCI_LINT_VERSION = v2.15.0

SERVICES = api-gateway auth-service tenant-service academic-service member-service assessment-service notification-service finance-service asset-service payroll-service

all: openapi-gen tidy build

# swag must be the version go.mod pins (CI installs exactly that one); a different swag can
# render the specs differently, which openapi-check would then report as drift.
SWAG ?= swag
OPENAPI_OUT ?= api/openapi

openapi-gen:
	@echo "==> Generating OpenAPI / Swagger specifications via Swag library..."
	@mkdir -p $(OPENAPI_OUT)/services/auth $(OPENAPI_OUT)/services/tenant $(OPENAPI_OUT)/services/academic $(OPENAPI_OUT)/services/member $(OPENAPI_OUT)/services/assessment $(OPENAPI_OUT)/services/notification $(OPENAPI_OUT)/services/finance $(OPENAPI_OUT)/services/asset $(OPENAPI_OUT)/services/billing $(OPENAPI_OUT)/services/payroll
	$(SWAG) init -g main.go -d cmd/api-gateway,internal/gateway,internal/asset,internal/auth/handler,internal/auth/service,internal/auth/domain,pkg/rbac,internal/tenant/handler,internal/tenant/service,internal/tenant/domain,internal/platform/handler,internal/platform/service,internal/platform/domain,internal/billing/handler,internal/billing/service,internal/billing/domain,internal/academic/handler,internal/academic/service,internal/academic/domain,internal/member,internal/payroll,internal/assessment,internal/notification,internal/finance,pkg/health,pkg/response,pkg/storage -o $(OPENAPI_OUT) --tags "!internal"
	$(SWAG) init -g main.go -d cmd/auth-service,internal/auth/handler,internal/auth/service,internal/auth/domain,pkg/rbac,pkg/response -o $(OPENAPI_OUT)/services/auth --instanceName auth
	$(SWAG) init -g main.go -d cmd/tenant-service,internal/tenant/handler,internal/tenant/service,internal/tenant/domain,internal/platform/handler,internal/platform/service,internal/platform/domain,pkg/response -o $(OPENAPI_OUT)/services/tenant --instanceName tenant
	$(SWAG) init -g main.go -d cmd/academic-service,internal/academic/handler,internal/academic/service,internal/academic/domain,pkg/response -o $(OPENAPI_OUT)/services/academic --instanceName academic
	$(SWAG) init -g main.go -d cmd/member-service,internal/member,pkg/response -o $(OPENAPI_OUT)/services/member --instanceName member
	$(SWAG) init -g main.go -d cmd/assessment-service,internal/assessment,pkg/response -o $(OPENAPI_OUT)/services/assessment --instanceName assessment
	$(SWAG) init -g main.go -d cmd/notification-service,internal/notification,pkg/response -o $(OPENAPI_OUT)/services/notification --instanceName notification
	$(SWAG) init -g main.go -d cmd/finance-service,internal/finance,pkg/response -o $(OPENAPI_OUT)/services/finance --instanceName finance
	$(SWAG) init -g main.go -d cmd/asset-service,internal/asset,pkg/response,pkg/storage -o $(OPENAPI_OUT)/services/asset --instanceName asset
	$(SWAG) init -g main.go -d cmd/billing-service,internal/billing/handler,internal/billing/service,internal/billing/domain,pkg/response -o $(OPENAPI_OUT)/services/billing --instanceName billing
	$(SWAG) init -g main.go -d cmd/payroll-service,internal/payroll,pkg/response -o $(OPENAPI_OUT)/services/payroll --instanceName payroll
	@echo "==> All OpenAPI specifications generated successfully in $(OPENAPI_OUT)/"

# Drift guard: regenerates every spec into a temp dir and fails if api/openapi differs, so a
# handler annotation changed without `make openapi-gen` cannot merge. The temp dir keeps the
# api/openapi base names, so the generated docs.go package names match. Not part of `make check`:
# it needs swag installed (CI installs the go.mod version in its own job).
openapi-check:
	@tmp="$$(mktemp -d)" && [ -n "$$tmp" ] && [ -d "$$tmp" ] || exit 1; \
	trap 'if [ -n "$$tmp" ]; then rm -rf "$$tmp"; fi' EXIT; \
	$(MAKE) --no-print-directory openapi-gen OPENAPI_OUT="$$tmp/api/openapi" >"$$tmp/gen.log" 2>&1 || { cat "$$tmp/gen.log"; exit 1; }; \
	if diff -r -x index.html -x spec_test.go -x gen.log api/openapi "$$tmp/api/openapi"; then \
		echo "==> api/openapi matches the handler annotations"; \
	else \
		echo "==> api/openapi is out of date: run make openapi-gen and commit the result"; exit 1; \
	fi

lint:
	@echo "==> Running golangci-lint..."
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...

identity-keys:
	@go run ./cmd/identity-keygen

service-keys:
	@go run ./cmd/service-keygen

tidy:
	@echo "==> Resolving and downloading Go dependencies..."
	go mod tidy

build: tidy openapi-gen
	@echo "==> Building all Go microservices binaries..."
	@mkdir -p bin
	@for service in $(SERVICES); do \
		echo "Building $$service..."; \
		go build -o bin/$$service ./cmd/$$service; \
	done
	@echo "==> All binaries built successfully in ./bin"

build-images:
	@echo "==> Building individual Docker images for all services..."
	docker build -t skool/api-gateway:latest -f build/package/Dockerfile.gateway .
	docker build -t skool/auth-service:latest -f build/package/Dockerfile.auth .
	docker build -t skool/tenant-service:latest -f build/package/Dockerfile.tenant .
	docker build -t skool/academic-service:latest -f build/package/Dockerfile.academic .
	docker build -t skool/member-service:latest -f build/package/Dockerfile.member .
	docker build -t skool/assessment-service:latest -f build/package/Dockerfile.assessment .
	docker build -t skool/notification-service:latest -f build/package/Dockerfile.notification .
	docker build -t skool/finance-service:latest -f build/package/Dockerfile.finance .
	docker build -t skool/asset-service:latest -f build/package/Dockerfile.asset .
	docker build -t skool/billing-service:latest -f build/package/Dockerfile.billing .
	docker build -t skool/payroll-service:latest -f build/package/Dockerfile.payroll .
	@echo "==> All Docker images built successfully."

docker-up:
	@echo "==> Starting local cluster (Zitadel, Postgres, NATS, and Go services)..."
	docker-compose -f deployments/docker-compose.yml up -d

docker-down:
	@echo "==> Stopping local cluster..."
	docker-compose -f deployments/docker-compose.yml down

# Generate a new sequential migration pair (*.up.sql and *.down.sql)
# Usage: make migrate-create service=tenant name=create_billing_table
migrate-create:
	@if [ -z "$(name)" ]; then \
		echo "Error: 'name' is required. Example: make migrate-create service=tenant name=create_billing_table"; \
		exit 1; \
	fi
	@target_dir="migrations/$${service:-tenant}"; \
	mkdir -p $$target_dir; \
	if command -v migrate > /dev/null 2>&1; then \
		migrate create -ext sql -dir $$target_dir -digits 6 -seq $(name); \
	else \
		go run -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest create -ext sql -dir $$target_dir -digits 6 -seq $(name); \
	fi

# Run all microservices concurrently in development mode with Ctrl+C trap
run: build
	@echo "==> Starting all Skool Go Microservices locally..."
	@echo "API Gateway Swagger Docs: http://localhost:8000/docs"
	@echo "Press Ctrl+C to stop all services."
	@( \
		trap 'kill 0' SIGINT SIGTERM EXIT; \
		./bin/api-gateway & \
		./bin/auth-service & \
		./bin/tenant-service & \
		./bin/academic-service & \
		./bin/member-service & \
		./bin/assessment-service & \
		./bin/notification-service & \
		./bin/finance-service & \
		./bin/asset-service & \
		./bin/billing-service & \
		./bin/payroll-service & \
		wait \
	)

# Individual service run targets for focused development
run-gateway:
	go run ./cmd/api-gateway

run-auth:
	go run ./cmd/auth-service

run-tenant:
	go run ./cmd/tenant-service

run-academic:
	go run ./cmd/academic-service

run-member:
	go run ./cmd/member-service

run-assessment:
	go run ./cmd/assessment-service

run-notification:
	go run ./cmd/notification-service

run-finance:
	go run ./cmd/finance-service

run-asset:
	go run ./cmd/asset-service

run-billing:
	go run ./cmd/billing-service
run-payroll:
	go run ./cmd/payroll-service

# Testing Targets
test:
	@if [ -n "$(pkg)" ] && [ -n "$(run)" ]; then \
		echo "==> Running test '$(run)' in $(pkg)..."; \
		go test -v -race -run $(run) $(pkg) | grep -v '^\?'; \
	elif [ -n "$(pkg)" ]; then \
		echo "==> Running tests in $(pkg)..."; \
		go test -v -race $(pkg) | grep -v '^\?'; \
	elif [ -n "$(run)" ]; then \
		echo "==> Running tests matching '$(run)'..."; \
		go test -v -race -run $(run) ./... | grep -v '^\?'; \
	else \
		echo "==> Running all test suites with race detection..."; \
		go test -v -race ./... | grep -v '^\?'; \
	fi

test-auth:
	@echo "==> Running Auth & Identity Service tests..."
	@go test -v -race ./internal/auth/... | grep -v '^\?'

test-tenant:
	@echo "==> Running Tenant & Platform Management tests..."
	@go test -v -race ./internal/tenant/... ./internal/platform/... | grep -v '^\?'

test-billing:
	@echo "==> Running Billing Service tests..."
	go test -v -race ./internal/billing/... ./pkg/billingclient/... ./migrations/billing/... | grep -v '^\?'

test-academic:
	@echo "==> Running Academic Service tests..."
	go test -v -race ./internal/academic/... | grep -v '^\?'

test-member:
	@echo "==> Running Member & Admissions tests..."
	go test -v -race ./internal/member/... | grep -v '^\?'

test-assessment:
	@echo "==> Running Assessment & Attendance tests..."
	go test -v -race ./internal/assessment/... | grep -v '^\?'

test-notification:
	@echo "==> Running Notification Service tests..."
	go test -v -race ./internal/notification/... | grep -v '^\?'

test-finance:
	@echo "==> Running Finance & Fees Service tests..."
	go test -v -race ./internal/finance/... | grep -v '^\?'

test-gateway:
	@echo "==> Running API Gateway tests..."
	go test -v -race ./internal/gateway/... | grep -v '^\?'

test-asset:
	@echo "==> Running Asset Service tests..."
	go test -v -race ./internal/asset/... | grep -v '^\?'

test-payroll:
	@echo "==> Running Payroll Service tests..."
	go test -v -race ./internal/payroll/... | grep -v '^\?'

test-e2e:
	@echo "==> Running Playwright Browser End-to-End Test Suite..."
	@cd tests/e2e && yarn playwright test

test-e2e-ui:
	@echo "==> Opening Playwright Interactive Test Runner UI..."
	@cd tests/e2e && yarn playwright test --ui

test-bench:
	@echo "==> Running memory & CPU allocation benchmarks..."
	go test -bench=. -benchmem ./... | grep -v '^\?'

clean:
	@rm -rf bin/

# ---------------------------------------------------------------------------
# AI factory gates (.factory/). Mirror the CI jobs in .github/workflows/ci.yml.
# generate: templ views + Tailwind CSS for client/web.
# check:    generate + gofmt + go vet + golangci-lint + race unit tests (-short), both Go modules.
# verify:   check + the full race suite with integration tests required (needs Docker).
# ---------------------------------------------------------------------------
GOLANGCI_LINT = go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

generate:
	$(MAKE) -C client/web vendor templ tailwind

check: generate
	@echo "==> gofmt"
	@out="$$(gofmt -l pkg internal cmd)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	@out="$$(cd client/web && find . -name node_modules -prune -o -name '*.go' ! -name '*_templ.go' -print | xargs gofmt -l)"; if [ -n "$$out" ]; then echo "gofmt needed in client/web (run gofmt -w on these):"; echo "$$out"; exit 1; fi
	@echo "==> go vet"
	go vet ./...
	cd client/web && go vet ./...
	@echo "==> golangci-lint"
	$(GOLANGCI_LINT) run ./...
	cd client/web && $(GOLANGCI_LINT) run --config ../../.golangci.yml ./...
	@echo "==> go test -race -short"
	go test -race -short -count=1 ./...
	cd client/web && go test -race -short -count=1 ./...

# Integration packages each start their own Postgres container, and several hammer it with stress
# tests that have wall-clock limits. With go test's default -p (one package per host CPU) a laptop
# runs that many containers and -race binaries at once; container starts and those limits fail once
# another worktree tests too. Half the Docker VM's CPUs (host CPUs without Docker) keeps the run
# about as fast, as the slowest package sets its length. Override with VERIFY_PARALLEL=n.
VERIFY_PARALLEL ?= $(shell n=$$(docker info --format '{{.NCPU}}' 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4); echo $$(( n > 3 ? n / 2 : 2 )))

verify: check
	@echo "==> go test -race (integration required, -p $(VERIFY_PARALLEL))"
	REQUIRE_INTEGRATION_TESTS=true go test -race -count=1 -timeout 15m -p $(VERIFY_PARALLEL) ./...
	cd client/web && go test -race -count=1 -timeout 10m -p $(VERIFY_PARALLEL) ./...
