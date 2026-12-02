# syntax=docker/dockerfile:1

# Multistage build for server images, user-device client artifacts and e2e helpers.
#
# mole uses gorm.io/driver/sqlite (mattn/go-sqlite3), which requires CGO. We
# therefore build with CGO_ENABLED=1 on a golang Alpine image (musl + gcc) and
# run on a matching Alpine runtime that provides libc, so the sqlite-backed
# tower actually starts in-container. Production runtime images carry only
# mole-server; user-device mole binaries come from client-artifacts.
#
# The Postgres and MySQL/MariaDB drivers are pure Go and need nothing at runtime,
# so pointing MOLE_TOWER_DATABASE at a server engine requires no image change.
# CGO is here for SQLite alone.
#
# The build needs no credentials:
#
#   docker build --target runtime .
ARG GO_VERSION=1.26.2
ARG NODE_VERSION=22
ARG NPM_VERSION=11.6.2

# The admin UI is built first, in its own stage, so the Go builder never needs npm
# and a UI-only change does not invalidate the Go module cache. The output is
# copied into the embed directory so the tower can serve it from its own binary.
FROM node:${NODE_VERSION}-alpine AS webui
ARG NPM_VERSION
WORKDIR /web
# Dependencies are installed from the lock file alone so this layer is reused
# whenever only application source changed.
COPY web/package.json web/package-lock.json ./
RUN npm install --global "npm@${NPM_VERSION}" --no-audit --no-fund \
    && npm ci --no-audit --no-fund
COPY web/ ./
# Sourcemaps are dropped from the image: they are several times larger than the
# bundle and would be compiled into the binary, which cannot use them.
RUN npm run build && find dist -name '*.map' -delete

FROM golang:${GO_VERSION}-alpine AS build
RUN apk add --no-cache gcc musl-dev sqlite-dev
ENV CGO_ENABLED=1
WORKDIR /src

# Cache module downloads separately from the source.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .

# Stage the built UI where //go:embed reads it. This overwrites the placeholder
# committed at that path (see pkg/tower/webui), so the embedui build below embeds
# the real assets rather than the explanatory .gitkeep.
COPY --from=webui /web/dist/ ./pkg/tower/webui/dist/

# Build the mole binaries plus the helpers used by the containerized e2e
# topologies.
#
# embedui is added to every image build: the UI was built in the webui stage above
# and staged into the embed directory, so a container tower serves the admin UI from
# its own binary on the same origin as the API (no CORS, no separate web server).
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
    cd /client-artifacts; \
    sha256sum * > SHA256SUMS

FROM scratch AS client-artifacts
COPY --from=client-artifact-build /client-artifacts/ /

# mole-nginx is a consumer image that binds a mole tunnel to a Unix domain
# socket and reverse-proxies HTTP to it via nginx. The entrypoint starts the
# mole export in the background, waits for the socket, then execs nginx.
FROM nginx:alpine AS mole-nginx
COPY --from=build /out/mole /usr/local/bin/mole
COPY --from=build /out/mole-server /usr/local/bin/mole-server
COPY deploy/test/nginx.conf /etc/nginx/nginx.conf
COPY deploy/test/mole-nginx-entrypoint.sh /usr/local/bin/mole-nginx-entrypoint.sh
RUN chmod +x /usr/local/bin/mole-nginx-entrypoint.sh && mkdir -p /run/mole
ENTRYPOINT ["/usr/local/bin/mole-nginx-entrypoint.sh"]

# runtime is the production server image. User-device clients are distributed from
# the client-artifacts target instead of being hidden inside a server container.
FROM alpine:3.20 AS runtime
# sqlite shared lib + certs for the CGO-linked server binary.
RUN apk add --no-cache ca-certificates sqlite-libs
COPY --from=build /out/mole-server /usr/local/bin/mole-server
ENTRYPOINT ["mole-server"]

# e2e carries the test fixtures on top of the runtime image: the echo origin, the
# tester binaries and the mock OIDC issuer.
#
# They are a SEPARATE stage on purpose. mockoidc approves every authorization request
# without authenticating anyone, so shipping it in a production image would be handing
# out a credential forge; the same argument applies more weakly to the other helpers,
# which only add size and attack surface. The test topologies target this stage
# explicitly.
FROM runtime AS e2e
COPY --from=build /out/mole /usr/local/bin/mole
COPY --from=build /out/echo /usr/local/bin/echo
COPY --from=build /out/e2ectl /usr/local/bin/e2ectl
COPY --from=build /out/httporigin /usr/local/bin/httporigin
COPY --from=build /out/httpcheck /usr/local/bin/httpcheck
COPY --from=build /out/mockoidc /usr/local/bin/mockoidc

# The LAST stage is what a plain `docker build .` produces, and it must be the
# production image rather than the test one. `runtime` cannot simply be moved down
# here because `e2e` is built FROM it, so this alias re-selects it as the default.
#
# Without this, forgetting --target silently ships mockoidc. Defaulting to the safe
# stage means --target is an optimization, not the only thing standing between a
# credential forge and a published image.
FROM runtime AS default
