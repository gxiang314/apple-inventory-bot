# 1.25, not 1.24: gin v1.12.0 declares go 1.25.0, so go.mod's directive moved up
# with it and a 1.24 toolchain refuses the module outright.
#
# --platform=$BUILDPLATFORM: the builder always runs on the native runner arch
# and cross-compiles via GOOS/GOARCH below. Without it, the arm64 half of a
# multi-arch build compiles under QEMU emulation — that's minutes, not seconds.
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder
WORKDIR /usr/src/app
COPY go.mod go.sum ./
RUN go mod download && go mod verify
# The whole tree now, not just main.go — the code lives in cmd/ and internal/.
COPY . .

# Stamped by the release workflow. Defaults keep a plain `docker build` honest
# about not being a release build.
ARG VERSION=dev
ARG COMMIT=none

# CGO_ENABLED=0 is not incidental: the sqlite driver is pure Go precisely so the
# binary can be built without a C toolchain and run on a bare alpine image —
# and so cross-compiling to TARGETARCH needs no C cross-toolchain either.
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -v \
    -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /usr/local/bin/app ./cmd/bot

FROM alpine:3.20
ARG TZ="Asia/Taipei"
ENV TZ=${TZ}
RUN apk add --no-cache tzdata ca-certificates \
    && ln -sf /usr/share/zoneinfo/${TZ} /etc/localtime \
    && echo ${TZ} > /etc/timezone

COPY --from=builder /usr/local/bin/app /usr/local/bin/app

# Price history and watch.yml both live here. Without a mounted volume the
# price history and the listed/delisted state reset on every restart.
#
# Created and chowned BEFORE the VOLUME declaration: Docker snapshots the mount
# point's contents and ownership at that instruction, so a chown afterwards is
# discarded and the container starts with a root-owned /data it cannot write.
#
# uid 1000, not something exotic: a bind mount replaces /data wholesale, so the
# chown below only covers named volumes and `docker run` with no mount. For a
# bind mount the *host* directory's owner is what counts, and this uid has to
# match it or SQLite cannot create history.db — which surfaces as the
# thoroughly misleading "unable to open database file: out of memory (14)"
# (SQLITE_CANTOPEN). 1000 is the first non-system uid on every mainstream
# distro, so it is what a host directory created by a normal user already has,
# and what runtipi's ${APP_DATA_DIR} is owned by.
RUN addgroup -g 1000 bot \
    && adduser -u 1000 -G bot -h /home/bot -D bot \
    && mkdir -p /data \
    && chown -R bot:bot /data
VOLUME /data
ENV WATCH_CONFIG=/data/watch.yml \
    DB_PATH=/data/history.db

# The process went from an outbound-only scraper to a public JSON parser, so a
# parser bug is now reachable by anyone who can send it a request. Dropping root
# means such a bug cannot write outside /data or install anything.
USER bot:bot

EXPOSE 17999
CMD ["/usr/local/bin/app"]
