.PHONY: dev test lint build check gen docker

PORT ?= 8080
WEB_PORT ?= 5173
IMAGE ?= my-ticket:local
PLATFORM ?=

dev:
	mkdir -p bin
	cd server && go build -o ../bin/my-ticket-dev ./cmd/my-ticket
	PORT="$(PORT)" WEB_PORT="$(WEB_PORT)" node scripts/dev.mjs

lint:
	cd server && go vet ./...
	pnpm --dir web lint

test:
	cd server && go test ./...
	pnpm --dir web test

build:
	pnpm --dir web build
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
	mkdir -p bin
	cd server && go run ./cmd/my-ticket -openapi > ../bin/openapi.json
	pnpm --dir web exec openapi-typescript ../bin/openapi.json -o src/generated/api.ts

docker:
	docker buildx build --load --platform "$(PLATFORM)" -t "$(IMAGE)" .
