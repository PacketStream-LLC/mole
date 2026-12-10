# syntax=docker/dockerfile:1

# Multistage build for server images, user-device client artifacts and e2e helpers.
#
# CGO is on for SQLite alone (mattn/go-sqlite3), hence the Alpine build and runtime
# images. The Postgres and MySQL/MariaDB drivers are pure Go, so a server engine
# needs no image change.
#
# The build needs no credentials:
#
#   docker build --target runtime .
ARG GO_VERSION=1.26.2
ARG NODE_VERSION=22
ARG NPM_VERSION=11.6.2

# The admin UI is built in its own stage, so the Go builder needs no npm and a UI-only
# change does not invalidate the Go module cache.
FROM node:${NODE_VERSION}-alpine AS webui
ARG NPM_VERSION
WORKDIR /web
# Install from the lock file alone so this layer is reused when only source changed.
COPY web/package.json web/package-lock.json ./
RUN npm install --global "npm@${NPM_VERSION}" --no-audit --no-fund \
    && npm ci --no-audit --no-fund
COPY web/ ./
# Drop sourcemaps: they are several times larger than the bundle and would be compiled
# into the binary.
RUN npm run build && find dist -name '*.map' -delete

FROM golang:${GO_VERSION}-alpine AS build
RUN apk add --no-cache gcc musl-dev sqlite-dev
ENV CGO_ENABLED=1
WORKDIR /src

# Cache module downloads separately from the source.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .

# Stage the built UI where //go:embed reads it, over the committed placeholder (see
# pkg/tower/webui).
COPY --from=webui /web/dist/ ./pkg/tower/webui/dist/

# The mole binaries plus the e2e helpers. embedui makes the tower serve the admin UI
# from its own binary.
ARG VERSION=dev
ENV VERSION_LDFLAGS="-X github.com/PacketStream-LLC/mole/pkg/cli.Version=${VERSION}"
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    for pkg in mole mole-server; do \
      go build -trimpath -tags embedui -ldflags "${VERSION_LDFLAGS}" -o "/out/${pkg}" "./cmd/${pkg}"; \
    done; \
    for pkg in echo e2ectl httporigin httpcheck mockoidc; do \
      go build -trimpath -o "/out/${pkg}" "./test/${pkg}"; \
    done

FROM build AS client-artifact-build
ARG CLIENT_BINARY_NAME=mole
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    mkdir -p /client-artifacts; \
    for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do \
      goos="${target%/*}"; \
      goarch="${target#*/}"; \
      suffix=""; \
      if [ "${goos}" = windows ]; then suffix=".exe"; fi; \
      CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" \
        go build -trimpath -ldflags "${VERSION_LDFLAGS}" \
        -o "/client-artifacts/${CLIENT_BINARY_NAME}-${goos}-${goarch}${suffix}" ./cmd/mole; \
    done; \
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
      go build -trimpath -ldflags "${VERSION_LDFLAGS} -H windowsgui" \
      -o "/client-artifacts/mole-tray-windows-amd64.exe" ./cmd/mole-tray; \
    cd /client-artifacts; \
    sha256sum * > SHA256SUMS

FROM scratch AS client-artifacts
COPY --from=client-artifact-build /client-artifacts/ /

# mole-nginx is a consumer image: it binds a mole tunnel to a Unix domain socket and
# reverse-proxies HTTP to it with nginx.
FROM nginx:alpine AS mole-nginx
COPY --from=build /out/mole /usr/local/bin/mole
COPY --from=build /out/mole-server /usr/local/bin/mole-server
COPY deploy/test/nginx.conf /etc/nginx/nginx.conf
COPY deploy/test/mole-nginx-entrypoint.sh /usr/local/bin/mole-nginx-entrypoint.sh
RUN chmod +x /usr/local/bin/mole-nginx-entrypoint.sh && mkdir -p /run/mole
ENTRYPOINT ["/usr/local/bin/mole-nginx-entrypoint.sh"]

# runtime is the production server image. User-device clients come from the
# client-artifacts target.
FROM alpine:3.20 AS runtime
# sqlite shared lib + certs for the CGO-linked server binary.
RUN apk add --no-cache ca-certificates sqlite-libs
COPY --from=build /out/mole-server /usr/local/bin/mole-server
ENTRYPOINT ["mole-server"]

# e2e adds the test fixtures to the runtime image. It is a separate stage because
# mockoidc approves every authorization request without authenticating anyone and must
# never ship in a production image.
FROM runtime AS e2e
COPY --from=build /out/mole /usr/local/bin/mole
COPY --from=build /out/echo /usr/local/bin/echo
COPY --from=build /out/e2ectl /usr/local/bin/e2ectl
COPY --from=build /out/httporigin /usr/local/bin/httporigin
COPY --from=build /out/httpcheck /usr/local/bin/httpcheck
COPY --from=build /out/mockoidc /usr/local/bin/mockoidc

# The last stage is what a plain `docker build .` produces, so this alias makes it the
# production image: `e2e` is built FROM runtime and has to come after it. Without the
# alias, forgetting --target ships mockoidc.
FROM runtime AS default
