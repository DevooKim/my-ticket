# syntax=docker/dockerfile:1
# VERSION is the display version (0.1.0 or 0.1.0+abc1234, from scripts/version.sh). Without it the
# build falls back to the VERSION file, so a plain `docker build .` still carries the number.
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
ARG VERSION
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
# The web build reads both from the folder above web/.
COPY VERSION CHANGELOG.md /src/
COPY web/ ./
RUN MT_VERSION="$VERSION" pnpm build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS server
ARG TARGETOS
ARG TARGETARCH
ARG VERSION
ENV GOTOOLCHAIN=auto
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY VERSION /src/VERSION
COPY --from=web /src/web/dist/ ./web/static/dist/
RUN v="${VERSION:-$(tr -d '[:space:]' < /src/VERSION)}" \
 && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-X my-ticket/server/internal/version.value=$v" -o /out/my-ticket ./cmd/my-ticket \
 && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-X my-ticket/server/internal/version.value=$v" -o /out/mt ./cmd/mt

FROM alpine:3.22
ARG VERSION
LABEL org.opencontainers.image.version="$VERSION"
RUN addgroup -g 10001 -S app \
 && adduser -u 10001 -S -G app -h /data -s /sbin/nologin app \
 && mkdir -p /data \
 && chown app:app /data
COPY --from=server /out/my-ticket /out/mt /usr/local/bin/
ENV MT_DATA_DIR=/data
USER 10001:10001
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/my-ticket"]
