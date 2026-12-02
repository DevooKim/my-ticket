.PHONY: dev test lint build check gen docker mac-check

PORT ?= 8080
WEB_PORT ?= 5173
IMAGE ?= my-ticket:local
PLATFORM ?= $(DOCKER_DEFAULT_PLATFORM)

dev:
	mkdir -p bin
	cd server && go build -o ../bin/my-ticket-dev ./cmd/my-ticket
	PORT="$(PORT)" WEB_PORT="$(WEB_PORT)" node scripts/dev.mjs

lint:
	cd server && go vet ./...
	cd web && pnpm lint

test:
	cd server && go test ./...
	cd web && pnpm test

build:
	cd web && pnpm build
	rm -rf server/web/static/dist
	mkdir -p server/web/static/dist bin
	cp -R web/dist/. server/web/static/dist/
	cd server && CGO_ENABLED=0 go build -trimpath -o ../bin/my-ticket ./cmd/my-ticket
	cd server && CGO_ENABLED=0 go build -trimpath -o ../bin/mt ./cmd/mt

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
	cd mac && cargo fmt --check
	cd mac && cargo clippy --all-targets -- -D warnings
	cd mac && cargo test

docker:
	DOCKER_DEFAULT_PLATFORM="$(PLATFORM)" docker buildx build --load -t "$(IMAGE)" .
