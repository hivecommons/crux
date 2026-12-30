# ghcr.io/hivecommons/crux — the crux binary plus tmux, which the runtime
# drives to host agent processes. Built by goreleaser (.goreleaser.yaml) from
# the already cross-compiled binary for each platform; `docker build` from a
# checkout works too via the builder stage.
#
# The Go base is a literal FROM, not an ARG: Dependabot's docker ecosystem
# (.github/dependabot.yml) only sees literal image references, and nothing
# passes a --build-arg for the builder image anyway.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN for i in 1 2 3; do go mod download && break; [ "$i" = 3 ] && exit 1; sleep $((i * 2)); done
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/crux ./cmd/crux

FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
# apk upgrade before apk add: the base digest is pinned, so a package
# fixed in the Alpine repository can still be vulnerable in the pinned
# base image until Alpine republishes the tag (busybox 1.38.0-r9 carried
# CVE-2026-124747, fixed in the v3.25 index, #620). Upgrading rolls every
# installed package to the repository's fixed version.
RUN apk upgrade --no-cache \
 && apk add --no-cache tmux ca-certificates git openssh-client bash \
 && adduser -D -u 1000 crux
COPY --from=build /out/crux /usr/local/bin/crux
USER crux
WORKDIR /home/crux
ENV CRUX_SOCKET=/home/crux/crux.sock
ENTRYPOINT ["crux"]
CMD ["--help"]
