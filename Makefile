# LoreFrame local verification targets. No hosted CI; run these before review.
# Go 1.26 and Node 20.19+ (or 22.12+) are required. See README.md.

GO ?= go
NPM ?= npm

.PHONY: help build test vet fmt lint run run-app release clean web-install web-build web-check deps

help: ## Show available targets.
	@grep -E '^[a-z-]+:[^#]*## ' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":[^#]*## "} {printf "  %-12s %s\n", $$1, $$2}'

build: ## Build all packages and the backend binary.
	$(GO) build ./...
	$(GO) build -o loreframe ./cmd/loreframe

test: ## Run Go tests.
	$(GO) test ./...

vet: ## Run go vet.
	$(GO) vet ./...

fmt: ## Check Go formatting (does not rewrite files).
	@test -z "$$(gofmt -l .)" || (echo "unformatted files found; run 'gofmt -w' on them" && gofmt -l . && exit 1)

lint: vet fmt web-check ## Run backend and frontend checks.

run: build ## Run the backend without rebuilding the frontend (Ctrl-C to stop).
	./loreframe

run-app: build web-build ## Build and run the full local app at 127.0.0.1:8080 by default.
	exec ./loreframe

release: web-build ## Build a self-contained binary for the target platform.
	mkdir -p dist
	CGO_ENABLED=0 $(GO) build -trimpath -tags loreframe_embed -o dist/loreframe ./cmd/loreframe

web-install: ## Install frontend dependencies from the lockfile.
	cd web && $(NPM) ci

web-build: web-install ## Build the frontend for production.
	cd web && $(NPM) run build

web-check: web-install ## Type-check the frontend.
	cd web && $(NPM) run check

deps: ## Download Go module dependencies.
	$(GO) mod download

clean: ## Remove build outputs (never deletes the SQLite database file).
	rm -f loreframe dist/loreframe coverage.out
	rm -rf web/dist
