.DEFAULT_GOAL := help

.PHONY: build clean check check/race docs/check docs/render fmt fmt/check help image image/omni lint site/build site/clean site/serve test test/race tidy/check vet

MODULE     := github.com/abn/what-if-mcp
VERSION    := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE       := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS    := -s -w -X $(MODULE)/internal/version.Version=$(VERSION) -X $(MODULE)/internal/version.Commit=$(COMMIT) -X $(MODULE)/internal/version.Date=$(DATE)

PODMAN     ?= podman
GO_IMAGE   ?= docker.io/library/golang:1.26
OKF_IMAGE  ?= ghcr.io/abn/okf-wiki:latest
IMAGE      ?= localhost/what-if:dev
IMAGE_OMNI ?= localhost/what-if:dev-omni
SITE_PORT  ?= 8791

HOST_GO    := $(shell command -v go 2>/dev/null)
HOST_OKF   := $(shell command -v okf 2>/dev/null || ([ -x "$(HOME)/.local/bin/okf" ] && echo "$(HOME)/.local/bin/okf"))

ifeq ($(strip $(HOST_GO)),)
# Bounded rootless container fallback when Go is not installed on the host.
GO_PREP := mkdir -p .scratch/gocache .scratch/gomodcache
GO      := $(PODMAN) run --rm --memory=4g --memory-swap=4g --cpus=4 --pids-limit=256 \
	-v "$(CURDIR):/src:Z" -w /src \
	-e CGO_ENABLED -e GOCACHE=/src/.scratch/gocache -e GOMODCACHE=/src/.scratch/gomodcache \
	$(GO_IMAGE) go
GOFMT   := $(PODMAN) run --rm --memory=2g --memory-swap=2g --cpus=2 \
	-v "$(CURDIR):/src:Z" -w /src $(GO_IMAGE) gofmt
else
GO_PREP := @true
GO      := $(HOST_GO)
GOFMT   := gofmt
endif

GO_SRC     := $(wildcard *.go cmd internal skills)

##@ Build & Quality

build: ## Build the static what-if binary into bin/what-if
	$(GO_PREP)
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/what-if ./cmd/what-if

fmt: ## Format Go source files
	@if [ -n "$(GO_SRC)" ]; then $(GOFMT) -w -s $(GO_SRC); fi

fmt/check: ## Fail if Go source files are not gofmt-formatted
	@if [ -n "$(GO_SRC)" ]; then \
		unformatted="$$($(GOFMT) -l -s $(GO_SRC))"; \
		if [ -n "$$unformatted" ]; then \
			echo "not gofmt-formatted:"; echo "$$unformatted"; exit 1; \
		fi; \
	fi

vet: ## Run go vet
	$(GO_PREP)
	$(GO) vet ./...

tidy/check: ## Fail if go.mod/go.sum are not tidy
	$(GO_PREP)
	$(GO) mod tidy -diff

lint: ## Run golangci-lint if installed on host
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "WARNING: golangci-lint not installed; skipping lint"; \
	fi

test: ## Run fast unit tests (-short)
	$(GO_PREP)
	$(GO) test -short ./...

test/race: ## Run full test suite with race detector
	$(GO_PREP)
	CGO_ENABLED=1 $(GO) test -race ./...

check: fmt/check vet tidy/check test docs/check ## Run format, vet, tidy, fast tests, and OKF validation

check/race: fmt/check vet tidy/check test/race docs/check ## Run format, vet, tidy, race tests, and OKF validation

clean: ## Remove build artifacts and scratch caches
	rm -rf bin/ dist/ coverage.out .scratch/

##@ Documentation & Site

docs/check: ## Validate the OKF v0.2 docs bundle
	@[ -n "$(HOST_OKF)" ] || { echo "error: okf CLI not found in PATH or ~/.local/bin"; exit 1; }
	$(HOST_OKF) validate docs/

docs/render: docs/check ## Render OKF docs with site/theme into site/build/docs
	rm -rf site/build
	mkdir -p site/build
	$(PODMAN) run --rm --network=none --user 0:0 --security-opt label=disable \
		-v "$(CURDIR)/docs:/content:ro" \
		-v "$(CURDIR)/site/theme:/theme:ro" \
		-v "$(CURDIR)/site/build:/out" \
		$(OKF_IMAGE) render --content /content --out /out --theme /theme \
		--base /docs/ --brand "what-if" --brand-sub docs --title "what-if docs" \
		--sections "usage:Using what-if,architecture:Architecture,reference:Reference,adr:Decisions,contribution:Contribution" \
		--nav-links "Website=https://what-if.agync.dev/,GitHub=https://github.com/abn/what-if-mcp"

site/build: docs/render ## Assemble landing page and docs into site/dist
	rm -rf site/dist
	mkdir -p site/dist/docs
	cp -r site/build/docs/. site/dist/docs/
	cp site/index.html site/404.html site/_headers site/robots.txt site/sitemap.xml site/dist/
	cp site/theme/assets/brand-mark.svg site/theme/assets/favicon.svg site/dist/
	cp -r site/assets site/dist/assets
	chmod -R a+rX site/dist

site/serve: site/build ## Serve site/dist locally on 127.0.0.1:$(SITE_PORT)
	python3 -m http.server --directory site/dist --bind 127.0.0.1 $(SITE_PORT)

site/clean: ## Remove generated site build and dist outputs
	rm -rf site/build site/dist

##@ Containers

image: ## Build lightweight scratch runtime image
	$(PODMAN) build -f Containerfile --target runtime \
		--build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE) \
		-t $(IMAGE) .

image/omni: ## Build Alpine + ffmpeg omni runtime image
	$(PODMAN) build -f Containerfile --target omni \
		--build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE) \
		-t $(IMAGE_OMNI) .

##@ Utilities

help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} \
	  /^[a-zA-Z0-9_/-]+:.*?##/ { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 } \
	  /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)
