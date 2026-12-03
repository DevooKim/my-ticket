.PHONY: dev test lint build check gen docker mac-check mac-app release

PORT ?= 8080
WEB_PORT ?= 5173
IMAGE ?= my-ticket:local
PLATFORM ?= $(DOCKER_DEFAULT_PLATFORM)

# One version for the server, mt, the web and the Mac app (SPEC §19). The web build and the Mac app read it
# from MT_VERSION; Go takes it at link time.
export MT_VERSION := $(shell scripts/version.sh)
GO_LDFLAGS := -X my-ticket/server/internal/version.value=$(MT_VERSION)

dev:
	mkdir -p bin
	cd server && go build -ldflags "$(GO_LDFLAGS)" -o ../bin/my-ticket-dev ./cmd/my-ticket
	PORT="$(PORT)" WEB_PORT="$(WEB_PORT)" node scripts/dev.mjs

lint:
	scripts/check-gofmt.sh
	cd server && go vet ./...
	cd web && pnpm lint

test:
	cd server && go test ./...
	cd web && pnpm test
	scripts/release_test.sh

build:
	cd web && pnpm build
	rm -rf server/web/static/dist
	mkdir -p server/web/static/dist bin
	cp -R web/dist/. server/web/static/dist/
	cd server && CGO_ENABLED=0 go build -trimpath -ldflags "$(GO_LDFLAGS)" -o ../bin/my-ticket ./cmd/my-ticket
	cd server && CGO_ENABLED=0 go build -trimpath -ldflags "$(GO_LDFLAGS)" -o ../bin/mt ./cmd/mt

check:
	$(MAKE) lint
	$(MAKE) test
	$(MAKE) build

gen:
	cd server && go tool sqlc generate
	mkdir -p bin
	cd server && go run ./cmd/my-ticket -openapi > ../bin/openapi.json
	cd web && pnpm exec openapi-typescript ../bin/openapi.json -o src/generated/api.ts

# Not part of `check`: needs a Rust toolchain and macOS. Run it when touching mac/.
mac-check:
	scripts/version.sh check
	cd mac && cargo fmt --check
	cd mac && cargo clippy --all-targets -- -D warnings
	cd mac && cargo test

# The menu bar app as bin/my-ticket.app with mt inside (SPEC §12). Not part of `check`.
# Signed ad hoc so macOS can tell builds apart; notifications need the bundle id.
mac-app:
	cd server && CGO_ENABLED=0 go build -trimpath -ldflags "$(GO_LDFLAGS)" -o ../bin/mt ./cmd/mt
	cd mac && cargo build --release
	rm -rf bin/my-ticket.app
	mkdir -p bin/my-ticket.app/Contents/MacOS
	cp mac/Info.plist bin/my-ticket.app/Contents/Info.plist
	cp mac/target/release/my-ticket-mac bin/mt bin/my-ticket.app/Contents/MacOS/
	codesign --force --sign - bin/my-ticket.app

docker:
	DOCKER_DEFAULT_PLATFORM="$(PLATFORM)" docker buildx build --load --build-arg VERSION="$(MT_VERSION)" -t "$(IMAGE)" .

# Checks, then tags v<VERSION> locally. PUBLISH=1 also pushes the tag and creates the GitHub release.
release:
	RELEASE_CHECK='$(MAKE) check' PUBLISH='$(PUBLISH)' scripts/release.sh
