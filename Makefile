include .env

.PHONY: help
help: ## Show the help
	@grep -hE '^[A-Za-z0-9_ \-]*?:.*##.*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-30s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## Build the Gotenberg's Docker image (use TARGET=gotenberg-chromium, TARGET=gotenberg-libreoffice or TARGET=gotenberg-slim for variants)
	docker build \
	--target $(TARGET) \
	--build-arg GOTENBERG_VERSION=$(GOTENBERG_VERSION) \
	-t $(DOCKER_REGISTRY)/$(DOCKER_REPOSITORY):$(GOTENBERG_VERSION) \
	-f $(DOCKERFILE) $(DOCKER_BUILD_CONTEXT)

TZ=UTC
GOTENBERG_GRACEFUL_SHUTDOWN_DURATION=auto
# Empty, so that local testing can reach the host.
OUTBOUND_DENY=
OUTBOUND_DENY_EXCEPT=
OUTBOUND_ENABLE_ENVIRONMENT_PROXY=false
API_PORT=3000
API_PORT_FROM_ENV=
API_BIND_IP=
API_TLS_CERT_FILE=
API_TLS_KEY_FILE=
API_TIMEOUT=30s
API_BODY_LIMIT=none
API_ARCHIVE_MAX_ENTRIES=10000
API_ARCHIVE_MAX_RATIO=100
API_ROOT_PATH=/
# Comma-separated list of chromium, libreoffice, convert, pdf, stages, webhook
# and download-from.
API_DISABLE=
API_CORRELATION_ID_HEADER=Gotenberg-Trace
API_ENABLE_BASIC_AUTH=false
GOTENBERG_API_BASIC_AUTH_USERNAME=
GOTENBERG_API_BASIC_AUTH_PASSWORD=
API_ENABLE_OIDC_AUTH=false
API_OIDC_ISSUER=
API_OIDC_AUDIENCE=
API_OIDC_JWKS_URL=
API_DOWNLOAD_FROM_MAX_RETRY=4
API_DOWNLOAD_FROM_MAX_CONCURRENCY=10
API_DOWNLOAD_FROM_MAX_ENTRIES=none
API_ENABLE_SYSTEM_ROUTES_TELEMETRY=false
API_ENABLE_DEBUG_ROUTE=false
CHROMIUM_RESTART_AFTER=100
CHROMIUM_MAX_QUEUE_SIZE=none
CHROMIUM_MAX_MEMORY=none
CHROMIUM_IDLE_SHUTDOWN_TIMEOUT=0
CHROMIUM_MAX_CONCURRENCY=auto
CHROMIUM_AUTO_START=false
CHROMIUM_START_TIMEOUT=20s
CHROMIUM_ALLOW_INSECURE_LOCALHOST=false
CHROMIUM_IGNORE_CERTIFICATE_ERRORS=false
CHROMIUM_DISABLE_WEB_SECURITY=false
CHROMIUM_ALLOW_FILE_ACCESS_FROM_FILES=false
CHROMIUM_HOST_RESOLVER_RULES=
CHROMIUM_PROXY_SERVER=
CHROMIUM_SHARED_BROWSER_CONTEXT=false
CHROMIUM_CLEAR_CACHE=false
CHROMIUM_CLEAR_COOKIES=false
CHROMIUM_CLEAR_STORAGE=false
CHROMIUM_DISABLE_JAVASCRIPT=false
CHROMIUM_DEBUG_PROTOCOL=false
LIBREOFFICE_RESTART_AFTER=10
LIBREOFFICE_MAX_QUEUE_SIZE=none
LIBREOFFICE_MAX_MEMORY=auto
LIBREOFFICE_IDLE_SHUTDOWN_TIMEOUT=0
LIBREOFFICE_AUTO_START=false
LIBREOFFICE_START_TIMEOUT=20s
LIBREOFFICE_ENABLE_MACROS=false
LIBREOFFICE_DOWNSCALE_IMAGES_TO=0
LIBREOFFICE_PAGES_PER_EXPORT=0
LOG_LEVEL=info
LOG_FIELDS_PREFIX=
LOG_STD_FORMAT=auto
LOG_STD_LEVEL_CASE=lower
CONVERT_MAX_CONCURRENCY=auto
CONVERT_MAX_QUEUE_SIZE=none
CONVERT_MAX_MEMORY=1GiB
SHARED_MAX_MEMORY=auto
PDF_MAX_CONCURRENCY=auto
PDF_MAX_STREAM_BYTES=256MiB
PDF_MAX_EMBEDDED_FILE_BYTES=50MiB
PDF_MAX_IMAGE_PIXELS=100MP
PDF_MAX_RENDER_PIXELS=50MP
OTEL_SERVICE_NAME=gotenberg
OTEL_TRACES_EXPORTER=none
OTEL_METRICS_EXPORTER=none
OTEL_LOGS_EXPORTER=none
OTEL_EXPORTER_OTLP_PROTOCOL=grpc
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4317
OTEL_EXPORTER_OTLP_INSECURE=true
WEBHOOK_ENABLE_SYNC_MODE=false
WEBHOOK_MAX_RETRY=4
WEBHOOK_CLIENT_TIMEOUT=30s

# Export all variables so they are available to Compose
export

.PHONY: run
run: ## Start a Gotenberg container via Compose
	docker compose up gotenberg

.PHONY: telemetry
telemetry: ## Start an OpenTelemetry collector and OpenObserve containers via Compose
	docker compose up otel-collector openobserve

.PHONY: down
down: ## Stop all containers
	docker compose down -v

.PHONY: test-unit
test-unit: ## Run unit tests
	go test -race ./...

PLATFORM=
# Variant image to test, such as chromium, libreoffice or slim, tagged
# GOTENBERG_VERSION-VARIANT. Empty tests the full image.
VARIANT=
# Number of scenarios run at once; 0 runs one per CPU.
CONCURRENCY=0
# Directory receiving the working directory of each failed scenario, its
# outputs included. Empty discards them.
KEEP_FAILED=
# Available tags:
# chromium
# api-limits
# api-archives
# api-disable
# chromium-concurrent
# chromium-convert-html
# chromium-image-deduplication
# chromium-convert-markdown
# chromium-convert-url
# chromium-screenshot-html
# chromium-screenshot-markdown
# chromium-screenshot-url
# chromium-ssrf
# convert
# convert-documents
# convert-html
# convert-markdown
# convert-ssrf
# debug
# health
# libreoffice
# libreoffice-convert
# libreoffice-ssrf
# output-filename
# pdf
# pdf-pipe
# pdf-merge
# pdf-split
# pdf-pages
# pdf-compose
# pdf-rotate
# pdf-stamp
# pdf-metadata
# pdf-bookmarks
# pdf-form
# pdf-attach
# pdf-extract-attachments
# pdf-extract-text
# pdf-encrypt
# pdf-remediate
# factur-x
# pdf-sign
# pdf-optimize
# pdf-redact
# pdf-colors
# pdf-render
# pdf-read
# root
# version
# webhook
# download-from
TAGS=

.PHONY: test-integration
test-integration: ## Run integration tests (automatically retries failed scenarios up to 3 times)
	go test -timeout 40m -tags=integration -v github.com/gotenberg/gotenberg/v9/test/integration -args \
	--gotenberg-docker-repository=$(DOCKER_REPOSITORY) \
	--gotenberg-version=$(GOTENBERG_VERSION) \
	--gotenberg-variant=$(VARIANT) \
 	--gotenberg-container-platform=$(PLATFORM) \
 	--concurrency=$(CONCURRENCY) \
 	--keep-failed="$(KEEP_FAILED)" \
 	--tags="$(TAGS)"

# Tags of the corpus suite: chromium, libreoffice, pdf. TAGS selects among them
# for test-corpus, as it does among the integration tags for test-integration.
.PHONY: test-corpus
test-corpus: ## Run the release QA corpus (realistic documents, automatically retries failed scenarios up to 3 times)
	go test -timeout 40m -tags=corpus -v github.com/gotenberg/gotenberg/v9/test/corpus -args \
	--gotenberg-docker-repository=$(DOCKER_REPOSITORY) \
	--gotenberg-version=$(GOTENBERG_VERSION) \
	--gotenberg-variant=$(VARIANT) \
 	--gotenberg-container-platform=$(PLATFORM) \
 	--concurrency=$(CONCURRENCY) \
 	--keep-failed="$(KEEP_FAILED)" \
 	--tags="$(TAGS)"

# golangci-lint runs at a pinned version, so a Homebrew upgrade cannot move the
# findings under the zero-warnings policy. An env var of the same name overrides
# it.
GOLANGCI_LINT_VERSION ?= v2.15.0
GOLANGCI_LINT = go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

.PHONY: lint
lint: ## Lint Golang codebase
	$(GOLANGCI_LINT) run

.PHONY: lint-prettier
lint-prettier: ## Lint non-Golang codebase
	npx prettier --check .

.PHONY: lint-todo
lint-todo: ## Find TODOs in Golang codebase
	$(GOLANGCI_LINT) run --no-config --default=none --enable godox

# TODO: restore a plain "go fix ./..." once the errorsastype modernizer stops
# rewriting this codebase into code that does not compile. Re-check by dropping
# the flag and running "make fmt && make lint". Removing the analyzer upstream
# makes go fix fail with "flag provided but not defined", so this cannot rot
# silently.
#   errorsastype rewrites errors.As to errors.AsType[T] without checking that T
#   satisfies error, which breaks on api.HttpError since it does not embed
#   error. Still broken as of Go 1.27.1.
.PHONY: fmt
fmt: ## Format Golang codebase and "optimize" the dependencies
	go fix -errorsastype=false ./...
	$(GOLANGCI_LINT) fmt
	go mod tidy

.PHONY: prettify
prettify: ## Format non-Golang codebase
	npx prettier --write .

# go install golang.org/x/tools/cmd/godoc@latest
.PHONY: godoc
godoc: ## Run a webserver with Gotenberg godoc
	$(info http://localhost:6060/pkg/github.com/gotenberg/gotenberg/v9)
	godoc -http=:6060
