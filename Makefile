# Build static sdf and sdf-server binaries. CGO is off so the SQLite driver stays pure Go.
BINARY ?= sdf
SERVER_BINARY ?= sdf-server

# staticcheck 2026.2.2. CI installs that GitHub release and checks its sha256;
# this target runs the same release as a module.
STATICCHECK_MODULE := honnef.co/go/tools/cmd/staticcheck@v0.8.2

.PHONY: build test vet vuln clean fmt-check staticcheck race e2e bench-concurrency docs docs-serve diagrams diagrams-check pricing-audit

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BINARY) ./cmd/sdf
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(SERVER_BINARY) ./cmd/sdf-server

test:
	go test ./...

vet:
	go vet ./...

fmt-check:
	@files=$$(gofmt -l .); \
	if [ -n "$$files" ]; then \
		echo "gofmt -l:"; \
		echo "$$files"; \
		exit 1; \
	fi

staticcheck:
	go run $(STATICCHECK_MODULE) -tags e2e ./...

pricing-audit:
	go run ./tools/pricingaudit -format text

race:
	go test -race ./...

# Local concurrency measurement. Does not change the collector.
# Default matrix: N=4,8,16,32,64,128 and the in-process commit section.
bench-concurrency:
	CGO_ENABLED=0 go run ./bench/concurrency -duration 3s

# Post-merge check. Builds both static binaries, then receives tests/samples.
# ./sdf is the HTTP path. ./sdf-server is gRPC and the UI.
e2e: build
	SDF_BIN=$(abspath $(BINARY)) SDF_SERVER_BIN=$(abspath $(SERVER_BINARY)) go test -tags e2e -count=1 -timeout 5m ./tests/e2e

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...

clean:
	rm -f $(BINARY) $(SERVER_BINARY)
	rm -rf site .mkdocs-gen

# Documentation site (MkDocs Material). Requires:
#   python3 -m venv .venv-docs && .venv-docs/bin/pip install -r requirements-docs.txt
MKDOCS ?= $(shell if [ -x .venv-docs/bin/mkdocs ]; then echo .venv-docs/bin/mkdocs; else echo mkdocs; fi)

docs:
	NO_MKDOCS_2_WARNING=1 $(MKDOCS) build --strict

docs-serve:
	NO_MKDOCS_2_WARNING=1 $(MKDOCS) serve

# Headless PNG render for docs/diagrams/*.excalidraw (@excalidraw/cli).
# Needs Node 22+ and Chromium (or EXCALIDRAW_BROWSER_PATH). CI uses Linux
# Chromium; commit the PNG that `make diagrams-check` accepts there.
diagrams:
	npm --prefix docs/diagrams ci
	npm --prefix docs/diagrams run render

diagrams-check:
	npm --prefix docs/diagrams ci
	npm --prefix docs/diagrams run check

