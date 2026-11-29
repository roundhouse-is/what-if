.DEFAULT_GOAL := help

.PHONY: build clean check check/race docs/check docs/render fmt fmt/check help image image/omni lint site/brand site/build site/clean site/serve test test/oauth test/race tidy/check vet

MODULE     := github.com/roundhouse-is/what-if
VERSION    := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE       := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS    := -s -w -X $(MODULE)/internal/version.Version=$(VERSION) -X $(MODULE)/internal/version.Commit=$(COMMIT) -X $(MODULE)/internal/version.Date=$(DATE)

PODMAN     ?= podman
GO_IMAGE   ?= docker.io/library/golang:1.26
OKF_IMAGE  ?= ghcr.io/abn/okf-wiki:latest
PLAYWRIGHT_IMAGE ?= mcr.microsoft.com/playwright:v1.65.0-noble
IMAGE          ?= localhost/what-if:dev
IMAGE_OMNI     ?= localhost/what-if:dev-omni
KEYCLOAK_IMAGE ?= quay.io/keycloak/keycloak:26.8.2
OAUTH_PORT     ?= 18080
SITE_PORT      ?= 8791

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
	$(GO) vet -tags=integration ./...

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

test/oauth: ## Run OAuth 2.1 integration tests against a standalone Keycloak container
	@set -eu; \
	cid=$$($(PODMAN) run -d --memory=1536m --memory-swap=1536m --cpus=2 --pids-limit=512 \
		--security-opt label=disable \
		-p 127.0.0.1:$(OAUTH_PORT):8080 \
		-e KC_BOOTSTRAP_ADMIN_USERNAME=admin \
		-e KC_BOOTSTRAP_ADMIN_PASSWORD=admin \
		-e JAVA_OPTS_APPEND="-Xms256m -Xmx512m" \
		-v "$(CURDIR)/internal/mcpserver/testdata:/opt/keycloak/data/import:ro" \
		$(KEYCLOAK_IMAGE) start-dev --import-realm); \
	cleanup() { $(PODMAN) rm -f "$$cid" >/dev/null 2>&1 || true; }; \
	trap cleanup EXIT INT TERM; \
	ready=0; \
	for _ in $$(seq 1 90); do \
		if curl -fsS --max-time 2 "http://127.0.0.1:$(OAUTH_PORT)/realms/what-if/.well-known/openid-configuration" >/dev/null 2>&1; then \
			ready=1; \
			break; \
		fi; \
		if ! $(PODMAN) inspect -f '{{.State.Running}}' "$$cid" 2>/dev/null | grep -q true; then \
			break; \
		fi; \
		sleep 1; \
	done; \
	if [ "$$ready" != "1" ]; then \
		echo "error: keycloak did not become ready on port $(OAUTH_PORT)"; \
		$(PODMAN) logs "$$cid" || true; \
		exit 1; \
	fi; \
	if [ -n "$(strip $(HOST_GO))" ]; then \
		CGO_ENABLED=1 WHAT_IF_KEYCLOAK_URL="http://127.0.0.1:$(OAUTH_PORT)" \
			$(HOST_GO) test -tags=integration -race -count=1 -v -run TestKeycloakOAuthIntegration ./internal/mcpserver/...; \
	else \
		mkdir -p .scratch/gocache .scratch/gomodcache; \
		CGO_ENABLED=1 $(PODMAN) run --rm --network=host --memory=4g --memory-swap=4g --cpus=4 --pids-limit=256 \
			-v "$(CURDIR):/src:Z" -w /src \
			-e CGO_ENABLED=1 -e GOCACHE=/src/.scratch/gocache -e GOMODCACHE=/src/.scratch/gomodcache \
			-e WHAT_IF_KEYCLOAK_URL="http://127.0.0.1:$(OAUTH_PORT)" \
			$(GO_IMAGE) go test -tags=integration -race -count=1 -v -run TestKeycloakOAuthIntegration ./internal/mcpserver/...; \
	fi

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
	mkdir -p site/build/render site/build/theme
	cp -r site/theme/. site/build/theme/
	rm site/build/theme/tokens.wiki.css
	cat site/assets/css/tokens.css site/theme/tokens.wiki.css > site/build/theme/assets/tokens.css
	cp -r site/assets/fonts site/build/theme/assets/fonts
	$(PODMAN) run --rm --network=none --user 0:0 --security-opt label=disable \
		-v "$(CURDIR)/docs:/content:ro" \
		-v "$(CURDIR)/site/build/theme:/theme:ro" \
		-v "$(CURDIR)/site/build/render:/out" \
		$(OKF_IMAGE) render --content /content --out /out --theme /theme \
		--base /docs/ --brand "what-if" --brand-sub docs --title "what-if docs" \
		--sections "usage:Using what-if,architecture:Architecture,reference:Reference,adr:Decisions,contribution:Contribution" \
		--nav-links "Website=https://what-if.roundhouse.is/,GitHub=https://github.com/roundhouse-is/what-if,Roundhouse=https://roundhouse.is"

site/build: docs/render ## Assemble landing page and docs into site/dist
	rm -rf site/dist
	mkdir -p site/dist/docs
	cp -r site/build/render/docs/. site/dist/docs/
	cp site/index.html site/404.html site/_headers site/robots.txt site/sitemap.xml site/dist/
	cp site/theme/assets/brand-mark.svg site/theme/assets/favicon.svg site/dist/
	cp site/brand/favicon-32.png site/brand/apple-touch-icon.png site/dist/
	cp -r site/assets site/dist/assets
	chmod -R a+rX site/dist

site/brand: ## Render the PNG icons and social card from site/brand in the Playwright container
	$(PODMAN) run --rm --network=none --security-opt label=disable \
		-v "$(CURDIR)/site:/site" -w /site $(PLAYWRIGHT_IMAGE) sh -ec '\
		chrome=$$(ls -d /ms-playwright/chromium-*/chrome-linux*/chrome | head -n1); \
		shot() { "$$chrome" --headless --no-sandbox --disable-gpu --hide-scrollbars \
			--force-device-scale-factor=1 --window-size="$$1" --screenshot="$$2" "file:///site/brand/$$3"; }; \
		shot 1200,630 assets/img/og.png card.html; \
		shot 32,32 brand/favicon-32.png "icon.html#../theme/assets/favicon.svg"; \
		shot 180,180 brand/apple-touch-icon.png "icon.html#touch-icon.svg"'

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
