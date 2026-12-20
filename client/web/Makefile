.PHONY: all build dev templ tailwind vendor clean kill-dev docker-build docker-run check-390 check-390-checker test-js

# Ensure GOPATH/bin is on PATH so air and templ are found
export PATH := $(shell go env GOPATH)/bin:$(PATH)

TEMPL_VERSION ?= $(shell go list -m -f '{{.Version}}' github.com/a-h/templ 2>/dev/null || echo "v0.3.1100")
TEMPL_BIN ?= $(shell which templ 2>/dev/null || echo "go run github.com/a-h/templ/cmd/templ@$(TEMPL_VERSION)")

all: build

build: vendor templ tailwind
	go build -o bin/web ./cmd/web

dev: build
	@echo "Starting development environment..."
	@which air >/dev/null 2>&1 || go install github.com/air-verse/air@latest
	@trap 'kill 0' EXIT INT TERM; \
	npx @tailwindcss/cli -i ./static/css/input.css -o ./static/css/output.css --watch & \
	$(TEMPL_BIN) generate --watch --proxy="http://127.0.0.1:3000" --proxyport="3001" --open-browser=false & \
	air -c .air.toml

templ:
	$(TEMPL_BIN) generate

tailwind:
	npx @tailwindcss/cli -i ./static/css/input.css -o ./static/css/output.css --minify

vendor:
	@if [ ! -d "node_modules" ]; then yarn install; fi
	@mkdir -p ./static/js/vendor
	@mkdir -p ./static/css/vendor
	@cp ./node_modules/htmx.org/dist/htmx.esm.min.js ./static/js/vendor/
	@cp ./node_modules/alpinejs/dist/cdn.min.js ./static/js/vendor/alpine.min.js
	@cp ./node_modules/@andreasnicolaou/toastify/dist/index.umd.min.js ./static/js/vendor/toastify.min.js
	@cp ./node_modules/@andreasnicolaou/toastify/dist/styles.css ./static/css/vendor/toastify.css 

clean:
	rm -rf bin/
	rm -f static/css/output.css
	rm -rf static/css/vendor/
	rm -rf static/js/vendor/
	rm -rf tmp/
	rm -rf node_modules

# 390 px phone check (test/responsive): every page in pages.json, en and km, on demo data
# (MOCK_API=true). Needs Chrome; set CHROME_PATH if it is not in the usual place.
check-390: vendor
	go build -o bin/web ./cmd/web
	WEB_BIN=./bin/web node test/responsive/run.cjs

# Tests of the service worker's push paths and the notification script (also run by go test).
test-js:
	node --test test/pwa/*.test.cjs

# Tests of the checker itself, including a page made deliberately wider than 390 px.
check-390-checker:
	node --test test/responsive/checker.test.cjs

kill-dev:
	@echo "Stopping running dev processes..."
	@pkill -f "air -c .air.toml" || true
	@pkill -f "templ generate --watch" || true
	@pkill -f "@tailwindcss/cli" || true

docker-build:
	docker build -t skool-web:latest .

docker-run:
	docker run -p 3000:3000 skool-web:latest

