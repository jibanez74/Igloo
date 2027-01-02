BINARY_NAME := igloo-server

SERVER_DIR := server
WEB_DIR := web
WEB_DIST := $(WEB_DIR)/dist
WEB_EMBED_DIR := $(SERVER_DIR)/cmd/api/webdist
OPENAPI_EMBED_DIR := $(SERVER_DIR)/cmd/api/openapi

DIST_DIR := $(SERVER_DIR)/dist
SERVER_BINARY := dist/$(BINARY_NAME)
BINARY_PATH := $(SERVER_DIR)/$(SERVER_BINARY)
DEV_BINARY := dist/$(BINARY_NAME)-dev
DEV_BINARY_PATH := $(SERVER_DIR)/$(DEV_BINARY)
PID_FILE := $(DIST_DIR)/$(BINARY_NAME).pid
LOG_FILE := $(DIST_DIR)/$(BINARY_NAME).log

# The checked-in database code is this version's output; another one rewrites it.
SQLC_TOOL := github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1

# Pinned so a CI run cannot pick up a tool release that changes the analysis.
DEADCODE_TOOL := golang.org/x/tools/cmd/deadcode@v0.52.0
DEADCODE_REPORT_REL := dist/deadcode.txt
DEADCODE_REPORT := $(SERVER_DIR)/$(DEADCODE_REPORT_REL)
DEADCODE_MAIN_REPORT_REL := dist/deadcode-main.txt
DEADCODE_MAIN_REPORT := $(SERVER_DIR)/$(DEADCODE_MAIN_REPORT_REL)
DEADCODE_MAIN_RAW_REL := dist/deadcode-main-raw.txt
DEADCODE_MAIN_RAW := $(SERVER_DIR)/$(DEADCODE_MAIN_RAW_REL)
# mediabin keeps both build configurations in one package and documents that
# each tag set reports the other half as unreachable, so the release half is
# expected output here rather than dead code. See mediabin.go's package comment.
DEADCODE_MAIN_ALLOW := ^cmd/internal/mediabin/

GO_TAGS := sqlite_fts5
DEV_TAGS := externalbin sqlite_fts5
PROFILE_TAGS := externalbin sqlite_fts5 pprofdebug
TEST_TAGS := externalbin sqlite_fts5
LDFLAGS := -s -w

GOOS_CURRENT := $(shell go env GOOS 2>/dev/null)
GOARCH_CURRENT := $(shell go env GOARCH 2>/dev/null)
PLATFORM := $(GOOS_CURRENT)-$(GOARCH_CURRENT)
PAYLOAD_SUFFIX := $(GOOS_CURRENT)_$(GOARCH_CURRENT)
FFMPEG_PAYLOAD := $(SERVER_DIR)/cmd/internal/ffmpeg/ffmpeg_$(PAYLOAD_SUFFIX)
FFPROBE_PAYLOAD := $(SERVER_DIR)/cmd/internal/ffprobe/ffprobe_$(PAYLOAD_SUFFIX)
FFMPEG_PAYLOAD_ZST := $(FFMPEG_PAYLOAD).zst
FFPROBE_PAYLOAD_ZST := $(FFPROBE_PAYLOAD).zst
MEDIA_BIN_DIR := $(DIST_DIR)/media-bin

.DEFAULT_GOAL := dev

.PHONY: dev dev-profile build start stop clean help check test test-server test-music-race test-shutdown-race lint-server test-tmdb-integration test-spotify-integration test-itunes-integration test-web test-visual test-visual-docker test-visual-docker-update lint-web build-web test-openapi lint-openapi generate-openapi check-openapi preview-openapi
.PHONY: check-go-tools check-web-tools check-media-tools check-dev-tools check-build-tools check-server-test-tools check-platform media-payloads media-bin compress-media-payloads generate check-generate prepare-webdist-placeholder prepare-openapi-embed prepare-web

dev: check-dev-tools generate prepare-webdist-placeholder prepare-openapi-embed
	@echo "Starting development server..."
	@echo "Start the web client separately with: cd $(WEB_DIR) && bun run dev"
	@mkdir -p $(DIST_DIR)
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go build -tags "$(DEV_TAGS)" -o $(DEV_BINARY) ./cmd/api
	@env VITE_DEV_SERVER=http://localhost:3000 "$(DEV_BINARY_PATH)"

dev-profile: check-dev-tools generate prepare-webdist-placeholder prepare-openapi-embed
	@echo "Starting development server with pprof at /api/debug/pprof (admin only)..."
	@mkdir -p $(DIST_DIR)
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go build -tags "$(PROFILE_TAGS)" -o $(DEV_BINARY) ./cmd/api
	@env VITE_DEV_SERVER=http://localhost:3000 "$(DEV_BINARY_PATH)"

build: check-build-tools media-payloads compress-media-payloads prepare-web prepare-openapi-embed
	@echo "Building $(BINARY_NAME) for $(PLATFORM)..."
	@mkdir -p $(DIST_DIR)
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go build -trimpath -tags "$(GO_TAGS)" -ldflags="$(LDFLAGS)" -o $(SERVER_BINARY) ./cmd/api
	@echo "Built $(BINARY_PATH)."

start:
	@mkdir -p $(DIST_DIR)
	@if [ -f "$(PID_FILE)" ]; then \
		pid="$$(cat "$(PID_FILE)")"; \
		if [ -n "$$pid" ] && kill -0 "$$pid" 2>/dev/null; then \
			echo "$(BINARY_NAME) is already running with PID $$pid."; \
			exit 1; \
		fi; \
		echo "Removing stale PID file."; \
		rm -f "$(PID_FILE)"; \
	fi
	@$(MAKE) --no-print-directory build
	@echo "Starting $(BINARY_NAME) in the background..."
	@nohup env VITE_DEV_SERVER= "$(BINARY_PATH)" > "$(LOG_FILE)" 2>&1 & echo $$! > "$(PID_FILE)"
	@sleep 1
	@if ! kill -0 "$$(cat "$(PID_FILE)")" 2>/dev/null; then \
		echo "$(BINARY_NAME) exited during startup. See $(LOG_FILE)."; \
		rm -f "$(PID_FILE)"; \
		exit 1; \
	fi
	@echo "Started $(BINARY_NAME) with PID $$(cat "$(PID_FILE)")."
	@echo "Logs: $(LOG_FILE)"

stop:
	@if [ ! -f "$(PID_FILE)" ]; then \
		echo "No running $(BINARY_NAME) found."; \
		exit 0; \
	fi; \
	pid="$$(cat "$(PID_FILE)")"; \
	if [ -z "$$pid" ]; then \
		echo "Removing empty PID file."; \
		rm -f "$(PID_FILE)"; \
		exit 0; \
	fi; \
	if kill -0 "$$pid" 2>/dev/null; then \
		echo "Stopping $(BINARY_NAME) with PID $$pid..."; \
		kill -TERM "$$pid"; \
		waited=0; \
		while [ "$$waited" -lt 125 ] && kill -0 "$$pid" 2>/dev/null; do \
			sleep 0.2; \
			waited=$$((waited + 1)); \
		done; \
		if kill -0 "$$pid" 2>/dev/null; then \
			echo "$(BINARY_NAME) did not stop after 25 seconds."; \
			exit 1; \
		fi; \
	else \
		echo "Removing stale PID file for PID $$pid."; \
	fi; \
	rm -f "$(PID_FILE)"; \
	echo "Stopped."

clean: stop
	@echo "Cleaning build artifacts..."
	@rm -f $(SERVER_DIR)/$(BINARY_NAME) $(SERVER_DIR)/api
	@rm -rf $(DIST_DIR) $(WEB_DIST) $(WEB_EMBED_DIR) $(WEB_DIR)/.tanstack
	@echo "Cleaned."

help:
	@echo "Igloo Make targets:"
	@echo "  make dev           Generate sqlc code and run the API for local development"
	@echo "  make dev-profile   Run the dev API with pprof endpoints at /api/debug/pprof"
	@echo "  make build         Build the native binary with embedded web assets and media tools"
	@echo "  make start         Build and run the full application in the background"
	@echo "  make stop          Stop the background application"
	@echo "  make clean         Remove ignored build artifacts"
	@echo "  make media-payloads Download this platform's pinned ffmpeg/ffprobe payloads (media-payloads/payloads.lock)"
	@echo "  make media-bin     Also link them as ffmpeg/ffprobe in server/dist/media-bin, for PATH"
	@echo "  make generate      Regenerate the database code after a schema or query change"
	@echo "  make check-generate Verify the committed database code is current"
	@echo "  make check         Run generated-code and contract checks, backend lint and tests, web lint, web tests, and web build"
	@echo "  make test          Run backend and web unit tests"
	@echo "  make test-server   Run backend tests with required build tags"
	@echo "  make test-music-race Run music scanner, Spotify and iTunes tests with the race detector"
	@echo "  make test-shutdown-race Run the server shutdown tests with the race detector"
	@echo "  make lint-server   Run go vet and the dead-code reachability checks"
	@echo "  make test-tmdb-integration Run live TMDB API tests (requires TMDB_API_KEY)"
	@echo "  make test-spotify-integration Run live Spotify API tests (requires SPOTIFY_CLIENT_ID and SPOTIFY_CLIENT_SECRET)"
	@echo "  make test-itunes-integration  Run live iTunes Lookup API tests (no credentials needed)"
	@echo "  make test-web      Run frontend unit tests"
	@echo "  make test-visual   Run the gallery and page screenshot specs (compares no pixels outside the pinned image; use test-visual-docker)"
	@echo "  make test-visual-docker        Compare the screenshots with the committed baselines in the pinned Playwright image (needs Docker)"
	@echo "  make test-visual-docker-update Redraw the committed baselines in the pinned Playwright image (needs Docker)"
	@echo "  make lint-web      Run frontend lint"
	@echo "  make build-web     Build and type-check the frontend"
	@echo "  make test-openapi  Lint the OpenAPI contract and run route coverage tests"
	@echo "  make lint-openapi  Lint docs/openapi.json with Redocly"
	@echo "  make generate-openapi Generate web TypeScript schemas from OpenAPI"
	@echo "  make check-openapi Verify committed generated OpenAPI schemas are current"
	@echo "  make preview-openapi Build and serve local OpenAPI documentation on localhost"

check: check-generate test-openapi check-openapi lint-server test-server lint-web test-web build-web

test: test-server test-web

test-server: check-server-test-tools prepare-webdist-placeholder prepare-openapi-embed
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go test -count=1 -v -tags "$(TEST_TAGS)" ./...

test-music-race: check-server-test-tools
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go test -race -count=1 -tags "$(TEST_TAGS)" ./cmd/internal/scanner/music ./cmd/internal/spotify ./cmd/internal/itunes

test-shutdown-race: check-server-test-tools prepare-webdist-placeholder prepare-openapi-embed
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go test -race -count=1 -tags "$(TEST_TAGS)" -run Shutdown ./cmd/api

# go vet plus a whole-program reachability check. deadcode roots at the tests as
# well as main, so the baseline is empty and needs no allowlist; the trade-off is
# that a function reached only from a test still passes. Only the externalbin
# configuration can be checked here — the release build needs the ffmpeg/ffprobe
# payloads, which are gitignored. deadcode exits 0 whether or not it finds
# anything, so the emptiness of its output is what fails the target.
#
# The second pass closes that trade-off: it roots at main alone, so a handler no
# route registers is caught even when a test still calls it. That is the only
# way a dead sqlc query surfaces here. deadcode cannot flag the query method
# itself — RTA puts every (*Queries) method in the reflection-reachable set, so
# -generated buys nothing — but a query is only ever reachable through a caller,
# and dead callers do get reported. Verify with -whylive before deleting.
#
# The allowlist is applied in a separate step rather than in a pipe: sh has no
# pipefail, so piping deadcode into grep would hand the pipeline grep's status,
# and the `|| true` that an empty grep result needs would then also swallow a
# deadcode failure and leave an empty report that passes the emptiness test.
#
# The darwin vet type-checks the macOS-only files on Linux, where CI runs. It
# leaves out cmd/api, which needs SQLite's cgo half and with it a macOS SDK, and
# the payload embeds, which the externalbin tag excludes.
lint-server: check-server-test-tools prepare-webdist-placeholder prepare-openapi-embed
	@mkdir -p $(DIST_DIR)
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go vet -tags "$(TEST_TAGS)" ./...
	@cd $(SERVER_DIR) && env GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet -tags "$(TEST_TAGS)" ./cmd/internal/...
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go run $(DEADCODE_TOOL) -test -tags "$(TEST_TAGS)" ./... > $(DEADCODE_REPORT_REL)
	@test ! -s $(DEADCODE_REPORT) || (echo "unreachable code:"; cat $(DEADCODE_REPORT); rm -f $(DEADCODE_REPORT); exit 1)
	@rm -f $(DEADCODE_REPORT)
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go run $(DEADCODE_TOOL) -tags "$(TEST_TAGS)" ./cmd/api > $(DEADCODE_MAIN_RAW_REL)
	@cd $(SERVER_DIR) && grep -Ev '$(DEADCODE_MAIN_ALLOW)' $(DEADCODE_MAIN_RAW_REL) > $(DEADCODE_MAIN_REPORT_REL) || true
	@rm -f $(DEADCODE_MAIN_RAW)
	@test ! -s $(DEADCODE_MAIN_REPORT) || (echo "unreachable from main (reached only by tests, if at all):"; cat $(DEADCODE_MAIN_REPORT); rm -f $(DEADCODE_MAIN_REPORT); exit 1)
	@rm -f $(DEADCODE_MAIN_REPORT)

test-tmdb-integration: check-go-tools
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go test -count=1 -v -tags "$(TEST_TAGS) integration" ./cmd/internal/tmdb/

test-spotify-integration: check-go-tools
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go test -count=1 -v -tags "$(TEST_TAGS) integration" ./cmd/internal/spotify/

test-itunes-integration: check-go-tools
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go test -count=1 -v -tags "$(TEST_TAGS) integration" ./cmd/internal/itunes/

test-web: check-web-tools
	@cd $(WEB_DIR) && bun run test

# Not part of `check` or CI: the committed baselines are drawn in a pinned
# Playwright image, so a bare run compares no pixels
# (web/playwright.visual.config.ts). The docker targets below run that image
# and do compare; `make test-visual-docker` is the gate for UI changes.
test-visual: check-web-tools
	@cd $(WEB_DIR) && bun run test:visual

# The image the baselines are drawn in, and the one CI's test-frontend job runs
# in. Keep the tag, digest and the locked @playwright/test in step:
# web/scripts/check-playwright-image.ts fails when they disagree. Dependencies
# install into a Docker volume, so the host's node_modules (perhaps built for
# another OS) is never used. Each checkout gets its own volume, named from its
# path: two worktrees with different lockfiles would otherwise reinstall over
# each other's dependencies mid-run. A comparing run ends by printing its near
# misses (web/e2e/visual/flake-summary.ts) and keeps the run's status.
# Anything the run writes into the checkout (reports, baselines, a regenerated
# route tree or its .tanstack temp files) is handed back to the caller's user.
# Only under rootful Docker, though: with rootless Docker or Podman the
# container's root is the caller already, the whole checkout reads as root
# inside, and a chown would give it away. The mount point is made first, or
# Docker would create web/node_modules as root.
VISUAL_IMAGE := mcr.microsoft.com/playwright:v1.66.1-noble@sha256:6e51ecafc37cbc4a35e851b5610767561f89e7f0de7d2e91032b74a24f854199
VISUAL_BUN_VERSION ?= $(shell bun --version 2>/dev/null)
# Lazy (=), so only the docker targets hash. macOS ships shasum, not sha256sum.
VISUAL_CHECKOUT_HASH = $(shell printf %s "$(CURDIR)" | { sha256sum 2>/dev/null || shasum -a 256; } | cut -c1-12)
VISUAL_NODE_MODULES_VOLUME = igloo-visual-node-modules-$(or $(VISUAL_CHECKOUT_HASH),$(error could not hash the checkout path for the visual volume name))
VISUAL_DOCKER_SCRIPT := set -e; \
	npm install --global --silent --no-fund --no-audit bun@$(VISUAL_BUN_VERSION) >/dev/null; \
	bun install --frozen-lockfile >/dev/null; \
	if [ "$$0" = test:visual ]; then rm -f test-results/visual-results.json; fi; \
	status=0; bun run "$$0" || status=$$?; \
	if [ "$$0" = test:visual ]; then bun e2e/visual/flake-summary.ts || true; fi; \
	if [ "$$(stat -c %u .)" != 0 ]; then \
		find . -path ./node_modules -prune -o -user 0 -exec chown $(shell id -u):$(shell id -g) {} + 2>/dev/null || true; \
	fi; \
	exit $$status

test-visual-docker test-visual-docker-update: check-web-tools
	@command -v docker >/dev/null || (echo "docker is required"; exit 1)
	@cd $(WEB_DIR) && bun run check:playwright-image
	@mkdir -p $(WEB_DIR)/node_modules
	@docker run --rm --ipc=host --init \
		-v "$(CURDIR)":/repo \
		-v $(VISUAL_NODE_MODULES_VOLUME):/repo/$(WEB_DIR)/node_modules \
		-e VISUAL_STRICT=1 -e E2E_WEB_PORT=3210 -e E2E_MOCK_API_PORT=8210 \
		-w /repo/$(WEB_DIR) $(VISUAL_IMAGE) \
		bash -c '$(VISUAL_DOCKER_SCRIPT)' \
		$(if $(filter test-visual-docker-update,$@),test:visual:update,test:visual)

lint-web: check-web-tools
	@cd $(WEB_DIR) && bun run lint

build-web: check-web-tools
	@cd $(WEB_DIR) && bun run build

test-openapi: lint-openapi check-server-test-tools prepare-webdist-placeholder prepare-openapi-embed
	@cd $(SERVER_DIR) && env CGO_ENABLED=1 go test -tags "$(TEST_TAGS)" ./cmd/api -run TestOpenAPIDocumentsRegisteredAPIRoutes -count=1

lint-openapi: check-web-tools
	@cd $(WEB_DIR) && bun run lint:openapi

generate-openapi: check-web-tools
	@cd $(WEB_DIR) && bun run generate:openapi

check-openapi: check-web-tools
	@cd $(WEB_DIR) && bun run check:openapi

preview-openapi: check-web-tools
	@cd $(WEB_DIR) && bun run preview:openapi

check-go-tools:
	@command -v go >/dev/null || (echo "go is required"; exit 1)
	@command -v cc >/dev/null || command -v clang >/dev/null || command -v gcc >/dev/null || (echo "a C compiler is required for CGO/sqlite builds"; exit 1)

check-web-tools:
	@command -v bun >/dev/null || (echo "bun is required"; exit 1)

check-media-tools:
	@command -v ffmpeg >/dev/null || (echo "ffmpeg is required on PATH"; exit 1)
	@command -v ffprobe >/dev/null || (echo "ffprobe is required on PATH"; exit 1)

check-dev-tools: check-go-tools check-media-tools

check-build-tools: check-go-tools check-web-tools

check-server-test-tools: check-go-tools check-media-tools

check-platform:
	@case "$(PLATFORM)" in \
		linux-amd64|darwin-arm64) ;; \
		*) echo "Unsupported release platform $(PLATFORM). Supported: linux-amd64 darwin-arm64."; exit 1 ;; \
	esac

# Installs the ffmpeg/ffprobe payloads media-payloads/payloads.lock pins for this
# platform, downloading any that are missing or differ from their pin.
media-payloads: check-platform
	@command -v curl >/dev/null || (echo "curl is required to download media payloads"; exit 1)
	@media-payloads/fetch-payloads.sh $(PAYLOAD_SUFFIX)

# The same payloads as ffmpeg and ffprobe commands, for PATH in development and
# CI: export PATH="$PWD/server/dist/media-bin:$PATH"
media-bin: media-payloads
	@mkdir -p $(MEDIA_BIN_DIR)
	@ln -sf "$(CURDIR)/$(FFMPEG_PAYLOAD)" $(MEDIA_BIN_DIR)/ffmpeg
	@ln -sf "$(CURDIR)/$(FFPROBE_PAYLOAD)" $(MEDIA_BIN_DIR)/ffprobe

# The payload files come from media-payloads. The empty recipe makes make
# re-read their mtimes afterwards, so under -j compression waits for the
# download and runs only when a payload actually changed.
$(FFMPEG_PAYLOAD) $(FFPROBE_PAYLOAD): media-payloads ;

# The release binary embeds the .zst payloads; regenerate them whenever the
# raw payloads change.
compress-media-payloads: $(FFMPEG_PAYLOAD_ZST) $(FFPROBE_PAYLOAD_ZST)

$(FFMPEG_PAYLOAD_ZST): $(FFMPEG_PAYLOAD)
	@command -v zstd >/dev/null || (echo "zstd is required to compress media payloads"; exit 1)
	@echo "Compressing ffmpeg payload..."
	@zstd -19 -T0 -f -q -o $@ $<

$(FFPROBE_PAYLOAD_ZST): $(FFPROBE_PAYLOAD)
	@command -v zstd >/dev/null || (echo "zstd is required to compress media payloads"; exit 1)
	@echo "Compressing ffprobe payload..."
	@zstd -19 -T0 -f -q -o $@ $<

generate: check-go-tools
	@cd $(SERVER_DIR)/sqlc && env CGO_ENABLED=1 go run $(SQLC_TOOL) generate

# Writes nothing. `make build` compiles the checked-in code as it is, so this is
# what notices a schema or query change that was not generated.
check-generate: check-go-tools
	@cd $(SERVER_DIR)/sqlc && env CGO_ENABLED=1 go run $(SQLC_TOOL) diff || (echo "database code check failed; if it printed a diff, run make generate"; exit 1)

prepare-webdist-placeholder:
	@mkdir -p $(WEB_EMBED_DIR)
	@touch $(WEB_EMBED_DIR)/.keep

# The server embeds docs/openapi.json to serve it at /api/openapi.json, and
# go:embed cannot reach outside the package, so the copy is refreshed before
# every build and test run.
prepare-openapi-embed:
	@mkdir -p $(OPENAPI_EMBED_DIR)
	@cp docs/openapi.json $(OPENAPI_EMBED_DIR)/openapi.json

prepare-web:
	@echo "Building web app..."
	@cd $(WEB_DIR) && bun run build
	@echo "Embedding web app..."
	@rm -rf $(WEB_EMBED_DIR)
	@mkdir -p $(WEB_EMBED_DIR)
	@cp -R $(WEB_DIST)/. $(WEB_EMBED_DIR)/
